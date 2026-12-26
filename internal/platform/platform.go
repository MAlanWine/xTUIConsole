// Package platform covers what differs between operating systems: file
// locations, privileges and system service registration.
package platform

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"time"

	"github.com/kardianos/service"

	"xtuiconsole/internal/engine"
	"xtuiconsole/internal/ipc"
)

const serviceName = "xtuiconsole"

// UserData is where data lives when running without the system service.
func UserData() string {
	dir, err := os.UserConfigDir()
	if err != nil {
		dir, _ = os.Getwd()
	}
	return filepath.Join(dir, "xtuiconsole")
}

// Instance bundles the locations of one service instance.
type Instance struct {
	Data     string
	Endpoint ipc.Endpoint
}

// User is the per-user instance used by direct run.
func User() Instance { return Instance{UserData(), ipc.Endpoint{Path: userEndpoint()}} }

// System is the installed system service.
func System() Instance {
	return Instance{systemData(), ipc.Endpoint{Path: systemEndpoint(), System: true}}
}

// Host is an engine being served.
type Host struct {
	e    *engine.Engine
	s    *ipc.Server
	done chan error
}

// Start opens the data directory, claims the endpoint and serves in the
// background. The endpoint is claimed first since it doubles as the lock that
// keeps two processes from writing the same data.
func Start(in Instance, mode string) (*Host, error) {
	if err := ensureDataDir(in.Data, in.Endpoint.System); err != nil {
		return nil, fmt.Errorf("data directory: %w", err)
	}
	s, err := ipc.Listen(in.Endpoint)
	if err != nil {
		return nil, fmt.Errorf("cannot listen on %s: %w", in.Endpoint.Path, err)
	}
	e, err := engine.New(in.Data, mode)
	if err != nil {
		s.Close()
		return nil, err
	}
	h := &Host{e: e, s: s, done: make(chan error, 1)}
	go func() { h.done <- s.Serve(e) }()
	e.Run()
	return h, nil
}

// Close stops all xray processes and releases the endpoint.
func (h *Host) Close() {
	h.s.Close()
	h.e.Close()
}

// program adapts Host to the service manager.
type program struct {
	in   Instance
	mode string
	h    *Host
}

func (p *program) Start(s service.Service) error {
	h, err := Start(p.in, p.mode)
	if err != nil {
		return err
	}
	p.h = h
	go func() {
		if err := <-h.done; err != nil {
			fmt.Fprintln(os.Stderr, "xtui:", err)
			h.e.Close()
			os.Exit(1) // let the service manager restart us
		}
	}()
	return nil
}

func (p *program) Stop(service.Service) error {
	if p.h != nil {
		p.h.Close()
	}
	return nil
}

func newService(p *program) (service.Service, error) {
	return service.New(p, &service.Config{
		Name:        serviceName,
		DisplayName: "xTUIConsole",
		Description: "Manages xray processes; configured with xtui.",
		Executable:  installPath(),
		Arguments:   []string{"serve", "--system"},
		Dependencies: map[bool][]string{true: {
			"Wants=network-online.target",
			"After=network-online.target",
		}}[runtime.GOOS == "linux"],
		Option: service.KeyValue{
			"LimitNOFILE": 1 << 20,
			"OnFailure":   "restart",
			"RunAtLoad":   true,
		},
	})
}

// Serve runs in the foreground, or under the service manager if started by it.
func Serve(in Instance, mode string) error {
	s, err := newService(&program{in: in, mode: mode})
	if err != nil {
		return err
	}
	return s.Run()
}

// ServiceState is the registration state of the system service.
type ServiceState string

const (
	NotInstalled ServiceState = "not_installed"
	Stopped      ServiceState = "stopped"
	Running      ServiceState = "running"
)

// ErrPrivileges is returned by operations that need root or administrator.
var ErrPrivileges = errors.New("administrator privileges are required")

// ErrDeclined means the user said no when asked for administrator rights.
var ErrDeclined = errors.New("the request for administrator rights was declined")

// Elevation is a way to run this program with more rights: a function to call,
// or commands that need the terminal.
type Elevation struct {
	Func func() error
	Auth *exec.Cmd // optional, to be run successfully before Cmd
	Cmd  *exec.Cmd
}

