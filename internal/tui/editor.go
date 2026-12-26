package tui

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	tea "charm.land/bubbletea/v2"

	"xtuiconsole/internal/api"
	. "xtuiconsole/internal/i18n"
	"xtuiconsole/internal/xconf"
)

// editor changes one profile. All edits collect in a draft that is sent to
// the service as a whole.
type editor struct {
	a     *app
	p     api.Profile
	draft []byte
	sec   int
	right bool // focus is on the entries
	l     [secCount]list
}

const (
	secIn = iota
	secOut
	secRules
	secBalancers
	secGeneral
	secJSON
	secCount
)

var secPath = [secCount]string{"inbounds", "outbounds", "routing.rules", "routing.balancers"}

func (a *app) openEditor(id string) tea.Cmd {
	return do(a, api.ProfileGet, api.ID{ID: id}, func(p api.Profile) tea.Cmd {
		return a.push(&editor{a: a, p: p, draft: p.Config})
	})
}

func (e *editor) Title() string { return e.p.Name }
func (e *editor) Typing() bool  { return false }
func (e *editor) dirty() bool   { return !xconf.Equal(e.draft, e.p.Config) }

func (e *editor) secName(s int) string {
	return [secCount]string{T("Inbounds"), T("Outbounds"), T("Routing rules"), T("Balancers"), T("General"), T("Full JSON")}[s]
}

func (e *editor) items() [][]byte { return xconf.Items(e.draft, secPath[e.sec]) }

func (e *editor) put(items [][]byte) {
	if len(items) == 0 && e.sec == secBalancers {
		e.draft = xconf.Del(e.draft, secPath[e.sec])
		return
	}
	e.draft = xconf.SetItems(e.draft, secPath[e.sec], items)
}

func (e *editor) Update(msg tea.Msg) tea.Cmd {
	k, ok := msg.(tea.KeyPressMsg)
	if !ok {
		return nil
	}
	s := k.String()
	switch s {
	case "ctrl+s":
		return e.save(api.ModeAuto)
	case "esc":
		if e.right {
			e.right = false
			return nil
		}
		return e.leave()
	case "tab":
		e.right = !e.right && e.sec < secGeneral
		return nil
	case "left", "h":
		e.right = false
		return nil
	case "right", "l":
		e.right = e.sec < secGeneral
		return nil
	}
	if !e.right {
		l := list{cur: e.sec}
		if l.key(s, secCount) {
			e.sec = l.cur
			return nil
		}
	}
	switch e.sec {
	case secGeneral:
		if s == "enter" || s == "e" {
			return e.a.push(e.a.edit(T("General"), e.draft, generalFields, e.setDraft))
		}
		return nil
	case secJSON:
		if s == "enter" || s == "e" {
			return e.a.editJSON(e.p.Name, e.draft, func(doc []byte) tea.Cmd {
				doc, notes := xconf.Normalize(doc)
				e.draft = doc
				if len(notes) > 0 {
					return e.a.warn(strings.Join(notes, "; "))
				}
				return nil
			})
		}
		return nil
	}
	if !e.right && s == "enter" {
		e.right = true
		return nil
	}
	return e.entryKey(s)
}

func (e *editor) setDraft(doc []byte) tea.Cmd { e.draft = doc; return nil }

