package console

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/nevzatcirak/cirak/internal/access"
	"github.com/nevzatcirak/cirak/internal/profiles"
	"github.com/nevzatcirak/cirak/internal/projects"
)

// ADR-033 S5 (D55 Q1): the gate's write surface. The amendment of ADR-031 invariant 1 and of the gate's "GET/HEAD only" rule is exactly this: GET and HEAD, plus
// the TWO templates below, proxied ONLY to the Bridge's dedicated projects socket (console.projects_socket): never to the dashboard socket and never to the
// admin socket. Every ADR-031 check stays (Host, secret, identity pair) and a POST adds, in this order: the exact Origin (required), the custom header
// X-Cirak-Console-Action: 1 and, when the browser sends it, Sec-Fetch-Site: same-origin (a simple HTML form cannot set the header; a cross-origin script cannot
// without a CORS preflight, and the gate sends no CORS header); no query; Content-Type exactly application/json; a body of at most 4 KiB; a strictly decoded
// body (no unknown or duplicate field). The upstream request is BUILT from the matched template and the validated body: no client header and no client byte
// outside the validated fields reaches the socket. A write surface exists only when a projects socket is configured; without one a POST is refused as before.

// The route templates of the write surface.
const (
	tmplRegister = "/projects"
	tmplOnboard  = "/projects/{name}/onboard"
	// tmplLimits (LIMITS-1, ADR-022 A2 section 5.1) sets one project's limits, proxied ONLY to console.projects_socket. The body is the six numbers (the five limits and, since SPLIT-1, max_workspaces), strictly decoded and re-encoded.
	tmplLimits = "/projects/{name}/limits"
	// tmplWorkLimits (LIMITS-IN-CONSOLE, D228) sets how long agents work for every project that has no value of its own, proxied ONLY to console.projects_socket. The body is `{"steps":n,"hours":n}`, strictly decoded and re-encoded.
	tmplWorkLimits = "/work-limits"
	// tmplRemove (PROJECT-REMOVE, D219 (8)) takes one project off the list, proxied ONLY to console.projects_socket. The body is exactly `{}`; the answer is rebuilt from closed fields.
	tmplRemove = "/projects/{name}/remove"
	// The six templates of a clean-up request's decision (CLEAN-UP-REQUEST, #2780), proxied ONLY to console.projects_socket. The kind is in the path so that the row of the yes is the row of the removal
	// itself (access.WriteRows). The body is exactly `{}`; the request is the one named in the path.
	tmplRequestYesAgent     = "/requests/agent/{id}/yes"
	tmplRequestNoAgent      = "/requests/agent/{id}/no"
	tmplRequestYesWorkspace = "/requests/workspace/{id}/yes"
	tmplRequestNoWorkspace  = "/requests/workspace/{id}/no"
	tmplRequestYesProject   = "/requests/project/{id}/yes"
	tmplRequestNoProject    = "/requests/project/{id}/no"
	// The sixteenth to eighteenth (PUB-3, ADR-022 A3 section 14): the publishing token form, the operator's switch and one project's switch, proxied ONLY to console.projects_socket with every
	// check of the S5 write surface. The token's value passes through the gate once, in the validated body, and is in no record, no audit line and no answer.
	tmplCloneKey       = "/clone-key"
	tmplPublishToken   = "/publish/token"
	tmplPublishSwitch  = "/publish/switch"
	tmplPublishProject = "/projects/{name}/publish"
	// tmplPublishForget is the nineteenth (PUB-3 part 2): "Forget this branch", the Bridge stops calling a branch it made its own. The branch on GitHub is not touched.
	tmplPublishForget = "/projects/{name}/publish/forget"
	// tmplPublishMerge (MRG-2, ADR-022 A4): the person's Merge or Decline of one request from Chat, proxied to the projects socket.
	tmplPublishMerge = "/projects/{name}/publish/merge"
	// tmplPublishKey (PROJECT-KEY, #2717, D211): one project's own publishing key: the choice (own or common), its value and its removal, proxied to the projects socket. The value is in no audit line.
	tmplPublishKey = "/projects/{name}/publish/key"
	// tmplApprove is the third template (D85 item 4, ADR-040 "As built"): approve the observed extension set of one worker, proxied ONLY to console.extensions_socket.
	tmplApprove = "/workers/{name}/extensions/approve"
	// tmplAddWorker is the fourth (D91, task #1448): add a worker, proxied ONLY to console.workers_socket.
	tmplAddWorker = "/workers/add"
	// tmplProfileFields and tmplProfileSecret are the fourth and fifth templates (ADR-038 A2 HP1): the non-secret fields of a profile and one of its secrets (set,
	// replace, delete), proxied ONLY to console.profiles_socket. The secret value passes through the gate once, in the validated body, and is in no record.
	tmplProfileFields = "/profiles/{name}"
	tmplProfileSecret = "/profiles/{name}/secrets/{secret}"
	// tmplProfileOpenCode is the seventh (ADR-038 A2 HP4): set or clear the profile's OpenCode body (references to secrets, never a value), proxied ONLY to console.profiles_socket.
	tmplProfileOpenCode = "/profiles/{name}/opencode"
	// tmplConnectStart and tmplConnectCancel are the eighth and ninth (ADR-038 A4 CN5, D100 item 3): start and cancel a connect of the profile's account, on the profiles socket
	// with the secret forms' checks. CN5 builds the one account `github` (the Bridge's device flow); `claude` and `claude_login` stay refused until CN3 and CN4 add their handlers.
	// The body is exactly `{}`: the account and the profile are in the path, and no link, code or token is ever in a request.
	tmplConnectStart  = "/profiles/{name}/connect/{account}"
	tmplConnectCancel = "/profiles/{name}/connect/{account}/cancel"

	// tmplWorkspaceStart and tmplWorkspaceStop are the tenth and eleventh (ADR-038 A6 TF1c): start and stop one workspace, proxied ONLY to console.workspaces_socket. The body is
	// exactly `{}`: the workspace is in the path (its closed ID shape) and nothing a client sends is read. Create, delete and wake have no template.
	tmplWorkspaceStart = "/workspaces/{id}/start"
	tmplWorkspaceStop  = "/workspaces/{id}/stop"
	// tmplWorkspaceClearCache is the twelfth (WS-CLEAN-2, ADR-038 A12 section 4): empty the download cache of one stopped workspace, proxied ONLY to console.workspaces_socket, the
	// body exactly `{}` as for start and stop. The page asks the person to confirm first and shows the size; the Bridge refuses a running workspace (workspace_busy).
	tmplWorkspaceClearCache = "/workspaces/{id}/clear-cache"
	// tmplWorkspaceStopAnyway is the fifteenth (STOP-BTN, task #2123): "Stop anyway", the stop of a workspace that the plain stop refused (workspace_busy) because of what is not the
	// Bridge's own (an attached exec, an old release's agent, an exec list the daemon cannot give). Proxied ONLY to console.workspaces_socket, the body exactly `{}`; the page asks twice,
	// and the Bridge never stops a run of its own by it (workspace_in_use).
	tmplWorkspaceStopAnyway = "/workspaces/{id}/stop-anyway"
	// tmplWorkspaceRemove is the thirteenth (WS-DELETE-2, ADR-038 A14 slice 3): remove one workspace (export, archive, delete), proxied ONLY to console.workspaces_socket, the body exactly
	// `{}`. The page makes the person read what is kept and what is lost and type the workspace's ID before it sends this; the Bridge checks everything again and no MCP tool reaches it.
	tmplWorkspaceRemove = "/workspaces/{id}/remove"
	// tmplWorkspaceArchiveAgent is AGENT-ARCHIVE's (ADR-022 A2 6, task #2264): archive ONE agent of a workspace (its export, its sessions archived, its directory removed), proxied ONLY to
	// console.workspaces_socket, the body exactly {"confirm":"<the agent's name>"} as the removal's (the person types the agent's name). The workspace and its other agents are untouched.
	tmplWorkspaceArchiveAgent = "/workspaces/{id}/agents/{agent}/archive"
	// tmplArchivedDelete is ARCHIVE-DELETE's (task #2723, D214): delete ONE archived export, proxied ONLY to console.workspaces_socket, the body exactly {"confirm":"<the archive's id>"}. The id is 12 hex digits and the only name in the request.
	tmplArchivedDelete = "/archived/{id}/delete"
	// tmplArchivedPolicy is the "Delete by itself" choice (task #2723, D214): the body exactly {"keep_days":0|90|365}, proxied ONLY to console.workspaces_socket.
	tmplArchivedPolicy = "/archived/policy"
	// tmplSettingsChange is SETTINGS-S5's (task #2941, D200, D202): one setting of the free class to one value, proxied ONLY to console.settings_socket. The body is exactly
	// {"key":"<the key>","value":<a boolean, an integer, a text or a list of texts>}, rebuilt from those two fields; the Bridge's Changer decides everything else (the closed list, the class,
	// the pin, the lock, a change that widens) and writes the values on its own audit line. The gate's line names the key, never a value.
	tmplSettingsChange = "/settings/change"

	// HeaderAction is the custom header every POST must carry, exactly once, with the value 1.
	HeaderAction = "X-Cirak-Console-Action"

	// writeBodyMax is the largest body the gate reads (the same 4 KiB the Bridge's handler enforces).
	writeBodyMax = 4 << 10
	// openCodeBodyMax is the larger bound of the one route whose body is a configuration (the schema allows 16 KiB of it); every other template keeps writeBodyMax.
	openCodeBodyMax = 20 << 10
	// answerMax bounds what the gate reads back from the projects socket.
	answerMax = 64 << 10

	projectsHost = "projects.invalid" // a placeholder authority: the transport dials the socket whatever the host is
)

