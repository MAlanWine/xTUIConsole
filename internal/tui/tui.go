// Package tui implements the interactive configurator.
package tui

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/atotto/clipboard"
	"github.com/charmbracelet/x/ansi"

	"xtuiconsole/internal/api"
	. "xtuiconsole/internal/i18n"
	"xtuiconsole/internal/ipc"
	"xtuiconsole/internal/platform"
)

// screen is a page: a tab, or something opened on top of one.
type screen interface {
	Update(msg tea.Msg) tea.Cmd
	View(w, h int) string
	Hints() []hint
	Title() string
	// Typing reports that plain keys are text input, so that global
	// shortcuts must stay off.
	Typing() bool
}

// modal is a dialog that takes all input until closed.
type modal interface {
	Update(msg tea.Msg) tea.Cmd
	View(w, h int) string
	Hints() []hint
}

// app is the root model. Screens hold a pointer to it and are only touched
// from its Update method.
type app struct {
	ctx     context.Context
	socket  string
	langSet bool
	opts    Options

	w, h int
	t    *theme

	c      *ipc.Client
	status api.Status
	host   *platform.Host // set in direct run

	start  *startScreen // shown while not connected
	tab    int
	tabs   []screen
	stack  []screen
	modals []modal

	toast    string
	toastSt  *lipgloss.Style
	toastID  int
	busy     int
	quitting bool
}

type (
	runMsg   func() tea.Cmd // work to finish on the update loop
	tickMsg  time.Time
	toastEnd int
	openMsg  struct{} // sent to a screen when it becomes visible
)

// Options configures Run.
type Options struct {
	Socket  string // endpoint to use instead of searching for one
	LangSet bool   // the language was chosen; ignore the one of the service

	// Then is a service operation to perform first, ThenInstall or ThenStart.
	// ImportData seeds a new installation.
	Then, ImportData string
}

const (
	ThenInstall = "install"
	ThenStart   = "start"
)

// Run shows the TUI until the user quits.
func Run(ctx context.Context, o Options) error {
	a := &app{ctx: ctx, socket: o.Socket, langSet: o.LangSet, opts: o, t: newTheme(true)}
	a.start = &startScreen{a: a, probing: true}
	_, err := tea.NewProgram(a, tea.WithContext(ctx)).Run()
	if a.host != nil {
		a.host.Close()
	}
	if errors.Is(err, tea.ErrInterrupted) || errors.Is(err, context.Canceled) {
		return nil
	}
	return err
}

func tick() tea.Cmd {
	return tea.Tick(time.Second, func(t time.Time) tea.Msg { return tickMsg(t) })
}

func (a *app) Init() tea.Cmd {
	return tea.Batch(tea.RequestBackgroundColor, a.start.first(), tick())
}

// call performs an RPC in the background and continues on the update loop.
func call[Q, R any](a *app, m api.Method[Q, R], q Q, done func(R, error) tea.Cmd) tea.Cmd {
	c := a.c
	if c == nil {
		return nil
	}
	return func() tea.Msg {
		r, err := ipc.Call(a.ctx, c, m, q)
		return runMsg(func() tea.Cmd {
			if errors.Is(err, ipc.ErrNotRunning) && a.c == c {
				return a.disconnected()
			}
			return done(r, err)
		})
	}
}

// do is call for user actions: it shows activity and reports errors itself.
func do[Q, R any](a *app, m api.Method[Q, R], q Q, ok func(R) tea.Cmd) tea.Cmd {
	a.busy++
	return call(a, m, q, func(r R, err error) tea.Cmd {
		a.busy = max(0, a.busy-1)
		if err != nil {
			return a.fail(err)
		}
		return ok(r)
	})
}

// background runs f off the update loop.
func (a *app) background(f func() error, done func(error) tea.Cmd) tea.Cmd {
	a.busy++
	return func() tea.Msg {
		err := f()
		return runMsg(func() tea.Cmd { a.busy = max(0, a.busy-1); return done(err) })
	}
}

func (a *app) say(st lipgloss.Style, s string) tea.Cmd {
	a.toast, a.toastSt = clean(s), &st
	a.toastID++
	id := a.toastID
	return tea.Tick(6*time.Second, func(time.Time) tea.Msg { return toastEnd(id) })
}

