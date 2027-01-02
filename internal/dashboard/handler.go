package dashboard

import (
	"context"
	"embed"
	"fmt"
	"github.com/nevzatcirak/cirak/internal/access"
	"github.com/nevzatcirak/cirak/internal/i18n"
	"github.com/nevzatcirak/cirak/internal/owner"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"
	"unicode/utf8"
)

//go:embed assets/dashboard.css assets/dashboard-live.css assets/dashboard-sheet.css assets/dashboard-layout.css assets/dashboard-days.css assets/v6.css assets/dashboard-sheet.js assets/dashboard-pane.js assets/dashboard-agent-live.js assets/dashboard.js assets/dashboard-list.js assets/dashboard-detail.js assets/dashboard-audit.js assets/dashboard-extensions.js assets/dashboard-transcript.js assets/dashboard-profiles.js assets/dashboard-connections.js assets/dashboard-workspaces.js assets/dashboard-wsactions.js assets/dashboard-projects.js assets/dashboard-publish.js assets/dashboard-signin.js assets/dashboard-agents.js assets/dashboard-time.js assets/dashboard-merge.js assets/dashboard-archived.js assets/dashboard-remove.js assets/dashboard-publish-key.js assets/theme.js assets/fonts/schibsted-grotesk-latin.woff2 assets/fonts/schibsted-grotesk-latin-ext.woff2 assets/fonts/OFL.txt assets/faces/*.svg assets/scripts.tsv assets/dashboard-ask.js assets/dashboard-cleanup.js assets/dashboard-settings.js assets/dashboard-worklimits.js assets/dashboard-live.js
var assets embed.FS

