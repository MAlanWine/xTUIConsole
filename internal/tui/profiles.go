package tui

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"

	"xtuiconsole/internal/api"
	. "xtuiconsole/internal/i18n"
	"xtuiconsole/internal/xconf"
)

// profiles is the config library tab.
type profiles struct {
	a      *app
	all    []api.Profile
	loaded bool
	l      list
	want   string // ID of a new profile to select once it is listed
}

func (p *profiles) Title() string { return T("Profiles") }
func (p *profiles) Typing() bool  { return false }

func (p *profiles) reload() tea.Cmd {
	return call(p.a, api.ProfileList, api.Empty{}, func(all []api.Profile, err error) tea.Cmd {
		if err != nil {
			return p.a.fail(err)
		}
		p.all, p.loaded = all, true
		for i := range all {
			if all[i].ID == p.want {
				p.l.cur, p.want = i, ""
			}
		}
		return nil
	})
}

func (p *profiles) cur() (api.Profile, bool) {
	p.l.clamp(len(p.all))
	if len(p.all) == 0 {
		return api.Profile{}, false
	}
	return p.all[p.l.cur], true
}

func (p *profiles) act(m api.Method[api.ID, api.Empty], id, msg string) tea.Cmd {
	return tea.Batch(do(p.a, m, api.ID{ID: id}, func(api.Empty) tea.Cmd {
		return tea.Batch(p.reload(), p.a.ok(msg))
	}), p.reload())
}

func (p *profiles) Update(msg tea.Msg) tea.Cmd {
	switch msg := msg.(type) {
	case openMsg, tickMsg:
		return p.reload()
	case tea.KeyPressMsg:
		k := msg.String()
		if p.l.key(k, len(p.all)) {
			return nil
		}
		if k == "n" {
			return p.create()
		}
		it, ok := p.cur()
		if !ok {
			return nil
		}
		switch k {
		case "enter", "e":
			return p.a.openEditor(it.ID)
		case "s":
			if it.State == api.Stopped || it.State == api.Failed {
				return p.act(api.ProfileStart, it.ID, T("Started."))
			}
			return p.act(api.ProfileStop, it.ID, T("Stopped."))
		case "r":
			return p.act(api.ProfileRestart, it.ID, T("Restarted."))
		case "a":
			msg := T("Will start together with the service.")
			if it.Autostart {
				msg = T("Will no longer start by itself.")
			}
			return do(p.a, api.ProfileAutostart, api.Autostart{ID: it.ID, On: !it.Autostart}, func(api.Empty) tea.Cmd {
				return tea.Batch(p.reload(), p.a.ok(msg))
			})
		case "l":
			return p.a.push(&links{a: p.a, id: it.ID, name: it.Name})
		case "g":
			return p.a.push(&logs{a: p.a, id: it.ID, name: it.Name, follow: true})
		case "m":
			return p.a.ask(T("Rename"), "", it.Name, func(s string) tea.Cmd {
				return do(p.a, api.ProfileRename, api.Rename{ID: it.ID, Name: s}, func(api.Empty) tea.Cmd { return p.reload() })
			})
		case "c":
			return p.a.ask(T("Duplicate"), T("Name of the copy:"), it.Name+" 2", func(name string) tea.Cmd {
				return do(p.a, api.ProfileGet, api.ID{ID: it.ID}, func(full api.Profile) tea.Cmd {
					return do(p.a, api.ProfileCreate, api.CreateProfile{Name: name, Config: full.Config}, func(api.Profile) tea.Cmd { return p.reload() })
				})
			})
		case "d", "delete":
			return p.a.confirm(T("Delete"), T("Delete the profile \"%s\"? If it is running, it will be stopped. This cannot be undone.", it.Name), T("Delete"), func() tea.Cmd {
				return p.act(api.ProfileDelete, it.ID, T("Deleted."))
			})
		}
	}
	return nil
}

