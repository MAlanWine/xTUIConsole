package tui

import (
	"slices"
	"strconv"
	"strings"

	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"

	. "xtuiconsole/internal/i18n"
	"xtuiconsole/internal/xconf"
)

type kind int

const (
	kText   kind = iota
	kNumber      // a number, or text such as "443,1000-2000"
	kToggle
	kChoice // one of opts
	kStrs   // list of strings
	kMulti  // several of opts, stored as a list
	kOpen   // opens something else
	kInfo   // read-only
	kHead   // section heading
)

// field maps one line of a form to a place in a JSON document. Fields are
// recomputed from the document on every update, which is how they appear and
// disappear depending on other values.
type field struct {
	kind  kind
	label string
	help  string
	path  string
	alts  []string // other spellings xray accepts; read if path is absent, removed on write
	opts  []string // values
	names []string // labels for opts, optional
	empty string   // shown when unset

	get  func(doc []byte) string
	set  func(doc []byte, v string) []byte
	gen  func(doc []byte) string
	open func() tea.Cmd
}

func (f *field) paths() []string { return append([]string{f.path}, f.alts...) }

func (f *field) value(doc []byte) string {
	if f.get != nil {
		return f.get(doc)
	}
	for _, p := range f.paths() {
		if r := xconf.Get(doc, p); r.Exists() {
			if f.kind == kStrs || f.kind == kMulti {
				return strings.Join(xconf.Strings(r), "\n")
			}
			return r.String()
		}
	}
	return ""
}

func (f *field) store(doc []byte, v string) []byte {
	if f.set != nil {
		return f.set(doc, v)
	}
	for _, p := range f.alts {
		doc = xconf.Del(doc, p)
	}
	if v == "" || (f.kind == kToggle && v == "false") {
		return xconf.Del(doc, f.path)
	}
	switch f.kind {
	case kNumber:
		if n, err := strconv.Atoi(v); err == nil {
			return xconf.Set(doc, f.path, n)
		}
	case kToggle:
		return xconf.Set(doc, f.path, true)
	case kStrs, kMulti:
		return xconf.Set(doc, f.path, strings.Split(v, "\n"))
	}
	return xconf.Set(doc, f.path, v)
}

// form edits a JSON document through a list of fields.
type form struct {
	a      *app
	title  string
	doc    []byte
	orig   []byte
	fields func(doc []byte) []field
	check  func(doc []byte) string // validation message, "" if fine
	done   func(doc []byte) tea.Cmd

	l       list
	editing bool
	in      textinput.Model
}

func (a *app) edit(title string, doc []byte, fields func([]byte) []field, done func([]byte) tea.Cmd) *form {
	return &form{a: a, title: title, doc: doc, orig: doc, fields: fields, done: done}
}

func (f *form) Title() string { return f.title }
func (f *form) Typing() bool  { return f.editing }

func (f *form) rows() []field {
	return append(f.fields(f.doc), field{kind: kOpen, label: "[ " + T("OK") + " ]", open: f.accept})
}

func (f *form) accept() tea.Cmd {
	if f.check != nil {
		if msg := f.check(f.doc); msg != "" {
			return f.a.say(f.a.t.bad, msg)
		}
	}
	pop := f.a.pop()
	return tea.Batch(pop, f.done(f.doc))
}

func (f *form) apply(fl field, v string) { f.doc = fl.store(f.doc, v) }

