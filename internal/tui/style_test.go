package tui

import (
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
)

func TestOverlayKeepsWidth(t *testing.T) {
	base := strings.Repeat("中文字符", 5) // 40 cells
	for x := range 20 {
		for _, top := range []string{"|", "||", "|中|"} {
			got := overlay(base, top, x, 0)
			if w := ansi.StringWidth(got); w != 40 {
				t.Errorf("x=%d top=%q: width %d: %q", x, top, w, ansi.Strip(got))
			}
			if i := strings.Index(ansi.Strip(got), top); ansi.StringWidth(ansi.Strip(got)[:i]) != x {
				t.Errorf("x=%d top=%q misplaced: %q", x, top, ansi.Strip(got))
			}
		}
	}
}

func TestFit(t *testing.T) {
	for _, s := range []string{"", "abc", "中文字符很长很长", "\x1b[31m红色\x1b[0m"} {
		for w := 1; w < 20; w++ {
			if got := ansi.StringWidth(fit(s, w)); got != w {
				t.Errorf("fit(%q, %d) is %d wide", s, w, got)
			}
		}
	}
}
