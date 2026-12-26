package tui

import (
	"strings"

	"charm.land/bubbles/v2/textarea"
	tea "charm.land/bubbletea/v2"

	. "xtuiconsole/internal/i18n"
	"xtuiconsole/internal/xconf"
)

// jsonEdit edits a JSON object as text.
type jsonEdit struct {
	a     *app
	title string
	ta    textarea.Model
	orig  string
	done  func(doc []byte) tea.Cmd
}

func (a *app) editJSON(title string, doc []byte, done func([]byte) tea.Cmd) tea.Cmd {
	text := strings.TrimRight(string(xconf.Pretty(doc)), "\n")
	ta := newTextarea(text, true)
	if ta.Value() != text { // never hand back a silently shortened document
		return a.say(a.t.bad, T("This document cannot be edited here; export it and edit the file."))
	}
	return a.push(&jsonEdit{a: a, title: title, ta: ta, orig: text, done: done})
}

func (e *jsonEdit) Title() string { return e.title + " (JSON)" }
func (e *jsonEdit) Typing() bool  { return true }

func (e *jsonEdit) Update(msg tea.Msg) tea.Cmd {
	switch msg := msg.(type) {
	case openMsg:
		return e.ta.Focus()
	case tickMsg:
		return nil
	case tea.KeyPressMsg:
		switch msg.String() {
		case "ctrl+s":
			doc, err := xconf.ParseObject([]byte(e.ta.Value()))
			if err != nil {
				return e.a.say(e.a.t.bad, T("Invalid JSON: %s", err))
			}
			return tea.Batch(e.a.pop(), e.done(doc))
		case "esc":
			if e.ta.Value() == e.orig {
				return e.a.pop()
			}
			return e.a.confirm(T("Discard changes?"), T("The edited text will be lost."), T("Discard"), e.a.pop)
		}
	}
	var cmd tea.Cmd
	e.ta, cmd = e.ta.Update(msg)
	return cmd
}

func (e *jsonEdit) View(w, h int) string {
	e.ta.SetWidth(w)
	e.ta.SetHeight(h)
	return e.ta.View()
}

func (e *jsonEdit) Hints() []hint {
	return []hint{{"ctrl+s", T("accept")}, {"esc", T("cancel")}}
}