// WriteTemplates lists the POST templates the gate serves, in a fixed order. A test pins that there are exactly nineteen (PUB-3 added the last four, on the projects socket): the others are the fifteen of before: the three project templates (projects
// socket: register, onboard and, since LIMITS-1, limits), the extension approval (extensions socket), the add-worker template (workers socket, D91), the five profile templates (profiles socket, ADR-038 A2 HP1, HP4 and
// A4 CN5) and the five workspace templates (workspaces socket, ADR-038 A6 TF1c, A12, A14 and STOP-BTN).
func WriteTemplates() []string {
	return []string{tmplRegister, tmplOnboard, tmplLimits, tmplApprove, tmplAddWorker, tmplProfileFields, tmplProfileSecret, tmplProfileOpenCode, tmplConnectStart, tmplConnectCancel, tmplWorkspaceStart, tmplWorkspaceStop,
		tmplWorkspaceClearCache, tmplWorkspaceRemove, tmplWorkspaceStopAnyway, tmplPublishToken, tmplPublishSwitch, tmplPublishProject, tmplPublishForget,
		tmplLoginTest, tmplLoginOn, tmplLoginOff, tmplLoginLink, tmplLoginConfirm, tmplLoginUnlink, tmplLoginSettings, tmplWorkspaceArchiveAgent, tmplPublishMerge, tmplCloneKey, tmplArchivedDelete, tmplRemove, tmplPublishKey, tmplArchivedPolicy, tmplWorkLimits, tmplSettingsChange,
		tmplRequestYesAgent, tmplRequestNoAgent, tmplRequestYesWorkspace, tmplRequestNoWorkspace, tmplRequestYesProject, tmplRequestNoProject}
}

// ProjectAudit is one gate-side audit record of the write surface (ADR-033 section 2): event project_register or project_onboard (project_console for a
// request that matched no template), the operator login (empty until the identity pair matched), the route template, the validated project name, the outcome
// (refused, accepted, upstream_error) and a closed reason (the gate's refusal word) or the closed error code and reason the projects socket answered with.
// Never a URL query, a header or a body value beyond the validated name.
type ProjectAudit struct {
	Event, Operator, Route, Project, Outcome, Code, Reason string
	// Workspace is the validated workspace ID of a workspace template (empty for every other); its Action is "start" or "stop".
	Workspace string
	// Worker is the validated worker name of the extension approval (empty for a project template).
	Worker string
	// Profile, Secret and Action are the validated names and the closed action of a profile change (never a value, a fingerprint or a body field).
	Profile, Secret, Action string
	// Names is the count of extension names the approval wrote (outcome accepted only; the Bridge's answer carries it).
	Names int
	// Setting is the validated key of a settings change (SETTINGS-S5); its old and new value are on the Bridge's settings line only (D202 DQ-SETTINGS-5).
	Setting string
}

func slogProjectAudit(a ProjectAudit) {
	attrs := []any{"event", a.Event, "source", "console_gate", "operator", a.Operator, "route", a.Route, "outcome", a.Outcome}
	if a.Event == "worker_extensions_approve" && a.Outcome == "accepted" {
		attrs = append(attrs, "names", a.Names)
	}
	for _, kv := range [][2]string{{"project", a.Project}, {"setting", a.Setting}, {"worker", a.Worker}, {"workspace", a.Workspace}, {"profile", a.Profile}, {"secret", a.Secret}, {"action", a.Action}, {"error_code", a.Code}, {"reason", a.Reason}} {
		if kv[1] != "" {
			attrs = append(attrs, kv[0], kv[1])
		}
	}
	slog.Info("project console gate", attrs...)
}

