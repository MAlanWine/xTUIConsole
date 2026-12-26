package tui

import (
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"xtuiconsole/internal/api"
	. "xtuiconsole/internal/i18n"
)

// logs follows the output of an xray process.
type logs struct {
	a        *app
	id, name string
	last     int64
	lines    []string
	off      int // first visible row when not following
	follow   bool
	rows     int
	height   int
}

type logTick struct{ s *logs }

func (s *logs) Title() string { return s.name + " - " + T("log") }
func (s *logs) Typing() bool  { return false }

func (s *logs) fetch() tea.Cmd {
	return call(s.a, api.ProfileLogs, api.LogsRequest{ID: s.id, After: s.last}, func(l api.Logs, err error) tea.Cmd {
		if err != nil {
			return s.a.fail(err)
		}
		for _, line := range l.Lines {
			s.lines = append(s.lines, clean(line))
		}
		if n := len(s.lines); n > 5000 {
			s.lines = s.lines[n-4000:]
		}
		s.last = l.Last
		return tea.Tick(500*time.Millisecond, func(time.Time) tea.Msg { return logTick{s} })
	})
}

func (s *logs) Update(msg tea.Msg) tea.Cmd {
	switch msg := msg.(type) {
	case openMsg:
		return s.fetch()
	case logTick:
		if msg.s == s {
			return s.fetch()
		}
	case tea.KeyPressMsg:
		bottom := max(0, s.rows-s.height)
		if s.follow {
			s.off = bottom
		}
		switch msg.String() {
		case "esc", "q":
			return s.a.pop()
		case "up", "k":
			s.off--
		case "down", "j":
			s.off++
		case "pgup":
			s.off -= s.height
		case "pgdown", "space":
			s.off += s.height
		case "home":
			s.off = 0
		case "end", "f":
			s.off = bottom
		}
		s.off = max(0, min(s.off, bottom))
		s.follow = s.off == bottom
	}
	return nil
}

func (s *logs) View(w, h int) string {
	t := s.a.t
	var rows []string
	for _, l := range s.lines {
		st := t.text
		switch {
		case strings.HasPrefix(l, "[xtui]"):
			st = t.accent
		case strings.Contains(l, "[Error]") || strings.Contains(l, "Failed to start"):
			st = t.bad
		case strings.Contains(l, "[Warning]"):
			st = t.warn
		case strings.Contains(l, "[Info]") || strings.Contains(l, "[Debug]"):
			st = t.dim
		}
		for _, r := range strings.Split(ansi.Hardwrap(l, w-2, true), "\n") {
			rows = append(rows, " "+st.Render(r))
		}
	}
	if len(rows) == 0 {
		return "\n  " + t.dim.Render(T("Nothing logged yet."))
	}
	s.rows, s.height = len(rows), h
	off := max(0, len(rows)-h)
	if !s.follow {
		off = min(s.off, off)
	}
	return strings.Join(rows[off:min(len(rows), off+h)], "\n")
}

func (s *logs) Hints() []hint {
	return []hint{{"up/down", T("scroll")}, {"end", T("follow")}, {"esc", T("back")}}
}