// The script files (ADR-023 A1.6, D34): a shared core that every page loads and one script per page kind, loaded
// after it. Each of them is capped at 16 KiB and the sum of the four at 32 KiB (the tests pin both). The theme script
// (JS-2, slice S3b) is a fifth file with its own cap of 1 KiB: it is blocking in the head of every page, and the
// toggle it drives is in every top bar.
const (
	scriptCore   = "dashboard.js"
	scriptList   = "dashboard-list.js"
	scriptDetail = "dashboard-detail.js"
	scriptAudit  = "dashboard-audit.js"
	scriptTheme  = "theme.js"
	// scriptTranscript is the follow-live script of the transcript page (ADR-041 T5, Q5: within 6 KiB and the D34 caps).
	scriptTranscript = "dashboard-transcript.js"
	// scriptProfiles is the forms script of the harness profile pages (ADR-038 A2 HP1, D94 raised the sum to 40 KiB for it); no other page loads it.
	scriptProfiles = "dashboard-profiles.js"
	// scriptConnections is the script of the Connections part of a profile page (ADR-038 A4 CN6, D107): the Add a provider form and the Set the key buttons. It has a cap of its own (4 KiB,
	// maxConnectionsBytes) and is not part of the D94 sum; only the page of one profile loads it.
	scriptConnections = "dashboard-connections.js"
	// scriptWorkspaces is the script of the page of one workspace (ADR-038 A6 section 7, D112; WS-CLEAN-2): the Clear downloads button. It has a cap of its own (4 KiB) outside the
	// D94 sum, and the page loads it only when the button is there (a stopped workspace, the write socket on).
	scriptWorkspaces = "dashboard-workspaces.js"
	// scriptProjects is the script of the page of one project (LIMITS-FORM, ADR-022 A2 section 5.1): the limits form. It has a cap of its own (4 KiB) outside the D94 sum, and the page
	// loads it only when the form is there (the write surface on and a template to check against).
	scriptProjects = "dashboard-projects.js"
	// scriptSheet (LAYOUT-1, #3088, D248) opens a link marked data-sheet in a <dialog>: GET only, a cap of its own (4 KiB) outside the D94 sum.
	scriptSheet = "dashboard-sheet.js"
	// scriptPane (LAYOUT-1, D248) shows a Settings page beside the list on a wide screen; GET only, a cap of its own outside the D94 sum.
	scriptPane = "dashboard-pane.js"
	// scriptWsActions is the script of the Start, Stop and Stop anyway buttons of a workspace (STOP-BTN, task #2123), on the page of one workspace and on its row of the list. It has a cap of
	// its own (4 KiB) outside the D94 sum, and a page loads it only when a button is there (the workspaces socket on, a workspace the daemon says runs or is stopped).
	scriptWsActions = "dashboard-wsactions.js"
	// scriptPublish is the script of the Publishing card of the project pages (PUB-3, ADR-022 A3 section 14): the token form, the operator's switch, a project's switch and "Forget this branch".
	// It has a cap of its own (8 KiB, maxPublishBytes in the tests) outside the D94 sum, and a page loads it only when a form or button of the card is there (the write surface on, publishing
	// configured). No existing script's cap is changed.
	scriptPublish = "dashboard-publish.js"
	// scriptPublishKey (PROJECT-KEY, #2717) is the script of the key section of one project's Publishing card: the choice of the key, the project's own key and its removal. One POST each, textContent
	// only, a cap of its own (4 KiB, outside the D94 sum); a page loads it only when the section's form is on it.
	scriptPublishKey = "dashboard-publish-key.js"
	// scriptSignin is the script of the Sign-in page (LOGIN-L2b-page, D161): the test, on, off, link, confirm and unlink buttons. It has a cap of its own (8 KiB, maxSigninBytes in the tests)
	// outside the D94 sum, and the page loads it only when the buttons are there (the login socket on). No existing script's cap is changed.
	scriptSignin = "dashboard-signin.js"
	// scriptAgents is the script of the archive buttons of the agents card of one project's page (AGENT-ARCHIVE-BTN, ADR-022 A2 6): the typed name and the POST. It has a cap of its own
	// (4 KiB, maxWorkspacesBytes in the tests) outside the D94 sum, as D107, D112 and D162's, because the project page's own script is at its cap; the page loads it only when a button is there.
	scriptAgents = "dashboard-agents.js"
	// scriptTime (CONSOLE-S4) writes the <time data-loc> of Home and of an agent's page in the reader's own zone. A cap of its own (1 KiB, maxTimeBytes in the tests) outside the D94 sum, which the core script is at; a page loads it only when such a time is on it.
	scriptTime = "dashboard-time.js"
	// scriptMerge (MRG-2) is the script of the buttons of a request to merge (Home) and of the merging setting (the page of a project): one POST each, textContent only. A cap of its own (3 KiB,
	// maxMergeBytes in the tests) outside the D94 sum; a page loads it only when such a button or form is on it.
	scriptMerge = "dashboard-merge.js"
	// scriptAsk (CONFIRM-IN-PAGE, task #2751, D219 (7)) is the question beside a button that needs one: window.cirakAsk, used by the profile, workspace and Start/Stop scripts instead of a browser window. A cap of its own (2 KiB), outside the D94 sum.
	scriptAsk = "dashboard-ask.js"
	// scriptArchived is the script of the archive page's Delete button (ARCHIVE-DELETE, #2723): one POST, textContent only, a cap of its own (4 KiB, outside the D94 sum).
	scriptArchived = "dashboard-archived.js"
	// scriptRemove (PROJECT-REMOVE, D219 (8)) is the script of the page that takes a project off the list: one POST of `{}`, textContent only. A cap of its own (4 KiB, maxRemoveBytes in the tests)
	// outside the D94 sum; the page loads it only when its button is there.
	scriptRemove = "dashboard-remove.js"
	// scriptCleanup (CLEAN-UP-REQUEST, #2780) is the script of the Remove and No buttons of a request from Chat to clean something up: one POST of `{}`, textContent only. A cap of its own (4 KiB,
	// maxCleanupBytes in the tests) outside the D94 sum; Home loads it only when such a request waits.
	scriptCleanup = "dashboard-cleanup.js"
	// scriptWorkLimits (LIMITS-IN-CONSOLE, D228) is the script of the form of how long agents work: one POST of whole numbers (the common value on its Settings page, a project's own on its page),
	// textContent only, the words the form's own. A cap of its own (2 KiB, maxWorkLimitsBytes in the tests) outside the D94 sum, as D107, D112 and D162's; the page loads it only when the form is there.
	scriptWorkLimits = "dashboard-worklimits.js"
	// scriptSettings (SETTINGS-S5, task #2941) is the script of the Change of a setting: one POST of {"key","value"}, textContent only, the words the page's own (its language). A cap of its own
	// (4 KiB, its line in assets/scripts.tsv) outside the D94 sum; the page loads it only when a Change is on it.
	scriptSettings = "dashboard-settings.js"
)

