package xconf

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	"github.com/tidwall/gjson"
)

// Normalize rewrites a full config into the layout this program edits and
// current xray versions accept:
//
//   - every inbound and outbound gets a tag, since the gRPC API can only
//     address handlers by tag;
//   - the removed nested "vnext"/"servers" outbound settings become flat;
//   - the removed outbound "proxySettings" becomes sockopt.dialerProxy;
//   - per-transport acceptProxyProtocol switches are merged into sockopt.
//
// The returned notes describe what was changed.
func Normalize(cfg []byte) ([]byte, []string) {
	var notes []string
	for _, side := range []string{"inbounds", "outbounds"} {
		items := Items(cfg, side)
		if items == nil {
			continue
		}
		dirty := false
		tags := Tags(cfg, side)
		for i, it := range items {
			orig := it
			if side == "inbounds" {
				it = NormalizeInbound(it)
			} else {
				it = NormalizeOutbound(it)
			}
			if string(orig) != string(it) {
				notes = append(notes, fmt.Sprintf("%s[%d]: migrated legacy fields", side, i))
				dirty = true
			}
			if Get(it, "tag").String() == "" {
				base := Get(it, "protocol").String()
				if base == "" {
					base = strings.TrimSuffix(side, "s")
				}
				t := UniqueTag(base, tags)
				tags = append(tags, t)
				it = Set(it, "tag", t)
				notes = append(notes, fmt.Sprintf("%s[%d]: assigned tag %q", side, i, t))
				dirty = true
			}
			items[i] = it
		}
		if dirty {
			cfg = SetItems(cfg, side, items)
		}
	}
	return cfg, notes
}

// NormalizeInbound merges transport level acceptProxyProtocol into sockopt.
func NormalizeInbound(in []byte) []byte {
	for _, t := range []string{"rawSettings", "tcpSettings", "wsSettings", "httpupgradeSettings"} {
		p := "streamSettings." + t + ".acceptProxyProtocol"
		r := Get(in, p)
		if !r.Exists() {
			continue
		}
		if r.Bool() {
			in = Set(in, "streamSettings.sockopt.acceptProxyProtocol", true)
		}
		in = Del(in, p)
	}
	return in
}

// NormalizeOutbound flattens legacy server settings and migrates proxySettings.
func NormalizeOutbound(out []byte) []byte {
	if p := Get(out, "proxySettings"); p.Exists() {
		if t := p.Get("tag").String(); t != "" && !Get(out, "streamSettings.sockopt.dialerProxy").Exists() {
			out = Set(out, "streamSettings.sockopt.dialerProxy", t)
		}
		out = Del(out, "proxySettings")
	}
	for _, key := range []string{"vnext", "servers"} {
		list := Get(out, "settings."+key)
		if !list.IsArray() {
			continue
		}
		arr := list.Array()
		// Several servers or users cannot be expressed in the flat layout.
		if len(arr) != 1 || len(arr[0].Get("users").Array()) > 1 {
			continue
		}
		flat := Obj{}
		seen := map[string]bool{}
		add := func(k, v gjson.Result) bool {
			if k.String() != "users" && !seen[k.String()] {
				seen[k.String()] = true
				flat = flat.Set(k.String(), json.RawMessage(v.Raw))
			}
			return true
		}
		arr[0].ForEach(add)
		if u := arr[0].Get("users.0"); u.Exists() {
			u.ForEach(add)
		}
		Get(out, "settings").ForEach(func(k, v gjson.Result) bool {
			if k.String() == key {
				return true
			}
			return add(k, v)
		})
		out = Set(out, "settings", flat)
	}
	return out
}

// Issue is a problem found by Validate.
type Issue struct {
	Fatal bool   `json:"fatal"`
	Msg   string `json:"msg"`
}

// Validate checks cross references that xray itself does not report clearly:
// duplicate tags, and dialerProxy chains that are cyclic or point nowhere.
func Validate(cfg []byte) []Issue {
	var issues []Issue
	bad := func(fatal bool, f string, a ...any) {
		issues = append(issues, Issue{fatal, fmt.Sprintf(f, a...)})
	}
	for _, side := range []string{"inbounds", "outbounds"} {
		seen := map[string]bool{}
		for _, t := range Tags(cfg, side) {
			if seen[t] {
				bad(true, "duplicate tag %q in %s", t, side)
			}
			seen[t] = true
		}
	}

	known := map[string]bool{}
	for _, t := range Tags(cfg, "outbounds") {
		known[t] = true
	}
	next := chainMap(cfg)
	for _, t := range Tags(cfg, "outbounds") {
		n := next[t]
		if n == "" {
			continue
		}
		if !known[n] {
			bad(true, "outbound %q chains through unknown outbound %q", t, n)
		} else if _, cyclic := Chain(cfg, t); cyclic {
			bad(true, "outbound %q is part of a proxy chain loop", t)
		}
	}

	// Tags that become outbounds at runtime.
	if t := Get(cfg, "api.tag").String(); t != "" {
		known[t] = true
	}
	for _, in := range Items(cfg, "inbounds") {
		for _, k := range []string{"clients", "users"} {
			for _, u := range Get(in, "settings."+k).Array() {
				if t := u.Get("reverse.tag").String(); t != "" {
					known[t] = true
				}
			}
		}
	}
	balancers := map[string]bool{}
	for _, b := range Get(cfg, "routing.balancers").Array() {
		balancers[b.Get("tag").String()] = true
	}
	for i, r := range Get(cfg, "routing.rules").Array() {
		o, b := r.Get("outboundTag").String(), r.Get("balancerTag").String()
		switch {
		case b != "" && !balancers[b]:
			bad(true, "routing rule %d uses unknown balancer %q", i+1, b)
		case b == "" && o == "":
			bad(true, "routing rule %d has no target", i+1)
		case b == "" && !known[o]:
			bad(false, "routing rule %d uses unknown outbound %q", i+1, o)
		}
	}
	return issues
}

func chainMap(cfg []byte) map[string]string {
	next := map[string]string{}
	for _, o := range Get(cfg, "outbounds").Array() {
		next[o.Get("tag").String()] = o.Get("streamSettings.sockopt.dialerProxy").String()
	}
	return next
}

// Chain returns the proxy chain starting at tag, in dialing order: traffic of
// the first element is carried by the second, and so on. cyclic reports a loop.
func Chain(cfg []byte, tag string) (chain []string, cyclic bool) {
	next := chainMap(cfg)
	seen := map[string]bool{}
	for tag != "" {
		if seen[tag] {
			return append(chain, tag), true
		}
		seen[tag] = true
		chain = append(chain, tag)
		tag = next[tag]
	}
	return chain, false
}

// FirstPort returns the first port of an inbound "port" value, which may be a
// number, "443" or a list such as "443,1000-2000".
func FirstPort(r gjson.Result) int {
	s := r.String()
	if i := strings.IndexAny(s, ",-"); i > 0 {
		s = s[:i]
	}
	n, _ := strconv.Atoi(strings.TrimSpace(s))
	return n
}