type writeTarget struct {
	path, template, event, name string
	query                       bool
	pub                         bool   // a publishing template: the projects socket, its own bodies
	ext                         bool   // the extension approval: its own socket, its own body
	add                         bool   // the add-worker action: its own socket, its own body
	prof                        bool   // a profile template: the profiles socket
	wsp                         bool   // a workspace template: the workspaces socket
	agent                       string // AGENT-ARCHIVE: the agent of tmplWorkspaceArchiveAgent, of the closed name shape
	rem                         bool   // PROJECT-REMOVE: the projects socket; the answer is rebuilt
	req                         bool   // CLEAN-UP-REQUEST: the decision of a request, the projects socket; name is the request's id, the answer is rebuilt
	login                       bool   // a login template: the login socket (LOGIN-L2b-2)
	set                         bool   // the settings template: the settings socket (SETTINGS-S5)
	secret                      string
}

// requestPath is a clean-up decision: the kind, the request's id (32 lower-case hex digits) and the word.
var requestPath = regexp.MustCompile(`^/requests/(agent|workspace|project)/([0-9a-f]{32})/(yes|no)$`)

// matchWrite matches the RAW request target against the two templates. The name of the onboard template is taken from the path only when it is a valid
// project name; the upstream path is built from it, never copied.
func matchWrite(raw string) (writeTarget, bool) {
	if raw == "" || raw[0] != '/' {
		return writeTarget{}, false
	}
	p, _, hasQuery := strings.Cut(raw, "?")
	if !cleanPath(p) {
		return writeTarget{}, false
	}
	if t, ok := loginTemplate(p); ok {
		return writeTarget{path: p, template: t, event: "login_" + loginAction(t), query: hasQuery, login: true}, true
	}
	switch p {
	case tmplPublishToken:
		return writeTarget{path: p, template: tmplPublishToken, event: "publish_token", query: hasQuery, pub: true}, true
	case tmplWorkLimits:
		return writeTarget{path: p, template: tmplWorkLimits, event: "work_limits", query: hasQuery}, true
	case tmplCloneKey: // CLONE-KEY: the key for reading private projects, written the way the publishing key is
		return writeTarget{path: p, template: tmplCloneKey, event: "clone_key", query: hasQuery, pub: true}, true
	case tmplPublishSwitch:
		return writeTarget{path: p, template: tmplPublishSwitch, event: "publish_switch", query: hasQuery, pub: true}, true
	case tmplSettingsChange:
		return writeTarget{path: p, template: tmplSettingsChange, event: "settings_change", query: hasQuery, set: true}, true
	}
	if rest, ok := strings.CutPrefix(p, profilesPrefix); ok {
		name, tail, hasTail := strings.Cut(rest, "/")
		if !profiles.ValidName(name) {
			return writeTarget{}, false
		}
		if !hasTail {
			return writeTarget{path: profilesPrefix + name, template: tmplProfileFields, event: "profile_fields", name: name, query: hasQuery, prof: true}, true
		}
		if tail == "opencode" {
			return writeTarget{path: profilesPrefix + name + "/opencode", template: tmplProfileOpenCode, event: "profile_opencode", name: name, query: hasQuery, prof: true}, true
		}
		if acct, ok := strings.CutPrefix(tail, "connect/"); ok {
			if acct == connectGitHub {
				return writeTarget{path: profilesPrefix + name + "/connect/" + acct, template: tmplConnectStart, event: "profile_connect", name: name, query: hasQuery, prof: true}, true
			}
			if acct == connectGitHub+"/cancel" {
				return writeTarget{path: profilesPrefix + name + "/connect/" + acct, template: tmplConnectCancel, event: "profile_connect_cancel", name: name, query: hasQuery, prof: true}, true
			}
			return writeTarget{}, false
		}
		if sec, ok := strings.CutPrefix(tail, "secrets/"); ok && profiles.ValidSecretName(sec) {
			return writeTarget{path: profilesPrefix + name + "/secrets/" + sec, template: tmplProfileSecret, event: "profile_secret", name: name, secret: sec, query: hasQuery, prof: true}, true
		}
		return writeTarget{}, false
	}
	if rest, ok := strings.CutPrefix(p, archivedPrefix); ok {
		if rest == "policy" {
			return writeTarget{path: tmplArchivedPolicy, template: tmplArchivedPolicy, event: "archive_policy", query: hasQuery, wsp: true}, true
		}
		if id, ok := strings.CutSuffix(rest, "/delete"); ok && archivedIDPattern.MatchString(id) {
			return writeTarget{path: archivedPrefix + id + "/delete", template: tmplArchivedDelete, event: "archive_delete", name: id, query: hasQuery, wsp: true}, true
		}
		return writeTarget{}, false
	}
	if rest, ok := strings.CutPrefix(p, workspacesPrefix); ok {
		id, verb, hasVerb := strings.Cut(rest, "/")
		if !hasVerb || !workspaceIDPattern.MatchString(id) {
			return writeTarget{}, false
		}
		switch verb {
		case "start":
			return writeTarget{path: workspacesPrefix + id + "/start", template: tmplWorkspaceStart, event: "workspace_start", name: id, query: hasQuery, wsp: true}, true
		case "stop":
			return writeTarget{path: workspacesPrefix + id + "/stop", template: tmplWorkspaceStop, event: "workspace_stop", name: id, query: hasQuery, wsp: true}, true
		case "clear-cache":
			return writeTarget{path: workspacesPrefix + id + "/clear-cache", template: tmplWorkspaceClearCache, event: "workspace_clear_cache", name: id, query: hasQuery, wsp: true}, true
		case "stop-anyway":
			return writeTarget{path: workspacesPrefix + id + "/stop-anyway", template: tmplWorkspaceStopAnyway, event: "workspace_stop_anyway", name: id, query: hasQuery, wsp: true}, true
		case "remove":
			return writeTarget{path: workspacesPrefix + id + "/remove", template: tmplWorkspaceRemove, event: "workspace_remove", name: id, query: hasQuery, wsp: true}, true
		}
		if a, ok := strings.CutPrefix(verb, "agents/"); ok {
			if agent, ok := strings.CutSuffix(a, "/archive"); ok && consoleAgentName.MatchString(agent) {
				return writeTarget{path: workspacesPrefix + id + "/agents/" + agent + "/archive", template: tmplWorkspaceArchiveAgent, event: "workspace_archive_agent", name: id, agent: agent, query: hasQuery, wsp: true}, true
			}
		}
		return writeTarget{}, false
	}
	if p == "/projects" {
		return writeTarget{path: "/projects", template: tmplRegister, event: "project_register", query: hasQuery}, true
	}
	if p == "/workers/add" {
		return writeTarget{path: "/workers/add", template: tmplAddWorker, event: "worker_add", query: hasQuery, add: true}, true
	}
	if rest, ok := strings.CutPrefix(p, workersPrefix); ok {
		if name, ok := strings.CutSuffix(rest, "/extensions/approve"); ok && workerNamePattern.MatchString(name) {
			return writeTarget{path: workersPrefix + name + "/extensions/approve", template: tmplApprove, event: "worker_extensions_approve", name: name, query: hasQuery, ext: true}, true
		}
	}
	if m := requestPath.FindStringSubmatch(p); m != nil {
		return writeTarget{path: p, template: "/requests/" + m[1] + "/{id}/" + m[3], event: "cleanup_decide", name: m[2], query: hasQuery, req: true}, true
	}
	if rest, ok := strings.CutPrefix(p, "/projects/"); ok {
		if name, ok := strings.CutSuffix(rest, "/onboard"); ok && projects.ValidName(name) == nil {
			return writeTarget{path: "/projects/" + name + "/onboard", template: tmplOnboard, event: "project_onboard", name: name, query: hasQuery}, true
		}
		if name, ok := strings.CutSuffix(rest, "/remove"); ok && projects.ValidName(name) == nil {
			return writeTarget{path: "/projects/" + name + "/remove", template: tmplRemove, event: "project_remove", name: name, query: hasQuery, rem: true}, true
		}
		if name, ok := strings.CutSuffix(rest, "/limits"); ok && projects.ValidName(name) == nil {
			return writeTarget{path: "/projects/" + name + "/limits", template: tmplLimits, event: "project_limits", name: name, query: hasQuery}, true
		}
		if name, ok := strings.CutSuffix(rest, "/publish"); ok && projects.ValidName(name) == nil {
			return writeTarget{path: "/projects/" + name + "/publish", template: tmplPublishProject, event: "project_publish", name: name, query: hasQuery, pub: true}, true
		}
		if name, ok := strings.CutSuffix(rest, "/publish/forget"); ok && projects.ValidName(name) == nil {
			return writeTarget{path: "/projects/" + name + "/publish/forget", template: tmplPublishForget, event: "project_publish_forget", name: name, query: hasQuery, pub: true}, true
		}
		if name, ok := strings.CutSuffix(rest, "/publish/key"); ok && projects.ValidName(name) == nil {
			return writeTarget{path: "/projects/" + name + "/publish/key", template: tmplPublishKey, event: "project_publish_key", name: name, query: hasQuery, pub: true}, true
		}
		if name, ok := strings.CutSuffix(rest, "/publish/merge"); ok && projects.ValidName(name) == nil {
			return writeTarget{path: "/projects/" + name + "/publish/merge", template: tmplPublishMerge, event: "project_publish_merge", name: name, query: hasQuery, pub: true}, true
		}
	}
	return writeTarget{}, false
}

