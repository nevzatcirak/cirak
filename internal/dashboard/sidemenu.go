package dashboard

import (
	"context"

	"github.com/nevzatcirak/cirak/internal/access"
	"github.com/nevzatcirak/cirak/internal/i18n"
)

// SETTINGS-FRAME (task #2845, D234, I-Account-Desktop): from about 1000 px on, the settings pages and the account stand in one frame: the menu at the side, the page beside it. The menu holds
// only pages that EXIST on this Bridge (their source is configured) and that this person may open (access.RouteAllowed, the rule the gate itself applies to the address); a later page adds its
// own row, and no row leads to "soon". A phone does not see the menu (dashboard.css): it keeps the list of settings, then the page, and every address is the same as before.

// sideItem is one row of the menu.
type sideItem struct {
	Href, Label string
	Current     bool
}

// sideGroup is one heading of the menu with its rows.
type sideGroup struct {
	Title string
	Items []sideItem
}

// sideMenu is the menu of the frame; nil leaves the page without a frame.
type sideMenu struct {
	Label  string
	Groups []sideGroup
}

// sideOpen and sideClose are put around the <main> of every page that stands in the frame; with no menu (.Side nil) they write nothing.
const sideOpen = `{{if .Side}}<div class="sframe"><nav class="snav" aria-label="{{.Side.Label}}">{{range .Side.Groups}}<div role="group" aria-label="{{.Title}}"><p class="snav-h" aria-hidden="true">{{.Title}}</p>
{{range .Items}}<a href="{{.Href}}"{{if .Current}} aria-current="page"{{end}}>{{.Label}}</a>
{{end}}</div>
{{end}}</nav><div class="sbody">
{{end}}`

const sideClose = `{{if .Side}}</div></div>{{end}}`

// sideEntry is a page the menu may hold: its address, the route template the gate checks, the word of its row, and whether this Bridge has the page at all.
type sideEntry struct {
	href, tmpl, key string
	exists          bool
}

// sideFor is the menu for the request's person, with current (an address of the menu, "" for none) marked. nil when the person may open nothing in it (no person, no frame).
func (d *dash) sideFor(ctx context.Context, l i18n.Lang, current string) *sideMenu {
	person, ok := access.PersonFrom(ctx)
	if !ok || person == "" {
		return nil
	}
	healthy := false
	if d.src != nil { // the health page is one a reading was made for (the Settings list leaves its row away the same way)
		healthy = healthRead(d.healthWord(ctx, l))
	}
	groups := []struct {
		key     string
		entries []sideEntry
	}{
		{"side.you", []sideEntry{
			{accountRoute, "/account", "side.account", true},
			{"/audit", "/audit", "side.did", d.audit != nil},
		}},
		{"side.agents", []sideEntry{
			{profilesRoute, "/profiles", "side.logins", d.profiles != nil},
			{workspacesRoute, "/workspaces", "side.workspaces", d.workspaces != nil},
			{workerAddPath, "/workers/add", "side.workers", d.workerAdd != nil},
		}},
		{"side.connections", []sideEntry{
			{publishingRoute, "/settings/publishing", "side.github", d.projects != nil},
			{machinesRoute, "/machines", "side.machines", d.machines != nil},
		}},
		{"side.cirak", []sideEntry{
			{signinRoute, "/signin", "side.signin", d.signin != nil},
			{settingsKeysRoute, settingsKeysRoute, "side.keys", d.settingsList != nil}, // SETTINGS-S5: Cirak's own settings, each with its Change
			{archivedRoute, "/archived", "side.archives", d.archives != nil},
			{"/health", "/health", "side.health", healthy},
		}},
	}
	m := &sideMenu{Label: l.T("side.label")}
	for _, g := range groups {
		sg := sideGroup{Title: l.T(g.key)}
		for _, e := range g.entries {
			if e.exists && access.RouteAllowed(person, "", e.tmpl) {
				sg.Items = append(sg.Items, sideItem{Href: e.href, Label: l.T(e.key), Current: e.href == current})
			}
		}
		if len(sg.Items) > 0 {
			m.Groups = append(m.Groups, sg)
		}
	}
	if len(m.Groups) == 0 {
		return nil
	}
	return m
}
