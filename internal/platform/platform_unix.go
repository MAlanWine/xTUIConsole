//go:build !windows

package platform

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"

	"github.com/kardianos/service"
)

func systemData() string {
	if runtime.GOOS == "darwin" {
		return "/Library/Application Support/xtuiconsole"
	}
	return "/var/lib/xtuiconsole"
}

func systemEndpoint() string {
	if runtime.GOOS == "linux" {
		return "/run/xtuiconsole/xtui.sock"
	}
	return "/var/run/xtuiconsole/xtui.sock"
}

func userEndpoint() string { return filepath.Join(UserData(), "run", "xtui.sock") }

func installPath() string { return "/usr/local/bin/xtui" }

// Elevated reports whether we run as root.
func Elevated() bool { return os.Geteuid() == 0 }

func ensureDataDir(dir string, _ bool) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	return os.Chmod(dir, 0o700)
}

// State queries the service manager.
func State() ServiceState {
	s, err := newService(&program{})
	if err != nil {
		return NotInstalled
	}
	switch st, err := s.Status(); {
	case err != nil:
		return NotInstalled
	case st == service.StatusRunning:
		return Running
	default:
		return Stopped
	}
}

func sudo(args ...string) *exec.Cmd {
	self, err := os.Executable()
	if err != nil {
		self = "xtui"
	}
	return exec.Command("sudo", append([]string{self}, args...)...)
}

// RunElevated runs "xtui args..." as root in the current terminal.
func RunElevated(args ...string) Elevation { return Elevation{Cmd: sudo(args...)} }

// Reopen runs "xtui args..." as root in the current terminal, taking the place
// of this process until it ends. Auth asks for the password beforehand, so
// that nothing has to be stopped if the user is refused.
func Reopen(args ...string) Elevation {
	return Elevation{Auth: exec.Command("sudo", "-v"), Cmd: sudo(args...)}
}

// WaitExit is only needed where Reopen leaves two processes behind.
func WaitExit(int) {}

// OwnWindow reports whether the window disappears together with the program.
func OwnWindow() bool { return false }
