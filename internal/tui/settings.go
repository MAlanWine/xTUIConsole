package tui

import (
	"slices"
	"strconv"

	tea "charm.land/bubbletea/v2"

	"xtuiconsole/internal/api"
	. "xtuiconsole/internal/i18n"
	"xtuiconsole/internal/platform"
)

// settings is the third tab.
type settings struct {
	a     *app
	s     api.Settings
	state platform.ServiceState
	l     list
	ready bool
}

type settingRow struct {
	label, value, help string
	head               bool
	do                 func() tea.Cmd
}

func (s *settings) Title() string { return T("Settings") }
func (s *settings) Typing() bool  { return false }

func (s *settings) Update(msg tea.Msg) tea.Cmd {
	rows := s.rows()
	switch msg := msg.(type) {
	case openMsg:
		s.skip(rows, 1)
		return tea.Batch(call(s.a, api.SettingsGet, api.Empty{}, func(v api.Settings, err error) tea.Cmd {
			if err != nil {
				return s.a.fail(err)
			}
			s.s, s.ready = v, true
			return nil
		}), s.a.refreshStatus(), s.query())
	case tea.KeyPressMsg:
		k := msg.String()
		if s.l.key(k, len(rows)) {
			d := 1
			if k == "up" || k == "k" || k == "pgup" {
				d = -1
			}
			s.skip(rows, d)
			return nil
		}
		if (k == "enter" || k == "space") && s.ready && rows[s.l.cur].do != nil {
			return rows[s.l.cur].do()
		}
	}
	return nil
}

func (s *settings) query() tea.Cmd {
	return func() tea.Msg {
		st := platform.State()
		return runMsg(func() tea.Cmd { s.state = st; return nil })
	}
}

func (s *settings) skip(rows []settingRow, d int) {
	for i := s.l.cur; i >= 0 && i < len(rows); i += d {
		if !rows[i].head {
			s.l.cur = i
			return
		}
	}
	for i, r := range rows { // nothing in that direction
		if !r.head {
			s.l.cur = i
			return
		}
	}
}

func (s *settings) save(change func(v *api.Settings)) tea.Cmd {
	v := s.s
	change(&v)
	return do(s.a, api.SettingsSet, v, func(v api.Settings) tea.Cmd {
		s.s = v
		return tea.Batch(s.a.ok(T("Saved.")), s.a.refreshStatus())
	})
}

func (s *settings) rows() []settingRow {
	a := s.a
	text := func(label, help, empty string, p func(v *api.Settings) *string) settingRow {
		v := *p(&s.s)
		shown := v
		if v == "" {
			shown = a.t.dim.Render(empty)
		}
		return settingRow{label: label, value: shown, help: help, do: func() tea.Cmd {
			return a.ask(label, help, v, func(in string) tea.Cmd {
				return s.save(func(v *api.Settings) { *p(v) = in })
			})
		}}
	}
	langs := []string{"English", "中文"}
	xray := T("(search automatically)")
	if a.status.XrayPath != "" {
		xray = T("(found: %s)", a.status.XrayPath)
	}
	hours := T("manual only")
	if s.s.SubHours > 0 {
		hours = T("every %d hours", s.s.SubHours)
	}
	rows := []settingRow{
		{label: T("Interface"), head: true},
		{label: T("Language"), value: langs[max(0, slices.Index(Languages, Lang()))], do: func() tea.Cmd {
			return a.pick(T("Language"), langs, slices.Index(Languages, Lang()), func(i int) tea.Cmd { return a.setLanguage(Languages[i]) })
		}},
		{label: "Xray", head: true},
		text(T("Xray executable"), T("Absolute path on the machine that runs the service. Used from the next start of a profile."), xray, func(v *api.Settings) *string { return &v.XrayPath }),
		text(T("Geo data directory"), T("Directory with geoip.dat and geosite.dat, if they are not next to xray."), T("(default)"), func(v *api.Settings) *string { return &v.AssetDir }),
		{label: T("Share links"), head: true},
		text(T("Server IPv4 address"), T("Used in share links. When empty, ifconfig.me is asked."), T("(ask ifconfig.me)"), func(v *api.Settings) *string { return &v.IPv4 }),
		text(T("Server IPv6 address"), T("Used in share links. When empty, ifconfig.me is asked."), T("(ask ifconfig.me)"), func(v *api.Settings) *string { return &v.IPv6 }),
		{label: T("Subscriptions"), head: true},
		{label: T("Automatic update"), value: hours, do: func() tea.Cmd {
			return a.ask(T("Automatic update"), T("Interval in hours; 0 turns automatic updates off."), strconv.Itoa(s.s.SubHours), func(in string) tea.Cmd {
				n, err := strconv.Atoi(in)
				if err != nil {
					return a.say(a.t.bad, T("Not a number: %s", in))
				}
				return s.save(func(v *api.Settings) { v.SubHours = n })
			})
		}},
		{label: T("System service"), head: true},
	}
	switch s.state {
	case platform.NotInstalled:
		rows = append(rows, settingRow{label: T("Install as system service"), value: T("not installed"), help: T("Keeps profiles running without this program and starts them at boot."), do: a.installService})
	case platform.Running, platform.Stopped:
		st := T("running")
		if s.state == platform.Stopped {
			st = T("stopped")
		}
		rows = append(rows, settingRow{label: T("Update the installed service"), value: st, help: T("Replaces the installed program with this one (version %s) and restarts the service.", api.Version), do: a.installService},
			settingRow{label: T("Uninstall the service"), help: T("Stops all profiles. Their data is kept."), do: func() tea.Cmd {
				return a.confirm(T("Uninstall the service"), T("Stops all profiles. Their data is kept."), T("Uninstall"), func() tea.Cmd {
					return a.service(platform.Uninstall, []string{"service", "uninstall"}, func() tea.Cmd { return tea.Batch(s.query(), a.ok(T("Service removed; its data was kept."))) })
				})
			}})
	}
	return append(rows, settingRow{label: T("Data directory"), value: a.status.DataDir})
}

func (s *settings) View(w, h int) string {
	t := s.a.t
	rows := s.rows()
	body := s.l.view(t, w, h-3, len(rows), true, func(i int) string {
		r := rows[i]
		if r.head {
			return t.accent.Render(r.label)
		}
		return "  " + fit(r.label, 30) + r.value
	})
	return body + "\n\n" + t.dim.Render(indent(wrap(rows[s.l.cur].help, w-2)))
}

func (s *settings) Hints() []hint { return []hint{{"enter", T("change")}} }

func (a *app) setLanguage(lang string) tea.Cmd {
	Set(lang)
	_ = Save(platform.UserData(), lang)
	if a.c == nil {
		return nil
	}
	return do(a, api.SettingsGet, api.Empty{}, func(v api.Settings) tea.Cmd {
		v.Language = lang
		return do(a, api.SettingsSet, v, func(api.Settings) tea.Cmd { return a.top().Update(openMsg{}) })
	})
}