// scriptFiles lists the four dashboard*.js scripts, in the order a page loads them at the end of its body.
var scriptFiles = []string{scriptCore, scriptList, scriptDetail, scriptAudit}

// allScripts is every script the server serves, in the order of the table (assets/scripts.tsv: one line each, sorted). Every route, every cap and every scan of the scripts runs over it.
var allScripts = scriptNames(scriptTable)

// contentSecurityPolicy is the ADR-023 section 3 policy, verbatim.
const contentSecurityPolicy = "default-src 'none'; script-src 'self'; style-src 'self'; img-src 'self'; connect-src 'self'; font-src 'self'; frame-ancestors 'none'; base-uri 'none'; form-action 'none'"

// DefaultHosts is the Host allowlist for the TCP transport (ADR-023 T3, T9).
var DefaultHosts = []string{"localhost", "127.0.0.1", "[::1]"}

// operatorMaxBytes bounds the rendered X-Cirak-Operator value (a GitHub login is at most 39 bytes). The dashboard also
// serves its own loopback/socket listener, where any caller can send the header, so the value is cut (R769 P3-2).
const operatorMaxBytes = 64

// operatorHeader is the gate's display-only identity header (ADR-031 section 3). The
// dashboard only reads it; the gate is the only writer.
const operatorHeader = "X-Cirak-Operator"

// personOf is the person an operator is (ADR-044): today the one owner, whoever the login; the people store (P2) replaces it.
var personOf = owner.OwnerOf

type operatorKey struct{}

func withOperator(ctx context.Context, operator string) context.Context {
	if len(operator) > operatorMaxBytes {
		cut := operatorMaxBytes
		for cut > 0 && !utf8.RuneStart(operator[cut]) {
			cut--
		}
		operator = operator[:cut]
	}
	return context.WithValue(ctx, operatorKey{}, operator)
}

func operatorFrom(ctx context.Context) string {
	v, _ := ctx.Value(operatorKey{}).(string)
	return v
}

// langHeader is the gate's one word for the page's language (LANG-1): "en" or "tr". The gate alone reads the cookie and Accept-Language and writes it; here it is only read, and a value
// that is not exactly on the closed list is English.
const langHeader = "X-Cirak-Lang"

type langKey struct{}

func withLang(ctx context.Context, tag string) context.Context {
	l := i18n.EN
	if i18n.Known(tag) {
		l = i18n.Lang(tag)
	}
	return context.WithValue(ctx, langKey{}, l)
}

// langFrom is the language of the request, English where none was set.
func langFrom(ctx context.Context) i18n.Lang {
	if l, ok := ctx.Value(langKey{}).(i18n.Lang); ok {
		return l
	}
	return i18n.EN
}

// requestBound is the per-request context bound of ADR-023 section 4.
const requestBound = 5 * time.Second

// Route is one entry of the route table. The table is the single source of
// truth for routing: a path that is not in it is 404, and a method that is not
// in Methods is 405.
type Route struct {
	Path    string
	Methods []string
	Handler http.Handler
	// Data marks a route that reads the data source: it counts against the limit of
	// concurrent data requests (limits.go). Every route counts against the in-flight limit.
	Data bool
	// Prefix routes every path under Path (which ends in "/") to Handler. The
	// handler validates the remainder itself. An exact route always wins.
	Prefix bool
}

// sessionPrefix is the detail route: GET /session/<harness>/<id>.
const sessionPrefix = "/session/"

var getHead = []string{http.MethodGet, http.MethodHead}

// Routes returns the route table. Slice 2 has the session list, the session
// detail and the two embedded assets; there is no other route and no method but
// GET and HEAD.
func Routes(src Source) []Route { return routes(src, Options{}) }