func (e *editor) entryKey(s string) tea.Cmd {
	items := e.items()
	l := &e.l[e.sec]
	if l.key(s, len(items)) {
		return nil
	}
	l.clamp(len(items))
	switch s {
	case "a":
		e.right = true
		return e.add()
	case "i":
		if e.sec == secIn || e.sec == secOut {
			e.right = true
			return e.importNodes()
		}
	}
	if !e.right || len(items) == 0 {
		return nil
	}
	i := l.cur
	it := items[i]
	replace := func(doc []byte) tea.Cmd { return e.replace(i, doc) }
	switch s {
	case "enter":
		return e.a.push(e.formFor(e.entryName(it, i), it, i, replace))
	case "e":
		return e.a.editJSON(e.entryName(it, i), it, func(doc []byte) tea.Cmd {
			switch e.sec {
			case secIn:
				doc = xconf.NormalizeInbound(doc)
			case secOut:
				doc = xconf.NormalizeOutbound(doc)
			}
			if msg := e.checkTag(i)(doc); msg != "" {
				return e.a.say(e.a.t.bad, msg)
			}
			return replace(doc)
		})
	case "c":
		if e.sec != secRules {
			it = xconf.Set(it, "tag", xconf.UniqueTag(xconf.Get(it, "tag").String(), xconf.Tags(e.draft, secPath[e.sec])))
		}
		e.put(slices.Insert(items, i+1, it))
		l.cur++
	case "d", "delete":
		e.put(slices.Delete(items, i, i+1))
	case "K", "shift+up", "J", "shift+down":
		j := i + 1
		if s == "K" || s == "shift+up" {
			j = i - 1
		}
		if j >= 0 && j < len(items) {
			items[i], items[j] = items[j], items[i]
			e.put(items)
			l.cur = j
		}
	case "p":
		if e.sec == secIn {
			on := xconf.Get(it, opt+"acceptProxyProtocol").Bool()
			f := field{kind: kToggle, path: opt + "acceptProxyProtocol"}
			return e.replace(i, f.store(it, fmt.Sprint(!on)))
		}
	case "x":
		if e.sec == secOut {
			return e.chain(i)
		}
	}
	return nil
}

func (e *editor) entryName(it []byte, i int) string {
	if t := xconf.Get(it, "tag").String(); t != "" {
		return t
	}
	if t := xconf.Get(it, "ruleTag").String(); t != "" {
		return t
	}
	return fmt.Sprintf("%s %d", T("Rule"), i+1)
}

// replace stores an edited entry and follows a changed tag.
func (e *editor) replace(i int, doc []byte) tea.Cmd {
	items := e.items()
	old, now := xconf.Get(items[i], "tag").String(), xconf.Get(doc, "tag").String()
	items[i] = doc
	e.put(items)
	if e.sec == secIn || e.sec == secOut {
		e.draft = xconf.RenameTag(e.draft, secPath[e.sec], old, now)
	}
	return nil
}

// checkTag validates the tag of entry i (-1 for a new one).
func (e *editor) checkTag(i int) func([]byte) string {
	sec := e.sec
	return func(doc []byte) string {
		if sec == secRules {
			if xconf.Get(doc, "outboundTag").String() == "" && xconf.Get(doc, "balancerTag").String() == "" {
				return T("Choose where matching traffic is sent.")
			}
			if xconf.RuleSummary(doc) == "*" {
				return T("Set at least one condition. For a catch-all rule, use network tcp,udp.")
			}
			return ""
		}
		tag := xconf.Get(doc, "tag").String()
		if tag == "" {
			return T("The tag must not be empty.")
		}
		for j, r := range xconf.Get(e.draft, secPath[sec]).Array() {
			if j != i && r.Get("tag").String() == tag {
				return T("The tag \"%s\" is already in use.", tag)
			}
		}
		return ""
	}
}

func (e *editor) formFor(title string, doc []byte, i int, done func([]byte) tea.Cmd) *form {
	var f *form
	switch e.sec {
	case secIn:
		f = e.a.inboundForm(title, doc, done)
	case secOut:
		f = e.a.outboundForm(title, doc, e.draft, done)
	case secRules:
		f = e.a.edit(title, doc, ruleFields(e.draft), done)
	default:
		f = e.a.edit(title, doc, balancerFields(e.draft), done)
	}
	f.check = e.checkTag(i)
	return f
}

func (e *editor) append(doc []byte) tea.Cmd {
	e.put(append(e.items(), doc))
	e.l[e.sec].cur = len(e.items()) - 1
	return nil
}