func (f *form) Update(msg tea.Msg) tea.Cmd {
	rows := f.rows()
	f.l.clamp(len(rows))
	cur := rows[f.l.cur]
	k, isKey := msg.(tea.KeyPressMsg)

	if f.editing {
		if isKey {
			switch s := k.String(); s {
			case "esc":
				f.editing = false
				return nil
			case "enter", "tab", "down", "up", "shift+tab":
				f.editing = false
				f.apply(cur, strings.TrimSpace(f.in.Value()))
				if s == "up" || s == "shift+tab" {
					f.move(-1)
				} else {
					f.move(1)
				}
				return nil
			case "ctrl+s":
				f.editing = false
				f.apply(cur, strings.TrimSpace(f.in.Value()))
				return f.accept()
			}
		}
		var cmd tea.Cmd
		f.in, cmd = f.in.Update(msg)
		return cmd
	}
	if _, ok := msg.(openMsg); ok && cur.kind == kHead {
		f.move(1)
	}
	if !isKey {
		return nil
	}
	switch s := k.String(); s {
	case "up", "k", "shift+tab":
		f.move(-1)
	case "down", "j", "tab":
		f.move(1)
	case "pgup", "pgdown", "home", "end":
		f.l.key(s, len(rows))
		f.move(0)
	case "ctrl+s":
		return f.accept()
	case "esc":
		if xconf.Equal(f.doc, f.orig) {
			return f.a.pop()
		}
		return f.a.confirm(T("Discard changes?"), T("The changes in this form have not been accepted yet."), T("Discard"), f.a.pop)
	case "ctrl+g":
		if cur.gen != nil {
			f.apply(cur, cur.gen(f.doc))
		}
	case "delete", "backspace":
		switch cur.kind {
		case kText, kNumber, kStrs, kMulti, kToggle:
			f.apply(cur, "")
		}
	case "left", "right":
		if n := len(cur.opts); cur.kind == kChoice && n > 0 {
			i := slices.Index(cur.opts, cur.value(f.doc))
			if s == "left" {
				i = (max(i, 0) + n - 1) % n
			} else {
				i = (i + 1) % n
			}
			f.apply(cur, cur.opts[i])
		} else if cur.kind == kToggle {
			f.toggle(cur)
		}
	case "enter", "space":
		return f.activate(cur)
	}
	return nil
}

func (f *form) toggle(cur field) {
	v := "true"
	if cur.value(f.doc) == "true" {
		v = "false"
	}
	f.apply(cur, v)
}

func (f *form) activate(cur field) tea.Cmd {
	switch cur.kind {
	case kText, kNumber:
		f.editing = true
		f.in = newInput(cur.value(f.doc), max(10, f.a.w-34))
		return f.in.Focus()
	case kToggle:
		f.toggle(cur)
	case kChoice:
		return f.a.pick(cur.label, cur.optNames(), slices.Index(cur.opts, cur.value(f.doc)), func(i int) tea.Cmd {
			f.apply(cur, cur.opts[i])
			return nil
		})
	case kMulti:
		// Keep values that are not among the options, such as custom tags.
		have := strings.Split(cur.value(f.doc), "\n")
		names := cur.optNames()
		opts := slices.Clone(cur.opts)
		for _, h := range have {
			if h != "" && !slices.Contains(opts, h) {
				opts, names = append(opts, h), append(names, h)
			}
		}
		p := &picker{a: f.a, title: cur.label, items: names, multi: true, marked: map[int]bool{}}
		for i, o := range opts {
			p.marked[i] = slices.Contains(have, o)
		}
		p.do = func(idx []int) tea.Cmd {
			var v []string
			for _, i := range idx {
				v = append(v, opts[i])
			}
			f.apply(cur, strings.Join(v, "\n"))
			return nil
		}
		f.a.open(p)
	case kStrs:
		return f.a.askText(cur.label, strings.TrimSpace(cur.help+"\n"+T("One entry per line.")), cur.value(f.doc), func(s string) tea.Cmd {
			f.apply(cur, strings.Join(splitEntries(s), "\n"))
			return nil
		})
	case kOpen:
		return cur.open()
	}
	return nil
}

// splitEntries accepts commas as separators too, except in regular expressions.
func splitEntries(s string) []string {
	var out []string
	for _, line := range strings.Split(s, "\n") {
		parts := []string{line}
		if !strings.Contains(line, "regexp:") {
			parts = strings.Split(line, ",")
		}
		for _, p := range parts {
			if p = strings.TrimSpace(p); p != "" {
				out = append(out, p)
			}
		}
	}
	return out
}

func (f *field) optNames() []string {
	names := make([]string, len(f.opts))
	for i, o := range f.opts {
		names[i] = o
		if i < len(f.names) {
			names[i] = f.names[i]
		}
		if names[i] == "" {
			names[i] = T("(none)")
		}
	}
	return names
}

// move advances the cursor, skipping headings.
func (f *form) move(d int) {
	rows := f.rows()
	n := len(rows)
	i := max(0, min(f.l.cur+d, n-1))
	step := 1
	if d < 0 {
		step = -1
	}
	for i >= 0 && i < n && rows[i].kind == kHead {
		i += step
	}
	if i < 0 { // only a heading above: stay
		for i = 0; rows[i].kind == kHead; i++ {
		}
	}
	f.l.cur = min(i, n-1)
}

