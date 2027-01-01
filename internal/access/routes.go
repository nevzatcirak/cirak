package access

// RouteRows names the row of every console route template a GET reads (the gate's exact paths and the templates its prefix matchers build). A route in neither RouteRows nor
// OpenRoutes is refused (closed by default). The console's test lists every route of the gate and fails for one that is in neither. Several rows are choices the record does not make:
// limits and the publishing and profile writes (DQ-P0-2).
var RouteRows = map[string]Row{
	// pages and lists of a person's things
	"/": RowSeeState, "/api/state": RowSeeState, "/api/state/overview": RowSeeState, "/api/state/live": RowSeeState, "/api/state/executions": RowSeeState, "/executions": RowSeeState, "/sessions": RowSeeState,
	"/workspaces": RowSeeState, "/workspaces/{id}": RowSeeState, "/projects": RowSeeState, "/projects/{name}": RowSeeState, "/projects/{name}/remove": RowActRemoveProject, "/projects/{name}/{workspace}/{agent}": RowSeeState,
	"/projects/{name}/cleanup": RowSeeState, "/projects/{name}/archived": RowSeeState, "/projects/{name}/{workspace}/{agent}/archive": RowSeeState, // ARCHIVE-PAGES (#2722): pages to read; the archive is a POST (act: start)
	"/profiles": RowSeeState, "/workers/add": RowSeeState, "/profiles/{name}": RowSeeState, "/workers/{name}/extensions": RowSeeState, "/workers/add/{name}": RowSeeState,
	"/audit": RowSeeState, "/api/audit": RowSeeState, "/catalog": RowSeeState, "/api/state/catalog": RowSeeState,
	"/machines": RowSeeMachines, "/machines/{id}": RowSeeMachines, // CONSOLE-MACHINES: the machines page lists state, memory and the agents that work there
	"/archived": RowSeeState, "/archived/{id}": RowSeeState, "/archived/{id}/download": RowSeeSecrets, // ARCHIVE-DOWNLOAD (D213): the work of an archived agent may hold secrets: owner only
	"/account":  RowSeeState,
	"/history":  RowSeeJob, // CONSOLE-S5a: who, when, which job and its state, no conversation (D189: see: job)
	"/settings": RowSeeLimits, "/settings/keys": RowSeeLimits, "/settings/work": RowSeeLimits, "/settings/publishing": RowSeeLimits, "/settings/publishing/key": RowSeeLimits, "/settings/publishing/readkey": RowSeeLimits, "/settings/publishing/on": RowSeeLimits, "/settings/publishing/public": RowSeeLimits,
	// what an agent said and did
	"/session/{harness}/{id}": RowSeeConversation, "/session/{harness}/{id}/turn/{message}": RowSeeConversation, "/session/{harness}/{id}/timeline": RowSeeConversation,
	"/session/{harness}/{id}/timeline/item/{item}": RowSeeConversation, "/api/session/{harness}/{id}/timeline": RowSeeConversation, "/session/{harness}/{id}/transcript": RowSeeConversation,
	"/session/{harness}/{id}/details": RowSeeConversation, "/session/{harness}/{id}/transcript/output/{item}/{part}": RowSeeConversation,
	"/api/state/session/{harness}/{id}/transcript/tail": RowSeeConversation, "/api/state/session/{harness}/{id}": RowSeeConversation,
	"/w/{workspace}/{path}": RowSeeChanges, "/projects/{name}/{workspace}/{agent}/changes/{n}": RowSeeChanges, // CHANGED-LINES-1: one file's changed lines
}

