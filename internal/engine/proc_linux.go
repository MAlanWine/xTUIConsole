package engine

import (
	"os"
	"os/exec"
	"syscall"
)

func hideWindow(cmd *exec.Cmd) { cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true} }

// bindLifetime makes the kernel kill the child when we die. The signal is tied
// to the creating thread, which is why run() locks its goroutine to a thread.
func bindLifetime(cmd *exec.Cmd) { cmd.SysProcAttr.Pdeathsig = syscall.SIGKILL }

func started(*os.Process) {}

func terminate(p *os.Process) { _ = p.Signal(syscall.SIGTERM) }