func (p *profiles) create() tea.Cmd {
	named := func(def string, q api.CreateProfile) tea.Cmd {
		return p.a.ask(T("New profile"), T("Name:"), def, func(name string) tea.Cmd {
			q.Name = name
			return do(p.a, api.ProfileCreate, q, func(n api.Profile) tea.Cmd {
				p.want = n.ID
				return tea.Batch(p.reload(), p.a.openEditor(n.ID))
			})
		})
	}
	return p.a.pick(T("New profile"), []string{T("Client (local SOCKS proxy)"), T("Server"), T("Empty"), T("Import a config file"), T("Paste a config")}, 0, func(i int) tea.Cmd {
		switch i {
		case 0:
			return named("client", api.CreateProfile{Template: "client"})
		case 1:
			return named("server", api.CreateProfile{Template: "server"})
		case 2:
			return named("", api.CreateProfile{Template: "empty"})
		case 3:
			return p.a.ask(T("Import a config file"), T("Path of an xray JSON config on this machine:"), "", func(path string) tea.Cmd {
				b, err := os.ReadFile(strings.Trim(path, `"'`))
				if err == nil {
					b, err = xconf.ParseObject(b)
				}
				if err != nil {
					return p.a.fail(err)
				}
				base := filepath.Base(path)
				return named(strings.TrimSuffix(base, filepath.Ext(base)), api.CreateProfile{Config: b})
			})
		}
		return p.a.editJSON(T("Paste a config"), []byte("{}"), func(doc []byte) tea.Cmd {
			return named("", api.CreateProfile{Config: doc})
		})
	})
}

func (p *profiles) Hints() []hint {
	hs := []hint{{"n", T("new")}}
	if it, ok := p.cur(); ok {
		start := T("stop")
		if it.State == api.Stopped || it.State == api.Failed {
			start = T("start")
		}
		hs = []hint{{"enter", T("edit")}, {"s", start}, {"r", T("restart")}, {"n", T("new")}, {"l", T("share links")}, {"g", T("log")},
			{"a", T("autostart")}, {"d", T("delete")}, {"m", T("rename")}, {"c", T("duplicate")}}
	}
	return hs
}

func (a *app) stateText(p api.Profile) string {
	st := a.t.dim
	switch p.State {
	case api.Running:
		st = a.t.good
	case api.Starting, api.Restarting:
		st = a.t.warn
	case api.Failed:
		st = a.t.bad
	}
	s := st.Render(State(p.State))
	if p.Pending {
		s += a.t.warn.Render(" *")
	}
	return s
}

func (p *profiles) View(w, h int) string {
	t := p.a.t
	if !p.loaded {
		return ""
	}
	if len(p.all) == 0 {
		return "\n  " + T("No profiles yet.") + "\n\n  " + t.dim.Render(T("A profile is a complete xray config that can be started and stopped.")) + "\n  " + t.dim.Render(T("Press n to create one."))
	}
	lw := max(28, w*2/5)
	left := p.l.view(t, lw, h, len(p.all), true, func(i int) string {
		it := p.all[i]
		return fit(clean(it.Name), lw-14) + " " + p.a.stateText(it)
	})
	it, _ := p.cur()
	return columns(t, left, block(p.detail(it, w-lw-1), w-lw-1, h), h)
}

func (p *profiles) detail(it api.Profile, w int) string {
	t := p.a.t
	var b strings.Builder
	line := func(k, v string) { fmt.Fprintf(&b, "  %s %s\n", t.dim.Render(fit(k, 11)), v) }
	b.WriteString("  " + t.title.Render(clean(it.Name)) + "\n\n")
	line(T("State"), p.a.stateText(it))
	if it.State == api.Running {
		line("PID", fmt.Sprint(it.PID))
		line(T("Uptime"), time.Since(it.StartedAt).Round(time.Second).String())
		line("gRPC API", it.API)
	}
	auto := T("off")
	if it.Autostart {
		auto = T("on")
	}
	line(T("Autostart"), auto)
	if it.Pending {
		b.WriteString("\n" + t.warn.Render(indent(indent(wrap(T("Saved changes are waiting for a restart. Press r to apply them."), w-4)))) + "\n")
	}
	if it.LastError != "" {
		b.WriteString("\n" + t.bad.Render(indent(indent(wrap(Message(it.LastError), w-4)))) + "\n")
	}
	section := func(title string, eps []api.Endpoint) {
		fmt.Fprintf(&b, "\n  %s\n", t.accent.Render(fmt.Sprintf("%s (%d)", title, len(eps))))
		for _, e := range eps {
			addr := e.Address
			if e.Chain != "" {
				addr = e.Chain
			}
			fmt.Fprintf(&b, "  %s %s %s\n", fit(clean(e.Tag), 16), t.dim.Render(fit(e.Protocol, 12)), t.dim.Render(clean(addr)))
		}
	}
	section(T("Inbounds"), it.Inbounds)
	section(T("Outbounds"), it.Outbounds)
	fmt.Fprintf(&b, "\n  %s\n", t.accent.Render(fmt.Sprintf("%s (%d)", T("Routing rules"), it.Rules)))
	return b.String()
}
