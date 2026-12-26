package xconf

import (
	"fmt"
	"strings"
)

// RuleSummary describes what a routing rule matches in one line.
func RuleSummary(rule []byte) string {
	var parts []string
	for _, k := range []string{"inboundTag", "domain", "domains", "ip", "port", "network", "protocol", "source", "sourceIP", "sourcePort", "user", "process", "localIP", "localPort", "attrs"} {
		r := Get(rule, k)
		if !r.Exists() {
			continue
		}
		v := r.String()
		if r.IsArray() {
			l := Strings(r)
			if len(l) == 0 {
				continue
			}
			v = l[0]
			if len(l) > 1 {
				v += "," + l[1]
			}
			if len(l) > 2 {
				v += fmt.Sprintf(" +%d", len(l)-2)
			}
		}
		if v != "" {
			parts = append(parts, k+"="+v)
		}
	}
	if len(parts) == 0 {
		return "*"
	}
	return strings.Join(parts, "  ")
}

// RuleTarget names the outbound or balancer of a rule.
func RuleTarget(rule []byte) string {
	if b := Get(rule, "balancerTag").String(); b != "" {
		return "[" + b + "]"
	}
	return Get(rule, "outboundTag").String()
}
