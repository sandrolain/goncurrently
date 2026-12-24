//go:build unix

package main

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestDrainsProcessOutput(t *testing.T) {
	c := CommandConfig{Cmd: "sh", Args: []string{"-c", `seq 1 20000; seq 1 20000 >&2; printf 'tail\r'; printf 'errtail' >&2`}}
	var stdout, stderr []string
	_, _, err := executeOnce(c, "", func(s string) { stdout = append(stdout, s) }, func(s string) { stderr = append(stderr, s) }, stopSignals{}, 0)
	if err != nil {
		t.Fatal(err)
	}
	for tail, lines := range map[string][]string{"tail": stdout, "errtail": stderr} {
		if len(lines) != 20001 || lines[20000] != tail {
			t.Fatalf("stream ending in %s delivered %d lines", tail, len(lines))
		}
		for i, line := range lines[:20000] {
			if line != fmt.Sprint(i+1) {
				t.Fatalf("line %d = %q", i+1, line)
			}
		}
	}
}

func TestLongProcessLines(t *testing.T) {
	c := CommandConfig{Cmd: "sh", Args: []string{"-c", `awk 'BEGIN { for (i=0;i<200000;i++) printf "x"; printf "\r\nnext\r\n" }'`}, Duration: "2s"}
	var lines []string
	timedOut, _, err := executeOnce(c, "", func(s string) { lines = append(lines, s) }, nil, stopSignals{}, 0)
	if err != nil || timedOut || len(lines) != 2 || lines[0] != strings.Repeat("x", 200000) || lines[1] != "next" {
		t.Fatalf("long line or following CRLF line lost (lines=%d, timedOut=%t, err=%v)", len(lines), timedOut, err)
	}
}

func TestWaitDelaySuccess(t *testing.T) {
	start := time.Now()
	c := CommandConfig{Cmd: "sh", Args: []string{"-c", "sleep 5 & printf '%s' \"$!\""}}
	var child int
	_, _, err := executeOnce(c, "", func(s string) {
		fmt.Sscan(s, &child)
	}, nil, stopSignals{}, 0)
	if child > 1 {
		_ = syscall.Kill(child, syscall.SIGKILL)
	}
	if err != nil || child <= 1 || time.Since(start) >= 4500*time.Millisecond {
		t.Fatalf("inherited pipe: child=%d, err=%v", child, err)
	}
}

func TestProcessGroupStops(t *testing.T) {
	for _, mode := range []string{"deadline", "immediate", "duration"} {
		t.Run(mode, func(t *testing.T) {
			c := CommandConfig{Cmd: "sleep", Args: []string{"30"}}
			if mode == "duration" {
				c.Duration = "500ms"
			}
			leader, _, cancel, err := startProcess(c, io.Discard, io.Discard)
			if err != nil {
				t.Fatal(err)
			}
			if cancel != nil {
				defer cancel()
			}
			leaderDone := make(chan error, 1)
			leaderReaped := make(chan struct{})
			go func() {
				leaderDone <- leader.Wait()
				close(leaderReaped)
			}()
			defer func() {
				_ = signalProcess(leader.Process, true)
				<-leaderReaped
			}()

			// Join the leader's group. Keeping this member as our own child lets
			// the test reap it and inspect the signal that actually killed it.
			member := exec.Command("sh", "-c", `trap '' TERM; echo ready; exec sleep 30`)
			member.SysProcAttr = &syscall.SysProcAttr{Setpgid: true, Pgid: leader.Process.Pid}
			ready, err := member.StdoutPipe()
			if err != nil {
				t.Fatal(err)
			}
			if err := member.Start(); err != nil {
				t.Fatal(err)
			}
			memberDone := make(chan error, 1)
			defer func() {
				_ = member.Process.Kill()
				<-memberDone
			}()
			memberReady := make(chan string, 1)
			go func() {
				scanner := bufio.NewScanner(ready)
				scanner.Scan()
				memberReady <- scanner.Text()
				memberDone <- member.Wait()
			}()
			select {
			case line := <-memberReady:
				if line != "ready" {
					t.Fatalf("group member did not start: %q", line)
				}
			case <-time.After(time.Second):
				t.Fatal("group member never reported readiness")
			}
			if mode == "duration" {
				<-leaderDone
			} else {
				immediate := make(chan struct{})
				timeout := 80 * time.Millisecond
				if mode == "immediate" {
					close(immediate)
					timeout = 5 * time.Second
				}
				start := time.Now()
				terminateProcess(leader, timeout, leaderDone, immediate)
				elapsed := time.Since(start)
				if (mode == "deadline" && elapsed < timeout) || (mode == "immediate" && elapsed >= timeout) {
					t.Fatalf("incorrect grace period: %s", elapsed)
				}
			}
			select {
			case err := <-memberDone:
				memberDone <- err
				if member.ProcessState.Sys().(syscall.WaitStatus).Signal() != syscall.SIGKILL {
					t.Fatalf("group member did not receive SIGKILL: %v", err)
				}
			case <-time.After(time.Second):
				t.Fatal("group member survived")
			}
		})
	}
}

