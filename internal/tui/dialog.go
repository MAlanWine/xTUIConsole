package tui

import (
	"strings"

	"charm.land/bubbles/v2/textarea"
	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	. "xtuiconsole/internal/i18n"
)

func (a *app) boxed(title, body string, w int) string {
	return a.t.box.Render(a.t.boxTitle.Render(fit(title, w)) + "\n\n" + body)
}

// option is one answer of a choice dialog; a nil action just closes it.
type option struct {
	label string
	do    func() tea.Cmd
}

// choice asks the user to pick one of a few actions.
type choice struct {
	a       *app
	title   string
	body    string
	raw     bool // body is already styled and must not be wrapped
	options []option
	cur     int
	off     int // scroll offset of a long body
}

func alert(a *app, title, body string) *choice {
	return &choice{a: a, title: title, body: body, options: []option{{T("OK"), nil}}}
}

func (a *app) confirm(title, body, yes string, do func() tea.Cmd) tea.Cmd {
	a.open(&choice{a: a, title: title, body: body, options: []option{{yes, do}, {T("Cancel"), nil}}})
	return nil
}

func (c *choice) Update(msg tea.Msg) tea.Cmd {
	k, ok := msg.(tea.KeyPressMsg)
	if !ok {
		return nil
	}
	switch k.String() {
	case "left", "shift+tab", "h":
		c.cur = (c.cur + len(c.options) - 1) % len(c.options)
	case "right", "tab", "l":
		c.cur = (c.cur + 1) % len(c.options)
	case "up", "k":
		c.off = max(0, c.off-1)
	case "down", "j":
		c.off++
	case "esc", "q":
		c.a.close()
	case "enter", "space":
		c.a.close()
		if f := c.options[c.cur].do; f != nil {
			return f()
		}
	}
	return nil
}

func (c *choice) View(maxW, maxH int) string {
	var btn []string
	for i, o := range c.options {
		st := c.a.t.selDim
		if i == c.cur {
			st = c.a.t.sel
		}
		btn = append(btn, st.Render("  "+o.label+"  "))
	}
	buttons := strings.Join(btn, "  ")
	w := min(maxW-4, max(48, ansi.StringWidth(buttons)))
	body := c.body
	if !c.raw {
		body = wrap(body, w)
	}
	lines := strings.Split(body, "\n")
	if room := max(1, maxH-6); len(lines) > room {
		c.off = min(c.off, len(lines)-room)
		lines = lines[c.off : c.off+room]
	} else {
		c.off = 0
	}
	return c.a.boxed(c.title, block(strings.Join(lines, "\n"), w, len(lines))+"\n\n"+fit(buttons, w), w)
}

func (c *choice) Hints() []hint {
	return []hint{{"enter", T("choose")}, {"left/right", T("select")}, {"esc", T("close")}}
}

func newInput(value string, w int) textinput.Model {
	in := textinput.New()
	in.Prompt = ""
	in.SetWidth(w)
	in.SetValue(value)
	in.CursorEnd()
	return in
}

// prompt asks for one line of text.
type prompt struct {
	a           *app
	title, help string
	in          textinput.Model
	do          func(string) tea.Cmd
}

func (a *app) ask(title, help, value string, do func(string) tea.Cmd) tea.Cmd {
	p := &prompt{a: a, title: title, help: help, in: newInput(value, min(60, a.w-14)), do: do}
	a.open(p)
	return p.in.Focus()
}

func (p *prompt) Update(msg tea.Msg) tea.Cmd {
	if k, ok := msg.(tea.KeyPressMsg); ok {
		switch k.String() {
		case "esc":
			p.a.close()
			return nil
		case "enter":
			p.a.close()
			return p.do(strings.TrimSpace(p.in.Value()))
		}
	}
	var cmd tea.Cmd
	p.in, cmd = p.in.Update(msg)
	return cmd
}

func (p *prompt) View(maxW, _ int) string {
	w := min(60, maxW-6) + 2
	body := fit(p.in.View(), w)
	if p.help != "" {
		h := wrap(p.help, w)
		body = p.a.t.dim.Render(block(h, w, strings.Count(h, "\n")+1)) + "\n\n" + body
	}
	return p.a.boxed(p.title, body, w)
}

func (p *prompt) Hints() []hint { return []hint{{"enter", T("accept")}, {"esc", T("cancel")}} }

// textBox asks for several lines of text.
type textBox struct {
	a           *app
	title, help string
	ta          textarea.Model
	do          func(string) tea.Cmd
}