func (e *editor) add() tea.Cmd {
	o := xconf.Obj{}
	open := func(doc xconf.Obj) tea.Cmd {
		return e.a.push(e.formFor(T("New"), xconf.JSON(doc), -1, e.append))
	}
	switch e.sec {
	case secRules:
		return open(o)
	case secBalancers:
		return open(o.Set("tag", xconf.UniqueTag("balancer", xconf.Tags(e.draft, secPath[secBalancers]))).Set("selector", []string{}))
	case secOut:
		names := append([]string{T("From the node library"), T("From a share link")}, outProtocols...)
		return e.a.pick(T("New outbound"), names, 0, func(i int) tea.Cmd {
			switch i {
			case 0:
				return e.importNodes()
			case 1:
				return e.a.askText(T("From a share link"), T("Paste one or more share links:"), "", func(s string) tea.Cmd {
					nodes, errs := xconf.ParseLinks(s)
					for _, n := range nodes {
						e.addOutbound(n.Name, n.Outbound)
					}
					if len(errs) > 0 {
						return e.a.fail(errs[0])
					}
					return nil
				})
			}
			proto := outProtocols[i-2]
			doc := xconf.JSON(o.Set("tag", xconf.UniqueTag(proto, xconf.Tags(e.draft, "outbounds"))).Set("protocol", "").Set("settings", o))
			doc = setProtocol(false)(doc, proto)
			return e.a.push(e.formFor(T("New"), doc, -1, e.append))
		})
	}
	presets := []struct {
		name string
		doc  func(doc []byte) []byte
	}{
		{"VLESS + REALITY + Vision", func(d []byte) []byte {
			d = setSecurity(true)(setProtocol(true)(d, "vless"), "reality")
			return xconf.Set(d, "settings.clients.0.flow", flows[1])
		}},
		{"VLESS + XHTTP + REALITY", func(d []byte) []byte {
			d = setNetwork(true)(setProtocol(true)(d, "vless"), "xhttp")
			return setSecurity(true)(xconf.Set(d, ss+"xhttpSettings.path", "/"+xconf.NewShortID()), "reality")
		}},
		{"VLESS + TLS + Vision", func(d []byte) []byte {
			d = setSecurity(true)(setProtocol(true)(d, "vless"), "tls")
			return xconf.Set(d, "settings.clients.0.flow", flows[1])
		}},
		{"Shadowsocks 2022", func(d []byte) []byte { return setProtocol(true)(d, "shadowsocks") }},
		{"Trojan + TLS", func(d []byte) []byte { return setSecurity(true)(setProtocol(true)(d, "trojan"), "tls") }},
		{"Hysteria 2", func(d []byte) []byte { return setProtocol(true)(d, "hysteria") }},
		{"VMess", func(d []byte) []byte { return setProtocol(true)(d, "vmess") }},
		{"SOCKS", func(d []byte) []byte { return setProtocol(true)(d, "socks") }},
		{"HTTP", func(d []byte) []byte { return setProtocol(true)(d, "http") }},
		{"Port forward (dokodemo-door)", func(d []byte) []byte { return setProtocol(true)(d, "dokodemo-door") }},
	}
	names := []string{T("From the node library")}
	for _, p := range presets {
		names = append(names, p.name)
	}
	return e.a.pick(T("New inbound"), names, 0, func(i int) tea.Cmd {
		if i == 0 {
			return e.importNodes()
		}
		doc := presets[i-1].doc(xconf.JSON(o.Set("tag", "").Set("listen", "0.0.0.0").Set("port", 443).Set("protocol", "").
			Set("settings", o)))
		proto := xconf.Get(doc, "protocol").String()
		doc = xconf.Set(doc, "tag", xconf.UniqueTag(proto, xconf.Tags(e.draft, "inbounds")))
		if proto == "socks" || proto == "http" { // unauthenticated by default, so keep it local
			doc = xconf.Set(xconf.Set(doc, "listen", "127.0.0.1"), "port", 10808)
		}
		doc = xconf.Set(doc, "sniffing", xconf.DefaultSniffing())
		return e.a.push(e.formFor(T("New"), doc, -1, e.append))
	})
}

