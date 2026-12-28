package crafts

import (
	"regexp"
	"strconv"
	"strings"
	"testing"
)

var shape = regexp.MustCompile(`^[a-z][a-z0-9-]{0,15}$`)

// D169 (task #2338): the list is one place, plain ASCII, with a gloss for each, and a word chooses one craft only.
func TestTheListIsOnePlainAsciiPlaceWithAGlossForEachAndAWordInOneCraftOnly(t *testing.T) {
	if len(List) != 12 {
		t.Fatalf("the list has %d crafts (D169 names twelve)", len(List))
	}
	seenName, seenWord := map[string]bool{}, map[string]string{}
	for _, c := range List {
		if !shape.MatchString(c.Name) || len(c.Name) > 8 || seenName[c.Name] {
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
	for _, n := range []string{"nakkas", "demirci", "cilingir", "hattat", "sarraf", "tamirci", "mimar", "kasif", "marangoz", "saatci", "terzi", "dokumaci"} {
		if !seenName[n] {
			t.Errorf("D169's %s is not in the list", n)
		}
	}
	// the five plain words of the task are there
	for w, c := range map[string]string{"test": "sarraf", "docs": "hattat", "fix": "tamirci", "ui": "nakkas", "security": "cilingir"} {
		if seenWord[w] != c {
			t.Errorf("the word %q chooses %q, want %q", w, seenWord[w], c)
		}
	}
}

func TestGlossKnowsACraftAndItsNumberedOnes(t *testing.T) {
	for in, want := range map[string]string{"nakkas": "page work", "nakkas-2": "page work", "demirci-12": "infrastructure", "": "", "a2": "", "nakkas2": "", "nakkas-": "", "nakkas-x": "", "login-keycloak": "", "main": ""} {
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
		{"tests for the parser", none, "sarraf"},
		{"Docs: traefik", none, "hattat"},
		{"fix the login", none, "tamirci"}, // fix comes before login
		{"login page", none, "cilingir"},   // the first word that has one
		{"ui polish", none, "nakkas"},
		{"security review", none, "cilingir"},
		{"something else entirely", none, "nakkas"},                        // no plain word: the next free one of the list
		{"", none, "nakkas"},                                               // no title
		{"something else", set("nakkas"), "demirci"},                       // the next free one
		{"something else", set("nakkas", "demirci", "cilingir"), "hattat"}, //
		{"tests", set("sarraf"), "nakkas"},                                 // the craft of the word is taken: the next free one of the list
		{"fix tests", set("tamirci"), "sarraf"},                            // a later word of the title has a free craft
		{"tests", set("sarraf", "nakkas"), "demirci"},                      //
		{"security", set("cilingir", "cilingir-2"), "nakkas"},              // free crafts first, numbers only when every craft is taken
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
		{"tests", all(), "sarraf-2"},
		{"tests", all("sarraf-2"), "nakkas-2"}, // the numbers go round the crafts: every craft has its -2 before any has a -3
		{"", all(), "nakkas-2"},
		{"nothing plain", all("nakkas-2"), "demirci-2"}, // no craft of a word: the list's order
		{"ui", all("nakkas-2", "nakkas-3"), "demirci-2"},
		{"tests", all(numbered(2)...), "sarraf-3"},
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
	if strings.ContainsAny(n, "\n") || len(n) > 300 {
		t.Errorf("Names() is %d bytes: %q", len(n), n)
	}
}