// writeOn reports whether any write template is on.
func (g *Gate) writeOn() bool {
	return g.writeRT != nil || g.extRT != nil || g.profRT != nil || g.workRT != nil || g.wspRT != nil || g.logRT != nil || g.setRT != nil
}

// rtFor is the round tripper of one template: the projects socket for the two project templates, the extensions socket for the approval; nil when that
// template's socket is not configured.
func (g *Gate) rtFor(wt writeTarget) http.RoundTripper {
	if wt.add {
		return g.workRT
	}
	if wt.ext {
		return g.extRT
	}
	if wt.prof {
		return g.profRT
	}
	if wt.wsp {
		return g.wspRT
	}
	if wt.login {
		return g.logRT
	}
	if wt.set {
		return g.setRT
	}
	return g.writeRT
}

func (g *Gate) auditProject(a ProjectAudit) {
	if g.projectAudit != nil {
		g.projectAudit(a)
	}
}

// refuseWrite is refuse plus the project audit line of the refusal. The operator is empty until the identity pair has matched.
func (g *Gate) refuseWrite(w http.ResponseWriter, peer string, status int, reason string, countable bool, t target, a ProjectAudit) {
	a.Outcome, a.Reason = "refused", reason
	g.auditProject(a)
	g.refuse(w, peer, status, reason, countable, t)
}

// serveOtherMethod answers a method other than GET, HEAD and POST when the write surface is on.
func (g *Gate) serveOtherMethod(w http.ResponseWriter, r *http.Request, peer string) {
	w.Header().Set("Allow", "GET, HEAD, POST")
	a := ProjectAudit{Event: "project_console"}
	if wt, ok := matchWrite(r.RequestURI); ok {
		a.Event, a.Route, a.Project = wt.event, wt.template, wt.name
		if wt.prof {
			a.Project, a.Profile, a.Secret = "", wt.name, wt.secret
		}
		if wt.wsp {
			a.Project, a.Workspace, a.Action = "", wt.name, workspaceAction(wt)
		}
	}
	g.refuseWrite(w, peer, http.StatusMethodNotAllowed, "method", false, target{}, a)
}

var (
	closedCode   = regexp.MustCompile(`^[A-Z][A-Z_]{2,40}$`)
	closedReason = regexp.MustCompile(`^[a-z][a-z0-9_]{0,40}$`)
)

