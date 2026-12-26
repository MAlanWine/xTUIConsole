//go:build !windows && !linux

package engine

import (
	"os"
	"os/exec"
	"syscall"
)

func hideWindow(cmd *exec.Cmd) { cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true} }

func bindLifetime(*exec.Cmd) {}

func started(*os.Process) {}

func terminate(p *os.Process) { _ = p.Signal(syscall.SIGTERM) }