func TestRunCLIHelper(t *testing.T) {
	if os.Getenv("GONCURRENTLY_TEST_CLI") == "1" {
		os.Exit(run(nil, os.Stdin))
	}
}

type cliRun struct {
	cmd   *exec.Cmd
	lines chan string
	done  chan error
}

func startCLI(t *testing.T, yaml string) *cliRun {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	t.Cleanup(cancel)
	binary, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(ctx, binary, "-test.run=^TestRunCLIHelper$") // #nosec G204 G702 -- re-execute the test binary
	cmd.Env = append(os.Environ(), "GONCURRENTLY_TEST_CLI=1", "GORACE=atexit_sleep_ms=0", "NO_COLOR=1")
	cmd.Stdin = strings.NewReader(yaml)
	pipe, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	cmd.Stderr = cmd.Stdout
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	proc := &cliRun{cmd: cmd, lines: make(chan string, 64), done: make(chan error, 1)}
	go func() {
		scanner := bufio.NewScanner(pipe)
		for scanner.Scan() {
			proc.lines <- scanner.Text()
		}
		close(proc.lines)
		proc.done <- cmd.Wait()
		close(proc.done)
	}()
	t.Cleanup(func() {
		_ = cmd.Process.Signal(syscall.SIGTERM)
		for range proc.lines {
		}
		<-proc.done
	})
	return proc
}

func (p *cliRun) await(t *testing.T, marker string) {
	t.Helper()
	deadline := time.After(3 * time.Second)
	for {
		select {
		case line, ok := <-p.lines:
			if !ok {
				t.Fatalf("CLI exited before %q", marker)
			}
			if strings.Contains(line, marker) {
				return
			}
		case <-deadline:
			t.Fatalf("CLI output never contained %q", marker)
		}
	}
}

func (p *cliRun) finish(t *testing.T, code int) string {
	t.Helper()
	var output strings.Builder
	deadline := time.After(3 * time.Second)
	for {
		select {
		case line, ok := <-p.lines:
			if !ok {
				err := <-p.done
				if p.cmd.ProcessState.ExitCode() != code {
					t.Fatalf("expected exit %d, got %v\n%s", code, err, &output)
				}
				return output.String()
			}
			fmt.Fprintln(&output, line)
		case <-deadline:
			t.Fatalf("CLI never exited; output:\n%s", &output)
		}
	}
}

func TestSetupSignals(t *testing.T) {
	for _, tc := range []struct {
		name, setup, ready string
		sig                syscall.Signal
		code               int
	}{
		{"running", "cmd: sh\n    args: [-c, 'trap \"echo term-handled; exit 0\" TERM; echo ready; i=0; while [ \"$i\" -lt 200 ]; do sleep 0.02; i=$((i+1)); done']", "ready", syscall.SIGINT, 130},
		{"start delay", "cmd: echo\n    args: [unexpected]\n    startAfter: 30s", "Initialized goncurrently", syscall.SIGTERM, 143},
		{"retry delay", "cmd: 'false'\n    restartTries: 1\n    restartAfter: 30s", "scheduling restart", syscall.SIGTERM, 143},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := startCLI(t, "killTimeout: 250\nsetupCommands:\n  - "+tc.setup+"\n  - cmd: echo\n    args: [unexpected]\ncommands: [{cmd: echo, args: [unexpected]}]\nshutdownCommands: [{cmd: echo, args: [unexpected]}]\n")
			p.await(t, tc.ready)
			if err := p.cmd.Process.Signal(tc.sig); err != nil {
				t.Fatal(err)
			}
			output := p.finish(t, tc.code)
			if strings.Contains(output, "unexpected") || (tc.name == "running" && !strings.Contains(output, "term-handled")) {
				t.Fatalf("incorrect setup interruption:\n%s", output)
			}
		})
	}
}

func TestSignalMessages(t *testing.T) {
	p := startCLI(t, "killTimeout: 4000\ncommands: [{cmd: sh, args: [-c, 'trap \"\" TERM; echo main-ready; exec sleep 30']}]")
	p.await(t, "main-ready")
	for _, message := range []string{"Interrupt (terminated) received", "Second interrupt (terminated) received"} {
		if err := p.cmd.Process.Signal(syscall.SIGTERM); err != nil {
			t.Fatal(err)
		}
		p.await(t, message)
	}
	p.finish(t, 0)
}