// Options are the optional parts of the handler. The zero value is the shipped
// behavior: the default redaction list is ON (D17 Q5) and the clock is time.Now.
type Options struct {
	// Redactor replaces the default redactor (the default list plus operator
	// patterns). Nil means the default list.
	Redactor *Redactor
	// Now is the cache clock; tests replace it.
	Now func() time.Time
	// Audit is the read-only audit feed (the ring of the tee handler). Nil means the
	// feed is not enabled: the audit pages say so and show nothing.
	Audit AuditSource
	// CodeToStarter lets the profile page draw a device code (ADR-038 A4 CN5) for the operator who started the flow, judged by X-Cirak-Operator. That header is trustworthy only on
	// the Unix socket the console gate dials (the gate rebuilds the request's headers and the socket's directory is the Bridge user's, 0700); on the dashboard's own TCP listener any
	// caller can send it. OpenWithOptions (and so Open) therefore sets this from the transport and ignores the caller's value; a handler built any other way draws no code.
	CodeToStarter bool
	// Label is the instance label of the top bar (CIRAK_DASHBOARD_LABEL); empty shows none.
	Label string
	// CodeLink builds the "Open in VS Code" deep link of a session's root (ADR-031 S5): it receives the roots of every session the
	// Source lists and the root of THIS session, and returns ok=false for anything it will not link. Nil means the feature is not
	// configured: the session page then shows neither the link nor the terminal commands.
	CodeLink func(admittedRoots []string, root string) (string, bool)
	// WorkspaceCodeLink (CONSOLE-S3b) builds the link to the browser editor of ONE workspace (code-server behind the gate, /w/<id>/); nil when the editor is not switched on. The page draws it only for
	// a workspace that runs.
	WorkspaceCodeLink func(id string) (string, bool)
	// SessionLink is CodeLink for one OpenCode session (ADR-037 S1): it also receives the harness and the harness-qualified ID of the listed
	// session and returns the deep link that carries them for the "Cirak attach" extension. Nil, or ok=false (a Claude session, an unusual ID),
	// leaves the folder-only CodeLink. It needs CodeLink to be set.
	SessionLink func(admittedRoots []string, root, harness, id string) (string, bool)
	// DataNotice returns the rows of the host checks shown on the Health page (the OpenCode data check, task #1090); nil shows none. It is called when
	// the page's model is rebuilt (every few seconds at most), so it must be cheap or cache.
	DataNotice func() []DataNotice
	// AgentWorkspaces are the directories that are the home of an agent (console.agent_workspaces, D78): sessions whose root is exactly one of them are
	// shown in an Agents section apart from the repositories. Empty: nothing changes.
	AgentWorkspaces []AgentWorkspace
	// Extensions is the read-only reader of the worker extension page (D85 item 4). Nil: the page says it is not enabled. It carries no write method.
	Extensions ExtensionsSource
	// Profiles is the read-only reader of the harness profile pages (ADR-038 A2 HP1). Nil: the pages say they are not enabled. It carries no write method and
	// no way to read a secret value.
	Profiles ProfilesSource
	// Workspaces is the read-only reader of the workspace pages (ADR-038 A6 TF1b). Nil (no docker provider): both routes answer 404 and the menu has no entry. It carries no
	// write method.
	Workspaces WorkspacesSource
	// Projects is the read-only reader of the project pages (LIMITS-FORM). Nil: both routes answer 404 and the menu has no entry. It carries no write method.
	Projects ProjectPagesSource
	// Live (LIVE-1, #3001) gives /api/state/live the steps of an agent; nil: the agents are listed with no steps. LiveMachine is the name of the machine this Bridge runs on, given out with each agent.
	Live        LiveSource
	LiveMachine string
	// LiveOpenCode (OPENCODE-LIVE, #3089, D250) gives the steps of an OpenCode session whose run Cirak started; nil: no OpenCode row on the live map.
	LiveOpenCode SessionLiveSource
	// History is the read-only reader of the History store (CONSOLE-S5, ADR-045). Nil: /history says the History is not kept. It carries no write method.
	History HistorySource
	// Signin is the read-only reader of the Sign-in page (LOGIN-L2b-page). Nil: the route answers 404 and the menu has no entry. It carries no write method.
	Signin LoginPageSource
	// SettingsList is the read-only list of the settings that can be changed without a second yes (SETTINGS-S4). Nil: the route answers 404. It carries no write method.
	SettingsList SettingsListSource
	// SettingsChangeOn says the Bridge's settings socket is open (SETTINGS-S5, task #2941): then a setting the list calls changeable has a Change on the page. Nil, or false: the list only reads.
	SettingsChangeOn func() bool
	// Archives is the read-only reader of the archived agents and their download (ARCHIVE-DOWNLOAD, D213). Nil: the routes answer 404. It carries no write method.
	Archives ArchivesSource
	// Machines is the read-only reader of the machine pages (CONSOLE-MACHINES; the second-machine slice fills it). Nil: both routes answer 404 and Settings has no Machines row. It carries no write method.
	Machines MachinesSource
	// WorkerAdd is the read-only reader of the add-worker page (D91, task #1448). Nil: the page says it is not enabled. It carries no write method.
	WorkerAdd WorkerAddSource
	// Logins is the read-only list of the Claude logins that ended (LOGIN-ENDED, #2951): Home says each once, whatever number of agents used it. Nil: Home says none.
	Logins LoginsSource
	// NamesFile (D270, #3263) is the record of the names of sessions: an absolute path in the Bridge's state directory, 0600. Empty: no record, the names are worked out as in #3245.
	NamesFile string
}

