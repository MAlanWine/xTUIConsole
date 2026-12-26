package tui

import (
	"errors"
	"os/exec"

	tea "charm.land/bubbletea/v2"

	. "xtuiconsole/internal/i18n"
	"xtuiconsole/internal/ipc"
	"xtuiconsole/internal/platform"
)

// startScreen is shown while there is no service to talk to.
type startScreen struct {
	a       *app
	probing bool
	doing   string // shown instead of the options
	err     error
	state   platform.ServiceState
	l       list
}

func (s *startScreen) Title() string { return "" }
func (s *startScreen) Typing() bool  { return false }

// first is what happens at program start.
func (s *startScreen) first() tea.Cmd {
	switch o := s.a.opts; o.Then {
	case ThenInstall:
		return s.a.installHere(o.ImportData)
	case ThenStart:
		return s.a.startHere()
	}
	return s.probe()
}

func (s *startScreen) probe() tea.Cmd {
	a := s.a
	s.probing, s.doing = true, T("Connecting...")
	return func() tea.Msg {
		c, st, err := platform.Connect(a.ctx, a.socket)
		var state platform.ServiceState
		if err != nil {
			state = platform.State()
		}
		return runMsg(func() tea.Cmd {
			if a.c != nil {
				return nil
			}
			s.probing, s.err, s.state = false, err, state
			if err == nil {
				return a.connected(c, st)
			}
			return nil
		})
	}
}

type startOption struct {
	label, help string
	do          func() tea.Cmd
}

func (s *startScreen) options() []startOption {
	a := s.a
	quit := startOption{T("Quit"), "", a.quit}
	retry := startOption{T("Try again"), "", s.probe}
	if a.socket != "" {
		return []startOption{retry, quit}
	}
	direct := startOption{T("Direct run"), T("Nothing is installed. Every xray process stops when you quit this program."), a.directRun}
	switch {
	case errors.Is(s.err, ipc.ErrDenied):
		return []startOption{{T("Continue as administrator"), T("Opens this program again with administrator rights, which the service requires."), func() tea.Cmd { return a.reopen("") }}, direct, quit}
	case s.state == platform.NotInstalled:
		return []startOption{direct,
			{T("Install as system service"), T("Profiles keep running in the background and can start at boot. Asks for administrator rights and continues with them."), a.installService}, quit}
	case s.state == platform.Stopped:
		return []startOption{{T("Start the service"), T("Needs administrator rights."), a.startService}, direct, quit}
	}
	return []startOption{retry, direct, quit}
}

func (s *startScreen) Update(msg tea.Msg) tea.Cmd {
	k, ok := msg.(tea.KeyPressMsg)
	if !ok || s.probing {
		return nil
	}
	opts := s.options()
	if s.l.key(k.String(), len(opts)) {
		return nil
	}
	s.l.clamp(len(opts))
	switch k.String() {
	case "enter", "space":
		return opts[s.l.cur].do()
	case "l":
		lang := "zh"
		if Lang() == "zh" {
			lang = "en"
		}
		s.a.langSet = true
		return s.a.setLanguage(lang)
	}
	return nil
}

func (s *startScreen) View(w, h int) string {
	t := s.a.t
	if s.probing {
		return "\n  " + t.dim.Render(s.doing)
	}
	msg := T("The xTUIConsole service is not installed on this machine.")
	switch {
	case s.a.socket != "":
		msg = Err(s.err)
	case errors.Is(s.err, ipc.ErrDenied):
		msg = T("The service is running, but only administrators may configure it.")
	case s.state == platform.Stopped:
		msg = T("The service is installed but not running.")
	case s.state == platform.Running:
		msg = T("The service is running but cannot be reached: %s", Err(s.err))
	}
	opts := s.options()
	out := "\n" + indent(indent(wrap(msg, w-4))) + "\n\n  " + t.dim.Render(T("How do you want to continue?")) + "\n\n"
	out += s.l.view(t, min(w, 50), len(opts), len(opts), true, func(i int) string { return "  " + opts[i].label })
	return out + "\n\n" + t.dim.Render(indent(indent(wrap(opts[s.l.cur].help, w-4))))
}

