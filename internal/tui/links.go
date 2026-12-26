package tui

import (
	"fmt"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"xtuiconsole/internal/api"
	. "xtuiconsole/internal/i18n"
	"xtuiconsole/internal/qr"
)

// links shows share links and QR codes of a profile's inbounds.
type links struct {
	a        *app
	id, name string
	data     *api.Links
	l        list
	user     int
	v6       bool
	wide     bool
	full     bool // only the QR code, using the whole window
}

func (s *links) Title() string { return s.name + " - " + T("share links") }
func (s *links) Typing() bool  { return false }

func (s *links) Update(msg tea.Msg) tea.Cmd {
	switch msg := msg.(type) {
	case openMsg:
		return do(s.a, api.ProfileLinks, api.ID{ID: s.id}, func(l api.Links) tea.Cmd {
			s.data = &l
			s.v6 = l.IPv4 == "" && l.IPv6 != ""
			return nil
		})
	case tea.KeyPressMsg:
		k := msg.String()
		if s.full {
			s.full = false
			return nil
		}
		if k == "esc" || k == "q" {
			return s.a.pop()
		}
		if s.data == nil {
			return nil
		}
		if s.l.key(k, len(s.data.Inbounds)) {
			s.user = 0
			return nil
		}
		in, _, link := s.current()
		switch k {
		case "left", "right":
			if n := len(in.Users); n > 0 {
				d := 1
				if k == "left" {
					d = n - 1
				}
				s.user = (s.user + d) % n
			}
		case "v":
			s.v6 = !s.v6
		case "b":
			s.wide = !s.wide
		case "f":
			s.full = link != ""
		case "c", "enter":
			if link != "" {
				return s.a.copy(link, T("Link copied."))
			}
		}
	}
	return nil
}

func (s *links) current() (in api.InboundLinks, u api.Link, link string) {
	if s.data == nil || len(s.data.Inbounds) == 0 {
		return
	}
	s.l.clamp(len(s.data.Inbounds))
	in = s.data.Inbounds[s.l.cur]
	if s.user < len(in.Users) {
		u = in.Users[s.user]
		link = u.V4
		if s.v6 {
			link = u.V6
		}
	}
	return
}

func (s *links) View(w, h int) string {
	t := s.a.t
	if s.data == nil {
		return "\n  " + t.dim.Render(T("Determining the public address..."))
	}
	if len(s.data.Inbounds) == 0 {
		return "\n  " + t.dim.Render(T("This profile has no inbounds."))
	}
	const lw = 24
	left := s.l.view(t, lw, h, len(s.data.Inbounds), true, func(i int) string { return clean(s.data.Inbounds[i].Tag) })
	return columns(t, left, block(s.detail(w-lw-1, h), w-lw-1, h), h)
}

func (s *links) detail(w, h int) string {
	t := s.a.t
	in, u, link := s.current()
	var b []string
	add := func(l string) { b = append(b, strings.Split(l, "\n")...) }
	add(" " + t.title.Render(clean(in.Tag)) + t.dim.Render(fmt.Sprintf("  %s  %s", in.Protocol, clean(in.Listen))))
	if in.Error != "" {
		add("\n" + t.warn.Render(indent(wrap(Message(in.Error), w-2))))
		return strings.Join(b, "\n")
	}
	fam, ip := "IPv4", s.data.IPv4
	if s.v6 {
		fam, ip = "IPv6", s.data.IPv6
	}
	if ip == "" {
		ip = T("unknown")
	}
	line := " " + t.dim.Render(fam+" ") + ip
	if len(in.Users) > 1 {
		line += t.dim.Render(fmt.Sprintf("   %s %d/%d ", T("user"), s.user+1, len(in.Users))) + clean(u.User)
	}
	add(line)
	if in.Local {
		add(t.warn.Render(indent(wrap(T("This inbound only listens locally; the link works only if something forwards the port."), w-2))))
	}
	if link == "" {
		add("\n" + t.warn.Render(indent(wrap(T("The public %s address could not be determined. Enter it in the settings.", fam), w-2))))
		return strings.Join(b, "\n")
	}
	code, cw, err := qr.Render(link, s.wide)
	text := ansi.Hardwrap(link, w-2, true)
	if room := h - len(b); err == nil && len(code) < room && len(code)+strings.Count(text, "\n")+2 > room {
		text = fit(link, w-2) // shorten the text to make room for the code
	} else {
		add("")
	}
	add(indent(text))
	switch {
	case err != nil:
		add("\n" + t.dim.Render(indent(wrap(T("The link is too long for a QR code."), w-2))))
	case cw > w-1 || len(code) > h-len(b):
		add("\n" + t.warn.Render(indent(wrap(T("Not enough room for the QR code. Press f to show it in full screen."), w-2))))
	default:
		if len(code) < h-len(b) {
			add("")
		}
		for _, l := range code {
			b = append(b, " "+l)
		}
	}
	return strings.Join(b, "\n")
}

// Full implements the full screen QR code.
func (s *links) Full(w, h int) string {
	_, _, link := s.current()
	if !s.full || link == "" {
		return ""
	}
	code, cw, err := qr.Render(link, s.wide)
	if err != nil {
		return "\n " + T("The link is too long for a QR code.")
	}
	if cw > w || len(code) > h {
		return "\n" + indent(wrap(T("The QR code needs a window of at least %d x %d; this one is %d x %d. Enlarge it or use a smaller font.", cw, len(code), w, h), w-2))
	}
	pad := strings.Repeat(" ", (w-cw)/2)
	return strings.Repeat("\n", (h-len(code))/2) + pad + strings.Join(code, "\n"+pad)
}

func (s *links) Hints() []hint {
	hs := []hint{{"c", T("copy link")}, {"f", T("full screen QR")}, {"up/down", T("inbound")}}
	if in, _, _ := s.current(); len(in.Users) > 1 {
		hs = append(hs, hint{"left/right", T("user")})
	}
	return append(hs, hint{"v", "IPv4/IPv6"}, hint{"b", T("QR style")}, hint{"esc", T("back")})
}
