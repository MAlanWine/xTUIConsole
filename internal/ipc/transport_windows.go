package ipc

import (
	"context"
	"errors"
	"io/fs"
	"net"

	"github.com/Microsoft/go-winio"
	"golang.org/x/sys/windows"
)

func listen(ep Endpoint) (net.Listener, error) {
	// Whoever can talk to the service can make it run programs, so access to
	// the pipe is equivalent to access to the service's account.
	sddl := "D:P(A;;GA;;;SY)(A;;GA;;;BA)"
	if !ep.System {
		u, err := windows.GetCurrentProcessToken().GetTokenUser()
		if err != nil {
			return nil, err
		}
		sddl = "D:P(A;;GA;;;" + u.User.Sid.String() + ")"
	}
	l, err := winio.ListenPipe(ep.Path, &winio.PipeConfig{SecurityDescriptor: sddl})
	if err != nil && (errors.Is(err, windows.ERROR_ACCESS_DENIED) || errors.Is(err, windows.ERROR_PIPE_BUSY)) {
		if c, derr := winio.DialPipeContext(context.Background(), ep.Path); derr == nil {
			c.Close()
			return nil, errors.New("another instance is already running")
		}
	}
	return l, err
}

func dial(ctx context.Context, path string) (net.Conn, error) {
	return winio.DialPipeContext(ctx, path)
}

func notListening(err error) bool { return errors.Is(err, fs.ErrNotExist) }
