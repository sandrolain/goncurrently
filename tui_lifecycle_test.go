//go:build unix

package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/gdamore/tcell/v2"
	"github.com/rivo/tview"
)

func simulationRouter(t *testing.T, names ...string) (*tuiRouter, tcell.SimulationScreen) {
	t.Helper()
	layout, views := buildTUILayout(append([]string{basePanelName}, names...), nil)
	screen := tcell.NewSimulationScreen("")
	app := tview.NewApplication().SetScreen(screen).SetRoot(layout, true)
	router := &tuiRouter{app: app, baseName: basePanelName, views: views, defaultView: views[basePanelName], runDone: make(chan struct{})}
	router.start()
	t.Cleanup(router.Stop)
	return router, screen
}

func captureConsole(t *testing.T) (stdout, stderr *os.File) {
	t.Helper()
	dir := t.TempDir()
	stdout, err := os.Create(filepath.Join(dir, "stdout")) // #nosec G304 -- test-owned temporary directory
	if err != nil {
		t.Fatal(err)
	}
	stderr, err = os.Create(filepath.Join(dir, "stderr")) // #nosec G304 -- test-owned temporary directory
	if err != nil {
		stdout.Close()
		t.Fatal(err)
	}
	oldOut, oldErr := os.Stdout, os.Stderr
	os.Stdout, os.Stderr = stdout, stderr
	t.Cleanup(func() {
		os.Stdout, os.Stderr = oldOut, oldErr
		stdout.Close()
		stderr.Close()
	})
	return stdout, stderr
}

func consoleText(t *testing.T, file *os.File) string {
	t.Helper()
	p, err := os.ReadFile(file.Name())
	if err != nil {
		t.Fatal(err)
	}
	return string(p)
}

func TestTUIQueuedAndLateWritesFallBack(t *testing.T) {
	stdout, stderr := captureConsole(t)
	view := tview.NewTextView()
	router := &tuiRouter{baseName: basePanelName, defaultView: view}
	line := router.LineWriter("worker", nil, "[worker] ")
	log := router.BaseWriter()
	line("queued")
	fmt.Fprintln(log, "queued log")
	var writers sync.WaitGroup
	writers.Go(func() {
		line("racing")
		fmt.Fprintln(log, "racing log")
	})
	router.drain(true)
	writers.Wait()
	line("late")
	fmt.Fprintln(log, "late log")
	out, logs := consoleText(t, stdout), consoleText(t, stderr)
	for _, value := range []string{"queued", "racing", "late"} {
		if strings.Count(out, "[worker] "+value+"\n") != 1 || strings.Count(logs, value+" log\n") != 1 {
			t.Fatalf("missing or duplicate fallback output: stdout %q, stderr %q", out, logs)
		}
	}
}

func TestTUIStopsAndAwaitsMainBeforeShutdown(t *testing.T) {
	for _, mode := range []string{"ctrl-c", "SIGTERM", "screen error"} {
		t.Run(mode, func(t *testing.T) {
			out, logs := captureConsole(t)
			router, screen := simulationRouter(t, "worker")
			termination := newTerminationManager(nil)
			defer termination.Shutdown()
			dir := t.TempDir()
			ready, stopped := filepath.Join(dir, "pid"), filepath.Join(dir, "stopped")
			cfg := Config{
				KillTimeout: 250,
				Commands: []CommandConfig{{Name: "worker", Cmd: "sh", Args: []string{"-c",
					`trap 'touch "$2"; exit 0' TERM; printf '%s\n' "$$" > "$1"; i=0; while [ "$i" -lt 200 ]; do sleep 0.02; i=$((i+1)); done`, "_", ready, stopped}}},
				ShutdownCommands: []CommandConfig{{Name: "cleanup", Cmd: "sh", Args: []string{"-c",
					`test -f "$2" && ! kill -0 "$(cat "$1")" 2>/dev/null && echo shutdown-after-reap`, "_", ready, stopped}}},
			}
			done := make(chan int, 1)
			go func() { done <- runWithRouter(cfg, router, termination) }()
			defer func() {
				router.Stop()
				<-done
			}()
			awaitFile(t, ready)
			switch mode {
			case "ctrl-c":
				screen.InjectKey(tcell.KeyCtrlC, 0, tcell.ModNone)
			case "SIGTERM":
				if err := syscall.Kill(os.Getpid(), syscall.SIGTERM); err != nil {
					t.Fatal(err)
				}
			case "screen error":
				if err := screen.PostEvent(tcell.NewEventError(errors.New("simulated screen failure"))); err != nil {
					t.Fatal(err)
				}
			}
			want := 0
			if mode == "screen error" {
				want = 1
			}
			select {
			case code := <-done:
				done <- code
				if code != want {
					t.Errorf("exit code %d, want %d", code, want)
				}
			case <-time.After(2 * time.Second):
				t.Fatal("TUI run did not exit")
			}
			if !strings.Contains(consoleText(t, out), "shutdown-after-reap") {
				t.Error("shutdown did not run on the console after reaping the worker")
			}
			stderr := consoleText(t, logs)
			if !strings.Contains(stderr, "[shutdown:cleanup] completed") || (want == 1 && !strings.Contains(stderr, "simulated screen failure")) {
				t.Errorf("missing shutdown log or TUI error on stderr: %q", stderr)
			}
		})
	}
}