func (a *app) ok(s string) tea.Cmd   { return a.say(a.t.good, s) }
func (a *app) warn(s string) tea.Cmd { return a.say(a.t.warn, s) }

// fail reports an error: short ones in the status line, long ones in a dialog.
func (a *app) fail(err error) tea.Cmd {
	s := Err(err)
	if strings.Contains(s, "\n") || ansi.StringWidth(s) > a.w-4 {
		a.open(alert(a, T("Error"), s))
		return nil
	}
	return a.say(a.t.bad, s)
}

func (a *app) copy(s, what string) tea.Cmd {
	// OSC 52 reaches the user's machine through SSH; the native clipboard
	// covers terminals without OSC 52 support.
	return tea.Batch(tea.SetClipboard(s), func() tea.Msg { _ = clipboard.WriteAll(s); return nil }, a.ok(what))
}

func (a *app) open(m modal) { a.modals = append(a.modals, m) }
func (a *app) close() {
	if n := len(a.modals); n > 0 {
		a.modals = a.modals[:n-1]
	}
}

func (a *app) push(s screen) tea.Cmd {
	a.stack = append(a.stack, s)
	return s.Update(openMsg{})
}

// pop closes the top screen and lets the one below refresh.
func (a *app) pop() tea.Cmd {
	if n := len(a.stack); n > 0 {
		a.stack = a.stack[:n-1]
	}
	return a.top().Update(openMsg{})
}

func (a *app) top() screen {
	if a.c == nil {
		return a.start
	}
	if n := len(a.stack); n > 0 {
		return a.stack[n-1]
	}
	return a.tabs[a.tab]
}

func (a *app) connected(c *ipc.Client, st api.Status) tea.Cmd {
	a.c, a.status = c, st
	a.stack = nil // but keep dialogs: one may explain what just went wrong
	a.tabs = []screen{&profiles{a: a}, &nodes{a: a}, &settings{a: a}}
	a.tab = 0
	return tea.Batch(a.top().Update(openMsg{}), call(a, api.SettingsGet, api.Empty{}, func(s api.Settings, err error) tea.Cmd {
		if err == nil && !a.langSet && s.Language != "" {
			Set(s.Language)
		}
		return nil
	}))
}

func (a *app) disconnected() tea.Cmd {
	a.c, a.modals, a.stack, a.busy = nil, nil, nil, 0
	a.start = &startScreen{a: a, probing: true}
	return a.start.probe()
}

func (a *app) refreshStatus() tea.Cmd {
	return call(a, api.StatusGet, api.Empty{}, func(s api.Status, err error) tea.Cmd {
		if err == nil {
			a.status = s
		}
		return nil
	})
}

func (a *app) quit() tea.Cmd {
	active := false
	if len(a.tabs) > 0 {
		for _, p := range a.tabs[0].(*profiles).all {
			active = active || (p.State != api.Stopped && p.State != api.Failed)
		}
	}
	if a.host == nil || !active {
		a.quitting = true
		return tea.Quit
	}
	a.open(&choice{a: a, title: T("Quit"), body: T("This is a direct run: quitting stops every xray process started here."),
		options: []option{
			{T("Quit"), func() tea.Cmd { a.quitting = true; return tea.Quit }},
			{T("Cancel"), nil},
		}})
	return nil
}

func (a *app) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		a.w, a.h = msg.Width, msg.Height
		return a, nil
	case tea.BackgroundColorMsg:
		a.t = newTheme(msg.IsDark())
		return a, nil
	case runMsg:
		return a, msg()
	case toastEnd:
		if int(msg) == a.toastID {
			a.toast = ""
		}
		return a, nil
	case tickMsg:
		return a, tea.Batch(tick(), a.top().Update(msg))
	case tea.KeyPressMsg:
		return a, a.key(msg)
	}
	if n := len(a.modals); n > 0 { // cursor blinking, paste
		return a, a.modals[n-1].Update(msg)
	}
	return a, a.top().Update(msg)
}

