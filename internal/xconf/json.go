// Package xconf contains pure functions that operate on xray JSON
// configurations: parsing, migration of legacy layouts, share links, key
// material, and the diff that decides what can be hot-applied.
//
// Configurations are handled as raw JSON and edited in place, so fields this
// program knows nothing about are always preserved.
package xconf

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strconv"
	"strings"

	"github.com/tidwall/gjson"
	"github.com/tidwall/pretty"
	"github.com/tidwall/sjson"
)

// Obj is a JSON object that keeps insertion order when marshalled.
type Obj []kv

type kv struct {
	k string
	v any
}

// Set appends a key unconditionally. It always copies, so a partially built
// object can safely be extended in several directions.
func (o Obj) Set(k string, v any) Obj { return append(o[:len(o):len(o)], kv{k, v}) }

// Opt appends a key unless the value is empty ("", 0, false, nil, empty list/object).
func (o Obj) Opt(k string, v any) Obj {
	if v == nil {
		return o
	}
	rv := reflect.ValueOf(v)
	switch rv.Kind() {
	case reflect.Slice, reflect.Map:
		if rv.Len() == 0 {
			return o
		}
	default:
		if rv.IsZero() {
			return o
		}
	}
	return o.Set(k, v)
}

func (o Obj) MarshalJSON() ([]byte, error) {
	var b bytes.Buffer
	b.WriteByte('{')
	for i, e := range o {
		if i > 0 {
			b.WriteByte(',')
		}
		k, _ := json.Marshal(e.k)
		b.Write(k)
		b.WriteByte(':')
		v, err := marshal(e.v)
		if err != nil {
			return nil, err
		}
		b.Write(v)
	}
	b.WriteByte('}')
	return b.Bytes(), nil
}

func marshal(v any) ([]byte, error) {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return bytes.TrimRight(b.Bytes(), "\n"), nil
}

// JSON marshals v without HTML escaping.
func JSON(v any) []byte {
	b, err := marshal(v)
	if err != nil {
		panic(err) // only reachable with unmarshalable Go values
	}
	return b
}

// Pretty formats JSON for display and storage, preserving key order.
func Pretty(b []byte) []byte {
	return pretty.PrettyOptions(b, &pretty.Options{Width: 80, Indent: "  "})
}

// StripComments removes //, # and /* */ comments and trailing commas, which
// xray accepts in config files but encoding/json does not.
func StripComments(in []byte) []byte {
	out := make([]byte, 0, len(in))
	inStr := false
	for i := 0; i < len(in); i++ {
		c := in[i]
		if inStr {
			out = append(out, c)
			if c == '\\' && i+1 < len(in) {
				i++
				out = append(out, in[i])
			} else if c == '"' {
				inStr = false
			}
			continue
		}
		switch {
		case c == '"':
			inStr = true
			out = append(out, c)
		case c == '#' || (c == '/' && i+1 < len(in) && in[i+1] == '/'):
			for i < len(in) && in[i] != '\n' {
				i++
			}
			out = append(out, '\n')
		case c == '/' && i+1 < len(in) && in[i+1] == '*':
			end := bytes.Index(in[i+2:], []byte("*/"))
			if end < 0 {
				return out
			}
			// Keep line numbers stable for syntax error reporting.
			for _, b := range in[i : i+2+end] {
				if b == '\n' {
					out = append(out, '\n')
				}
			}
			i += end + 3
		case c == '}' || c == ']':
			j := len(out) - 1
			for j >= 0 && (out[j] == ' ' || out[j] == '\t' || out[j] == '\n' || out[j] == '\r') {
				j--
			}
			if j >= 0 && out[j] == ',' {
				out[j] = ' '
			}
			out = append(out, c)
		default:
			out = append(out, c)
		}
	}
	return out
}

