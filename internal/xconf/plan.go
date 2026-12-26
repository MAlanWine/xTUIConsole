package xconf

import (
	"encoding/json"
	"sort"

	"github.com/tidwall/gjson"
)

// Plan describes how to move a running xray from one config to another.
//
// xray's gRPC API can add and remove inbounds and outbounds and can replace
// all routing rules and balancers. Everything else is read once at startup, so
// any other difference is listed in Restart.
type Plan struct {
	RemoveInbounds  []string
	AddInbounds     [][]byte
	RemoveOutbounds []string // outbounds that no longer exist
	ReplaceOutbound [][]byte // outbounds whose definition changed; same tag
	AddOutbounds    [][]byte
	Routing         json.RawMessage // whole routing object, nil if unchanged
	Restart         []string        // top level keys (or key.sub) that force a restart
}

// NeedsRestart reports whether the change cannot be hot-applied.
func (p *Plan) NeedsRestart() bool { return len(p.Restart) > 0 }

// Empty reports whether there is nothing to do.
func (p *Plan) Empty() bool {
	return len(p.Restart) == 0 && p.Routing == nil && len(p.RemoveInbounds) == 0 && len(p.AddInbounds) == 0 &&
		len(p.RemoveOutbounds) == 0 && len(p.ReplaceOutbound) == 0 && len(p.AddOutbounds) == 0
}

// Diff computes the plan from old to new. Both must be normalized.
func Diff(old, new []byte) *Plan {
	p := &Plan{}
	reasons := map[string]bool{}

	a, b := topLevel(old), topLevel(new)
	for k := range union(a, b) {
		switch k {
		case "inbounds", "outbounds", "routing":
		default:
			if !Equal(a[k], b[k]) {
				reasons[k] = true
			}
		}
	}

	ra, rb := topLevel(a["routing"]), topLevel(b["routing"])
	for k := range union(ra, rb) {
		if Equal(ra[k], rb[k]) || (emptyList(ra[k]) && emptyList(rb[k])) {
			continue
		}
		if k == "rules" || k == "balancers" {
			p.Routing = b["routing"]
			if p.Routing == nil {
				p.Routing = json.RawMessage(`{"rules":[]}`)
			}
		} else {
			// The API only swaps rules and balancers inside the router.
			reasons["routing."+k] = true
		}
	}

	// The first outbound is xray's default route. Replacing it in place works,
	// but the API offers no way to promote another handler to default.
	oa, ob := Get(old, "outbounds").Array(), Get(new, "outbounds").Array()
	if len(oa) > 0 && (len(ob) == 0 || oa[0].Get("tag").String() != ob[0].Get("tag").String()) {
		reasons["outbounds.default"] = true
	}

	gone, changed, added := diffTagged(oa, ob)
	p.RemoveOutbounds, p.ReplaceOutbound, p.AddOutbounds = gone, changed, added

	ia, ib := Get(old, "inbounds").Array(), Get(new, "inbounds").Array()
	gone, changed, added = diffTagged(ia, ib)
	p.RemoveInbounds = gone
	for _, c := range changed {
		p.RemoveInbounds = append(p.RemoveInbounds, Get(c, "tag").String())
	}
	p.AddInbounds = append(changed, added...)
	touched := map[string]bool{}
	for _, t := range p.RemoveInbounds {
		touched[t] = true
	}
	for _, i := range append(ia, ib...) {
		// A tun device cannot be reliably torn down and recreated in-process.
		if i.Get("protocol").String() == "tun" && (touched[i.Get("tag").String()] || containsRaw(p.AddInbounds, i.Raw)) {
			reasons["inbounds.tun"] = true
		}
	}

	for r := range reasons {
		p.Restart = append(p.Restart, r)
	}
	sort.Strings(p.Restart)
	return p
}

func diffTagged(a, b []gjson.Result) (gone []string, changed, added [][]byte) {
	old := map[string]string{}
	for _, r := range a {
		old[r.Get("tag").String()] = r.Raw
	}
	seen := map[string]bool{}
	for _, r := range b {
		t := r.Get("tag").String()
		seen[t] = true
		if o, ok := old[t]; !ok {
			added = append(added, []byte(r.Raw))
		} else if !Equal([]byte(o), []byte(r.Raw)) {
			changed = append(changed, []byte(r.Raw))
		}
	}
	for _, r := range a {
		if t := r.Get("tag").String(); !seen[t] {
			gone = append(gone, t)
		}
	}
	return
}

func topLevel(b []byte) map[string]json.RawMessage {
	m := map[string]json.RawMessage{}
	_ = json.Unmarshal(orNull(b), &m)
	return m
}

func union(a, b map[string]json.RawMessage) map[string]bool {
	u := map[string]bool{}
	for k := range a {
		u[k] = true
	}
	for k := range b {
		u[k] = true
	}
	return u
}

func emptyList(b []byte) bool {
	r := gjson.ParseBytes(b)
	return !r.Exists() || r.Type == gjson.Null || (r.IsArray() && len(r.Array()) == 0)
}

func containsRaw(list [][]byte, raw string) bool {
	for _, b := range list {
		if string(b) == raw {
			return true
		}
	}
	return false
}

// APITag is the tag used for the injected API section.
const APITag = "xtui-api"

// Runtime derives the config handed to xray: the user's config plus an API
// listener with the services needed for hot updates, and a router (which must
// exist from the start for rules to be added later).
func Runtime(cfg []byte, listen string) (runtime []byte, apiAddr string) {
	if Get(cfg, "api.tag").String() == "" {
		cfg = Set(cfg, "api.tag", APITag)
	}
	if l := Get(cfg, "api.listen").String(); l != "" {
		listen = l
	} else {
		cfg = Set(cfg, "api.listen", listen)
	}
	services := Strings(Get(cfg, "api.services"))
	for _, want := range []string{"HandlerService", "RoutingService"} {
		found := false
		for _, s := range services {
			found = found || equalFold(s, want)
		}
		if !found {
			services = append(services, want)
		}
	}
	cfg = Set(cfg, "api.services", services)
	if !Get(cfg, "routing.rules").Exists() {
		cfg = Set(cfg, "routing.rules", []string{})
	}
	return cfg, listen
}
