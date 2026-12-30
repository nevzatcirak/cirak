package dashboard

// The console's four places (CONSOLE-S1, D172, D174, D178): Home, Projects, History, Settings. Every old route still answers; the old menu items
// are reached from the page of the place they belong to (CONSOLE-FIT-1 took the "section" row under the header out: Settings rows, the foot of Projects and of Sessions), so no page is unreachable.

// navItem is one link of the header: the main four.
type navItem struct {
	Label   string
	Href    string
	Current bool
}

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
func navPlaces(active string, profiles, workspaces, projects, signin bool) []navItem {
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
		{"Home", "/", g == "home"},
		{"Projects", projectsHref, g == "projects"},
		{"History", historyRoute, g == "history"},
		{"Settings", settingsHref, g == "settings"},
	}
}

func (t topBar) Places() []navItem {
	return navPlaces(t.Active, t.Profiles, t.Workspaces, t.Projects, t.Signin)
}

// AllProjects is the one quiet link of the phone's header (CONSOLE-FIT-1; the approved Main screen): to the projects, drawn on Home only (the approved Settings and History have none; a project page has its own "All projects" above its name). The more menu is gone:
// the operator, the instance and the token are rows at the foot of Settings, the theme is Settings > Appearance.
func (t topBar) AllProjects() bool { return t.Projects && t.Active == "overview" && t.Operator == "" }

func (p page) Places() []navItem {
	return navPlaces(p.Active, p.Profiles, p.Workspaces, p.Projects, p.Signin)
}

func (p page) AllProjects() bool { return p.Projects && p.Active == "overview" && p.Operator == "" }

// SessionsFoot says the page is one of the old History pages that has no place in the header: its foot links the other two.
func (p page) SessionsFoot() bool {
	return p.Active == "sessions" || p.Active == "executions" || p.Active == "audit"
}
