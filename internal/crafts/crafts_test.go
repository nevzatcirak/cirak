package crafts

import (
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/nevzatcirak/cirak/internal/i18n"
)

var shape = regexp.MustCompile(`^[a-z][a-z0-9-]{0,15}$`)

// D169 (task #2338): the list is one place, plain ASCII, with a gloss for each, and a word chooses one craft only.
func TestTheListIsOnePlainAsciiPlaceWithAGlossForEachAndAWordInOneCraftOnly(t *testing.T) {
	if len(List) != 18 {
		t.Fatalf("the list has %d crafts (D171 names eighteen)", len(List))
	}
	seenName, seenWord := map[string]bool{}, map[string]string{}
	for _, c := range List {
		if !shape.MatchString(c.Name) || len(c.Name) > 11 || seenName[c.Name] {
			t.Errorf("the name %q is not a plain short unique agent name", c.Name)
		}
		seenName[c.Name] = true
		if len(strings.Fields(c.Gloss)) < 1 || len(strings.Fields(c.Gloss)) > 4 || strings.ContainsAny(c.Gloss, ".\n<>\"") {
			t.Errorf("the gloss of %s is %q", c.Name, c.Gloss)
		}
		for _, w := range c.Words {
			if w != strings.ToLower(w) || !shape.MatchString(w) && !regexp.MustCompile(`^[a-z0-9]+$`).MatchString(w) {
				t.Errorf("the word %q of %s is not plain", w, c.Name)
			}
			if o, ok := seenWord[w]; ok {
				t.Errorf("the word %q chooses both %s and %s", w, o, c.Name)
			}
			seenWord[w] = c.Name
		}
	}
	for _, n := range []string{"nightingale", "cezeri", "kindi", "popper", "katipcelebi", "hopper", "sinan", "curie", "harezmi", "amdahl", "shannon", "turing", "lovelace", "arf", "biruni", "noether", "euler", "gauss"} {
		if !seenName[n] {
			t.Errorf("D169's %s is not in the list", n)
		}
	}
	// the five plain words of the task are there
	for w, c := range map[string]string{"test": "popper", "docs": "katipcelebi", "fix": "hopper", "ui": "nightingale", "security": "kindi"} {
		if seenWord[w] != c {
			t.Errorf("the word %q chooses %q, want %q", w, seenWord[w], c)
		}
	}
}