// servePost is the whole write path. It runs after the failure budget; nothing here calls an upstream before every check has passed.
func (g *Gate) servePost(w http.ResponseWriter, r *http.Request, peer string) {
	wt, ok := matchWrite(r.RequestURI)
	if ok && g.rtFor(wt) == nil {
		ok = false // a template whose socket is not configured does not exist
	}
	if !ok {
		a := ProjectAudit{Event: "project_console"}
		if _, readable := matchTarget(r); readable {
			// a path the dashboard serves for GET: the method is the refusal
			w.Header().Set("Allow", "GET, HEAD")
			g.refuseWrite(w, peer, http.StatusMethodNotAllowed, "method", false, target{}, a)
			return
		}
		g.refuseWrite(w, peer, http.StatusNotFound, "path", false, target{}, a)
		return
	}
	t := target{template: wt.template}
	a := ProjectAudit{Event: wt.event, Route: wt.template, Project: wt.name}
	if wt.ext {
		a.Project, a.Worker = "", wt.name
	}
	if wt.add || wt.req {
		a.Project = "" // a request's id is not a project's name: it is never in the line
	}
	if wt.prof {
		a.Project, a.Profile, a.Secret = "", wt.name, wt.secret
	}
	if wt.wsp {
		a.Project, a.Workspace, a.Action = "", wt.name, workspaceAction(wt)
	}
	// Gate 1: Host, then the exact Origin (required on a POST).
	host, ok := g.checkHost(r)
	if !ok {
		g.refuseWrite(w, peer, http.StatusForbidden, "host", true, t, a)
		return
	}
	if v := headerValues(r.Header, "Origin"); len(v) != 1 || v[0] != "https://"+host {
		g.refuseWrite(w, peer, http.StatusForbidden, "origin", true, t, a)
		return
	}
	// Gates 2 and 3: the shared secret, then the identity pair (or a session of the gate's own login).
	op, via, reason := g.authenticate(r)
	if reason != "" {
		g.refuseWrite(w, peer, http.StatusForbidden, reason, true, t, a)
		return
	}
	a.Operator = op
	t.operator = a.Operator
	// CSRF without a token store: the custom header, exactly once, and Sec-Fetch-Site when the browser sends it.
	if v := headerValues(r.Header, HeaderAction); len(v) != 1 || v[0] != "1" {
		g.refuseWrite(w, peer, http.StatusForbidden, "csrf", true, t, a)
		return
	}
	if v := headerValues(r.Header, "Sec-Fetch-Site"); len(v) > 1 || len(v) == 1 && v[0] != "same-origin" {
		g.refuseWrite(w, peer, http.StatusForbidden, "csrf", true, t, a)
		return
	}
	if wt.query {
		g.refuseWrite(w, peer, http.StatusBadRequest, "query", false, t, a)
		return
	}
	if v := headerValues(r.Header, "Content-Type"); len(v) != 1 || v[0] != "application/json" {
		g.refuseWrite(w, peer, http.StatusUnsupportedMediaType, "content_type", false, t, a)
		return
	}
	limit := int64(writeBodyMax)
	if wt.template == tmplProfileOpenCode {
		limit = openCodeBodyMax
	}
	if r.ContentLength > limit {
		g.refuseWrite(w, peer, http.StatusRequestEntityTooLarge, "body", false, t, a)
		return
	}
	var buf bytes.Buffer
	if r.Body != nil {
		if _, err := buf.ReadFrom(http.MaxBytesReader(w, r.Body, limit)); err != nil {
			status := http.StatusBadRequest
			var tooBig *http.MaxBytesError
			if errors.As(err, &tooBig) {
				status = http.StatusRequestEntityTooLarge
			}
			g.refuseWrite(w, peer, status, "body", false, t, a)
			return
		}
	}
	if wt.login {
		a.Action = loginAction(wt.template)
		if (wt.template == tmplLoginLink || wt.template == tmplLoginConfirm) && g.oidc == nil {
			g.refuseWrite(w, peer, http.StatusConflict, "link", false, t, a)
			return
		}
		if reason := loginProofRefusal(wt.template, via, buf.Bytes()); reason != "" {
			g.refuseWrite(w, peer, http.StatusForbidden, reason, false, t, a)
			return
		}
	}
	canonical, name, ok := canonicalBody(wt, buf.Bytes())
	if !ok {
		g.refuseWrite(w, peer, http.StatusBadRequest, "json", false, t, a)
		return
	}
	if wt.add {
		a.Worker = name // the validated worker name; the repository and the login source never enter the gate's audit line
	}
	if wt.prof {
		a.Action = profileAction(wt, buf.Bytes())
	}
	if wt.set {
		a.Setting, a.Action, name = name, "change", "" // the key, of the closed shape; never a project
	}
	if name != "" && !wt.ext && !wt.add && !wt.prof {
		a.Project = name
	}
	if wt.pub {
		a.Action = publishAction(wt, canonical)
	}
	if wt.rem {
		a.Action = "remove"
	}
	if wt.req {
		a.Action = "cleanup_" + strings.TrimPrefix(wt.template[strings.LastIndex(wt.template, "/")+1:], "/")
	}
	if !access.WriteAllowed(personOf(a.Operator), "", wt.template) { // ADR-044 slice P0: the one place that decides who acts
		g.refuseWrite(w, peer, http.StatusNotFound, "path", false, target{template: wt.template}, a)
		return
	}
	if wt.template == tmplLoginConfirm { // the gate's own: no socket, the pending link of this operator and browser
		g.journal(Access{Operator: a.Operator, Route: wt.template, Outcome: "allowed"})
		g.serveConfirm(w, r, a)
		return
	}
	g.journal(Access{Operator: a.Operator, Route: wt.template, Outcome: "allowed"})
	g.forwardWrite(w, r.Context(), wt, canonical, a)
}