func routes(src Source, opts Options) []Route {
	d := newDash(src, opts)
	table := []Route{
		{Path: "/", Methods: getHead, Handler: d.overviewHandler(), Data: true},
		{Path: "/sessions", Methods: getHead, Handler: d.sessionsHandler(), Data: true},
		{Path: historyRoute, Methods: getHead, Handler: d.historyHandler(), Data: true},
		{Path: "/api/state/overview", Methods: getHead, Handler: d.overviewJSONHandler(), Data: true},
		{Path: sessionPrefix, Methods: getHead, Handler: d.detailHandler(), Prefix: true, Data: true},
		{Path: "/api/state", Methods: getHead, Handler: d.stateListHandler(), Data: true},
		{Path: statePrefix, Methods: getHead, Handler: d.stateDetailHandler(), Prefix: true, Data: true},
		{Path: apiSessionPrefix, Methods: getHead, Handler: d.timelineJSONHandler(), Prefix: true, Data: true},
		{Path: "/executions", Methods: getHead, Handler: d.executionsHandler(), Data: true},
		{Path: "/catalog", Methods: getHead, Handler: d.catalogRoute(), Data: true},
		{Path: "/health", Methods: getHead, Handler: d.healthHandler(), Data: true},
		{Path: "/api/state/executions", Methods: getHead, Handler: d.executionsJSONHandler(), Data: true},
		{Path: "/api/state/catalog", Methods: getHead, Handler: d.catalogJSONHandler(), Data: true},
		{Path: "/api/state/health", Methods: getHead, Handler: d.healthJSONHandler(), Data: true},
		{Path: liveRoute, Methods: getHead, Handler: d.liveJSONHandler(), Data: true},
		{Path: workersPrefix, Methods: getHead, Handler: d.extensionsHandler(), Prefix: true, Data: true},
		{Path: profilesRoute, Methods: getHead, Handler: d.profilesHandler(false), Data: true},
		{Path: profilesPrefix, Methods: getHead, Handler: d.profilesHandler(true), Prefix: true, Data: true},
		{Path: settingsRoute, Methods: getHead, Handler: d.settingsHandler(), Data: true},
		{Path: settingsKeysRoute, Methods: getHead, Handler: d.settingsKeysHandler(), Data: true},
		{Path: workRoute, Methods: getHead, Handler: d.workPageHandler(), Data: true},
		{Path: accountRoute, Methods: getHead, Handler: d.accountHandler(), Data: true},
		{Path: publishingRoute, Methods: getHead, Handler: d.publishingPageHandler("list"), Data: true},
		{Path: publishingKeyRoute, Methods: getHead, Handler: d.publishingPageHandler("key"), Data: true},
		{Path: publishingReadKeyRoute, Methods: getHead, Handler: d.publishingPageHandler("readkey"), Data: true},
		{Path: publishingOnRoute, Methods: getHead, Handler: d.publishingPageHandler("on"), Data: true},
		{Path: publishingPublicRoute, Methods: getHead, Handler: d.publishingPageHandler("public"), Data: true},
		{Path: projectsRoute, Methods: getHead, Handler: d.projectsHandler(false), Data: true},
		{Path: projectsPrefix, Methods: getHead, Handler: d.projectsHandler(true), Prefix: true, Data: true},
		{Path: workspacesRoute, Methods: getHead, Handler: d.workspacesHandler(false), Data: true},
		{Path: signinRoute, Methods: getHead, Handler: d.signinHandler(), Data: true},
		{Path: archivedRoute, Methods: getHead, Handler: d.archivedListHandler(), Data: true},
		{Path: archivedPrefix, Methods: getHead, Handler: d.archivedHandler(), Prefix: true, Data: true},
		{Path: machinesRoute, Methods: getHead, Handler: d.machinesHandler(false), Data: true},
		{Path: machinesPrefix, Methods: getHead, Handler: d.machinesHandler(true), Prefix: true, Data: true},
		{Path: workspacesPrefix, Methods: getHead, Handler: d.workspacesHandler(true), Prefix: true, Data: true},
		{Path: "/audit", Methods: getHead, Handler: d.auditPageHandler()},
		{Path: "/api/audit", Methods: getHead, Handler: d.auditJSONHandler()},
		{Path: "/dashboard.css", Methods: getHead, Handler: assetHandler("assets/dashboard.css", "text/css; charset=utf-8")},
		{Path: "/dashboard-live.css", Methods: getHead, Handler: assetHandler("assets/dashboard-live.css", "text/css; charset=utf-8")},     // LIVE-2: the live map's rules, linked by Home and (LIVE-3) by the agent's page
		{Path: "/dashboard-sheet.css", Methods: getHead, Handler: assetHandler("assets/dashboard-sheet.css", "text/css; charset=utf-8")},   // LAYOUT-1: the sheet's rules, linked by dashboard-sheet.js when it opens one
		{Path: "/dashboard-layout.css", Methods: getHead, Handler: assetHandler("assets/dashboard-layout.css", "text/css; charset=utf-8")}, // LAYOUT-2: Home, a project and an agent in the new layout (D248), linked by those pages
		{Path: "/v6.css", Methods: getHead, Handler: assetHandler("assets/v6.css", "text/css; charset=utf-8")},                             // LAYOUT-5 (D254): the look of the drawing, linked last on every page
		{Path: "/dashboard-days.css", Methods: getHead, Handler: assetHandler("assets/dashboard-days.css", "text/css; charset=utf-8")},     // LAYOUT-4: History days and Projects rows
	}
	// CONSOLE-S1 (D178): the typeface, served by the console itself with its licence; font-src 'self' is the CSP's only new word.
	table = append(table,
		Route{Path: "/fonts/schibsted-grotesk-latin.woff2", Methods: getHead, Handler: assetHandler("assets/fonts/schibsted-grotesk-latin.woff2", "font/woff2")},
		Route{Path: "/fonts/schibsted-grotesk-latin-ext.woff2", Methods: getHead, Handler: assetHandler("assets/fonts/schibsted-grotesk-latin-ext.woff2", "font/woff2")},
		Route{Path: "/fonts/OFL.txt", Methods: getHead, Handler: assetHandler("assets/fonts/OFL.txt", "text/plain; charset=utf-8")})
	// CONSOLE-S3: the agents' faces (docs/design/console-v4/faces), one file each, served by the console itself (img-src 'self').
	for _, f := range faceFiles() {
		table = append(table, Route{Path: "/faces/" + f, Methods: getHead, Handler: assetHandler("assets/faces/"+f, "image/svg+xml")})
	}
	for _, name := range allScripts {
		table = append(table, Route{Path: "/" + name, Methods: getHead, Handler: assetHandler("assets/"+name, "text/javascript; charset=utf-8")})
	}
	return table
}