func TestGlossKnowsACraftAndItsNumberedOnes(t *testing.T) {
	for in, want := range map[string]string{"nightingale": "pages and charts", "nightingale-2": "pages and charts", "cezeri-12": "infrastructure", "": "", "a2": "", "nightingale2": "", "nightingale-": "", "nightingale-x": "", "login-keycloak": "", "main": ""} {
		if got := Gloss(in); got != want {
			t.Errorf("Gloss(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestWordsAreThePlainWordsOfATitle(t *testing.T) {
	for in, want := range map[string]string{
		"Fix the Login page": "fix the login page", "ŞABLON ığdır çöz üzüm Ödev": "sablon igdir coz uzum odev", "docs: Traefik!": "docs traefik",
		"a--b 12": "a b 12", "": "", "日本語": "", "İstanbul": "istanbul",
	} {
		if got := strings.Join(Words(in), " "); got != want {
			t.Errorf("Words(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestAWordOfTheTitleChoosesTheCraftElseTheNextFreeOne(t *testing.T) {
	none := func(string) bool { return false }
	set := func(names ...string) func(string) bool {
		return func(n string) bool {
			for _, x := range names {
				if x == n {
					return true
				}
			}
			return false
		}
	}
	for _, c := range []struct {
		title string
		taken func(string) bool
		want  string
	}{
		{"tests for the parser", none, "popper"},
		{"Docs: traefik", none, "katipcelebi"},
		{"fix the login", none, "hopper"}, // fix comes before login
		{"login page", none, "kindi"},     // the first word that has one
		{"ui polish", none, "nightingale"},
		{"security review", none, "kindi"},
		{"something else entirely", none, "nightingale"},                    // no plain word: the next free one of the list
		{"", none, "nightingale"},                                           // no title
		{"something else", set("nightingale"), "cezeri"},                    // the next free one
		{"something else", set("nightingale", "cezeri", "kindi"), "popper"}, //
		{"tests", set("popper"), "nightingale"},                             // the craft of the word is taken: the next free one of the list
		{"fix tests", set("hopper"), "popper"},                              // a later word of the title has a free craft
		{"tests", set("popper", "nightingale"), "cezeri"},                   //
		{"security", set("kindi", "kindi-2"), "nightingale"},                // free crafts first, numbers only when every craft is taken
	} {
		if got := Pick(Words(c.title), c.taken); got != c.want {
			t.Errorf("Pick(%q) = %q, want %q", c.title, got, c.want)
		}
	}
	// every craft taken: a numbered one, the craft of the word first
	all := func(extra ...string) func(string) bool {
		names := append([]string{}, extra...)
		for _, c := range List {
			names = append(names, c.Name)
		}
		return set(names...)
	}
	numbered := func(n int) []string {
		var out []string
		for _, c := range List {
			out = append(out, c.Name+"-"+strconv.Itoa(n))
		}
		return out
	}
	for _, c := range []struct {
		title string
		taken func(string) bool
		want  string
	}{
		{"tests", all(), "popper-2"},
		{"tests", all("popper-2"), "nightingale-2"}, // the numbers go round the crafts: every craft has its -2 before any has a -3
		{"", all(), "nightingale-2"},
		{"nothing plain", all("nightingale-2"), "cezeri-2"}, // no craft of a word: the list's order
		{"ui", all("nightingale-2", "nightingale-3"), "cezeri-2"},
		{"tests", all(numbered(2)...), "popper-3"},
	} {
		if got := Pick(Words(c.title), c.taken); got != c.want {
			t.Errorf("all taken, Pick(%q) = %q, want %q", c.title, got, c.want)
		}
	}
	// a name is never one that is taken, whatever is taken, and always of an agent's shape
	for i := 0; i < len(List); i++ {
		taken := map[string]bool{}
		for _, c := range List[:i] {
			taken[c.Name] = true
		}
		got := Pick(Words("fix tests ui"), func(n string) bool { return taken[n] })
		if taken[got] || !shape.MatchString(got) {
			t.Errorf("with %d taken: %q", i, got)
		}
	}
}

func TestNamesIsTheListInOneLine(t *testing.T) {
	n := Names()
	for _, c := range List {
		if !strings.Contains(n, c.Name+" ("+c.Gloss+")") {
			t.Errorf("Names() lacks %s (%s)", c.Name, c.Gloss)
		}
	}
	if strings.ContainsAny(n, "\n") || len(n) > 450 {
		t.Errorf("Names() is %d bytes: %q", len(n), n)
	}
}

func TestBareIsTheNamesAloneInTheOrderOfTheList(t *testing.T) {
	b := Bare()
	var want []string
	for _, c := range List {
		want = append(want, c.Name)
	}
	if b != strings.Join(want, ", ") || strings.ContainsAny(b, "()\n") || len(b) > 180 {
		t.Errorf("Bare() is %d bytes: %q", len(b), b)
	}
}

// NAMES-WHY (D212): every name has the sentences of who the person was and why the work carries the name, in English and Turkish; the key is of the name, numbered or not.
func TestEveryNameHasItsWhyInBothLanguages(t *testing.T) {
	for _, c := range List {
		if k := WhyKey(c.Name); k != "craft.why."+c.Name {
			t.Errorf("%s: key %q", c.Name, k)
		}
		if k := WhyKey(c.Name + "-3"); k != "craft.why."+c.Name {
			t.Errorf("%s-3: key %q", c.Name, k)
		}
		for _, l := range i18n.Languages {
			forms, ok := i18n.Raw(l, "craft.why."+c.Name)
			if !ok || len(forms) != 1 {
				t.Fatalf("%s %s: no text", l, c.Name)
			}
			s := forms[0]
			if n := strings.Count(s, ". "); n > 1 || !strings.HasSuffix(s, ".") || len([]rune(s)) > 260 || len([]rune(s)) < 60 {
				t.Errorf("%s %s: %d sentence breaks, %d letters (want two short sentences): %q", l, c.Name, n, len([]rune(s)), s)
			}
		}
	}
	for _, bad := range []string{"", "demirci", "kindi-", "kindi-x", "x-2"} {
		if k := WhyKey(bad); k != "" {
			t.Errorf("%q has a key %q", bad, k)
		}
	}
	if len(List) != 18 {
		t.Errorf("the list has %d names: write the why of the new one (and its sources in the report)", len(List))
	}
}
