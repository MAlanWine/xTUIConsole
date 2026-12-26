package platform

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"testing"
	"time"

	"github.com/Microsoft/go-winio"

	"xtuiconsole/internal/ipc"
)

// TestShellRun covers everything about shellRun but the consent prompt, by
// using an ordinary verb.
func TestShellRun(t *testing.T) {
	code, err := shellRun("open", os.Getenv("ComSpec"), true, "/c", "exit 7")
	if err != nil || code != 7 {
		t.Errorf("code %d, err %v", code, err)
	}
	if _, err := shellRun("open", `C:\no\such\program.exe`, true); err == nil {
		t.Error("missing program: no error")
	}
}

func TestWaitExit(t *testing.T) {
	c := exec.Command(os.Getenv("ComSpec"), "/c", "ping -n 2 127.0.0.1 >nul")
	if err := c.Start(); err != nil {
		t.Fatal(err)
	}
	go func() { _ = c.Wait() }()
	start := time.Now()
	WaitExit(c.Process.Pid)
	if d := time.Since(start); d < 500*time.Millisecond || d > 20*time.Second {
		t.Errorf("waited %v", d)
	}
	WaitExit(c.Process.Pid) // gone: returns at once
}

// TestDeniedPipe checks that a service this user may not use is told apart
// from one that does not run.
func TestDeniedPipe(t *testing.T) {
	if Elevated() {
		t.Skip("needs an ordinary user")
	}
	path := fmt.Sprintf(`\\.\pipe\xtui-denied-%d`, os.Getpid())
	l, err := winio.ListenPipe(path, &winio.PipeConfig{SecurityDescriptor: "D:P(A;;GA;;;SY)"})
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	if _, _, err := ipc.Dial(context.Background(), ipc.Endpoint{Path: path}); !errors.Is(err, ipc.ErrDenied) {
		t.Errorf("got %v", err)
	}
	if err := Install(""); !errors.Is(err, ErrPrivileges) {
		t.Errorf("install without rights: %v", err)
	}
}