func (e *editor) addOutbound(name string, out []byte) {
	var def bool
	e.draft, _, def = xconf.AddOutbound(e.draft, out, name)
	e.l[secOut].cur = len(xconf.Items(e.draft, "outbounds")) - 1
	if def {
		e.l[secOut].cur = 0
	}
}

func (e *editor) importNodes() tea.Cmd {
	return e.a.push(&nodePicker{nodes: nodes{a: e.a}, multi: e.sec == secOut, done: func(picked []api.Node) tea.Cmd {
		if e.sec == secOut {
			for _, n := range picked {
				e.addOutbound(n.Name, n.Outbound)
			}
			return e.a.ok(T("Copied %d nodes into the profile.", len(picked)))
		}
		return e.importInbound(picked[0])
	}})
}

// importInbound asks for what the server side of a node needs.
func (e *editor) importInbound(n api.Node) tea.Cmd {
	sec := xconf.Get(n.Outbound, ss+"security").String()
	o := xconf.Obj{}.Set("tag", xconf.UniqueTag(n.Name, xconf.Tags(e.draft, "inbounds"))).Set("listen", "0.0.0.0").
		Set("port", xconf.Get(n.Outbound, "settings.port").Int())
	fields := func([]byte) []field {
		fs := []field{
			{label: T("Tag"), path: "tag"},
			{label: T("Listen address"), path: "listen", help: T("0.0.0.0 for all IPv4 addresses, :: for all addresses, 127.0.0.1 for this machine only, or an absolute path for a Unix socket.")},
			{kind: kNumber, label: T("Port"), path: "port"},
			{kind: kToggle, label: T("Accept PROXY protocol"), path: "pp"},
		}
		switch sec {
		case "reality":
			fs = append(fs, field{label: T("Private key"), path: "privateKey", empty: T("(generate a new pair)"), help: T("The node only contains the public key. Without the matching private key a new pair is generated, and clients need the new share link.")},
				field{label: T("Target"), path: "target", empty: xconf.Get(n.Outbound, rea+"serverName").String() + ":443"})
		case "tls":
			fs = append(fs, field{label: T("Certificate file"), path: "cert", help: T("PEM file on the machine that runs the service.")}, field{label: T("Key file"), path: "key"})
		}
		return fs
	}
	f := e.a.edit(T("Import as inbound"), xconf.JSON(o), fields, nil)
	var in []byte
	var notes []string
	f.check = func(doc []byte) string {
		get := func(k string) string { return xconf.Get(doc, k).String() }
		if get("listen") == "" {
			return T("The listen address must not be empty.")
		}
		if msg := e.checkTag(-1)(doc); msg != "" {
			return msg
		}
		var err error
		in, notes, err = xconf.OutboundToInbound(n.Outbound, xconf.InboundOptions{Tag: get("tag"), Listen: get("listen"), Port: int(xconf.Get(doc, "port").Int()),
			PrivateKey: get("privateKey"), Target: get("target"), CertFile: get("cert"), KeyFile: get("key")})
		if err != nil {
			return Message(err.Error())
		}
		if get("pp") == "true" {
			in = xconf.Set(in, opt+"acceptProxyProtocol", true)
		}
		return ""
	}
	f.done = func([]byte) tea.Cmd {
		e.append(in)
		if len(notes) > 0 {
			var l []string
			for _, s := range notes {
				l = append(l, "- "+Message(s))
			}
			e.a.open(alert(e.a, T("Imported"), T("Clients using the original node will not be able to connect; give them the new share link.")+"\n\n"+strings.Join(l, "\n")))
		}
		return nil
	}
	return e.a.push(f)
}

