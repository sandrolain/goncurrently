package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"sync"
	"time"

	"github.com/fatih/color"
)

// lineWriter assembles complete lines across writes and serializes both streams.
type lineWriter struct {
	mu      *sync.Mutex
	pending []byte
	emit    func(string)
}

func (w *lineWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	n := len(p)
	for {
		i := bytes.IndexByte(p, '\n')
		if i < 0 {
			w.pending = append(w.pending, p...)
			return n, nil
		}
		w.pending = append(w.pending, p[:i]...)
		w.emit(string(bytes.TrimSuffix(w.pending, []byte{'\r'})))
		w.pending = w.pending[:0]
		p = p[i+1:]
	}
}

func (w *lineWriter) flush() {
	if len(w.pending) > 0 {
		w.emit(string(bytes.TrimSuffix(w.pending, []byte{'\r'})))
		w.pending = nil
	}
}

func logCommandLine(stdoutWriter, stderrWriter func(string), identifier, message string) {
	switch {
	case stderrWriter != nil:
		stderrWriter(message)
	case stdoutWriter != nil:
		stdoutWriter(message)
	default:
		fmt.Fprintf(errorOutput, "%s%s\n", identifier, message) //nolint:errcheck
	}
}

func terminateProcess(cmd *exec.Cmd, killTimeout time.Duration, done <-chan error, immediate <-chan struct{}) {
	if cmd == nil || cmd.Process == nil {
		return
	}
	timer := time.NewTimer(killTimeout)
	defer timer.Stop()
	_ = signalProcess(cmd.Process, false) //nolint:errcheck
	if killTimeout <= 0 || !waitForGroup(cmd.Process, timer.C, immediate) {
		_ = signalProcess(cmd.Process, true) //nolint:errcheck
	}
	<-done //nolint:errcheck // Only reaping matters after a stop.
}

func waitForGroup(process *os.Process, deadline <-chan time.Time, immediate <-chan struct{}) bool {
	poll := time.NewTicker(10 * time.Millisecond)
	defer poll.Stop()
	for processGroupAlive(process) {
		select {
		case <-poll.C:
		case <-immediate:
			return false
		case <-deadline:
			return false
		}
	}
	return true
}

func startProcess(c CommandConfig, stdout, stderr io.Writer) (*exec.Cmd, context.Context, context.CancelFunc, error) {
	var ctx context.Context
	var cancel context.CancelFunc
	var cmd *exec.Cmd
	dur, _ := time.ParseDuration(c.Duration) //nolint:errcheck // Validated before execution.
	if dur > 0 {
		ctx, cancel = context.WithTimeout(context.Background(), dur)
		cmd = exec.CommandContext(ctx, c.Cmd, c.Args...) // #nosec G204 -- controlled config
		cmd.Cancel = func() error { return signalProcess(cmd.Process, true) }
	} else {
		cmd = exec.Command(c.Cmd, c.Args...) // #nosec G204 -- controlled config
	}
	configureProcess(cmd)
	cmd.WaitDelay = 2 * time.Second
	if c.Env != nil {
		cmd.Env = os.Environ()
		for k, v := range c.Env {
			cmd.Env = append(cmd.Env, fmt.Sprintf("%s=%s", k, v))
		}
	}
	cmd.Stdout, cmd.Stderr = stdout, stderr
	if err := cmd.Start(); err != nil {
		if cancel != nil {
			cancel()
		}
		return nil, ctx, nil, err
	}
	return cmd, ctx, cancel, nil
}

func executeOnce(c CommandConfig, identifier string, stdoutWriter, stderrWriter func(string), signals stopSignals, killTimeout time.Duration) (bool, bool, error) {
	if waitDelay(0, signals.stop) {
		return false, true, nil
	}
	var mu sync.Mutex
	stdout := &lineWriter{mu: &mu, emit: stdoutWriter}
	stderr := &lineWriter{mu: &mu, emit: stderrWriter}
	cmd, ctx, cancel, err := startProcess(c, commandOutput(c.Silent, stdout), commandOutput(c.Silent, stderr))
	if errors.Is(err, context.DeadlineExceeded) {
		return true, false, err
	}
	if err != nil {
		logCommandLine(stdoutWriter, stderrWriter, identifier, fmt.Sprintf("failed to start: %v", err))
		return false, false, err
	}
	var deadline <-chan struct{}
	if cancel != nil {
		defer cancel()
		deadline = ctx.Done()
	}
	defer stdout.flush()
	defer stderr.flush()
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()

	select {
	case err := <-done:
		return processOutcome(ctx, err)
	case <-deadline:
		select {
		case err := <-done:
			return processOutcome(ctx, err)
		default:
			_ = signalProcess(cmd.Process, true) //nolint:errcheck
			<-done                               //nolint:errcheck // Only reaping matters after a timeout.
			return true, false, ctx.Err()
		}
	case <-signals.stop:
		terminateProcess(cmd, killTimeout, done, signals.immediate)
		logCommandLine(stdoutWriter, stderrWriter, identifier, "interrupted")
		return false, true, nil
	}
}

