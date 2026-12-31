package i18n

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"
)

var placeholder = regexp.MustCompile(`\{(n|[0-9]+)\}`)

func shape(l Lang, k string) (forms int, holders []string) {
	f, _ := Raw(l, k)
	for _, s := range f {
		for _, m := range placeholder.FindAllString(s, -1) {
			holders = append(holders, m)
		}
	}
	sort.Strings(holders)
	return len(f), uniq(holders)
}

func uniq(s []string) []string {
	var out []string
	for i, x := range s {
		if i == 0 || x != s[i-1] {
			out = append(out, x)
		}
	}
	return out
}

func TestEveryKeyHasEveryLanguageWithTheSameShape(t *testing.T) {
	base := Keys(EN)
	if len(base) == 0 {
		t.Fatal("the English catalogue is empty")
	}
	for _, l := range Languages {
		got := Keys(l)
		if strings.Join(got, "\n") != strings.Join(base, "\n") {
			t.Errorf("%s has not the keys of English: %v vs %v", l, got, base)
		}
	}
	for _, k := range base {
		fe, he := shape(EN, k)
		for _, l := range Languages {
			f, h := shape(l, k)
			if f != fe {
				t.Errorf("%s %s: %d forms, English has %d", l, k, f, fe)
			}
			if strings.Join(h, ",") != strings.Join(he, ",") {
				t.Errorf("%s %s: placeholders %v, English has %v (the same values in each language)", l, k, h, he)
			}
			forms, _ := Raw(l, k)
			for _, s := range forms {
				if strings.TrimSpace(s) == "" {
					t.Errorf("%s %s: empty text", l, k)
				}
			}
		}
	}
}

var markup = regexp.MustCompile(`[<>]|&[#a-zA-Z0-9]+;`)

func TestNoTextHoldsHTML(t *testing.T) {
	for _, l := range Languages {
		for _, k := range Keys(l) {
			forms, _ := Raw(l, k)
			for _, s := range forms {
				if markup.MatchString(s) {
					t.Errorf("%s %s holds markup: %q (escaping is the template's)", l, k, s)
				}
			}
		}
	}
}

// sources are the files of the repository that may use a key: Go (not tests) and the console's scripts.
func sources(t *testing.T) string {
	t.Helper()
	root := filepath.Join("..", "..")
	var b strings.Builder
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if n := d.Name(); n == ".git" || n == "node_modules" || n == "docs" || n == "i18n" {
				return filepath.SkipDir
			}
			return nil
		}
		if (strings.HasSuffix(p, ".go") && !strings.HasSuffix(p, "_test.go")) || strings.HasSuffix(p, ".js") {
			data, rerr := os.ReadFile(p)
			if rerr != nil {
				return rerr
			}
			b.Write(data)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return b.String()
}

func TestNoKeyIsWithoutAUse(t *testing.T) {
	src := sources(t)
	for _, k := range Keys(EN) {
		if strings.Contains(src, `"`+k+`"`) || strings.Contains(src, `'`+k+`'`) {
			continue
		}
		// a key of a numbered family ("home.heading.3") is built from its quoted prefix ("home.heading.")
		if i := strings.LastIndex(k, "."); i > 0 && strings.Contains(src, `"`+k[:i+1]+`"`) {
			continue
		}
		t.Errorf("the key %q is used nowhere", k)
	}
}

func TestParseIsAClosedList(t *testing.T) {
	for in, want := range map[string]Lang{"": EN, "en": EN, "EN": EN, "tr": TR, "TR": TR, "tr-TR": TR, "tr_TR": TR, " tr ": TR, "de": EN, "tr\x00": EN, "tra": EN, "<script>": EN, strings.Repeat("tr", 40): EN} {
		if got := Parse(in); got != want {
			t.Errorf("Parse(%q) = %q, want %q", in, got, want)
		}
	}
	if Known("tr-TR") || Known("TR") || !Known("tr") || !Known("en") || Known("") {
		t.Error("Known is the exact tag of the list only")
	}
}

func TestTheChoiceIsSettingThenCookieThenHeaderThenEnglish(t *testing.T) {
	for _, c := range []struct {
		name                string
		setting, cookie, al string
		want                Lang
	}{
		{"nothing", "", "", "", EN},
		{"header", "", "", "tr-TR,tr;q=0.9,en;q=0.8", TR},
		{"cookie beats header", "", "en", "tr", EN},
		{"cookie turkish over english header", "", "tr", "en-US,en;q=0.9", TR},
		{"setting beats cookie", "en", "tr", "tr", EN},
		{"setting turkish beats all", "tr", "en", "en", TR},
		{"unknown setting falls to cookie", "xx", "tr", "", TR},
		{"unknown cookie falls to header", "", "xx", "tr", TR},
		{"region tag is not a cookie value", "", "tr-TR", "", EN},
		{"unknown header is english", "", "", "de,fr;q=0.8", EN},
		{"q decides", "", "", "en;q=0.5,tr;q=0.9", TR},
		{"q decides the other way", "", "", "tr;q=0.4,en;q=0.9", EN},
		{"q=0 is not acceptable", "", "", "tr;q=0,de", EN},
		{"a parameter without q is q=1 (RFC 9110)", "", "", "tr;level=1", TR},
		{"a parameter without q beats a lower q", "", "", "en;q=0.5,tr;level=1", TR},
		{"a parameter then q=0 is not acceptable", "", "", "tr;level=1;q=0,de", EN},
		{"star is nothing", "", "", "*", EN},
		{"bad q is not acceptable", "", "", "tr;q=abc,de", EN},
		{"q above 1", "", "", "tr;q=5", EN},
		{"an oversize header is english", "", "", strings.Repeat("de,", 300) + "tr", EN},
		{"first of equal q wins", "", "", "tr,en", TR},
		{"first of equal q wins (en)", "", "", "en,tr", EN},
	} {
		if got := Choose(c.setting, c.cookie, c.al); got != c.want {
			t.Errorf("%s: Choose(%q, %q, %q) = %q, want %q", c.name, c.setting, c.cookie, c.al, got, c.want)
		}
	}
}