// WriteRows names the row of every console write template (a POST). The same path may be a page to read and a template to write, so the two are separate tables.
var WriteRows = map[string]Row{
	"/workers/add": RowActStart, "/workers/{name}/extensions/approve": RowActStart,
	"/projects/{name}/onboard": RowActStart, "/workspaces/{id}/start": RowActStart, "/workspaces/{id}/clear-cache": RowActStart, "/workspaces/{id}/remove": RowActStart,
	"/workspaces/{id}/agents/{agent}/archive": RowActStart, "/archived/{id}/delete": RowActStart, "/archived/policy": RowActStart, "/workspaces/{id}/stop": RowActStop, "/workspaces/{id}/stop-anyway": RowActStop,
	"/projects/{name}/limits": RowActSetShare, "/work-limits": RowActSetShare, // LIMITS-IN-CONSOLE: how long agents work, the same row as a project's limits
	"/settings/change": RowActSetShare,
	// CLEAN-UP-REQUEST (#2780): the class of the yes is that of the removal itself (an agent and a workspace as their own removal, a project as removing a project); the no has the same row: no one who may not remove may answer.
	"/requests/agent/{id}/yes": RowActStart, "/requests/agent/{id}/no": RowActStart, "/requests/workspace/{id}/yes": RowActStart, "/requests/workspace/{id}/no": RowActStart,
	"/requests/project/{id}/yes": RowActRemoveProject, "/requests/project/{id}/no": RowActRemoveProject,
	"/projects/{name}/remove": RowActRemoveProject,                                                                                                                                                                                                                                         // PROJECT-REMOVE: as onboarding, the owner
	"/publish/token":          RowActMerge, "/clone-key": RowActMerge, "/publish/switch": RowActMerge, "/projects/{name}/publish": RowActMerge, "/projects/{name}/publish/forget": RowActMerge, "/projects/{name}/publish/merge": RowActMerge, "/projects/{name}/publish/key": RowActMerge, // MRG-2: the merge card's button (R2509-D P2-1)
	"/profiles/{name}": RowActStart, "/profiles/{name}/opencode": RowActStart, "/profiles/{name}/connect/{account}": RowActStart, "/profiles/{name}/connect/{account}/cancel": RowActStart,
	"/profiles/{name}/secrets/{secret}": RowSeeSecrets,
	"/projects":                         RowActStart,
}

// OpenRoutes hold nothing of a person's: the page's own scripts, styles, fonts and faces, the health line, the catalog and the sign-in (the gate's own login routes).
var OpenRoutes = map[string]bool{
	"/health": true, "/api/state/health": true, "/signin": true, "/theme.js": true, "/dashboard.css": true, "/dashboard-live.css": true, "/dashboard-sheet.css": true, "/dashboard-layout.css": true, "/dashboard-days.css": true, "/look.css": true, "/dashboard.js": true,
	"/fonts/OFL.txt": true, "/fonts/schibsted-grotesk-latin-ext.woff2": true, "/fonts/schibsted-grotesk-latin.woff2": true,
	"/account/language": true, // LANG-1b: the cookie of the person's own language; it holds nothing of a person's
	"/login/test":       true, "/login/on": true, "/login/off": true, "/login/link": true, "/login/link/confirm": true, "/login/unlink/{id}": true, "/login/settings": true,
}

// RouteAllowed says person may use the route template on a thing of thingOwner. A static asset (/dashboard-*.js, /faces/*.svg) is open by its shape; every other template must be named.
func RouteAllowed(person, thingOwner, template string) bool {
	return routeAllowed(person, thingOwner, template, RouteRows, true)
}

// WriteAllowed is RouteAllowed for a write template (a POST): only WriteRows name them, and an asset is never written.
func WriteAllowed(person, thingOwner, template string) bool {
	if OpenRoutes[template] {
		return person != ""
	}
	return routeAllowed(person, thingOwner, template, WriteRows, false)
}

func routeAllowed(person, thingOwner, template string, rows map[string]Row, read bool) bool {
	if person == "" {
		return false
	}
	if read && (OpenRoutes[template] || openAsset(template)) {
		return true
	}
	row, ok := rows[template]
	if !ok {
		return false
	}
	v, err := Check(person, thingOwner, row)
	return err == nil && (v == Yes || v == Write)
}

// openAsset: the page scripts and the faces are static files with no data of anybody's.
func openAsset(t string) bool {
	switch {
	case len(t) > len("/dashboard-") && t[:len("/dashboard-")] == "/dashboard-" && len(t) > 3 && t[len(t)-3:] == ".js":
		return true
	case len(t) > len("/faces/") && t[:len("/faces/")] == "/faces/" && len(t) > 4 && t[len(t)-4:] == ".svg":
		return true
	}
	return false
}
