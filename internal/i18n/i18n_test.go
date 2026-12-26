package i18n

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

var verb = regexp.MustCompile(`%[a-z]`)

// TestTranslationsComplete finds every T("literal") in the program and checks
// that a translation with the same placeholders exists.
func TestTranslationsComplete(t *testing.T) {
	used := map[string]bool{}
	err := filepath.WalkDir("..", func(path string, d fs.DirEntry, err error) error {
		if err != nil || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return err
		}
		f, err := parser.ParseFile(token.NewFileSet(), path, nil, 0)
		if err != nil {
			return err
		}
		ast.Inspect(f, func(n ast.Node) bool {
			c, ok := n.(*ast.CallExpr)
			if !ok || len(c.Args) == 0 {
				return true
			}
			if id, ok := c.Fun.(*ast.Ident); !ok || id.Name != "T" {
				return true
			}
			if lit, ok := c.Args[0].(*ast.BasicLit); ok {
				s, _ := strconv.Unquote(lit.Value)
				used[s] = true
			}
			return true
		})
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(used) < 100 {
		t.Fatalf("only %d strings found; is the scan broken?", len(used))
	}
	for s := range used {
		if _, ok := zh[s]; !ok {
			t.Errorf("no translation: %s", strconv.Quote(s))
		}
	}
	for s, z := range zh {
		if a, b := verb.FindAllString(s, -1), verb.FindAllString(z, -1); strings.Join(a, "") != strings.Join(b, "") {
			t.Errorf("placeholders differ: %q %q", s, z)
		}
	}
}

func TestMessage(t *testing.T) {
	defer Set("en")
	Set("zh")
	for in, want := range map[string]string{
		`outbound "a" chains through unknown outbound "b"`:         `出站 "a" 的下一跳 "b" 不存在`,
		"the inbound has no users":                                 "该入站没有用户",
		"something else":                                           "something else",
		`bad; reverting to the previous config also failed: worse`: "bad；恢复之前的配置也失败了：worse",
	} {
		if got := Message(in); got != want {
			t.Errorf("%q: %q", in, got)
		}
	}
	for s, z := range zhMessages {
		if strings.Count(s, "%s") != strings.Count(z, "%s") {
			t.Errorf("placeholders differ: %q", s)
		}
	}
}
