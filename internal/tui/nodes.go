package tui

import (
	"fmt"
	"net/url"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"

	"xtuiconsole/internal/api"
	. "xtuiconsole/internal/i18n"
	"xtuiconsole/internal/xconf"
)

// nodes is the node library tab.
type nodes struct {
	a      *app
	groups []api.Group
	nodes  []api.Node
	of     string // group the nodes belong to
	loaded bool
	gl, nl list
	right  bool
	want   string // ID of a new group to select once it is listed
}

func (s *nodes) Title() string { return T("Nodes") }
func (s *nodes) Typing() bool  { return false }

func (s *nodes) group() (api.Group, bool) {
	s.gl.clamp(len(s.groups))
	if len(s.groups) == 0 {
		return api.Group{}, false
	}
	return s.groups[s.gl.cur], true
}

func (s *nodes) node() (api.Node, bool) {
	g, ok := s.group()
	if !ok || s.of != g.ID || len(s.nodes) == 0 {
		return api.Node{}, false
	}
	s.nl.clamp(len(s.nodes))
	return s.nodes[s.nl.cur], true
}

func (s *nodes) reload() tea.Cmd {
	return call(s.a, api.GroupList, api.Empty{}, func(g []api.Group, err error) tea.Cmd {
		if err != nil {
			return s.a.fail(err)
		}
		s.groups, s.loaded = g, true
		for i := range g {
			if g[i].ID == s.want {
				s.gl.cur, s.nl, s.want = i, list{}, ""
			}
		}
		return s.loadNodes()
	})
}

func (s *nodes) loadNodes() tea.Cmd {
	g, ok := s.group()
	if !ok {
		s.nodes, s.of = nil, ""
		return nil
	}
	return call(s.a, api.NodeList, api.ID{ID: g.ID}, func(n []api.Node, err error) tea.Cmd {
		if err != nil {
			return s.a.fail(err)
		}
		if cur, _ := s.group(); cur.ID == g.ID { // the selection may have moved on
			s.nodes, s.of = n, g.ID
		}
		return nil
	})
}

// navigate handles the keys shared with the picker.
func (s *nodes) navigate(k string) (tea.Cmd, bool) {
	switch k {
	case "tab":
		s.right = !s.right
		return nil, true
	case "left", "h":
		s.right = false
		return nil, true
	case "right", "l":
		s.right = true
		return nil, true
	}
	if s.right {
		return nil, s.nl.key(k, len(s.nodes))
	}
	if s.gl.key(k, len(s.groups)) {
		s.nl = list{}
		return s.loadNodes(), true
	}
	return nil, false
}

func (s *nodes) Update(msg tea.Msg) tea.Cmd {
	switch msg := msg.(type) {
	case openMsg:
		return s.reload()
	case tea.KeyPressMsg:
		k := msg.String()
		if cmd, ok := s.navigate(k); ok {
			return cmd
		}
		switch k {
		case "n":
			return s.a.ask(T("New group"), T("Name:"), "", func(name string) tea.Cmd { return s.saveGroup(api.Group{Name: name}, false) })
		case "u":
			return s.a.ask(T("New subscription"), T("Subscription URL:"), "", func(link string) tea.Cmd {
				def := link
				if u, err := url.Parse(link); err == nil && u.Host != "" {
					def = u.Hostname()
				}
				return s.a.ask(T("New subscription"), T("Name:"), def, func(name string) tea.Cmd {
					return s.saveGroup(api.Group{Name: name, URL: link}, true)
				})
			})
		}
		g, ok := s.group()
		if !ok {
			return nil
		}
		if k == "a" {
			if g.URL != "" {
				return s.readOnly()
			}
			return s.add(g)
		}
		if k == "r" && g.URL != "" {
			return s.refresh(g)
		}
		if s.right {
			return s.nodeKey(k, g)
		}
		return s.groupKey(k, g)
	}
	return nil
}

func (s *nodes) readOnly() tea.Cmd {
	return s.a.warn(T("Subscriptions are read-only. Press y to copy a node to another group."))
}

func (s *nodes) groupKey(k string, g api.Group) tea.Cmd {
	switch k {
	case "enter":
		s.right = true
	case "m":
		return s.a.ask(T("Rename"), "", g.Name, func(name string) tea.Cmd {
			g.Name = name
			return s.saveGroup(g, false)
		})
	case "e":
		if g.URL != "" {
			return s.a.ask(T("Subscription URL:"), "", g.URL, func(link string) tea.Cmd {
				g.URL = link
				return s.saveGroup(g, true)
			})
		}
	case "d", "delete":
		return s.a.confirm(T("Delete"), T("Delete the group \"%s\" and its %d nodes? Profiles keep their copies. This cannot be undone.", g.Name, g.Count), T("Delete"), func() tea.Cmd {
			return do(s.a, api.GroupDelete, api.ID{ID: g.ID}, func(api.Empty) tea.Cmd { return tea.Batch(s.reload(), s.a.ok(T("Deleted."))) })
		})
	}
	return nil
}