// ParseObject strips comments and verifies that data is a JSON object. Syntax
// errors are reported with their line number.
func ParseObject(data []byte) ([]byte, error) {
	data = StripComments(bytes.TrimPrefix(data, []byte("\xef\xbb\xbf")))
	var m map[string]json.RawMessage
	if err := json.Unmarshal(data, &m); err != nil {
		var se *json.SyntaxError
		if errors.As(err, &se) {
			off := min(int(se.Offset), len(data))
			return nil, fmt.Errorf("line %d: %w", 1+bytes.Count(data[:off], []byte("\n")), err)
		}
		return nil, err
	}
	if m == nil {
		return nil, errors.New("not a JSON object")
	}
	return bytes.TrimSpace(data), nil
}

// Get reads a gjson path.
func Get(doc []byte, path string) gjson.Result { return gjson.GetBytes(doc, path) }

// Set writes v at an sjson path. json.RawMessage and Obj are inserted verbatim.
func Set(doc []byte, path string, v any) []byte {
	out, err := sjson.SetRawBytes(doc, path, JSON(v))
	if err != nil {
		return doc
	}
	return out
}

// Del removes a path and any ancestor objects that become empty because of it.
func Del(doc []byte, path string) []byte {
	if !gjson.GetBytes(doc, path).Exists() {
		return doc
	}
	out, err := sjson.DeleteBytes(doc, path)
	if err != nil {
		return doc
	}
	for {
		i := strings.LastIndexByte(path, '.')
		if i < 0 {
			return out
		}
		path = path[:i]
		p := gjson.GetBytes(out, path)
		if !p.IsObject() || len(p.Map()) > 0 {
			return out
		}
		if next, err := sjson.DeleteBytes(out, path); err == nil {
			out = next
		} else {
			return out
		}
	}
}

// Equal compares two JSON values semantically (key order is ignored).
func Equal(a, b []byte) bool {
	if bytes.Equal(a, b) {
		return true
	}
	var x, y any
	if json.Unmarshal(orNull(a), &x) != nil || json.Unmarshal(orNull(b), &y) != nil {
		return false
	}
	return reflect.DeepEqual(x, y)
}

func orNull(b []byte) []byte {
	if len(b) == 0 {
		return []byte("null")
	}
	return b
}

// Items returns the raw elements of an array path.
func Items(doc []byte, path string) [][]byte {
	var out [][]byte
	for _, r := range gjson.GetBytes(doc, path).Array() {
		out = append(out, []byte(r.Raw))
	}
	return out
}

// SetItems replaces the array at path.
func SetItems(doc []byte, path string, items [][]byte) []byte {
	raw := append([]byte{'['}, bytes.Join(items, []byte(","))...)
	return Set(doc, path, json.RawMessage(append(raw, ']')))
}

// Tags lists the non-empty tags of an array path such as "outbounds".
func Tags(doc []byte, path string) []string {
	var out []string
	for _, r := range gjson.GetBytes(doc, path).Array() {
		if t := r.Get("tag").String(); t != "" {
			out = append(out, t)
		}
	}
	return out
}

// UniqueTag returns base, or base-2, base-3... if already taken.
func UniqueTag(base string, taken []string) string {
	used := map[string]bool{}
	for _, t := range taken {
		used[t] = true
	}
	if base != "" && !used[base] {
		return base
	}
	for i := 2; ; i++ {
		if t := base + "-" + strconv.Itoa(i); !used[t] {
			return t
		}
	}
}

// Strings reads a value that xray accepts either as an array of strings or as
// one comma separated string.
func Strings(r gjson.Result) []string {
	var out []string
	add := func(s string) {
		if s = strings.TrimSpace(s); s != "" {
			out = append(out, s)
		}
	}
	if r.IsArray() {
		for _, e := range r.Array() {
			add(e.String())
		}
		return out
	}
	for _, s := range strings.Split(r.String(), ",") {
		add(s)
	}
	return out
}

func first(rs ...gjson.Result) gjson.Result {
	for _, r := range rs {
		if r.Exists() && r.String() != "" {
			return r
		}
	}
	return gjson.Result{}
}

// Raw marks b as already encoded JSON.
func Raw(b []byte) json.RawMessage { return json.RawMessage(b) }

// RawList marks each element as already encoded JSON.
func RawList(items [][]byte) []json.RawMessage {
	out := make([]json.RawMessage, len(items))
	for i, b := range items {
		out[i] = b
	}
	return out
}
