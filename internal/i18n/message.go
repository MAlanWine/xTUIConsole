package i18n

import (
	"regexp"
	"slices"
	"strings"
	"sync"
)

type pattern struct {
	re  *regexp.Regexp
	out string
}

// patterns turns the templates of zhMessages into regular expressions, most
// specific first.
var patterns = sync.OnceValue(func() []pattern {
	keys := make([]string, 0, len(zhMessages))
	for k := range zhMessages {
		if strings.Contains(k, "%s") {
			keys = append(keys, k)
		}
	}
	slices.SortFunc(keys, func(a, b string) int { return len(b) - len(a) })
	var out []pattern
	for _, k := range keys {
		re := strings.ReplaceAll(regexp.QuoteMeta(k), "%s", "(.+)")
		out = append(out, pattern{regexp.MustCompile("(?s)^" + re + "$"), zhMessages[k]})
	}
	return out
})

// Message translates a message that already contains its values, as sent by
// the service. Text it does not know, such as xray's own output, is returned
// unchanged.
func Message(s string) string {
	if !chinese.Load() {
		return s
	}
	if t, ok := zhMessages[s]; ok {
		return t
	}
	if t, ok := zh[s]; ok {
		return t
	}
	for _, p := range patterns() {
		m := p.re.FindStringSubmatch(s)
		if m == nil {
			continue
		}
		out := p.out
		for _, v := range m[1:] {
			out = strings.Replace(out, "%s", v, 1)
		}
		return out
	}
	return s
}
