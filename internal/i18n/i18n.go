// Package i18n translates user-visible text. The English text is the key, so
// a missing translation degrades to English.
package i18n

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sync/atomic"
)

// Languages lists the supported language codes.
var Languages = []string{"en", "zh"}

var chinese atomic.Bool

// Set selects a language; unknown codes select English.
func Set(lang string) { chinese.Store(lang == "zh") }

// Lang returns the active language code.
func Lang() string {
	if chinese.Load() {
		return "zh"
	}
	return "en"
}

// T translates s and formats it with args, if any.
func T(s string, args ...any) string {
	if chinese.Load() {
		if t, ok := zh[s]; ok {
			s = t
		}
	}
	if len(args) == 0 {
		return s
	}
	return fmt.Sprintf(s, args...)
}

type prefs struct {
	Language string `json:"language"`
}

// Load reads the language remembered for this user, "" if none.
func Load(dir string) string {
	var p prefs
	b, err := os.ReadFile(filepath.Join(dir, "client.json"))
	if err != nil || json.Unmarshal(b, &p) != nil {
		return ""
	}
	return p.Language
}

// Save remembers the language for this user.
func Save(dir, lang string) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	b, _ := json.Marshal(prefs{lang})
	return os.WriteFile(filepath.Join(dir, "client.json"), b, 0o600)
}