func awaitFile(t *testing.T, path string) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if info, err := os.Stat(path); err == nil && info.Size() > 0 {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("command did not write %s", path)
}

func TestTUIPanelKeepsBracketedText(t *testing.T) {
	for input, want := range map[string]string{
		"[INFO] a[0] [red] done":        "[INFO] a[0] [red] done",
		"[\x1b[32mOK\x1b[0m] passed":    "[OK] passed",
		"\x1b[31m[error]\x1b[0m failed": "[error] failed",
	} {
		view := createPanelView("worker", panelAppearance{})
		router := &tuiRouter{baseName: basePanelName, views: map[string]*tview.TextView{"worker": view}}
		router.LineWriter("worker", nil, "[worker stderr] ")(input)
		router.drain(false)
		if got := view.GetText(true); got != "[stderr] "+want+"\n" {
			t.Errorf("panel text for %q = %q, want %q", input, got, want)
		}
	}
}

func TestTUIWaitsForQuitAfterMainCompletes(t *testing.T) {
	captureConsole(t)
	router, screen := simulationRouter(t, "worker")
	termination := newTerminationManager(nil)
	defer termination.Shutdown()
	started := filepath.Join(t.TempDir(), "started")
	cfg := Config{Commands: []CommandConfig{{Name: "worker", Cmd: "sh", Args: []string{"-c", `printf ready > "$1"`, "_", started}}}}
	done := make(chan int, 1)
	go func() { done <- runWithRouter(cfg, router, termination) }()
	defer func() {
		router.Stop()
		<-done
	}()
	awaitFile(t, started)
	var panel string
	for deadline := time.Now().Add(2 * time.Second); !strings.Contains(panel, "[worker] will not restart"); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("main command never completed: %q", panel)
		}
		router.app.QueueUpdate(func() { panel = router.defaultView.GetText(true) })
	}
	select {
	case code := <-done:
		done <- code
		t.Fatalf("TUI exited after main completed with code %d", code)
	case <-time.After(50 * time.Millisecond):
	}
	screen.InjectKey(tcell.KeyCtrlC, 0, tcell.ModNone)
	select {
	case code := <-done:
		done <- code
		if code != 0 {
			t.Errorf("exit code = %d", code)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("TUI did not exit after Ctrl-C")
	}
}

func TestTUIStopsOnSetupFailure(t *testing.T) {
	captureConsole(t)
	router, _ := simulationRouter(t, "worker")
	termination := newTerminationManager(nil)
	defer termination.Shutdown()
	cfg := Config{
		Commands:      []CommandConfig{{Name: "worker", Cmd: "true"}},
		SetupCommands: []CommandConfig{{Name: "failure", Cmd: "false"}},
	}
	if code := runWithRouter(cfg, router, termination); code != 1 {
		t.Errorf("exit code = %d, want 1", code)
	}
	select {
	case <-router.runDone:
	default:
		t.Error("TUI still running after setup failed")
	}
}

func TestConsolePrintsWholeLinesConcurrently(t *testing.T) {
	stdout, _ := captureConsole(t)
	router := &consoleRouter{}
	var workers sync.WaitGroup
	const count = 10
	expected := make(map[string]int)
	for i := range 4 {
		prefix := fmt.Sprintf("[%d] ", i)
		content := strings.Repeat(fmt.Sprint(i), 70000)
		expected[prefix+content] = count
		line := router.LineWriter("", nil, prefix)
		workers.Go(func() {
			for range count {
				line(content)
			}
		})
	}
	workers.Wait()
	for _, line := range strings.Split(strings.TrimSuffix(consoleText(t, stdout), "\n"), "\n") {
		if expected[line] == 0 {
			t.Fatalf("interleaved or unexpected output line (%d bytes)", len(line))
		}
		expected[line]--
	}
	for _, missing := range expected {
		if missing != 0 {
			t.Fatalf("%d lines were lost", missing)
		}
	}
}
