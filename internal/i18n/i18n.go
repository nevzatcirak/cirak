// Package i18n is the console's one catalogue of texts (LANG-1, D205, D206): keys with typed values, plural forms, English and Turkish as embedded files, and the choice of the
// language of a request. The list of languages is closed; anything else is English. A text is plain text: escaping stays the template's, and no value of this package is ever
// html/template.HTML. The words of logs, the audit trail and MCP answers are not here: they stay English.
package i18n

import (
	"embed"
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"sync"
)

// Lang is a language of the console. The zero value is English.
type Lang string

const (
	EN Lang = "en"
	TR Lang = "tr"
)

// Languages is the closed list, English first.
var Languages = []Lang{EN, TR}

// Parse is the language named by a tag ("tr", "TR", "tr-TR"), English for anything not on the list (an empty, unknown or hostile value included).
func Parse(tag string) Lang {
	tag = strings.ToLower(strings.TrimSpace(tag))
	if len(tag) > 35 {
		return EN
	}
	if i := strings.IndexAny(tag, "-_"); i >= 0 {
		tag = tag[:i]
	}
	for _, l := range Languages {
		if string(l) == tag {
			return l
		}
	}
	return EN
}

// Known says the tag is exactly a language of the list (no region, no case change): the form a cookie or a setting holds.
func Known(tag string) bool {
	for _, l := range Languages {
		if string(l) == tag {
			return true
		}
	}
	return false
}

// Choose is the language of a request: the person's setting when it is on the list, else the cookie's value when it is, else the first language of Accept-Language that is on the list
// (by its q value, then its place), else English.
func Choose(setting, cookie, acceptLanguage string) Lang {
	if Known(setting) {
		return Lang(setting)
	}
	if Known(cookie) {
		return Lang(cookie)
	}
	return FromAccept(acceptLanguage)
}

const maxAcceptBytes = 512

// FromAccept reads an Accept-Language value: the listed languages with the highest q (a q of 0 is "not acceptable"), ties by their order. Nothing usable gives English.
func FromAccept(h string) Lang {
	if h == "" || len(h) > maxAcceptBytes {
		return EN
	}
	best, bestQ := EN, 0.0
	for _, part := range strings.Split(h, ",") {
		tag, q := strings.TrimSpace(part), 1.0
		if i := strings.Index(tag, ";"); i >= 0 {
			params := tag[i+1:]
			tag = strings.TrimSpace(tag[:i])
			// RFC 9110: a tag without a q parameter has q=1, whatever other parameters it carries (`tr;level=1`); a q that is not a number from 0 to 1 is no preference at all.
			for _, p := range strings.Split(params, ";") {
				p = strings.TrimSpace(p)
				if v, ok := strings.CutPrefix(p, "q="); ok {
					q = 0
					if f, err := strconv.ParseFloat(v, 64); err == nil && f >= 0 && f <= 1 {
						q = f
					}
				}
			}
		}
		if q <= 0 || tag == "*" {
			continue
		}
		if i := strings.IndexAny(tag, "-_"); i >= 0 {
			tag = tag[:i]
		}
		l := Lang(strings.ToLower(tag))
		if !Known(string(l)) {
			continue
		}
		if q > bestQ {
			best, bestQ = l, q
		}
	}
	return best
}

//go:embed locales/*.json
var files embed.FS

// entry is one text: a plain string, or the plural forms of a count ("one" and "other").
type entry struct {
	one, other string
	plural     bool
}

func (e *entry) UnmarshalJSON(b []byte) error {
	var s string
	if json.Unmarshal(b, &s) == nil {
		e.other, e.plural = s, false
		return nil
	}
	var m map[string]string
	if err := json.Unmarshal(b, &m); err != nil {
		return err
	}
	if len(m) != 2 || m["one"] == "" || m["other"] == "" {
		return fmt.Errorf("a plural text has exactly the forms one and other")
	}
	e.one, e.other, e.plural = m["one"], m["other"], true
	return nil
}

var (
	once sync.Once
	cat  map[Lang]map[string]entry
	err  error
)

func load() {
	cat = map[Lang]map[string]entry{}
	for _, l := range Languages {
		b, rerr := files.ReadFile("locales/" + string(l) + ".json")
		if rerr != nil {
			err = rerr
			return
		}
		m := map[string]entry{}
		if jerr := json.Unmarshal(b, &m); jerr != nil {
			err = fmt.Errorf("locales/%s.json: %w", l, jerr)
			return
		}
		cat[l] = m
	}
}

func table(l Lang) map[string]entry {
	once.Do(load)
	if err != nil {
		panic("i18n: " + err.Error()) // the files are embedded and tested: this is a build fault, never a request's
	}
	if t, ok := cat[l]; ok {
		return t
	}
	return cat[EN]
}

// T is the text of key in l, with {0}, {1}... replaced by args (each by fmt's %v). A key that is not in the catalogue returns the key itself (a visible fault, never a blank), and a key
// that is missing in l falls back to English.
func (l Lang) T(key string, args ...any) string {
	e, ok := table(l)[key]
	if !ok {
		if e, ok = table(EN)[key]; !ok {
			return key
		}
	}
	return fill(e.other, args)
}

// N is the plural text of key for the count n: the form "one" when n is 1, "other" otherwise; {n} is the count and {0}... the rest of args. A text with no plural forms reads as T.
func (l Lang) N(key string, n int, args ...any) string {
	e, ok := table(l)[key]
	if !ok {
		if e, ok = table(EN)[key]; !ok {
			return key
		}
	}
	s := e.other
	if e.plural && n == 1 {
		s = e.one
	}
	return fill(strings.ReplaceAll(s, "{n}", strconv.Itoa(n)), args)
}

func fill(s string, args []any) string {
	if len(args) == 0 || !strings.Contains(s, "{") {
		return s
	}
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] == '{' {
			if j := strings.IndexByte(s[i:], '}'); j > 1 {
				if n, err := strconv.Atoi(s[i+1 : i+j]); err == nil && n >= 0 && n < len(args) {
					fmt.Fprint(&b, args[n])
					i += j
					continue
				}
			}
		}
		b.WriteByte(s[i])
	}
	return b.String()
}

// Keys are the keys of the catalogue of l, sorted (for the tests).
func Keys(l Lang) []string {
	var out []string
	for k := range table(l) {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// Raw is the unfilled text of key in l, its plural forms in the order one, other (for the tests).
func Raw(l Lang, key string) (forms []string, ok bool) {
	e, ok := table(l)[key]
	if !ok {
		return nil, false
	}
	if e.plural {
		return []string{e.one, e.other}, true
	}
	return []string{e.other}, true
}