func newTextarea(value string, numbers bool) textarea.Model {
	ta := textarea.New()
	ta.Prompt = ""
	ta.ShowLineNumbers = numbers
	// MaxHeight also sets the width of the line number column.
	ta.CharLimit, ta.MaxHeight, ta.MaxWidth = 0, 99999, 0
	ta.SetValue(value)
	ta.MoveToBegin()
	return ta
}

func (a *app) askText(title, help, value string, do func(string) tea.Cmd) tea.Cmd {
	b := &textBox{a: a, title: title, help: help, ta: newTextarea(value, false), do: do}
	if value != "" {
		b.ta.MoveToEnd()
	}
	a.open(b)
	return b.ta.Focus()
}

func (b *textBox) Update(msg tea.Msg) tea.Cmd {
	if k, ok := msg.(tea.KeyPressMsg); ok {
		switch k.String() {
		case "esc":
			b.a.close()
			return nil
		case "ctrl+s":
			b.a.close()
			return b.do(b.ta.Value())
		}
	}
	var cmd tea.Cmd
	b.ta, cmd = b.ta.Update(msg)
	return cmd
}

func (b *textBox) View(maxW, maxH int) string {
	w := min(90, maxW-4)
	h := wrap(b.help, w)
	hl := strings.Count(h, "\n") + 1
	b.ta.SetWidth(w)
	b.ta.SetHeight(max(3, min(12, maxH-hl-6)))
	return b.a.boxed(b.title, b.a.t.dim.Render(block(h, w, hl))+"\n\n"+b.ta.View(), w)
}

func (b *textBox) Hints() []hint { return []hint{{"ctrl+s", T("accept")}, {"esc", T("cancel")}} }

// picker selects from a list, one entry or several. Typing filters.
type picker struct {
	a      *app
	title  string
	items  []string
	multi  bool
	marked map[int]bool
	filter string
	l      list
	do     func(picked []int) tea.Cmd
}

func (a *app) pick(title string, items []string, cur int, do func(i int) tea.Cmd) tea.Cmd {
	a.open(&picker{a: a, title: title, items: items, l: list{cur: max(0, cur)}, do: func(p []int) tea.Cmd { return do(p[0]) }})
	return nil
}

func (p *picker) visible() []int {
	var v []int
	for i, s := range p.items {
		if strings.Contains(strings.ToLower(s), strings.ToLower(p.filter)) {
			v = append(v, i)
		}
	}
	return v
}

func (p *picker) Update(msg tea.Msg) tea.Cmd {
	k, ok := msg.(tea.KeyPressMsg)
	if !ok {
		return nil
	}
	v := p.visible()
	switch s := k.String(); s {
	case "up", "down", "pgup", "pgdown", "home", "end":
		p.l.key(s, len(v))
	case "esc":
		if p.filter != "" {
			p.filter = ""
			return nil
		}
		p.a.close()
	case "enter":
		if p.multi {
			var out []int
			for i := range p.items {
				if p.marked[i] {
					out = append(out, i)
				}
			}
			p.a.close()
			return p.do(out)
		}
		if len(v) > 0 {
			p.l.clamp(len(v))
			p.a.close()
			return p.do([]int{v[p.l.cur]})
		}
	case "space":
		if p.multi && len(v) > 0 {
			p.l.clamp(len(v))
			i := v[p.l.cur]
			p.marked[i] = !p.marked[i]
		}
	case "backspace":
		if r := []rune(p.filter); len(r) > 0 {
			p.filter = string(r[:len(r)-1])
		}
	default:
		if k.Text != "" {
			p.filter += k.Text
			p.l.cur = 0
		}
	}
	return nil
}

func (p *picker) View(maxW, maxH int) string {
	w := 36
	for _, s := range p.items {
		w = max(w, ansi.StringWidth(s)+8)
	}
	w = min(w, maxW-4)
	v := p.visible()
	h := max(1, min(len(p.items), maxH-6))
	body := p.l.view(p.a.t, w, h, len(v), true, func(i int) string {
		s := clean(p.items[v[i]])
		if p.multi {
			if p.marked[v[i]] {
				s = "[x] " + s
			} else {
				s = "[ ] " + s
			}
		}
		return s
	})
	title := p.title
	if p.filter != "" {
		title += "  /" + p.filter
	}
	return p.a.boxed(title, body, w)
}

func (p *picker) Hints() []hint {
	hs := []hint{{"enter", T("accept")}, {"esc", T("cancel")}, {T("type"), T("filter")}}
	if p.multi {
		hs = append([]hint{{"space", T("mark")}}, hs...)
	}
	return hs
}