const labelW = 26

func (f *form) View(w, h int) string {
	rows := f.rows()
	t := f.a.t
	body := f.l.view(t, w, h-3, len(rows), !f.editing, func(i int) string {
		r := rows[i]
		switch {
		case r.kind == kHead:
			return t.accent.Render(r.label)
		case i == len(rows)-1:
			return t.key.Render(r.label)
		}
		v := clean(strings.ReplaceAll(r.value(f.doc), "\n", ", "))
		switch r.kind {
		case kToggle:
			v = "[ ] " + T("off")
			if r.value(f.doc) == "true" {
				v = "[x] " + T("on")
			}
		case kChoice:
			if j := slices.Index(r.opts, r.value(f.doc)); j >= 0 {
				v = r.optNames()[j]
			} else if v == "" {
				v = r.empty
			}
			v = "< " + v + " >"
		case kOpen:
			v += " >"
		}
		if v == "" {
			v = t.dim.Render(r.empty)
		}
		return "  " + fit(r.label, labelW) + v
	})
	if f.editing {
		lines := strings.Split(body, "\n")
		if y := f.l.cur - f.l.off; y >= 0 && y < len(lines) {
			lines[y] = fit(t.key.Render("> "+fit(rows[f.l.cur].label, labelW+1))+f.in.View(), w)
		}
		body = strings.Join(lines, "\n")
	}
	cur := rows[f.l.cur]
	help := cur.help
	if cur.gen != nil {
		help = strings.TrimSpace(help + " " + T("Ctrl+G generates a value."))
	}
	return body + "\n" + t.dim.Render(strings.Repeat("─", w)) + "\n" + t.dim.Render(block(indent(wrap(help, w-2)), w, 2))
}

func indent(s string) string { return " " + strings.ReplaceAll(s, "\n", "\n ") }

func (f *form) Hints() []hint {
	if f.editing {
		return []hint{{"enter", T("accept")}, {"esc", T("cancel")}}
	}
	rows := f.rows()
	hs := []hint{{"enter", T("edit")}}
	if c := rows[min(f.l.cur, len(rows)-1)]; c.gen != nil {
		hs = append(hs, hint{"ctrl+g", T("generate")})
	}
	return append(hs, hint{"del", T("clear")}, hint{"ctrl+s", T("OK")}, hint{"esc", T("back")})
}

// items edits a list of objects inside a form, such as the users of an inbound.
type items struct {
	a      *app
	title  string
	get    func() [][]byte
	put    func([][]byte)
	label  func(it []byte) string
	fields func(it []byte) []field
	fresh  func() []byte
	l      list
}

func (s *items) Title() string { return s.title }
func (s *items) Typing() bool  { return false }

func (s *items) Update(msg tea.Msg) tea.Cmd {
	k, ok := msg.(tea.KeyPressMsg)
	if !ok {
		return nil
	}
	all := s.get()
	if s.l.key(k.String(), len(all)) {
		return nil
	}
	s.l.clamp(len(all))
	switch k.String() {
	case "esc":
		return s.a.pop()
	case "a":
		return s.a.push(s.a.edit(T("New"), s.fresh(), s.fields, func(doc []byte) tea.Cmd {
			s.put(append(s.get(), doc))
			s.l.cur = len(all)
			return nil
		}))
	case "enter", "e":
		if i := s.l.cur; i < len(all) {
			return s.a.push(s.a.edit(s.label(all[i]), all[i], s.fields, func(doc []byte) tea.Cmd {
				l := s.get()
				l[i] = doc
				s.put(l)
				return nil
			}))
		}
	case "d", "delete":
		if i := s.l.cur; i < len(all) {
			s.put(slices.Delete(all, i, i+1))
		}
	}
	return nil
}

func (s *items) View(w, h int) string {
	all := s.get()
	if len(all) == 0 {
		return "\n  " + s.a.t.dim.Render(T("Empty. Press a to add an entry."))
	}
	return s.l.view(s.a.t, w, h, len(all), true, func(i int) string { return clean(s.label(all[i])) })
}

func (s *items) Hints() []hint {
	return []hint{{"a", T("add")}, {"enter", T("edit")}, {"d", T("delete")}, {"esc", T("back")}}
}