func assetHandler(name, contentType string) http.Handler {
	data, err := assets.ReadFile(name)
	if err != nil {
		panic(fmt.Sprintf("dashboard: embedded asset %s missing: %v", name, err))
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", contentType)
		_, _ = w.Write(data)
	})
}

// NewHandler returns the dashboard handler. allowedHosts is the Host header
// allowlist for the TCP transport; nil or empty applies none (unix socket: the
// directory mode is the fence). Every response, including errors, carries the
// security headers; there are no CORS headers.
func NewHandler(src Source, allowedHosts []string) http.Handler {
	return NewHandlerOptions(src, allowedHosts, Options{})
}

// NewHandlerOptions is NewHandler with Options.
func NewHandlerOptions(src Source, allowedHosts []string, opts Options) http.Handler {
	if src == nil {
		src = NullSource{}
	}
	// ADR-031 S3: a Source that reads the audit ring for the timeline is handed the SAME read-only ring the audit pages use.
	if aa, ok := src.(interface{ UseAudit(AuditSource) }); ok && opts.Audit != nil {
		aa.UseAudit(opts.Audit)
	}
	table := map[string]Route{}
	var prefixes []Route
	for _, r := range routes(src, opts) {
		if r.Prefix {
			prefixes = append(prefixes, r)
			continue
		}
		table[r.Path] = r
	}
	lim := &limiter{}
	hosts := map[string]bool{}
	for _, h := range allowedHosts {
		hosts[strings.ToLower(h)] = true
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Content-Security-Policy", contentSecurityPolicy)
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Cache-Control", "no-store")
		if len(hosts) > 0 && !hosts[normalizeHost(r.Host)] {
			http.Error(w, "bad host", http.StatusBadRequest)
			return
		}
		// Origin (ADR-023 T3, T9): a request that carries an Origin must come from the
		// dashboard's own origin. With the TCP transport that is a host on the allowlist;
		// the unix socket has no browser origin at all, so any Origin is refused there.
		if o := r.Header.Get("Origin"); o != "" && !originAllowed(o, hosts) {
			http.Error(w, "bad origin", http.StatusForbidden)
			return
		}
		// Read-only by construction: any method but GET/HEAD is refused before
		// routing, whatever the path.
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			h.Set("Allow", "GET, HEAD")
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		route, ok := table[r.URL.Path]
		if !ok {
			for _, p := range prefixes {
				if strings.HasPrefix(r.URL.Path, p.Path) {
					route, ok = p, true
					break
				}
			}
		}
		if !ok {
			http.NotFound(w, r)
			return
		}
		if !methodIn(route.Methods, r.Method) {
			h.Set("Allow", strings.Join(route.Methods, ", "))
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		// Limits (ADR-023 section 4): never a queue. A request over a limit is refused at
		// once; the others run with the 5 s request bound.
		release, ok := lim.acquire(route.Data)
		if !ok {
			refuseBusy(w)
			return
		}
		defer release()
		ctx, cancel := context.WithTimeout(r.Context(), requestBound)
		defer cancel()
		ctx = withOperator(ctx, r.Header.Get(operatorHeader))
		ctx = withLang(ctx, r.Header.Get(langHeader))
		w.Header().Add("Vary", "Accept-Language, Cookie")         // a page depends on the language the gate chose from them; Cache-Control: no-store stays
		ctx = access.WithPerson(ctx, personOf(operatorFrom(ctx))) // ADR-044 P1: the person is decided once, here; the Source below filters by it
		// D17 Q7: archived sessions are hidden by default, with a filter. The filter is exactly
		// "archived=1", read here once for every data route; it only asks a Source to include
		// sessions its own authorization already lists.
		if r.URL.Query().Get("archived") == "1" {
			ctx = WithArchived(ctx)
		}
		route.Handler.ServeHTTP(w, r.WithContext(ctx))
	})
}

func originAllowed(origin string, hosts map[string]bool) bool {
	if len(hosts) == 0 {
		return false
	}
	u, err := url.Parse(origin)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil {
		return false
	}
	return hosts[normalizeHost(u.Host)]
}

func methodIn(methods []string, m string) bool {
	for _, x := range methods {
		if x == m {
			return true
		}
	}
	return false
}

// normalizeHost lower-cases a Host header and strips the port, keeping the
// brackets of an IPv6 literal so it compares with "[::1]".
func normalizeHost(host string) string {
	host = strings.ToLower(host)
	if h, _, err := net.SplitHostPort(host); err == nil {
		if strings.Contains(h, ":") {
			return "[" + h + "]"
		}
		return h
	}
	return host
}
