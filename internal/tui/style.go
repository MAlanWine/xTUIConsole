package tui

import (
	"image/color"
	"strings"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
)

// theme holds every style in use. It is rebuilt when the terminal reports
// whether its background is dark.
type theme struct {
	title, text, dim, accent, good, warn, bad, key lipgloss.Style
	tab, tabOn, sel, selDim, box, boxTitle         lipgloss.Style
}

func newTheme(dark bool) *theme {
	ld := lipgloss.LightDark(dark)
	c := func(light, darkC string) color.Color { return ld(lipgloss.Color(light), lipgloss.Color(darkC)) }
	accent := c("#0B6E99", "#5CC8F0")
	s := lipgloss.NewStyle
	return &theme{
		title:    s().Bold(true),
		text:     s(),
		dim:      s().Foreground(c("#6B7280", "#8A93A0")),
		accent:   s().Foreground(accent),
		good:     s().Foreground(c("#187A3D", "#5FD38A")),
		warn:     s().Foreground(c("#9A5B00", "#F0B04C")),
		bad:      s().Foreground(c("#B3261E", "#FF7B72")),
		key:      s().Foreground(accent).Bold(true),
		tab:      s().Foreground(c("#6B7280", "#8A93A0")).Padding(0, 1),
		tabOn:    s().Bold(true).Foreground(c("#FFFFFF", "#0B1520")).Background(accent).Padding(0, 1),
		sel:      s().Foreground(c("#FFFFFF", "#0B1520")).Background(accent),
		selDim:   s().Background(c("#DCE3EA", "#2C3642")),
		box:      s().Border(lipgloss.NormalBorder()).BorderForeground(accent).Padding(0, 1),
		boxTitle: s().Bold(true).Foreground(accent),
	}
}

// fit truncates or pads s to exactly w cells.
func fit(s string, w int) string {
	if w <= 0 {
		return ""
	}
	s = strings.ReplaceAll(s, "\t", " ")
	if ansi.StringWidth(s) > w {
		s = ansi.Truncate(s, w, "..")
	}
	return s + strings.Repeat(" ", max(0, w-ansi.StringWidth(s)))
}

// clean makes foreign text safe to print: one line, no control sequences.
func clean(s string) string {
	s = ansi.Strip(s)
	return strings.Map(func(r rune) rune {
		if r == '\n' || r == '\r' || r == '\t' {
			return ' '
		}
		if r < 0x20 || r == 0x7f {
			return -1
		}
		return r
	}, s)
}

// block fits text into a w by h area.
func block(s string, w, h int) string {
	lines := strings.Split(s, "\n")
	out := make([]string, h)
	for i := range out {
		if i < len(lines) {
			out[i] = fit(lines[i], w)
		} else {
			out[i] = strings.Repeat(" ", max(0, w))
		}
	}
	return strings.Join(out, "\n")
}

// columns joins two panes with a vertical rule.
func columns(t *theme, left, right string, h int) string {
	l, r := strings.Split(left, "\n"), strings.Split(right, "\n")
	bar := t.dim.Render("│")
	out := make([]string, h)
	for i := range out {
		out[i] = l[i] + bar + r[i]
	}
	return strings.Join(out, "\n")
}

// overlay draws top over base with its upper left corner at x, y.
func overlay(base, top string, x, y int) string {
	b := strings.Split(base, "\n")
	for i, line := range strings.Split(top, "\n") {
		if y+i < 0 || y+i >= len(b) {
			continue
		}
		// Cutting through a double width character leaves the left part one
		// cell short, and the right part one cell long.
		end := x + ansi.StringWidth(line)
		rest := max(0, ansi.StringWidth(b[y+i])-end)
		left, right := ansi.Truncate(b[y+i], x, ""), ansi.TruncateLeft(b[y+i], end, "")
		if ansi.StringWidth(right) > rest {
			right = ansi.TruncateLeft(b[y+i], end+1, "")
		}
		padL := strings.Repeat(" ", max(0, x-ansi.StringWidth(left)))
		padR := strings.Repeat(" ", max(0, rest-ansi.StringWidth(right)))
		b[y+i] = left + "\x1b[0m" + padL + line + "\x1b[0m" + padR + right
	}
	return strings.Join(b, "\n")
}

func wrap(s string, w int) string { return ansi.Wrap(s, max(8, w), "") }

// list is the cursor and scroll state of a vertical list.
type list struct{ cur, off int }

// key moves the cursor and reports whether k was a movement key.
func (l *list) key(k string, n int) bool {
	page := 10
	switch k {
	case "up", "k":
		l.cur--
	case "down", "j":
		l.cur++
	case "pgup":
		l.cur -= page
	case "pgdown":
		l.cur += page
	case "home":
		l.cur = 0
	case "end":
		l.cur = n - 1
	default:
		return false
	}
	l.clamp(n)
	return true
}

func (l *list) clamp(n int) { l.cur = max(0, min(l.cur, n-1)) }

// view renders n rows into w by h cells, keeping the cursor visible.
func (l *list) view(t *theme, w, h, n int, focused bool, row func(i int) string) string {
	l.clamp(n)
	if l.cur < l.off {
		l.off = l.cur
	}
	if l.cur >= l.off+h {
		l.off = l.cur - h + 1
	}
	l.off = max(0, min(l.off, n-h))
	var lines []string
	for i := l.off; i < n && len(lines) < h; i++ {
		s := " " + row(i)
		if i == l.cur {
			st := t.selDim
			if focused {
				st = t.sel
			}
			s = st.Render(fit(ansi.Strip(s), w))
		}
		lines = append(lines, s)
	}
	return block(strings.Join(lines, "\n"), w, h)
}

type hint struct{ key, label string }

func renderHints(t *theme, hs []hint, w int) string {
	var b strings.Builder
	used := 0
	for _, h := range hs {
		s := t.key.Render(h.key) + " " + t.dim.Render(h.label)
		n := ansi.StringWidth(s) + 2
		if used+n > w {
			break
		}
		b.WriteString(s + "  ")
		used += n
	}
	return b.String()
}