func (s *startScreen) Hints() []hint {
	return []hint{{"enter", T("choose")}, {"l", "English/中文"}, {"q", T("quit")}}
}

// directRun hosts the service inside this process.
func (a *app) directRun() tea.Cmd {
	var h *platform.Host
	return a.background(func() (err error) {
		h, err = platform.Start(platform.User(), "direct")
		return err
	}, func(err error) tea.Cmd {
		if err != nil {
			return a.fail(err)
		}
		a.host = h
		a.start.probing, a.start.doing = true, T("Connecting...")
		return func() tea.Msg {
			c, st, err := ipc.Dial(a.ctx, platform.User().Endpoint)
			return runMsg(func() tea.Cmd {
				a.start.probing = false
				if err != nil {
					return a.fail(err)
				}
				return a.connected(c, st)
			})
		}
	})
}

// service runs an operation on the system service, asking for more rights if
// this process lacks them.
func (a *app) service(f func() error, args []string, ok func() tea.Cmd) tea.Cmd {
	done := func(err error) tea.Cmd {
		if err != nil {
			return a.fail(err)
		}
		return ok()
	}
	if platform.Elevated() {
		return a.background(f, done)
	}
	el := platform.RunElevated(args...)
	if el.Cmd != nil {
		return a.exec(el.Cmd, done)
	}
	return a.background(el.Func, done)
}

// exec hands the terminal to another program.
func (a *app) exec(c *exec.Cmd, done func(error) tea.Cmd) tea.Cmd {
	return tea.ExecProcess(c, func(err error) tea.Msg { return runMsg(func() tea.Cmd { return done(err) }) })
}

// serviceHere performs a service operation in this process and then connects.
func (a *app) serviceHere(doing string, f func() error) tea.Cmd {
	a.c, a.modals, a.stack = nil, nil, nil
	a.start.probing, a.start.doing = true, doing
	return a.background(f, func(err error) tea.Cmd {
		if err == nil {
			return a.start.probe()
		}
		a.open(alert(a, T("Error"), Err(err)))
		return a.start.probe()
	})
}

func (a *app) installHere(importFrom string) tea.Cmd {
	h := a.host
	a.host = nil
	return a.serviceHere(T("Installing the service..."), func() error {
		if h != nil { // it would compete with the service for the same ports
			h.Close()
		}
		return platform.Install(importFrom)
	})
}

func (a *app) startHere() tea.Cmd {
	return a.serviceHere(T("Starting the service..."), platform.StartService)
}

func (a *app) startService() tea.Cmd {
	if platform.Elevated() {
		return a.startHere()
	}
	return a.reopen(ThenStart)
}

// installService installs or updates the system service.
func (a *app) installService() tea.Cmd {
	install := func() tea.Cmd {
		if platform.Elevated() {
			return a.installHere(platform.UserData())
		}
		return a.reopen(ThenInstall)
	}
	if a.host == nil {
		return install()
	}
	return a.confirm(T("Install as system service"), T("The profiles of this direct run are stopped and copied to the service. Those marked for autostart are started again by it."), T("Install"), install)
}

// reopen continues in a new instance with administrator rights, since only
// administrators can talk to the service. The new instance first performs the
// given service operation, if any. If the user declines, nothing changes.
func (a *app) reopen(then string) tea.Cmd {
	args := []string{"--lang", Lang()}
	if then != "" {
		args = append(args, "--then", then, "--import-data", platform.UserData())
	}
	el := platform.Reopen(args...)
	if el.Func != nil {
		return a.background(el.Func, func(err error) tea.Cmd {
			if err != nil {
				return a.fail(err)
			}
			a.quitting = true
			return tea.Quit
		})
	}
	return a.exec(el.Auth, func(err error) tea.Cmd {
		if err != nil {
			return a.fail(platform.ErrDeclined)
		}
		if a.host != nil {
			a.host.Close()
			a.host = nil
		}
		return a.exec(el.Cmd, func(err error) tea.Cmd {
			if err != nil {
				a.open(alert(a, T("Error"), Err(err)))
				return a.disconnected()
			}
			a.quitting = true
			return tea.Quit
		})
	})
}
