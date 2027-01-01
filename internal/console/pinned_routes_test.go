package console

import (
	"sort"

	"github.com/nevzatcirak/cirak/internal/dashboard"
)

// ONE-LIST (task #2902): what the gate serves, pinned literally and in ONE place, one entry per line and sorted. The tests that count or compare the gate's routes and POST templates read these three
// lists (and the scripts, from the table of the dashboard: assets/scripts.tsv): no test keeps a list or a count of its own. A new page or script is one line here (a script: one line in the table),
// and a route that is not on a line fails TestGateExactRoutesArePinned: the reviewer decides that the route is exposed.

// pinnedExact are the exact GET routes, but for the scripts (those are the table's).
var pinnedExact = []string{
	"/",
	"/account",
	"/api/audit",
	"/api/state",
	"/api/state/catalog",
	"/api/state/executions",
	"/api/state/health",
	"/api/state/live",
	"/api/state/overview",
	"/archived",
	"/audit",
	"/catalog",
	"/dashboard.css",
	"/dashboard-live.css",
	"/dashboard-sheet.css",
	"/dashboard-layout.css",
	"/dashboard-days.css",
	"/look.css",
	"/executions",
	"/faces/amdahl.svg",
	"/faces/arf.svg",
	"/faces/biruni.svg",
	"/faces/cezeri.svg",
	"/faces/curie.svg",
	"/faces/euler.svg",
	"/faces/gauss.svg",
	"/faces/harezmi.svg",
	"/faces/hopper.svg",
	"/faces/katipcelebi.svg",
	"/faces/kindi.svg",
	"/faces/lovelace.svg",
	"/faces/nightingale.svg",
	"/faces/noether.svg",
	"/faces/popper.svg",
	"/faces/shannon.svg",
	"/faces/sinan.svg",
	"/faces/turing.svg",
	"/fonts/OFL.txt",
	"/fonts/schibsted-grotesk-latin-ext.woff2",
	"/fonts/schibsted-grotesk-latin.woff2",
	"/health",
	"/history",
	"/machines",
	"/profiles",
	"/projects",
	"/sessions",
	"/settings",
	"/settings/keys",
	"/settings/publishing",
	"/settings/publishing/key",
	"/settings/publishing/on",
	"/settings/publishing/public",
	"/settings/publishing/readkey",
	"/settings/work",
	"/signin",
	"/workspaces",
}

// pinnedPrefixes are the prefix routes.
var pinnedPrefixes = []string{
	"/api/session/",
	"/api/state/session/",
	"/archived/",
	"/machines/",
	"/profiles/",
	"/projects/",
	"/session/",
	"/workers/",
	"/workspaces/",
}

// pinnedWrites are the POST templates, sorted (the order WriteTemplates lists them in is not a promise).
var pinnedWrites = []string{
	"/archived/policy",
	"/archived/{id}/delete",
	"/clone-key",
	"/login/link",
	"/login/link/confirm",
	"/login/off",
	"/login/on",
	"/login/settings",
	"/login/test",
	"/login/unlink/{id}",
	"/profiles/{name}",
	"/profiles/{name}/connect/{account}",
	"/profiles/{name}/connect/{account}/cancel",
	"/profiles/{name}/opencode",
	"/profiles/{name}/secrets/{secret}",
	"/projects",
	"/projects/{name}/limits",
	"/projects/{name}/onboard",
	"/projects/{name}/publish",
	"/projects/{name}/publish/forget",
	"/projects/{name}/publish/key",
	"/projects/{name}/publish/merge",
	"/projects/{name}/remove",
	"/publish/switch",
	"/publish/token",
	"/requests/agent/{id}/no",
	"/requests/agent/{id}/yes",
	"/requests/project/{id}/no",
	"/requests/project/{id}/yes",
	"/requests/workspace/{id}/no",
	"/requests/workspace/{id}/yes",
	"/settings/change",
	"/work-limits",
	"/workers/add",
	"/workers/{name}/extensions/approve",
	"/workspaces/{id}/agents/{agent}/archive",
	"/workspaces/{id}/clear-cache",
	"/workspaces/{id}/remove",
	"/workspaces/{id}/start",
	"/workspaces/{id}/stop",
	"/workspaces/{id}/stop-anyway",
}

// pinnedExactAll is every exact route the gate serves: the lines above and the scripts of the dashboard's table, sorted.
func pinnedExactAll() []string {
	all := append([]string{}, pinnedExact...)
	for _, s := range dashboard.ScriptNames() {
		all = append(all, "/"+s)
	}
	sort.Strings(all)
	return all
}

// sortedWrites is WriteTemplates() sorted.
func sortedWrites() []string {
	w := append([]string{}, WriteTemplates()...)
	sort.Strings(w)
	return w
}
