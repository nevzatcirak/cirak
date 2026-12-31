package dashboard

import (
	"html/template"
	"strconv"
	"strings"

	"github.com/nevzatcirak/cirak/internal/i18n"
)

// The console's four places (CONSOLE-S1, D172, D174, D178): Home, Projects, History, Settings. Every old route still answers; the old menu items
// are reached from the page of the place they belong to (CONSOLE-FIT-1 took the "section" row under the header out: Settings rows, the foot of Projects and of Sessions), so no page is unreachable.

// navItem is one link of the header: the main four.
type navItem struct {
	Label   string
	Href    string
	Current bool
	// Key names the place for its icon: "home", "projects", "history" or "settings" (PHONE-BAR, D236).
	Key string
	// Badge is the number that waits for the person, drawn on Home's icon on a phone ("9+" past nine); Say is the same in words for a screen reader. Both empty: nothing waits.
	Badge, Say string
}

// navBadgeMax is the largest number the badge writes in full: more waits is "9+".
const navBadgeMax = 9

// navGroups maps the current item of the old menu (page.Active) to the place it belongs to. Anything not listed is a Settings page (the profile,
// extension and worker pages, the health page, sign-in).
var navGroups = map[string]string{
	"overview":   "home",
	"projects":   "projects",
	"workspaces": "projects",
	"catalog":    "projects",
	"history":    "history",
	"sessions":   "history",
	"executions": "history",
	"audit":      "history",
}

func navGroupOf(active string) string {
	if active == "" {
		return ""
	}
	if g, ok := navGroups[active]; ok {
		return g
	}
	return "settings"
}

// navPlaces is the main menu. Each place links to the first page of it that exists on this console.
func navPlaces(l i18n.Lang, active string, profiles, workspaces, projects, signin bool) []navItem {
	g := navGroupOf(active)
	projectsHref := "/catalog"
	switch {
	case projects:
		projectsHref = projectsRoute
	case workspaces:
		projectsHref = workspacesRoute
	}
	settingsHref := settingsRoute // CONSOLE-S2: one page of rows; every place of Settings is a row of it
	return []navItem{
		{Label: l.T("menu.home"), Href: "/", Current: g == "home", Key: "home"},
		{Label: l.T("menu.projects"), Href: projectsHref, Current: g == "projects", Key: "projects"},
		{Label: l.T("menu.history"), Href: historyRoute, Current: g == "history", Key: "history"},
		{Label: l.T("menu.settings"), Href: settingsHref, Current: g == "settings", Key: "settings"},
	}
}

// withWaits puts the number of what waits for the person on Home's icon (PHONE-BAR, D236): the figure for the eye ("9+" past nine) and the sentence for a screen reader. Nothing waits: nothing.
func withWaits(l i18n.Lang, items []navItem, n int) []navItem {
	if n <= 0 || len(items) == 0 {
		return items
	}
	items[0].Badge = strconv.Itoa(n)
	if n > navBadgeMax {
		items[0].Badge = strconv.Itoa(navBadgeMax) + "+"
	}
	items[0].Say = l.N("menu.waits", n)
	return items
}

// HomeCurrent says the page is Home: the brand link then carries aria-current (LOGO-HOME, task #3014).
func (t topBar) HomeCurrent() bool { return navGroupOf(t.Active) == "home" }

func (t topBar) Places() []navItem {
	return withWaits(t.Lang, navPlaces(t.Lang, t.Active, t.Profiles, t.Workspaces, t.Projects, t.Signin), t.Waits)
}

// AllProjects is the one quiet link of the phone's header (CONSOLE-FIT-1; the approved Main screen): to the projects, drawn on Home only (the approved Settings and History have none; a project page has its own "All projects" above its name). The more menu is gone:
// the operator, the instance and the token are rows at the foot of Settings, the theme is Settings > Appearance.
func (t topBar) AllProjects() bool { return t.Projects && t.Active == "overview" && t.Operator == "" }

func (p page) HomeCurrent() bool { return navGroupOf(p.Active) == "home" }

func (p page) Places() []navItem {
	return withWaits(p.Lang, navPlaces(p.Lang, p.Active, p.Profiles, p.Workspaces, p.Projects, p.Signin), p.Waits)
}

func (p page) AllProjects() bool { return p.Projects && p.Active == "overview" && p.Operator == "" }

// SessionsFoot says the page is one of the old History pages that has no place in the header: its foot links the other two.
func (p page) SessionsFoot() bool {
	return p.Active == "sessions" || p.Active == "executions" || p.Active == "audit"
}

// langFuncs are the catalogue's two functions for every page template (LANG-1): {{t .Lang "key" args}} and {{tn .Lang "key" n args}}. The result is plain text: html/template escapes it
// where it is put, and no text of the catalogue is ever HTML.
var langFuncs = template.FuncMap{
	"t":  func(l i18n.Lang, key string, args ...any) string { return l.T(key, args...) },
	"tn": func(l i18n.Lang, key string, n int, args ...any) string { return l.N(key, n, args...) },
	// words is the scripts' words for a page that is not the shell's own (the agent page, History): one source with page.Words (FIX-2731 P2-1)
	"words": wordsOf,
	// tsplit is a sentence with ONE code term in it ({0}), cut in two at the term: the template writes <code>name</code> between the halves. The sentence is the translator's whole; the term is a name that
	// is never translated (a config key, a claim) and both halves are escaped like any text.
	"tsplit": func(l i18n.Lang, key string) [2]string {
		const mark = "\x01"
		var out [2]string
		parts := strings.SplitN(l.T(key, mark), mark, 2)
		copy(out[:], parts)
		return out
	},
}

// scriptWords are the catalogue's words that the page's scripts write (today, yesterday, "your time", and the four ends of the relative "5 min ago" of the polling lists, LANG-1b): a page that is not English carries them as JSON for the scripts; for
// English the scripts' own words are the same text (a test holds them equal), so the page has no block.
var scriptWords = []string{"time.today", "time.yesterday", "time.yourtime", "time.ago.s", "time.ago.min", "time.ago.h", "time.ago.d"}

// scriptKey is the short name a script reads a word by: "time.today" is "today".
func scriptKey(k string) string { return strings.TrimPrefix(k, "time.") }

func wordsOf(l i18n.Lang) map[string]string {
	if l == i18n.EN {
		return nil
	}
	out := make(map[string]string, len(scriptWords))
	for _, k := range scriptWords {
		if f, ok := i18n.Raw(l, k); ok {
			out[scriptKey(k)] = f[len(f)-1]
		}
	}
	return out
}

// Words is the JSON of the scripts' words, nil in English.
func (p page) Words() map[string]string { return wordsOf(p.Lang) }

// ContentEN is "en" on a page whose own words are not in the catalogue yet (LANG-1 converts the menu, the frame and Home first): its <main> says so, so a Turkish frame never claims English
// words are Turkish. "" for English, where nothing differs. A test counts the pages that still say it and the number may only fall.
func (t topBar) ContentEN() string {
	if t.Lang == i18n.EN || t.Lang == "" {
		return ""
	}
	return "en"
}

// ContentEN is the page's: Home and the health page are converted.
func (p page) ContentEN() string {
	if p.OverviewPage || p.HealthPage {
		return ""
	}
	return topBar{Lang: p.Lang}.ContentEN()
}