func (a *app) key(msg tea.KeyPressMsg) tea.Cmd {
	k := msg.String()
	if n := len(a.modals); n > 0 {
		if k == "ctrl+c" {
			a.close()
			return nil
		}
		return a.modals[n-1].Update(msg)
	}
	top := a.top()
	if k == "ctrl+c" {
		return a.quit()
	}
	if top.Typing() {
		return top.Update(msg)
	}
	switch k {
	case "?":
		a.open(a.help(top))
		return nil
	case "1", "2", "3":
		if a.c != nil && len(a.stack) == 0 {
			a.tab = int(k[0] - '1')
			return a.top().Update(openMsg{})
		}
	case "q":
		if len(a.stack) == 0 {
			return a.quit()
		}
	}
	return top.Update(msg)
}

func (a *app) help(s screen) modal {
	var b strings.Builder
	hs := s.Hints()
	if a.c != nil && len(a.stack) == 0 {
		hs = append(hs, hint{"1-3", T("switch tab")}, hint{"q", T("quit")})
	}
	for _, h := range hs {
		fmt.Fprintf(&b, "%s  %s\n", a.t.key.Render(fit(h.key, 12)), h.label)
	}
	m := alert(a, T("Keys"), strings.TrimRight(b.String(), "\n"))
	m.raw = true
	return m
}

const minW, minH = 60, 16

func (a *app) View() tea.View {
	v := tea.NewView(a.render())
	v.AltScreen = true
	v.WindowTitle = "xTUIConsole"
	return v
}

func (a *app) render() string {
	if a.w == 0 || a.quitting {
		return ""
	}
	if a.w < minW || a.h < minH {
		return T("The window is too small (at least %d x %d).", minW, minH)
	}
	if f, ok := a.top().(interface{ Full(w, h int) string }); ok && len(a.modals) == 0 {
		if s := f.Full(a.w, a.h); s != "" {
			return block(s, a.w, a.h)
		}
	}
	t := a.t
	head := " " + t.title.Render("xTUIConsole") + "  "
	if a.c != nil {
		for i, s := range a.tabs {
			st := t.tab
			if i == a.tab {
				st = t.tabOn
			}
			head += st.Render(fmt.Sprintf("%d %s", i+1, s.Title()))
		}
		mode := T("service")
		if a.status.Mode == "direct" {
			mode = T("direct run")
		}
		x := t.dim.Render("xray " + a.status.XrayVer)
		if a.status.XrayError != "" {
			x = t.bad.Render(T("xray not found"))
		}
		right := t.dim.Render(mode+" | ") + x + " "
		if gap := a.w - ansi.StringWidth(head) - ansi.StringWidth(right); gap > 0 {
			head += strings.Repeat(" ", gap) + right
		}
	}
	rule := t.dim.Render(strings.Repeat("─", a.w))
	top := a.top()
	bodyH := a.h - 5 // header, two rules, status, hints
	var body string
	if a.c != nil && len(a.stack) > 0 {
		crumb := a.tabs[a.tab].Title()
		for _, s := range a.stack {
			crumb += " > " + s.Title()
		}
		body = " " + t.accent.Render(fit(crumb, a.w-2)) + "\n" + rule + "\n" + block(top.View(a.w, bodyH-2), a.w, bodyH-2)
	} else {
		body = block(top.View(a.w, bodyH), a.w, bodyH)
	}
	hints := top.Hints()
	if n := len(a.modals); n > 0 {
		hints = a.modals[n-1].Hints()
		for _, m := range a.modals {
			box := m.View(a.w-8, bodyH-2)
			body = overlay(body, box, max(0, (a.w-lipgloss.Width(box))/2), max(0, (bodyH-lipgloss.Height(box))/2))
		}
	}
	status := ""
	switch {
	case a.toast != "":
		status = a.toastSt.Render(a.toast)
	case a.busy > 0:
		status = t.dim.Render(T("Working..."))
	}
	foot := fit(" "+renderHints(t, hints, a.w-10), a.w)
	if len(a.modals) == 0 && !top.Typing() {
		foot = fit(" "+renderHints(t, hints, a.w-10), a.w-8) + t.key.Render("?") + " " + fit(t.dim.Render(T("Keys")), 6)
	}
	return strings.Join([]string{fit(head, a.w), rule, body, rule, fit(" "+status, a.w), foot}, "\n")
}