func processOutcome(ctx context.Context, err error) (bool, bool, error) {
	if errors.Is(err, exec.ErrWaitDelay) {
		return false, false, nil
	}
	return err != nil && ctx != nil && ctx.Err() == context.DeadlineExceeded, false, err
}

func commandOutput(silent bool, writer *lineWriter) io.Writer {
	if silent || writer.emit == nil {
		return io.Discard
	}
	return writer
}

func logCommandOutcome(name string, err error, timedOut bool) {
	switch {
	case err == nil:
		baseLog("[%s] completed successfully", name)
	case timedOut:
		baseLog("[%s] timed out: %v", name, err)
	default:
		baseLog("[%s] exited with error: %v", name, err)
	}
}

func handleNoRestart(name string, killOthers bool, alert *color.Color, requestStop func()) {
	if killOthers {
		alert.Fprintf(errorOutput, "Stopping all processes due to killOnExit triggered by '%s'\n", name) //nolint:errcheck
		if requestStop != nil {
			requestStop()
		}
	}
	baseLog("[%s] will not restart (killOthers=%t)", name, killOthers)
}

func logRestartSchedule(name string, attempt int, restartTries int, triesLeft int) {
	if restartTries >= 0 {
		baseLog("[%s] scheduling restart (attempt %d of %d, remaining retries %d)", name, attempt, restartTries+1, triesLeft)
		return
	}
	baseLog("[%s] scheduling restart (attempt %d)", name, attempt)
}

func runManagedCommand(c CommandConfig, col *color.Color, sink outputRouter, signals stopSignals, killTimeout time.Duration, killOthers bool, requestStop func()) bool {
	identifier := fmt.Sprintf("[%s] ", c.Name)
	stdoutPrefix := identifier
	stderrPrefix := fmt.Sprintf("[%s stderr] ", c.Name)
	stdoutWriter := sink.LineWriter(c.Name, col, stdoutPrefix)
	stderrWriter := sink.LineWriter(c.Name, col, stderrPrefix)
	alert := color.New(color.FgRed, color.Bold)
	if waitStartDelay(c, signals.stop) {
		baseLog("[%s] start aborted before launch", c.Name)
		return false
	}
	run := func(signals stopSignals) (failed, interrupted bool) {
		return runWithRestarts(c, identifier, stdoutWriter, stderrWriter, signals, killTimeout)
	}
	if c.Watch != nil {
		failed := runWatched(c, signals, func(signals stopSignals) { run(signals) })
		if failed {
			handleNoRestart(c.Name, killOthers, alert, requestStop)
		}
		return failed
	}
	failed, interrupted := run(signals)
	if !interrupted {
		handleNoRestart(c.Name, killOthers, alert, requestStop)
	}
	return failed
}

// runWithRestarts runs a command and its retries until it finishes or is stopped.
func runWithRestarts(c CommandConfig, identifier string, stdoutWriter, stderrWriter func(string), signals stopSignals, killTimeout time.Duration) (failed, interrupted bool) {
	triesLeft := c.RestartTries
	baseLog("[%s] starting", c.Name)
	attempt := 1
	for {
		timedOut, interrupted, err := executeOnce(c, identifier, stdoutWriter, stderrWriter, signals, killTimeout)
		if interrupted {
			baseLog("[%s] interrupted", c.Name)
			return false, true
		}
		logCommandOutcome(c.Name, err, timedOut)
		if !shouldRestart(err, timedOut, &triesLeft, c.RestartTries) {
			return err != nil && !timedOut, false
		}
		attempt++
		logRestartSchedule(c.Name, attempt, c.RestartTries, triesLeft)
		if waitRestartDelay(c, signals.stop) {
			baseLog("[%s] restart aborted due to stop signal", c.Name)
			return false, true
		}
		baseLog("[%s] restarting now", c.Name)
	}
}

func waitStartDelay(c CommandConfig, stop <-chan struct{}) bool {
	d, _ := time.ParseDuration(c.StartAfter) //nolint:errcheck // Validated before execution.
	return waitDelay(d, stop)
}

func waitRestartDelay(c CommandConfig, stop <-chan struct{}) bool {
	d, _ := time.ParseDuration(c.RestartAfter) //nolint:errcheck // Validated before execution.
	return waitDelay(d, stop)
}

func waitDelay(d time.Duration, stop <-chan struct{}) bool {
	if d > 0 {
		timer := time.NewTimer(d)
		defer timer.Stop()
		select {
		case <-stop:
			return true
		case <-timer.C:
		}
	}
	select {
	case <-stop:
		return true
	default:
		return false
	}
}

func shouldRestart(err error, timedOut bool, triesLeft *int, restartTries int) bool {
	if err == nil || timedOut {
		return false
	}
	if restartTries < 0 {
		return true
	}
	if *triesLeft > 0 {
		*triesLeft--
		return true
	}
	return false
}
