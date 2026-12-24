//go:build unix

package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

func writeTestFile(t *testing.T, path string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(time.Now().String()), 0o600); err != nil {
		t.Fatal(err)
	}
}

func testWatcher(t *testing.T, cfg WatchConfig) *fileWatcher {
	t.Helper()
	cfg.Debounce = "50ms"
	w, err := newFileWatcher("test", cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(w.close)
	return w
}

func expectChange(t *testing.T, w *fileWatcher, want bool, action string) {
	t.Helper()
	wait := 3 * time.Second
	if !want {
		wait = 300 * time.Millisecond
	}
	select {
	case <-w.changes:
		if !want {
			t.Fatalf("unexpected change after: %s", action)
		}
	case <-time.After(wait):
		if want {
			t.Fatalf("no change after: %s", action)
		}
	}
}

func TestWatcherSelectsFiles(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{"main.go", "sub/deep/a.go", "dist/out.go", "node_modules/x/x.go"} {
		writeTestFile(t, filepath.Join(dir, name))
	}
	w := testWatcher(t, WatchConfig{Paths: []string{dir}, Include: []string{"*.go"}, Ignore: []string{"dist/", "sub/skip"}})
	for _, step := range []struct {
		name string
		want bool
	}{
		{"main.go", true},
		{"sub/deep/a.go", true},
		{"notes.txt", false},
		{"dist/out.go", false},
		{"node_modules/x/x.go", false},
		{"sub/skip/b.go", false},
		{"created/later/c.go", true}, // The file may exist before its directory is watched.
		{"created/later/c.go", true},
	} {
		writeTestFile(t, filepath.Join(dir, step.name))
		expectChange(t, w, step.want, "write "+step.name)
	}
	if err := os.Remove(filepath.Join(dir, "main.go")); err != nil {
		t.Fatal(err)
	}
	expectChange(t, w, true, "remove main.go")
	if err := os.Chmod(filepath.Join(dir, "sub/deep/a.go"), 0o400); err != nil {
		t.Fatal(err)
	}
	expectChange(t, w, false, "chmod")
}

func TestWatcherSingleFileSurvivesReplacement(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "app.conf")
	writeTestFile(t, file)
	w := testWatcher(t, WatchConfig{Paths: []string{file}, Include: []string{"*.go"}})
	for range 2 {
		writeTestFile(t, file+".tmp")
		if err := os.Rename(file+".tmp", file); err != nil {
			t.Fatal(err)
		}
		expectChange(t, w, true, "replace file")
	}
	writeTestFile(t, filepath.Join(dir, "other"))
	expectChange(t, w, false, "write sibling")
}

func TestWatcherDebouncesBursts(t *testing.T) {
	dir := t.TempDir()
	w := testWatcher(t, WatchConfig{Paths: []string{dir}})
	for i := range 10 {
		writeTestFile(t, filepath.Join(dir, fmt.Sprint(i)))
	}
	expectChange(t, w, true, "burst")
	expectChange(t, w, false, "burst already reported")
}

func TestWatchPatterns(t *testing.T) {
	for _, tc := range []struct {
		pattern, rel string
		want         bool
	}{
		{"*.go", "a/b/c.go", true},
		{"*.go", "a.go/x.txt", false},
		{"cmd/*.go", "cmd/main.go", true},
		{"./cmd/*.go", "cmd/main.go", true},
		{"cmd/*.go", "cmd/sub/main.go", false},
	} {
		if got := matchesAny([]string{tc.pattern}, tc.rel); got != tc.want {
			t.Errorf("match %q against %q = %t", tc.pattern, tc.rel, got)
		}
	}
}

func TestWatchValidation(t *testing.T) {
	for name, yaml := range map[string]string{
		"no paths":     "commands: [{cmd: echo, watch: {include: ['*.go']}}]",
		"empty path":   "commands: [{cmd: echo, watch: {paths: ['']}}]",
		"bad pattern":  "commands: [{cmd: echo, watch: {paths: [.], include: ['[']}}]",
		"double star":  "commands: [{cmd: echo, watch: {paths: [.], ignore: ['a/**/b']}}]",
		"bad debounce": "commands: [{cmd: echo, watch: {paths: [.], debounce: soon}}]",
		"setup":        "setupCommands: [{cmd: echo, watch: {paths: [.]}}]\ncommands: [{cmd: echo}]",
		"shutdown":     "shutdownCommands: [{cmd: echo, watch: {paths: [.]}}]\ncommands: [{cmd: echo}]",
	} {
		t.Run(name, func(t *testing.T) {
			cfg, err := loadConfig(strings.NewReader(yaml))
			if err != nil {
				t.Fatal(err)
			}
			if err := validateConfig(cfg); err == nil {
				t.Error("invalid watch configuration accepted")
			}
		})
	}
}

func TestCLIWatch(t *testing.T) {
	for _, tc := range []struct{ name, script, idle, event string }{
		{"running command", "echo run-$$; exec sleep 30", "run-", "files changed, restarting"},
		{"finished command", "echo run-$$", "waiting for file changes", "files changed, running again"},
		{"failed command", "echo run-$$; exit 1", "waiting for file changes", "files changed, running again"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			p := startCLI(t, fmt.Sprintf("killOthers: true\nkillTimeout: 1000\ncommands: [{name: w, cmd: sh, args: [-c, %q], watch: {paths: [%q], debounce: 20ms}}]", tc.script, dir))
			for i := range 2 {
				p.await(t, tc.idle)
				writeTestFile(t, filepath.Join(dir, fmt.Sprint(i)))
				p.await(t, tc.event)
				p.await(t, "[w] starting")
			}
			p.await(t, tc.idle)
			if err := p.cmd.Process.Signal(syscall.SIGTERM); err != nil {
				t.Fatal(err)
			}
			p.finish(t, 0)
		})
	}
}

func TestCLIWatchStopsPreviousProcess(t *testing.T) {
	dir, pids := t.TempDir(), t.TempDir()
	p := startCLI(t, fmt.Sprintf("commands: [{name: w, cmd: sh, args: [-c, 'sleep 30 & touch %s/$!; echo ready; wait'], watch: {paths: [%q], debounce: 20ms}}]", pids, dir))
	p.await(t, "ready")
	entries, err := os.ReadDir(pids)
	if err != nil || len(entries) != 1 {
		t.Fatalf("entries = %v, err = %v", entries, err)
	}
	var pid int
	if _, err := fmt.Sscan(entries[0].Name(), &pid); err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, filepath.Join(dir, "change"))
	p.await(t, "ready")
	if syscall.Kill(pid, 0) == nil {
		t.Error("descendant of the previous run is still alive")
	}
}

func TestCLIWatchMissingPath(t *testing.T) {
	out := startCLI(t, "commands: [{cmd: echo, args: [unexpected], watch: {paths: [does-not-exist]}}]").finish(t, 1)
	if !strings.Contains(out, "cannot watch files") || strings.Contains(out, "unexpected") {
		t.Errorf("incorrect output for a missing path:\n%s", out)
	}
}