func TestShutdownSignals(t *testing.T) {
	for _, mainSignal := range []bool{false, true} {
		t.Run(fmt.Sprint(mainSignal), func(t *testing.T) {
			mainCommand := "{cmd: 'true'}"
			if mainSignal {
				mainCommand = "{cmd: sh, args: [-c, 'echo main-ready; exec sleep 30']}"
			}
			p := startCLI(t, "killTimeout: 100\ncommands: ["+mainCommand+"]\nshutdownCommands:\n  - {cmd: sh, args: [-c, 'echo shutdown-ready; exec sleep 30']}\n  - {cmd: echo, args: [unexpected]}\n")
			if mainSignal {
				p.await(t, "main-ready")
				if err := p.cmd.Process.Signal(syscall.SIGTERM); err != nil {
					t.Fatal(err)
				}
			}
			p.await(t, "shutdown-ready")
			if err := p.cmd.Process.Signal(syscall.SIGINT); err != nil {
				t.Fatal(err)
			}
			if got := p.finish(t, 0); strings.Contains(got, "unexpected") {
				t.Fatalf("shutdown continued after signal:\n%s", got)
			}
		})
	}
}

func TestCLIExitStatus(t *testing.T) {
	for _, tc := range []struct {
		name, yaml, present, absent string
		code                        int
	}{
		{"main failure", "commands: [{cmd: 'false', restartTries: 1}]\nshutdownCommands: [{cmd: echo, args: [cleanup]}]", "cleanup", "", 1},
		{"start failure", "commands: [{cmd: missing-goncurrently-test-command}]\nshutdownCommands: [{cmd: echo, args: [cleanup]}]", "cleanup", "", 1},
		{"main timeout", "commands: [{cmd: sleep, args: ['30'], duration: 30ms}]", "timed out", "", 0},
		{"kill others", "killOthers: true\nkillTimeout: 0\ncommands: [{cmd: 'true'}, {cmd: sleep, args: ['30']}]", "Stopping all processes", "", 0},
		{"setup timeout", "setupCommands: [{cmd: sleep, args: ['30'], duration: 30ms, restartTries: 4}]\ncommands: [{cmd: echo, args: [unexpected]}]", "[setup:sleep] failed", "unexpected", 1},
		{"shutdown timeout", "commands: [{cmd: 'true'}]\nshutdownCommands: [{cmd: sleep, args: ['30'], duration: 30ms, restartTries: 4}, {cmd: echo, args: [cleanup]}]", "[shutdown:sleep] failed", "scheduling restart", 1},
		{"shutdown failure", "commands: [{cmd: 'true'}]\nshutdownCommands: [{cmd: 'false'}, {cmd: echo, args: [cleanup]}]", "cleanup", "", 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			output := startCLI(t, tc.yaml).finish(t, tc.code)
			if strings.Contains(tc.name, "timeout") && strings.Contains(output, "scheduling restart") {
				t.Errorf("timed-out command retried:\n%s", output)
			}
			if !strings.Contains(output, tc.present) || (tc.absent != "" && strings.Contains(output, tc.absent)) {
				t.Fatalf("unexpected output:\n%s", output)
			}
		})
	}
}

func TestCLIRejectsInvalidDurationsBeforeSetup(t *testing.T) {
	for _, phase := range []string{"setupCommands", "commands", "shutdownCommands"} {
		for _, field := range []string{"startAfter", "restartAfter", "duration"} {
			t.Run(phase+"/"+field, func(t *testing.T) {
				config := map[string]string{
					"setupCommands": "{cmd: echo, args: [unexpected]}",
					"commands":      "{cmd: 'true'}",
				}
				config[phase] += fmt.Sprintf(", {name: bad, cmd: echo, %s: '-1s'}", field)
				var yaml bytes.Buffer
				for name, entries := range config {
					fmt.Fprintf(&yaml, "%s: [%s]\n", name, strings.TrimPrefix(entries, ", "))
				}
				out := startCLI(t, yaml.String()).finish(t, 1)
				if !strings.Contains(out, field+` in command "bad"`) || strings.Contains(out, "unexpected") {
					t.Fatalf("unexpected validation output:\n%s", out)
				}
			})
		}
	}
}

func TestPipedColorsRespectDetection(t *testing.T) {
	out := startCLI(t, "noColors: false\ncommands: [{cmd: echo, args: [plain-output]}]").finish(t, 0)
	if !strings.Contains(out, "plain-output") || strings.Contains(out, "\x1b[") {
		t.Fatalf("unexpected piped output %q", out)
	}
}

func TestExampleConfigs(t *testing.T) {
	paths, err := filepath.Glob("examples/*.yaml")
	if err != nil || len(paths) == 0 {
		t.Fatalf("can't find example YAML: %v", err)
	}
	for _, path := range paths {
		t.Run(path, func(t *testing.T) {
			data, err := os.ReadFile(path) // #nosec G304 -- path from the local example glob
			if err != nil {
				t.Fatal(err)
			}
			cfg, err := loadConfig(bytes.NewReader(data))
			if err != nil {
				t.Fatal(err)
			}
			if err := validateConfig(cfg); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestTUIInitializationError(t *testing.T) {
	t.Setenv("TERM", "goncurrently-invalid-terminal")
	output := startCLI(t, "enableTUI: true\ncommands: [{cmd: 'true'}]").finish(t, 1)
	if !strings.Contains(output, "TUI failed:") {
		t.Fatalf("missing terminal initialization error: %s", output)
	}
}
