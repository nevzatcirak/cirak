// Package crafts is the one place of the agent names (D171, which replaced the craft names of D169): an agent is named after a person of science whose work fits the kind of work it does
// (`kindi` for security, `popper` for tests, `curie` for research). The workspace is named after the task (D166). The list, its short English glosses (one or two words of the work, not a
// biography) and the plain words of a title that choose from it are here, and nowhere else: the tool's description, the Bridge's pick and the console's page all read this.
// No living person is ever added to the list. (The package keeps its name and its `Craft` type from D169.)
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

// List is D171's list, in the order of the next free one. The first eleven are the maintainer's desk list by kind of work; the other seven (`turing` and after) are "then", for the rest: their
// glosses and the plain words of a title that choose any of them are the desk's. All plain ASCII, all of people no longer living.
var List = []Craft{
	{"nightingale", "pages and charts", []string{"ui", "page", "pages", "css", "html", "frontend", "layout", "style", "console", "chart", "charts"}},
	{"cezeri", "infrastructure", []string{"infra", "infrastructure", "docker", "ci", "deploy", "build", "pipeline", "workflow", "systemd"}},
	{"kindi", "security", []string{"security", "auth", "login", "oidc", "secret", "secrets", "cve", "vuln", "permission"}},
	{"popper", "tests", []string{"test", "tests", "testing", "coverage", "mutant", "mutants"}},
	{"katipcelebi", "documents", []string{"docs", "doc", "documentation", "readme", "guide", "notes", "adr", "changelog"}},
	{"hopper", "fixes", []string{"fix", "fixes", "bug", "bugfix", "hotfix", "repair", "regression"}},
	{"sinan", "architecture", []string{"design", "architecture", "plan", "spec"}},
	{"curie", "research", []string{"research", "investigate", "investigation", "explore", "review", "audit", "analysis"}},
	{"harezmi", "algorithms", []string{"algorithm", "algorithms", "sort", "parse", "parser", "logic"}},
	{"amdahl", "performance", []string{"perf", "performance", "speed", "latency", "slow", "timeout"}},
	{"shannon", "data and networks", []string{"data", "network", "networking", "database", "db", "sql", "protocol", "http"}},
	{"turing", "new features", []string{"feat", "feature", "features", "add", "implement", "new"}},
	{"lovelace", "interfaces", []string{"api", "sdk", "cli", "integrate", "integration", "connector", "glue", "merge"}},
	{"arf", "mathematics", []string{"math", "maths", "formula", "calculation"}},
	{"biruni", "measurement", []string{"metric", "metrics", "measure", "benchmark", "monitoring", "telemetry"}},
	{"noether", "refactoring", []string{"refactor", "cleanup", "rename", "tidy", "simplify"}},
	{"euler", "graphs", []string{"graph", "graphs", "tree", "dependency", "dependencies"}},
	{"gauss", "statistics", []string{"statistics", "stats", "estimate", "probability"}},
}

// WhyKey is the catalogue key of the sentences that say who a craft was named after and why the work carries the name (NAMES-WHY, D212): "craft.why.<name>", also for a numbered
// name (`demirci-2` reads `demirci`); "" for any other name. The texts are in the console's catalogue (internal/i18n), English and Turkish, and a test holds that every name has both.
func WhyKey(name string) string {
	if Gloss(name) == "" {
		return ""
	}
	base := name
	if i := strings.LastIndexByte(name, '-'); i > 0 {
		base = name[:i]
	}
	return "craft.why." + base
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

// Names is the list's names with their glosses, in one line for the tool's description: `nightingale (pages and charts), cezeri (infrastructure), ...`.
func Names() string {
	parts := make([]string, len(List))
	for i, c := range List {
		parts[i] = c.Name + " (" + c.Gloss + ")"
	}
	return strings.Join(parts, ", ")
}

// Bare is the list's names alone, in one line, for the tool's description: `nightingale, cezeri, kindi, ...`. What each one does (Names) is in the `agent` field, so the
// description stays under its size pin (FIX-2343).
func Bare() string {
	parts := make([]string, len(List))
	for i, c := range List {
		parts[i] = c.Name
	}
	return strings.Join(parts, ", ")
}
