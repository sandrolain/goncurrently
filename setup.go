package main

import (
	"fmt"
	"time"

	"github.com/fatih/color"
)

func runSequence(phase string, cmds []CommandConfig, colors []*color.Color, sink outputRouter, signals stopSignals, killTimeout time.Duration) bool {
	failed := false
	for i, c := range cmds {
		if waitStartDelay(c, signals.stop) {
			break
		}
		label := fmt.Sprintf("%s:%s", phase, c.Name)
		col := colors[i%len(colors)]
		stdout := sink.LineWriter(basePanelName, col, fmt.Sprintf("[%s] ", label))
		stderr := sink.LineWriter(basePanelName, col, fmt.Sprintf("[%s stderr] ", label))
		baseLog("[%s] starting", label)
		success, interrupted := runSetupWithRetries(c, "["+label+"] ", stdout, stderr, signals, killTimeout)
		if interrupted {
			break
		}
		if !success {
			baseLog("[%s] failed", label)
			failed = true
			if phase == "setup" {
				break
			}
			continue
		}
		baseLog("[%s] completed", label)
	}
	return failed
}

func runSetupWithRetries(c CommandConfig, identifier string, stdoutWriter, stderrWriter func(string), signals stopSignals, killTimeout time.Duration) (success, stopped bool) {
	triesLeft := c.RestartTries
	for {
		timedOut, interrupted, err := executeOnce(c, identifier, stdoutWriter, stderrWriter, signals, killTimeout)
		if interrupted {
			return false, true
		}
		if timedOut {
			logCommandLine(stdoutWriter, stderrWriter, identifier, "timed out")
			return false, false
		}
		if err == nil {
			return true, false
		}
		if !shouldRestart(err, false, &triesLeft, c.RestartTries) {
			return false, false
		}
		baseLog("%sscheduling restart", identifier)
		if waitRestartDelay(c, signals.stop) {
			return false, true
		}
	}
}