func (s *nodes) nodeKey(k string, g api.Group) tea.Cmd {
	n, ok := s.node()
	if !ok {
		return nil
	}
	save := func(name string, out []byte) tea.Cmd {
		n.Name, n.Outbound = name, out
		return do(s.a, api.NodeUpdate, n, func(api.Empty) tea.Cmd { return tea.Batch(s.reload(), s.a.ok(T("Saved."))) })
	}
	switch k {
	case "enter":
		if g.URL != "" {
			return s.readOnly()
		}
		// The form shows the node's name as the tag of its outbound.
		doc := xconf.Set(n.Outbound, "tag", n.Name)
		return s.a.push(s.a.outboundForm(n.Name, doc, nil, func(doc []byte) tea.Cmd {
			return save(xconf.Get(doc, "tag").String(), xconf.CleanNode(doc))
		}))
	case "e":
		if g.URL != "" {
			return s.readOnly()
		}
		return s.a.editJSON(n.Name, n.Outbound, func(doc []byte) tea.Cmd { return save(n.Name, doc) })
	case "c":
		l, err := xconf.BuildLink(n.Name, n.Outbound)
		if err != nil {
			return s.a.fail(err)
		}
		return s.a.copy(l, T("Link copied."))
	case "y":
		var names []string
		var targets []api.Group
		for _, t := range s.groups {
			if t.URL == "" {
				names, targets = append(names, t.Name), append(targets, t)
			}
		}
		if len(targets) == 0 {
			return s.a.warn(T("Create a group first (n)."))
		}
		return s.a.pick(T("Copy to group"), names, 0, func(i int) tea.Cmd {
			return do(s.a, api.NodeAdd, api.AddNodes{GroupID: targets[i].ID, Nodes: []api.Node{n}}, func(api.AddNodesResult) tea.Cmd {
				return tea.Batch(s.reload(), s.a.ok(T("Copied.")))
			})
		})
	case "d", "delete":
		if g.URL != "" {
			return s.readOnly()
		}
		return s.a.confirm(T("Delete"), T("Delete the node \"%s\"? This cannot be undone.", n.Name), T("Delete"), func() tea.Cmd {
			return do(s.a, api.NodeDelete, api.NodeRef{GroupID: g.ID, IDs: []string{n.ID}}, func(api.Empty) tea.Cmd { return s.reload() })
		})
	}
	return nil
}

func (s *nodes) saveGroup(g api.Group, refresh bool) tea.Cmd {
	return do(s.a, api.GroupSave, g, func(saved api.Group) tea.Cmd {
		if g.ID == "" {
			s.want = saved.ID
		}
		if refresh {
			return tea.Batch(s.reload(), s.refresh(saved))
		}
		return s.reload()
	})
}

func (s *nodes) refresh(g api.Group) tea.Cmd {
	s.a.busy++
	return call(s.a, api.GroupRefresh, api.ID{ID: g.ID}, func(g api.Group, err error) tea.Cmd {
		s.a.busy = max(0, s.a.busy-1)
		if err != nil {
			return tea.Batch(s.reload(), s.a.fail(err))
		}
		return tea.Batch(s.reload(), s.a.ok(T("Subscription updated: %d nodes.", g.Count)))
	})
}

func (s *nodes) add(g api.Group) tea.Cmd {
	return s.a.pick(T("Add nodes"), []string{T("Paste share links"), T("Fill in a form")}, 0, func(i int) tea.Cmd {
		if i == 0 {
			return s.a.askText(T("Add nodes"), T("Paste share links, one per line. Base64 and xray JSON also work."), "", func(text string) tea.Cmd {
				return do(s.a, api.NodeAdd, api.AddNodes{GroupID: g.ID, Text: text}, func(r api.AddNodesResult) tea.Cmd {
					if len(r.Errors) > 0 {
						s.a.open(alert(s.a, T("Some entries were skipped"), strings.Join(r.Errors, "\n")))
					}
					return tea.Batch(s.reload(), s.a.ok(T("Added %d nodes.", len(r.Added))))
				})
			})
		}
		doc := setSecurity(false)(setProtocol(false)([]byte(`{"tag":"","protocol":"","settings":{}}`), "vless"), "reality")
		f := s.a.outboundForm(T("New"), doc, nil, func(doc []byte) tea.Cmd {
			return do(s.a, api.NodeAdd, api.AddNodes{GroupID: g.ID, Nodes: []api.Node{{Name: xconf.Get(doc, "tag").String(), Outbound: xconf.CleanNode(doc)}}}, func(api.AddNodesResult) tea.Cmd {
				return s.reload()
			})
		})
		f.check = func(doc []byte) string {
			if xconf.Get(doc, "tag").String() == "" {
				return T("The name must not be empty.")
			}
			return ""
		}
		return s.a.push(f)
	})
}

