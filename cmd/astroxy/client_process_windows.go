package main

import (
	"os/exec"
	"strconv"
	"syscall"
	"time"
)

func configureClientCommand(command *exec.Cmd) {
	command.Cancel = func() error {
		kill := exec.Command("taskkill.exe", "/PID", strconv.Itoa(command.Process.Pid), "/T", "/F")
		kill.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
		if err := kill.Run(); err != nil {
			return command.Process.Kill()
		}
		return nil
	}
	command.WaitDelay = 2 * time.Second
}