func TestTextsFillPluralAndFallBack(t *testing.T) {
	if got := EN.T("frame.account", "ada"); got != "Your account, ada" {
		t.Errorf("T = %q", got)
	}
	if got := TR.T("frame.account", "ada"); got != "Hesabınız, ada" {
		t.Errorf("T tr = %q", got)
	}
	if got := EN.N("home.status.agents", 1); got != "Server fine, 1 agent ready" {
		t.Errorf("one: %q", got)
	}
	if got := EN.N("home.status.agents", 5); got != "Server fine, 5 agents ready" {
		t.Errorf("other: %q", got)
	}
	if got := TR.N("home.status.agents", 5); got != "Sunucu sorunsuz, 5 ajan hazır" {
		t.Errorf("tr: %q", got)
	}
	if got := Lang("de").T("menu.home"); got != "Home" {
		t.Errorf("an unknown language reads English: %q", got)
	}
	if got := EN.T("no.such.key"); got != "no.such.key" {
		t.Errorf("a missing key is shown as itself: %q", got)
	}
	// a value that holds a placeholder is not filled twice, and a missing argument stays as written
	if got := EN.T("frame.account", "{1}"); got != "Your account, {1}" {
		t.Errorf("a value is data: %q", got)
	}
	if got := EN.T("dur.hmin", 1); got != "1 h {1} min" {
		t.Errorf("a missing argument: %q", got)
	}
}

// LANG-1c: the Turkish B read as a Turkish reader (#2734), kept: the button asks the reader, "gün" and not "g", the time is "your" without saying "sizin", the language is the console's.
func TestTheTurkishOfTheRoundOfB(t *testing.T) {
	for _, c := range []struct {
		key  string
		args []any
		tr   string
	}{
		{"home.say.copy", nil, "Bu cümleyi kopyalayın"},
		{"home.status.fine", nil, "Sunucu sorunsuz"},
		{"time.yourtime", []any{"08:00", "09:00"}, "saatinizle 08:00 – 09:00"},
		{"time.ago.d", []any{3}, "3 gün önce"},
		{"account.lang.pick", nil, "Konsolun dili. Seçiminiz bu tarayıcıda kalır."},
	} {
		if got := TR.T(c.key, c.args...); got != c.tr {
			t.Errorf("%s: %q, want %q", c.key, got, c.tr)
		}
	}
	if got := EN.T("account.lang.pick"); got != "The console's language. Your choice stays in this browser." {
		t.Errorf("en account.lang.pick: %q", got)
	}
}

// FIX-2738 (E's FAIL in #2770): what the sentences of the names say is what their sources say. Popper: falsifiability marks what is SCIENTIFIC ("a criterion of demarcation, but not of meaning"),
// never what is worth believing; al-Jazari worked at the Artuqid court in Upper Mesopotamia (not "Anatolia"); Biruni was Harezmli (no apostrophe before a suffix that makes an adjective).
func TestTheSentencesOfTheNamesSayWhatTheirSourcesSay(t *testing.T) {
	has := func(l Lang, key string, in, out []string) {
		s := l.T(key)
		for _, w := range in {
			if !strings.Contains(s, w) {
				t.Errorf("%s %s lacks %q: %s", l, key, w, s)
			}
		}
		for _, w := range out {
			if strings.Contains(s, w) {
				t.Errorf("%s %s holds %q: %s", l, key, w, s)
			}
		}
	}
	has(EN, "craft.why.popper", []string{"a theory is scientific only if it can be tested and could be shown wrong"}, []string{"worth believing"})
	has(TR, "craft.why.popper", []string{"bilimsel sayılacağını", "yanlışlanabilecekse"}, []string{"inanmaya değer"})
	has(EN, "craft.why.cezeri", []string{"Artuqid court in Upper Mesopotamia"}, []string{"Anatolia"})
	has(TR, "craft.why.cezeri", []string{"Artuklu sarayında", "Yukarı Mezopotamya"}, []string{"Anadolu"})
	has(TR, "craft.why.biruni", []string{"Harezmli"}, []string{"Harezm'li"})
}
