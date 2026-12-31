package i18n

import (
	"unicode"
	"unicode/utf8"
)

// Sentence is T for a text that begins a sentence: its first letter is a capital in the language's own case (FIX-2731 P3-3). A word that can stand inside a sentence ("bir saat") is
// kept lower-case in the catalogue, and the sentence that begins with it carries the capital.
func (l Lang) Sentence(key string, args ...any) string { return l.capital(l.T(key, args...)) }

// Capital is the same for a text already made of the catalogue's words (FIX-2847: "its work" stands alone on one page and inside a sentence on another).
func (l Lang) Capital(s string) string { return l.capital(s) }

func (l Lang) capital(s string) string {
	r, n := utf8.DecodeRuneInString(s)
	if n == 0 {
		return s
	}
	if l == TR {
		r = unicode.TurkishCase.ToUpper(r)
	} else {
		r = unicode.ToUpper(r)
	}
	return string(r) + s[n:]
}
