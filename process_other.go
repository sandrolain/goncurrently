//go:build !unix

package main

import (
	"os"
	"os/exec"
)

func configureProcess(_ *exec.Cmd) {}

func signalProcess(process *os.Process, _ bool) error {
	if process.Pid <= 1 {
		return os.ErrProcessDone
	}
	return process.Kill()
}

func processGroupAlive(_ *os.Process) bool { return false }