// Install registers and starts the system service, or upgrades an existing
// installation. importFrom optionally names a data directory whose content
// seeds the service on first installation.
func Install(importFrom string) error {
	if !Elevated() {
		return ErrPrivileges
	}
	s, err := newService(&program{})
	if err != nil {
		return err
	}
	state := State()
	if state == Running {
		if err := s.Stop(); err != nil {
			return fmt.Errorf("stopping the old service: %w", err)
		}
		waitState(Stopped)
	}
	sys := System()
	if err := ensureDataDir(sys.Data, true); err != nil {
		return fmt.Errorf("data directory: %w", err)
	}
	if importFrom != "" {
		dst := filepath.Join(sys.Data, engine.StateFile)
		if _, err := os.Stat(dst); errors.Is(err, os.ErrNotExist) {
			err := copyFile(filepath.Join(importFrom, engine.StateFile), dst, 0o600)
			if err != nil && !errors.Is(err, os.ErrNotExist) {
				return fmt.Errorf("importing data: %w", err)
			}
		}
	}
	// Run from a location only administrators can write to; a service binary
	// in, say, a download folder would let any program of that user take over.
	self, err := os.Executable()
	if err != nil {
		return err
	}
	if self, err = filepath.EvalSymlinks(self); err != nil {
		return err
	}
	if !sameFile(self, installPath()) {
		if err := os.MkdirAll(filepath.Dir(installPath()), 0o755); err != nil {
			return err
		}
		if err := copyFile(self, installPath(), 0o755); err != nil {
			return fmt.Errorf("installing the program: %w", err)
		}
	}
	if state == NotInstalled {
		if err := s.Install(); err != nil {
			return err
		}
	}
	if err := s.Start(); err != nil {
		return fmt.Errorf("starting the service: %w", err)
	}
	return waitReachable()
}

// waitReachable waits for the freshly started service to answer.
func waitReachable() error {
	var err error
	for range 40 {
		if _, _, err = ipc.Dial(context.Background(), System().Endpoint); err == nil {
			return nil
		}
		time.Sleep(250 * time.Millisecond)
	}
	return fmt.Errorf("the service was started but does not answer: %w", err)
}

// Uninstall stops and removes the service. Data is kept.
func Uninstall() error {
	s, err := control()
	if err != nil {
		return err
	}
	if State() == Running {
		if err := s.Stop(); err != nil {
			return err
		}
		waitState(Stopped)
	}
	if err := s.Uninstall(); err != nil {
		return err
	}
	if self, err := os.Executable(); err == nil && !sameFile(self, installPath()) {
		_ = os.Remove(installPath())
	}
	return nil
}

func control() (service.Service, error) {
	if !Elevated() {
		return nil, ErrPrivileges
	}
	if State() == NotInstalled {
		return nil, errors.New("the service is not installed")
	}
	return newService(&program{})
}

// StartService starts the installed service.
func StartService() error {
	s, err := control()
	if err != nil {
		return err
	}
	if err := s.Start(); err != nil {
		return err
	}
	return waitReachable()
}

// StopService stops the installed service.
func StopService() error {
	s, err := control()
	if err != nil {
		return err
	}
	return s.Stop()
}

func waitState(want ServiceState) {
	for range 60 {
		if State() == want {
			return
		}
		time.Sleep(250 * time.Millisecond)
	}
}

func sameFile(a, b string) bool {
	x, err1 := os.Stat(a)
	y, err2 := os.Stat(b)
	return err1 == nil && err2 == nil && os.SameFile(x, y)
}

// copyFile replaces dst atomically, which also works while the old program is
// still being executed on Unix.
func copyFile(src, dst string, mode os.FileMode) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.CreateTemp(filepath.Dir(dst), ".xtui-*")
	if err != nil {
		return err
	}
	defer os.Remove(out.Name())
	_, err = io.Copy(out, in)
	if cerr := out.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Chmod(out.Name(), mode)
	}
	if err == nil {
		err = os.Rename(out.Name(), dst)
	}
	return err
}