// chain is the shortcut for setting the next hop of an outbound.
func (e *editor) chain(i int) tea.Cmd {
	it := e.items()[i]
	f := e.a.outboundForm("", it, e.draft, nil)
	for _, fl := range f.fields(it) {
		if fl.path == opt+"dialerProxy" {
			return e.a.pick(T("Chain \"%s\" through", xconf.Get(it, "tag").String()), fl.optNames(), slices.Index(fl.opts, fl.value(it)), func(j int) tea.Cmd {
				return e.replace(i, fl.store(it, fl.opts[j]))
			})
		}
	}
	return nil
}

func (e *editor) leave() tea.Cmd {
	if !e.dirty() {
		return e.a.pop()
	}
	e.a.open(&choice{a: e.a, title: T("Unsaved changes"), body: T("The profile was changed but not saved."), options: []option{
		{T("Save"), func() tea.Cmd { return e.save(api.ModeAuto) }},
		{T("Discard"), e.a.pop},
		{T("Cancel"), nil},
	}})
	return nil
}

func (e *editor) save(mode string) tea.Cmd {
	sent := e.draft
	return do(e.a, api.ProfileUpdate, api.UpdateProfile{ID: e.p.ID, BaseRev: e.p.Rev, Config: json.RawMessage(sent), Mode: mode}, func(r api.UpdateResult) tea.Cmd {
		if r.Result == api.ResultNeedsConfirm {
			return e.confirmRestart(r)
		}
		msg := Result(r.Result)
		if len(r.Warnings) > 0 {
			var l []string
			for _, w := range r.Warnings {
				l = append(l, Message(w))
			}
			e.a.open(alert(e.a, T("Saved with warnings"), strings.Join(l, "\n\n")))
		}
		say := e.a.ok(msg)
		if r.Result == api.ResultLater {
			say = e.a.warn(msg)
		}
		// Fetch what was stored: the service may have normalized it.
		return tea.Batch(say, call(e.a, api.ProfileGet, api.ID{ID: e.p.ID}, func(p api.Profile, err error) tea.Cmd {
			if err != nil {
				return e.a.fail(err)
			}
			if xconf.Equal(e.draft, sent) { // no edits while saving
				e.draft = p.Config
			}
			e.p = p
			return nil
		}))
	})
}

// confirmRestart is shown when a change cannot go through the gRPC API.
func (e *editor) confirmRestart(r api.UpdateResult) tea.Cmd {
	var why []string
	for _, s := range r.Reasons {
		why = append(why, "- "+Reason(s))
	}
	body := T("These changes cannot be applied to the running xray through its API:") + "\n\n" + strings.Join(why, "\n")
	if r.Detail != "" {
		body += "\n\n" + r.Detail
	}
	body += "\n\n" + T("Restarting drops all current connections of this profile.")
	e.a.open(&choice{a: e.a, title: T("Restart needed"), body: body, options: []option{
		{T("Restart now"), func() tea.Cmd { return e.save(api.ModeRestart) }},
		{T("Undo changes"), func() tea.Cmd { e.draft = e.p.Config; return e.a.ok(T("Changes undone.")) }},
		{T("Restart later"), func() tea.Cmd { return e.save(api.ModeLater) }},
	}})
	return nil
}

func (e *editor) Hints() []hint {
	hs := []hint{}
	if e.dirty() {
		hs = append(hs, hint{"ctrl+s", T("save and apply")})
	}
	switch {
	case e.sec >= secGeneral:
		hs = append(hs, hint{"enter", T("edit")})
	case !e.right:
		hs = append(hs, hint{"enter", T("open")}, hint{"a", T("add")})
	default:
		hs = append(hs, hint{"enter", T("edit")}, hint{"a", T("add")}, hint{"d", T("delete")})
		if e.sec == secOut {
			hs = append(hs, hint{"x", T("proxy chain")})
		}
		if e.sec == secIn {
			hs = append(hs, hint{"p", "PROXY protocol"})
		}
		if e.sec <= secOut {
			hs = append(hs, hint{"i", T("from library")})
		}
		hs = append(hs, hint{"J/K", T("move")}, hint{"c", T("duplicate")}, hint{"e", "JSON"})
	}
	return append(hs, hint{"esc", T("back")})
}

