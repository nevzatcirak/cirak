// Package crafts is the one place of D169's agent names: an agent is named after a craft by the kind of work it does (`nakkas` for pages, `demirci` for infrastructure), which is what
// Cirak (apprentice) means. The workspace is named after the task (D166). The list, its short English glosses and the plain words of a title that choose from it are here, and nowhere else:
// the tool's description, the Bridge's pick and the console's page all read this.
package crafts

import (
	"strconv"
	"strings"
	"unicode"
)

// Craft is one name of the list.
type Craft struct {
	Name  string   // plain ASCII, an agent's name
	Gloss string   // what the craft does, in a few English words, for a person who reads no Turkish
	Words []string // the plain words of a title that choose it (lower case, ASCII); a word is in one craft only
}

// List is D169's list, in the order of the next free one. The first eight are the maintainer's desk proposal by kind of work; the last four are "for the rest" and their glosses are the desk's.
var List = []Craft{
	{"nakkas", "page work", []string{"ui", "page", "pages", "css", "html", "frontend", "layout", "style", "console"}},
	{"demirci", "infrastructure", []string{"infra", "infrastructure", "docker", "ci", "deploy", "build", "pipeline", "workflow", "systemd"}},
	{"cilingir", "security", []string{"security", "auth", "login", "oidc", "secret", "secrets", "cve", "vuln", "permission"}},
	{"hattat", "documents", []string{"docs", "doc", "documentation", "readme", "guide", "notes", "adr", "changelog"}},
	{"sarraf", "tests", []string{"test", "tests", "testing", "coverage", "mutant", "mutants"}},
	{"tamirci", "fixes", []string{"fix", "fixes", "bug", "bugfix", "hotfix", "repair", "regression"}},
	{"mimar", "design", []string{"design", "architecture", "plan", "spec"}},
	{"kasif", "research", []string{"research", "investigate", "investigation", "explore", "review", "audit", "analysis"}},
	{"marangoz", "new features", []string{"feat", "feature", "features", "add", "implement", "new"}},
	{"saatci", "speed", []string{"perf", "performance", "speed", "latency", "slow", "timeout"}},
	{"terzi", "refactoring", []string{"refactor", "cleanup", "rename", "tidy", "simplify"}},
	{"dokumaci", "integration", []string{"integrate", "integration", "api", "connector", "merge", "glue"}},
}

// Gloss is the gloss of a craft name, also of a numbered one (`demirci-2`); "" for any other name.
func Gloss(name string) string {
	base := name
	if i := strings.LastIndexByte(name, '-'); i > 0 {
		n := name[i+1:]
		if n == "" || strings.Trim(n, "0123456789") != "" {
			return ""
		}
		base = name[:i]
	}
	for _, c := range List {
		if c.Name == base {
			return c.Gloss
		}
	}
	return ""
}

var plain = map[rune]rune{'ş': 's', 'Ş': 's', 'ı': 'i', 'ğ': 'g', 'Ğ': 'g', 'ç': 'c', 'Ç': 'c', 'ö': 'o', 'Ö': 'o', 'ü': 'u', 'Ü': 'u'}

// Words are the plain words of a title: lower case ASCII letters and digits, the Turkish letters turned into their plain ones (ş to s, ı to i, ğ to g, ç to c, ö to o, ü to u; İ is lowered to
// i by the lower-casing itself). Every other run of characters ends a word.
func Words(title string) []string {
	var out []string
	var b strings.Builder
	flush := func() {
		if b.Len() > 0 {
			out = append(out, b.String())
			b.Reset()
		}
	}
	for _, r := range title {
		if p, ok := plain[r]; ok {
			r = p
		}
		r = unicode.ToLower(r)
		if r >= 'a' && r <= 'z' || r >= '0' && r <= '9' {
			b.WriteRune(r)
		} else {
			flush()
		}
	}
	flush()
	return out
}

// Pick chooses a new agent's name: the craft of the first plain word of the title that has one and is free, else the next free craft of the list; when every craft is taken, a numbered one
// (`demirci-2`, the craft of a word first). taken says which names the workspace has (an agent, or anything else under work/). It always returns a name of an agent's shape.
func Pick(words []string, taken func(string) bool) string {
	var matched []string // the crafts of the title's words, in the order of the words
	for _, w := range words {
		for _, c := range List {
			for _, cw := range c.Words {
				if cw == w {
					matched = append(matched, c.Name)
				}
			}
		}
	}
	order := append(matched, namesOf(List)...)
	for _, n := range order {
		if !taken(n) {
			return n
		}
	}
	for i := 2; i < 1000; i++ {
		for _, n := range order {
			if m := n + "-" + strconv.Itoa(i); !taken(m) {
				return m
			}
		}
	}
	return List[0].Name + "-" + strconv.Itoa(1000)
}

func namesOf(l []Craft) []string {
	out := make([]string, len(l))
	for i, c := range l {
		out[i] = c.Name
	}
	return out
}

// Names is the list's names with their glosses, in one line for the tool's description: `nakkas (page work), demirci (infrastructure), ...`.
func Names() string {
	parts := make([]string, len(List))
	for i, c := range List {
		parts[i] = c.Name + " (" + c.Gloss + ")"
	}
	return strings.Join(parts, ", ")
}