func (s *nodes) Hints() []hint {
	g, ok := s.group()
	hs := []hint{}
	if ok && s.right {
		if g.URL == "" {
			hs = append(hs, hint{"enter", T("edit")}, hint{"a", T("add")}, hint{"d", T("delete")}, hint{"e", "JSON"})
		}
		hs = append(hs, hint{"c", T("copy link")}, hint{"y", T("copy to group")})
	} else if ok {
		hs = append(hs, hint{"enter", T("open")})
		if g.URL == "" {
			hs = append(hs, hint{"a", T("add nodes")})
		}
	}
	if ok && g.URL != "" {
		hs = append(hs, hint{"r", T("update")})
	}
	hs = append(hs, hint{"n", T("new group")}, hint{"u", T("new subscription")})
	if ok && !s.right {
		hs = append(hs, hint{"m", T("rename")}, hint{"d", T("delete")})
		if g.URL != "" {
			hs = append(hs, hint{"e", T("edit URL")})
		}
	}
	return hs
}

func (s *nodes) View(w, h int) string {
	return s.render(w, h, func(api.Node) string { return "" })
}

func (s *nodes) render(w, h int, mark func(api.Node) string) string {
	t := s.a.t
	if !s.loaded {
		return ""
	}
	if len(s.groups) == 0 {
		return "\n  " + T("No groups yet.") + "\n\n  " + t.dim.Render(T("Nodes are client side connection settings, organized in groups.")) +
			"\n  " + t.dim.Render(T("Press n for a new group, or u to add a subscription."))
	}
	lw := max(26, w/3)
	left := s.gl.view(t, lw, h, len(s.groups), !s.right, func(i int) string {
		g := s.groups[i]
		kind := "    "
		if g.URL != "" {
			kind = t.accent.Render("[S] ")
		}
		if g.LastError != "" {
			kind = t.bad.Render("[!] ")
		}
		return kind + fit(clean(g.Name), lw-11) + t.dim.Render(fmt.Sprintf("%5d", g.Count))
	})
	g, _ := s.group()
	rw := w - lw - 1
	var top []string
	if g.URL != "" {
		at := T("never")
		if !g.UpdatedAt.IsZero() {
			at = g.UpdatedAt.Local().Format(time.DateTime)
		}
		top = append(top, " "+t.dim.Render(T("Subscription (read-only), updated: %s", at)))
		if g.LastError != "" {
			top = append(top, " "+t.bad.Render(clean(Message(g.LastError))))
		}
		top = append(top, "")
	}
	body := ""
	if s.of == g.ID {
		if len(s.nodes) == 0 {
			body = " " + t.dim.Render(T("This group is empty."))
		} else {
			body = s.nl.view(t, rw, h-len(top), len(s.nodes), s.right, func(i int) string {
				n := s.nodes[i]
				addr := xconf.Get(n.Outbound, "settings.address").String() + ":" + xconf.Get(n.Outbound, "settings.port").String()
				proto := xconf.Get(n.Outbound, "protocol").String() + "/" + xconf.Network(n.Outbound)
				nw := max(16, rw-48)
				return mark(n) + fit(clean(n.Name), nw) + " " + t.dim.Render(fit(proto, 16)+" "+clean(addr))
			})
		}
	}
	return columns(t, left, block(strings.Join(append(top, body), "\n"), rw, h), h)
}

// nodePicker is the library opened from the editor to copy nodes from.
type nodePicker struct {
	nodes
	multi  bool
	marked []api.Node // in the order they were marked
	done   func([]api.Node) tea.Cmd
}

func (p *nodePicker) Title() string { return T("Node library") }

func (p *nodePicker) index(id string) int {
	for i, n := range p.marked {
		if n.ID == id {
			return i
		}
	}
	return -1
}

func (p *nodePicker) Update(msg tea.Msg) tea.Cmd {
	k, ok := msg.(tea.KeyPressMsg)
	if !ok {
		return p.nodes.Update(msg)
	}
	s := k.String()
	if s == "esc" {
		return p.a.pop()
	}
	if cmd, ok := p.navigate(s); ok {
		return cmd
	}
	if !p.right {
		if s == "enter" {
			p.right = true
		}
		return nil
	}
	n, ok := p.node()
	if !ok {
		return nil
	}
	switch s {
	case "space":
		if p.multi {
			if i := p.index(n.ID); i >= 0 {
				p.marked = append(p.marked[:i], p.marked[i+1:]...)
			} else {
				p.marked = append(p.marked, n)
			}
			p.nl.key("down", len(p.nodes.nodes))
		}
	case "enter":
		picked := p.marked
		if len(picked) == 0 {
			picked = []api.Node{n}
		}
		return tea.Batch(p.a.pop(), p.done(picked))
	}
	return nil
}

func (p *nodePicker) View(w, h int) string {
	return p.render(w, h, func(n api.Node) string {
		if !p.multi {
			return ""
		}
		if p.index(n.ID) >= 0 {
			return "[x] "
		}
		return "[ ] "
	})
}

func (p *nodePicker) Hints() []hint {
	hs := []hint{{"enter", T("import")}}
	if p.multi {
		hs = append(hs, hint{"space", T("mark")})
	}
	return append(hs, hint{"tab", T("switch pane")}, hint{"esc", T("cancel")})
}
