package dashboard

// The console's four places (CONSOLE-S1, D172, D174, D178): Home, Projects, History, Settings. Every old route still answers; the old menu items
// become the links of the place they belong to (the "section" row under the header), so no page is unreachable and no page has to move yet.

// navItem is one link of the header: the main four, or the section row.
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

// navSection is the row under the header: the old pages of the current place. It is empty (and not drawn) when the place has one page only.
func navSection(active string, profiles, workspaces, projects, signin bool) []navItem {
	var out []navItem
	add := func(label, href string, keys ...string) {
		cur := false
		for _, k := range keys {
			if k == active {
				cur = true
			}
		}
		out = append(out, navItem{label, href, cur})
	}
	switch navGroupOf(active) {
	case "projects":
		if projects {
			add("Projects", projectsRoute, "projects")
		}
		if workspaces {
			add("Workspaces", workspacesRoute, "workspaces")
		}
	case "history":
		add("Day by day", historyRoute, "history")
		add("Sessions", "/sessions", "sessions")
		add("Executions", "/executions", "executions")
		add("Audit", "/audit", "audit")
	case "settings":
		add("Settings", settingsRoute, "settings")
		if profiles {
			add("Accounts for agents", profilesRoute, "profiles")
		}
		if signin {
			add("Sign-in", signinRoute, "signin")
		}
		if projects {
			add("Publishing", publishingRoute, "publishing")
		}
		add("Health", "/health", "health")
	}
	if len(out) < 2 {
		return nil
	}
	return out
}

// The two views the header template runs on (the shell's page and the embedded topBar) answer the same two questions.
func (t topBar) Places() []navItem {
	return navPlaces(t.Active, t.Profiles, t.Workspaces, t.Projects, t.Signin)
}
func (t topBar) Section() []navItem {
	return navSection(t.Active, t.Profiles, t.Workspaces, t.Projects, t.Signin)
}
func (p page) Places() []navItem {
	return navPlaces(p.Active, p.Profiles, p.Workspaces, p.Projects, p.Signin)
}
func (p page) Section() []navItem {
	return navSection(p.Active, p.Profiles, p.Workspaces, p.Projects, p.Signin)
}
