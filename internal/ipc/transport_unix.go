//go:build !windows

package ipc

import (
	"context"
	"errors"
	"io/fs"
	"net"
	"os"
	"path/filepath"
	"syscall"
	"time"
)

func listen(ep Endpoint) (net.Listener, error) {
	// The directory, not just the socket, is private: this closes the window
	// between bind and chmod.
	if err := os.MkdirAll(filepath.Dir(ep.Path), 0o700); err != nil {
		return nil, err
	}
	l, err := net.Listen("unix", ep.Path)
	if errors.Is(err, syscall.EADDRINUSE) {
		if c, derr := net.DialTimeout("unix", ep.Path, time.Second); derr == nil {
			c.Close()
			return nil, errors.New("another instance is already running")
		}
		if err := os.Remove(ep.Path); err != nil { // left over from a crash
			return nil, err
		}
		l, err = net.Listen("unix", ep.Path)
	}
	if err != nil {
		return nil, err
	}
	if err := os.Chmod(ep.Path, 0o600); err != nil {
		l.Close()
		return nil, err
	}
	return l, nil
}

func dial(ctx context.Context, path string) (net.Conn, error) {
	return (&net.Dialer{}).DialContext(ctx, "unix", path)
}

func notListening(err error) bool {
	return errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ECONNREFUSED)
}
