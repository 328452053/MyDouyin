package app

import (
	"slices"
	"sync/atomic"
	"unicode"

	"github.com/egoist/mygo/ui"
)

// What the window shows goes through tl on its way to the screen, and a
// select's options through trSelect, so the window can speak another
// language than the code (#228): settings, choices and the values compared
// keep their Chinese.

// uiEnglish is whether the window shows English.
var uiEnglish atomic.Bool

// tl is s as the window shows it: s itself in Chinese, its line of enText
// in English.
func tl(s string) string {
	if !uiEnglish.Load() {
		return s
	}
	if en, ok := enText[s]; ok {
		return en
	}
	return s
}

// trSelect is ui.Select showing its options through tl. *selected and
// options stay the code's own, so what it compares and saves is the same
// in either language.
func trSelect(c *ui.Context, selected *string, options []string) ui.Element {
	if !uiEnglish.Load() {
		return ui.Select(c, selected, options)
	}
	shown := make([]string, len(options))
	for i, o := range options {
		shown[i] = tl(o)
	}
	pick := tl(*selected)
	e := ui.Select(c, &pick, shown)
	if i := slices.Index(shown, pick); i >= 0 {
		*selected = options[i]
	}
	return e
}

func hasHan(s string) bool {
	for _, r := range s {
		if r >= 0x2E80 && unicode.Is(unicode.Han, r) {
			return true
		}
	}
	return false
}