// canonicalBody decodes the body with the projects package's own strict decoders and re-encodes it: the bytes the socket receives are the validated fields,
// in a fixed order, and nothing else the client sent.
func canonicalBody(wt writeTarget, raw []byte) (body []byte, project string, ok bool) {
	if wt.set {
		return decodeSettingsChange(raw)
	}
	if wt.login && wt.template == tmplLoginSettings {
		sb, ok := DecodeLoginSettings(raw)
		return EncodeLoginSettings(sb), "", ok
	}
	if wt.login {
		code, ok := DecodeLoginBody(raw)
		return encodeLoginBody(code), "", ok
	}
	if wt.template == tmplWorkspaceArchiveAgent {
		return removeBody(wt.agent), "", decodeRemoveConfirm(raw, wt.agent) // the agent's name, typed by the person, checked again by the Bridge
	}
	if wt.template == tmplArchivedPolicy {
		days, also, ok := decodeKeepDays(raw)
		if also == 0 { // the older body: agents alone
			return []byte(`{"keep_days":` + strconv.Itoa(days) + `}`), "", ok
		}
		return []byte(`{"keep_days":` + strconv.Itoa(days) + `,"also":` + strconv.Itoa(also) + `}`), "", ok
	}
	if wt.template == tmplArchivedDelete {
		return removeBody(wt.name), "", decodeRemoveConfirm(raw, wt.name) // the archive's id, typed by the person, checked again by the Bridge
	}
	if wt.template == tmplWorkspaceRemove {
		// D145 (FIX-2063): the removal alone has a body, exactly {"confirm":"<the workspace's ID>"}: the page sends what the person typed, and the Bridge checks it again
		return removeBody(wt.name), "", decodeRemoveConfirm(raw, wt.name)
	}
	if wt.rem || wt.req {
		return profiles.EncodeConnect(), "", profiles.DecodeConnect(raw) // exactly `{}`: the project, or the request, is in the path
	}
	if wt.wsp {
		// exactly `{}` (the strict decoder of the connect templates): the workspace is in the path, so nothing a client sends in the body is read
		return profiles.EncodeConnect(), "", profiles.DecodeConnect(raw)
	}
	if wt.prof {
		if wt.template == tmplProfileFields {
			req, ok := profiles.DecodeFields(raw)
			if !ok {
				return nil, "", false
			}
			b, err := profiles.EncodeFields(req)
			return b, "", err == nil
		}
		if wt.template == tmplConnectStart || wt.template == tmplConnectCancel {
			return profiles.EncodeConnect(), "", profiles.DecodeConnect(raw)
		}
		if wt.template == tmplProfileOpenCode {
			req, ok := profiles.DecodeOpenCode(raw)
			if !ok {
				return nil, "", false
			}
			b, err := profiles.EncodeOpenCode(req)
			return b, "", err == nil
		}
		req, ok := profiles.DecodeSecret(raw)
		if !ok {
			return nil, "", false
		}
		b, err := profiles.EncodeSecret(req)
		return b, "", err == nil
	}
	if wt.add {
		req, ok := DecodeWorkerAdd(raw)
		if !ok {
			return nil, "", false
		}
		b, err := json.Marshal(req)
		return b, req.Name, err == nil
	}
	if wt.ext {
		d, ok := decodeApprove(raw)
		if !ok {
			return nil, "", false
		}
		b, err := json.Marshal(struct {
			Digest string `json:"digest"`
		}{d})
		return b, "", err == nil
	}
	switch wt.template {
	case tmplPublishToken, tmplCloneKey:
		req, reason := projects.DecodePublishToken(raw)
		return projects.EncodePublishToken(req), "", reason == ""
	case tmplPublishSwitch:
		req, reason := projects.DecodePublishSwitch(raw)
		return projects.EncodePublishSwitch(req), "", reason == ""
	case tmplPublishProject:
		req, reason := projects.DecodePublishProject(raw)
		return projects.EncodePublishProject(req), "", reason == ""
	case tmplPublishForget:
		req, reason := projects.DecodePublishForget(raw)
		return projects.EncodePublishForget(req), "", reason == ""
	case tmplPublishMerge:
		req, reason := projects.DecodePublishMerge(raw)
		return projects.EncodePublishMerge(req), "", reason == ""
	case tmplPublishKey:
		req, reason := projects.DecodePublishKey(raw)
		return projects.EncodePublishKey(req), "", reason == ""
	}
	if wt.template == tmplWorkLimits {
		w, reason := projects.DecodeWorkLimits(raw)
		if reason != "" {
			return nil, "", false
		}
		return projects.EncodeWorkLimits(w), "", true
	}
	if wt.template == tmplLimits {
		l, work, reason := projects.DecodeLimitsBody(raw)
		if reason != "" {
			return nil, "", false
		}
		return projects.EncodeLimitsBody(l, work), "", true // the shape of the body stays: six fields leave how long agents work as it is, eight set it
	}
	if wt.template == tmplOnboard {
		key, reason := projects.DecodeOnboard(raw)
		if reason != "" {
			return nil, "", false
		}
		b, err := json.Marshal(struct {
			Key string `json:"idempotency_key"`
		}{key})
		return b, "", err == nil
	}
	req, reason := projects.DecodeRegister(raw)
	if reason != "" {
		return nil, "", false
	}
	b, err := json.Marshal(req)
	return b, req.Name, err == nil
}

// workspaceAction is the closed action word of a workspace template.
func workspaceAction(wt writeTarget) string {
	switch wt.template {
	case tmplWorkspaceStop:
		return "stop"
	case tmplWorkspaceClearCache:
		return "clear_cache"
	case tmplWorkspaceStopAnyway:
		return "stop_anyway"
	case tmplWorkspaceRemove:
		return "remove"
	case tmplWorkspaceArchiveAgent:
		return "archive_agent"
	case tmplArchivedDelete:
		return "archive_delete"
	case tmplArchivedPolicy:
		return "archive_policy"
	}
	return "start"
}

// profileAction is the closed action word of an already validated body: "update" for the fields route, set, replace or delete for a secret.
// connectGitHub is the one account CN5 builds; the other two ids of A4 3.4 stay unmatched (a 404) until their slices exist.
const connectGitHub = "github"

func profileAction(wt writeTarget, raw []byte) string {
	if wt.template == tmplProfileFields {
		return "update"
	}
	if wt.template == tmplConnectStart {
		return "connect_github"
	}
	if wt.template == tmplConnectCancel {
		return "connect_cancel"
	}
	if wt.template == tmplProfileOpenCode {
		if req, ok := profiles.DecodeOpenCode(raw); ok && req.Body == nil {
			return "opencode_clear"
		}
		return "opencode"
	}
	if req, ok := profiles.DecodeSecret(raw); ok {
		return string(req.Action)
	}
	return ""
}

var approveDigest = regexp.MustCompile(`^[0-9a-f]{64}$`)