func (e *editor) View(w, h int) string {
	t := e.a.t
	const lw = 24
	l := list{cur: e.sec}
	left := l.view(t, lw, h, secCount, !e.right, func(i int) string {
		if i >= secGeneral {
			return e.secName(i)
		}
		return fit(e.secName(i), lw-6) + fmt.Sprintf("%3d", len(xconf.Get(e.draft, secPath[i]).Array()))
	})
	rw := w - lw - 1
	return columns(t, left, block(e.status(rw)+"\n\n"+e.content(rw, h-2), rw, h), h)
}

func (e *editor) status(w int) string {
	t := e.a.t
	switch {
	case !e.dirty():
		return t.dim.Render(" " + T("No unsaved changes."))
	case e.p.State != api.Running:
		return t.warn.Render(" " + T("Modified.") + " " + T("Ctrl+S saves."))
	}
	if r := xconf.Diff(e.p.Config, e.draft).Restart; len(r) > 0 {
		var names []string
		for _, s := range r {
			names = append(names, Reason(s))
		}
		return t.warn.Render(fit(" "+T("Modified; needs a restart:")+" "+strings.Join(names, ", "), w))
	}
	return t.good.Render(" " + T("Modified; can be applied without a restart. Ctrl+S applies."))
}

func (e *editor) content(w, h int) string {
	t := e.a.t
	switch e.sec {
	case secGeneral:
		var b strings.Builder
		for _, f := range generalFields(e.draft) {
			if f.kind == kHead {
				b.WriteString(" " + t.accent.Render(f.label) + "\n")
				continue
			}
			v := clean(strings.ReplaceAll(f.value(e.draft), "\n", ", "))
			if v == "" {
				v = t.dim.Render("-")
			}
			b.WriteString("   " + fit(f.label, labelW) + v + "\n")
		}
		return b.String()
	case secJSON:
		return indent(string(xconf.Pretty(e.draft)))
	}
	items := e.items()
	if len(items) == 0 {
		return " " + t.dim.Render(T("Empty. Press a to add an entry."))
	}
	return e.l[e.sec].view(t, w, h, len(items), e.right, func(i int) string {
		it := items[i]
		get := func(p string) string { return clean(xconf.Get(it, p).String()) }
		switch e.sec {
		case secIn:
			extra := xconf.Network(it)
			if s := security(it); s != "none" {
				extra += "+" + s
			}
			if xconf.Get(it, opt+"acceptProxyProtocol").Bool() {
				extra += "  " + t.accent.Render("[PROXY]")
			}
			return fit(get("tag"), 20) + " " + t.dim.Render(fit(get("protocol"), 12)) + " " + fit(get("listen")+":"+get("port"), 22) + " " + extra
		case secOut:
			addr := ""
			if xconf.IsProxy(get("protocol")) {
				addr = get("settings.address") + ":" + get("settings.port")
			}
			if chain, cyclic := xconf.Chain(e.draft, get("tag")); cyclic {
				addr = t.bad.Render(T("chain loop"))
			} else if len(chain) > 1 {
				addr += "  " + t.accent.Render(T("via")+" "+clean(strings.Join(chain[1:], " -> ")))
			}
			if i == 0 {
				addr = strings.TrimSpace(t.good.Render("["+T("default")+"]") + " " + addr)
			}
			return fit(get("tag"), 20) + " " + t.dim.Render(fit(get("protocol"), 12)) + " " + addr
		case secRules:
			target := clean(xconf.RuleTarget(it))
			return fmt.Sprintf("%2d ", i+1) + fit(get("ruleTag"), 12) + " " + t.accent.Render(fit("-> "+target, 18)) + " " + clean(xconf.RuleSummary(it))
		}
		return fit(get("tag"), 20) + " " + fit(get("strategy.type"), 12) + " " + clean(strings.Join(xconf.Strings(xconf.Get(it, "selector")), ", "))
	})
}