// decodeApprove decodes the approval body strictly: exactly one object with exactly one field, "digest", a string of 64 lower-case hex digits, and nothing after it
// (no unknown field, no duplicate field, no trailing data).
func decodeApprove(raw []byte) (string, bool) {
	// F4 of the review of #1349: a JSON escape could spell a key or a value ("dig\u0065st") past the duplicate check below. A body of this shape never holds a
	// backslash, so any backslash is refused.
	if bytes.IndexByte(raw, '\\') >= 0 {
		return "", false
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	var v struct {
		Digest *string `json:"digest"`
	}
	if dec.Decode(&v) != nil || v.Digest == nil || !approveDigest.MatchString(*v.Digest) {
		return "", false
	}
	if _, err := dec.Token(); err != io.EOF {
		return "", false
	}
	// a duplicate "digest" key would decode as the last one: refuse any body that is not the canonical single-field object
	var probe map[string]json.RawMessage
	if json.Unmarshal(raw, &probe) != nil || len(probe) != 1 || bytes.Count(raw, []byte(`"digest"`)) != 1 {
		return "", false
	}
	return *v.Digest, true
}

func (g *Gate) forwardWrite(w http.ResponseWriter, ctx context.Context, wt writeTarget, body []byte, a ProjectAudit) {
	timeout := 60 * time.Second
	if wt.wsp {
		timeout = workspaceActionTimeout // the longest of the three: a start waits for the health check (60 s), a stop for the daemon, a clear for the cleaner (3 min)
	}
	if wt.template == tmplWorkspaceRemove || wt.template == tmplWorkspaceArchiveAgent {
		timeout = workspaceRemoveTimeout // the export's bound
	}
	if wt.template == tmplRemove {
		timeout = projectRemoveTimeout // the archive of the clone comes first
	}
	if wt.req {
		timeout = workspaceRemoveTimeout // a yes may be the removal of a workspace: the export's bound
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	out, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://"+projectsHost+wt.path, bytes.NewReader(body))
	if err != nil {
		g.upstreamFailed(w, a)
		return
	}
	out.Header = http.Header{}
	out.Header.Set("Content-Type", "application/json")
	out.Header.Set(HeaderOperator, a.Operator)
	out.ContentLength = int64(len(body))
	client := &http.Client{Transport: g.rtFor(wt), CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := client.Do(out)
	if err != nil {
		g.upstreamFailed(w, a)
		return
	}
	defer resp.Body.Close()
	answer, err := io.ReadAll(io.LimitReader(resp.Body, answerMax+1))
	if err != nil || len(answer) > answerMax || resp.StatusCode < 200 || resp.StatusCode > 599 {
		g.upstreamFailed(w, a)
		return
	}
	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		a.Outcome = "accepted"
	} else {
		a.Outcome = "refused"
		var e struct {
			Code   string `json:"error_code"`
			Reason string `json:"reason"`
		}
		if json.Unmarshal(answer, &e) == nil {
			if closedCode.MatchString(e.Code) {
				a.Code = e.Code
			}
			if closedReason.MatchString(e.Reason) {
				a.Reason = e.Reason
			}
		}
	}
	if wt.prof {
		// the answer of the profiles socket is rebuilt from its closed fields: nothing else the socket said reaches the browser or the audit
		answer = cleanProfileAnswer(resp.StatusCode, answer)
	}
	if wt.login {
		answer = cleanLoginAnswer(resp.StatusCode, answer) // the ticket of a test or a link is the only value that passes; the code never does
		if wt.template == tmplLoginLink && a.Outcome == "accepted" {
			// the link ticket is bound to this browser and this operator: the cookie below is what the link route asks for (FIX-2234)
			var t struct {
				Ticket string `json:"ticket"`
			}
			if g.oidc == nil || json.Unmarshal(answer, &t) != nil || t.Ticket == "" {
				g.upstreamFailed(w, a)
				return
			}
			bind, ok := g.oidc.newPending(a.Operator, t.Ticket)
			if !ok {
				g.upstreamFailed(w, a)
				return
			}
			http.SetCookie(w, &http.Cookie{Name: linkCookie, Value: bind, Path: "/", MaxAge: int(pendingLinkTTL / time.Second), Secure: true, HttpOnly: true, SameSite: http.SameSiteLaxMode})
		}
	}
	if wt.rem {
		answer = cleanRemoveAnswer(resp.StatusCode, answer)
	}
	if wt.req {
		answer = cleanRequestAnswer(resp.StatusCode, answer)
	}
	if wt.set {
		answer = cleanSettingsAnswer(resp.StatusCode, answer)
	}
	if wt.wsp || wt.pub {
		// a publishing answer is rebuilt the same way: `{}` for a success, only the closed code and reason for a refusal; nothing the socket said beyond that reaches the browser (a token form must never echo)
		answer = cleanWorkspaceAnswer(resp.StatusCode, answer)
	}
	if wt.ext && a.Outcome == "accepted" {
		var ok struct {
			Names int `json:"names"`
		}
		if json.Unmarshal(answer, &ok) == nil && ok.Names > 0 && ok.Names <= 1024 { // an out-of-range or missing count is logged as 0, never trusted
			a.Names = ok.Names
		}
	}
	g.auditProject(a)
	setSecurityHeaders(w.Header())
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Content-Length", strconv.Itoa(len(answer)))
	w.WriteHeader(resp.StatusCode)
	_, _ = w.Write(answer)
}

// workspaceActionTimeout bounds one workspace action at the gate: longer than the Bridge's own bound for a start (3 minutes), so the gate never hangs up on a start that is
// still inside it.
const workspaceActionTimeout = 4 * time.Minute

// workspaceRemoveTimeout bounds a removal at the gate: longer than the Bridge's own bound (admin.WorkspaceRemoveTimeout, 50 minutes: the export, then the delete), so that the gate never hangs
// up on a removal that is still inside it. The console server's own write timeout is shorter (60 s): a browser may lose the answer of a long removal while the Bridge finishes it, and the
// page then tells the person to reload (the removal does not depend on the browser).
const workspaceRemoveTimeout = 55 * time.Minute

// projectRemoveTimeout bounds the removal of a project at the gate: a little longer than the Bridge's own bound (projects.RemoveTimeout, 10 minutes: the archive of the clone, then the removal).
const projectRemoveTimeout = 12 * time.Minute

// cleanWorkspaceAnswer keeps, of the answer of the workspaces socket, nothing for a success (the page reloads and reads the state itself) and only the closed error_code and
// reason for a refusal.
// cleanRemoveAnswer rebuilds the answer of a project's removal from closed fields: for a success only `removed`, the stamp of the archive (a UTC time) and the closed word of what became of the clone, for a refusal only the closed
// code and reason and, for workspaces_exist, the names of the workspaces and agents, each of the closed name shape and at most twenty.
func cleanRemoveAnswer(status int, answer []byte) []byte {
	var in struct {
		Code      string   `json:"error_code"`
		Reason    string   `json:"reason"`
		Removed   bool     `json:"removed"`
		Archive   string   `json:"archive"`
		CloneKept string   `json:"clone_kept"`
		Names     []string `json:"names"`
	}
	_ = json.Unmarshal(answer, &in)
	out := map[string]any{}
	if status >= 200 && status < 300 {
		out["removed"] = true
		if in.CloneKept == "clone_kept_failed" {
			out["clone_kept"] = in.CloneKept
		}
		if removeStampShape.MatchString(in.Archive) {
			out["archive"] = in.Archive
		}
		b, _ := json.Marshal(out)
		return b
	}
	if closedCode.MatchString(in.Code) {
		out["error_code"] = in.Code
	}
	if closedReason.MatchString(in.Reason) {
		out["reason"] = in.Reason
		if in.Reason == "workspaces_exist" {
			names := []string{}
			for _, n := range in.Names {
				if len(names) < 20 && removeNameShape.MatchString(n) {
					names = append(names, n)
				}
			}
			out["names"] = names
		}
	}
	b, _ := json.Marshal(out)
	return b
}

// cleanRequestAnswer rebuilds the answer of a decision from closed fields: for a success the state of the request and the closed word that ended it; for a refusal only the closed code and reason.
func cleanRequestAnswer(status int, answer []byte) []byte {
	var in struct {
		Code, Reason, State, Word string
	}
	var raw struct {
		Code   string `json:"error_code"`
		Reason string `json:"reason"`
		State  string `json:"state"`
		Word   string `json:"word"`
	}
	_ = json.Unmarshal(answer, &raw)
	in.Code, in.Reason, in.State, in.Word = raw.Code, raw.Reason, raw.State, raw.Word
	out := map[string]any{}
	if status >= 200 && status < 300 {
		if closedReason.MatchString(in.State) {
			out["state"] = in.State
		}
		if closedReason.MatchString(in.Word) {
			out["word"] = in.Word
		}
	} else {
		if closedCode.MatchString(in.Code) {
			out["error_code"] = in.Code
		}
		if closedReason.MatchString(in.Reason) {
			out["reason"] = in.Reason
		}
	}
	b, _ := json.Marshal(out)
	return b
}

var removeStampShape = regexp.MustCompile(`^[0-9]{8}T[0-9]{6}Z$`)

var removeNameShape = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)

func cleanWorkspaceAnswer(status int, answer []byte) []byte {
	if status >= 200 && status < 300 {
		return []byte("{}")
	}
	var in struct {
		Code   string          `json:"error_code"`
		Reason string          `json:"reason"`
		Detail json.RawMessage `json:"detail"`
	}
	_ = json.Unmarshal(answer, &in)
	out := map[string]any{}
	if closedCode.MatchString(in.Code) {
		out["error_code"] = in.Code
	}
	if closedReason.MatchString(in.Reason) {
		out["reason"] = in.Reason
		if in.Reason == "workspace_quota" {
			if d := cleanQuotaDetail(in.Detail); d != nil {
				out["detail"] = d
			}
		}
	}
	b, _ := json.Marshal(out)
	return b
}

// cleanQuotaDetail keeps of a workspace_quota refusal's detail only its closed kind and the closed whole numbers of that kind, each from 0 to a billion: nothing else the socket said (START-SPACE).
func cleanQuotaDetail(raw json.RawMessage) map[string]any {
	var in map[string]json.RawMessage
	if len(raw) == 0 || json.Unmarshal(raw, &in) != nil {
		return nil
	}
	var kind string
	if json.Unmarshal(in["quota"], &kind) != nil {
		return nil
	}
	fields := map[string][]string{"free": {"free_gib", "need_gib"}, "starts": {"max"}, "count": {"count", "max"}}[kind]
	if fields == nil {
		return nil
	}
	out := map[string]any{"quota": kind}
	for _, f := range fields {
		var n int64
		dec := json.NewDecoder(bytes.NewReader(in[f]))
		dec.UseNumber()
		var num json.Number
		if len(in[f]) == 0 || in[f][0] < '0' || in[f][0] > '9' || dec.Decode(&num) != nil { // a number token only: never a quoted one
			return nil
		}
		v, err := num.Int64()
		if err != nil || v < 0 || v > 1_000_000_000 {
			return nil
		}
		n = v
		out[f] = n
	}
	if kind == "free" {
		var b bool
		if json.Unmarshal(in["for_start"], &b) == nil && b {
			out["for_start"] = true
		}
	}
	return out
}

var fingerprintShape = regexp.MustCompile(`^[0-9a-f]{8}$`)

// cleanProfileAnswer keeps, of the answer of the profiles socket, only the closed fields: version and fingerprint for a success, error_code and reason for a refusal.
func cleanProfileAnswer(status int, answer []byte) []byte {
	var in struct {
		Version     int    `json:"version"`
		Fingerprint string `json:"fingerprint"`
		Code        string `json:"error_code"`
		Reason      string `json:"reason"`
	}
	_ = json.Unmarshal(answer, &in)
	out := map[string]any{}
	if status >= 200 && status < 300 {
		if in.Version > 0 && in.Version < 1<<30 {
			out["version"] = in.Version
		}
		if fingerprintShape.MatchString(in.Fingerprint) {
			out["fingerprint"] = in.Fingerprint
		}
	} else {
		if closedCode.MatchString(in.Code) {
			out["error_code"] = in.Code
		}
		if closedReason.MatchString(in.Reason) {
			out["reason"] = in.Reason
		}
	}
	b, _ := json.Marshal(out)
	return b
}

func (g *Gate) upstreamFailed(w http.ResponseWriter, a ProjectAudit) {
	a.Outcome = "upstream_error"
	g.auditProject(a)
	setSecurityHeaders(w.Header())
	http.Error(w, "bad gateway", http.StatusBadGateway)
}

// removeBody is the one body of the removal template: the workspace's own ID as the confirmation, in this fixed form.
func removeBody(id string) []byte { return []byte(`{"confirm":"` + id + `"}`) }

// decodeRemoveConfirm is true for exactly {"confirm":"<id>"} (one key, once, a string equal to id, nothing after it): a missing, another or an extra value is refused.
func decodeRemoveConfirm(raw []byte, id string) bool {
	var v struct {
		Confirm *string `json:"confirm"`
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if dec.Decode(&v) != nil || v.Confirm == nil || *v.Confirm != id || bytes.Count(raw, []byte(`"confirm"`)) != 1 {
		return false
	}
	var rest json.RawMessage
	return dec.Decode(&rest) == io.EOF // nothing but the object
}

// publishAction is the closed action word of an already validated publishing body: set or clear for the token, on or off for a switch. Never a value.
func publishAction(wt writeTarget, canonical []byte) string {
	if wt.template == tmplPublishForget {
		return "forget"
	}
	if wt.template == tmplPublishMerge { // MRG-2: "merge" or "decline", the person's word (the request's id is never in the audit)
		if req, reason := projects.DecodePublishMerge(canonical); reason == "" {
			return req.Action
		}
		return ""
	}
	if wt.template == tmplPublishToken || wt.template == tmplCloneKey {
		if req, reason := projects.DecodePublishToken(canonical); reason == "" {
			return req.Action
		}
		return ""
	}
	if wt.template == tmplPublishKey { // PROJECT-KEY: own, common, set or clear; never the value
		if req, reason := projects.DecodePublishKey(canonical); reason == "" {
			return req.Action
		}
		return ""
	}
	on := false
	if wt.template == tmplPublishSwitch {
		req, reason := projects.DecodePublishSwitch(canonical)
		on = reason == "" && req.On
	} else {
		req, reason := projects.DecodePublishProject(canonical)
		on = reason == "" && req.On
	}
	if on {
		return "on"
	}
	return "off"
}

// consoleAgentName is an agent's name (ADR-022 A2 2.1): the only names tmplWorkspaceArchiveAgent matches.
var consoleAgentName = regexp.MustCompile(`^[a-z][a-z0-9-]{0,15}$`)

// decodeKeepDays reads exactly {"keep_days":N} or {"keep_days":N,"also":M} with N one of 0, 90 and 365 (the choices of "Delete by itself") and M one of 0 to 3 (which kinds besides agents it covers:
// 1 workspaces, 2 projects; absent is 0): any other field, number, text or a second document is refused.
func decodeKeepDays(raw []byte) (days, also int, ok bool) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	var v struct {
		KeepDays *int `json:"keep_days"`
		Also     *int `json:"also"`
	}
	if err := dec.Decode(&v); err != nil || v.KeepDays == nil || dec.More() {
		return 0, 0, false
	}
	if v.Also != nil {
		if *v.Also < 0 || *v.Also > 3 {
			return 0, 0, false
		}
		also = *v.Also
	}
	switch *v.KeepDays {
	case 0, 90, 365:
		return *v.KeepDays, also, true
	}
	return 0, 0, false
}
