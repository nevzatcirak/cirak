package main

// ADR-038 A6 TF1c: the Bridge's half of the console's workspace start and stop. The dedicated workspaces socket (console.workspaces_socket) has FOUR templates,
// POST /workspaces/{id}/start, POST /workspaces/{id}/stop and (WS-CLEAN-2, ADR-038 A12 section 4) POST /workspaces/{id}/clear-cache and (WS-DELETE-2, ADR-038 A14 slice 3) POST /workspaces/{id}/remove, and nothing else: no create, no wake, no
// wake, no page. It asks the lifecycle manager (wslife.Manager.StartNow, StopNow and ClearCache), which keeps the start cap, the health check, the busy refusal, the workspace's
// lock and its own transition audit lines. Everything the socket says is a closed word. No MCP tool reaches
// it, and the Claude deny list names its directory (it changes what runs on the host as the Bridge's user).

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"github.com/nevzatcirak/cirak/internal/archives"
	"io"
	"log"
	"log/slog"
	"net"
	"net/http"
	"os"
	"regexp"
	"strconv"
	"time"

	"github.com/nevzatcirak/cirak/internal/admin"
	"github.com/nevzatcirak/cirak/internal/console"
	"github.com/nevzatcirak/cirak/internal/profiles"
	"github.com/nevzatcirak/cirak/internal/reasontext"
	"github.com/nevzatcirak/cirak/internal/workspace"
)

// workspaceActor is the whole of what the socket may ask: the five calls of the lifecycle manager. It has no delete, no wake and no create. ClearCache empties the download
// cache of a STOPPED workspace (the provider refuses a running one, workspace_busy) and nothing else of it.
type workspaceActor interface {
	StartNow(ctx context.Context, id workspace.ID) error
	StopNow(ctx context.Context, id workspace.ID) error
	StopAnyway(ctx context.Context, id workspace.ID) error
	ClearCache(ctx context.Context, id workspace.ID) error
	// Remove is the removal of A14 (WS-DELETE-2): export, archive, delete. The socket asks it only for the console's remove template, which the console sends after its confirmation page.
	Remove(ctx context.Context, id workspace.ID) error
	// ArchiveAgent is AGENT-ARCHIVE (ADR-022 A2 6): the export of one agent, its sessions archived, its directory removed; the workspace and its other agents untouched.
	ArchiveAgent(ctx context.Context, id workspace.ID, agent string) error
}

// workspacesAudit is one AUDIT line of an action (ADR-033 section 2 shape): who, which workspace, its template, the closed action, the outcome and a closed reason. Never a path, a
// container, a daemon text or a body.
type workspacesAudit struct {
	Operator, Workspace, Template, Action, Outcome, Reason string
	Agent                                                  string // the agent of archive_agent (the path's closed name), "" for every other action
	Archive                                                string // the archive id (12 hex) of archive_delete, "" for every other action
}

func slogWorkspacesAudit(a workspacesAudit) {
	attrs := []any{"event", "workspace_action", "source", "console_socket", "operator", a.Operator, "workspace", a.Workspace, "action", a.Action, "outcome", a.Outcome}
	for _, kv := range [][2]string{{"archive", a.Archive}, {"agent", a.Agent}, {"template", a.Template}, {"reason", a.Reason}} {
		if kv[1] != "" {
			attrs = append(attrs, kv[0], kv[1])
		}
	}
	slog.Info("workspace console", attrs...)
}

type workspacesService struct {
	actor    workspaceActor
	audit    func(workspacesAudit)
	userGate func() (word, detail string)
	// template names the record's template for the audit line; "" when it cannot be read (the line then has none).
	template func(context.Context, workspace.ID) string
	// deleteArchive removes one archived export (ARCHIVE-DELETE, #2723); nil: the route is off. It is given the id of the closed shape and nothing else.
	deleteArchive func(id string) error
	// setKeepDays sets the choice "Delete by itself" (0, 90 or 365 days); nil: the route is off.
	setKeepDays func(days, also int) error
}

// workspacesServiceFromEnv is nil, never a typed nil, without a docker runtime and its lifecycle manager: a workspace cannot be started by a Bridge that has none.
func workspacesServiceFromEnv(env func(string) string, rt *workspaceRuntime) *workspacesService {
	actor := rt.Actions()
	if actor == nil {
		return nil
	}
	svc := &workspacesService{actor: actor, audit: slogWorkspacesAudit, userGate: prodWorkspacesGate(env, os.Geteuid(), prodProcNet, containerPID)}
	svc.template = registryTemplate(rt.Registry().Get)
	if dir := rt.artifactDir; dir != "" {
		svc.deleteArchive = func(id string) error { return archives.Delete(dir, id) } // the hook below forgets what the record kept of the agent (HOME-WORDS), for the button and the age rule alike
		svc.setKeepDays = func(days, also int) error { return archives.WritePolicyAlso(dir, days, also) }
	}
	return svc
}

// containerPID is the process id the container rule asks (a test seam): a Bridge that is PID 1 of its container.
var containerPID = os.Getpid

// prodWorkspacesGate is prodExtensionsGate for the workspaces socket, with ONE added certainty (DOCKER-7, D201 on DQ-DOCKER-6-2). The same-uid rule of ADR-040 3.1 refuses when it cannot
// say who runs the harness listener, and on a host "nothing was seen" does not prove there is none (it may be in another namespace). In a container Cirak made, it does: the image sets
// CIRAK_IN_CONTAINER=1, the Bridge is PID 1 of its container (it is the container's entrypoint; under an init it is not), and the kernel's table of THIS network namespace, which every
// process of the container shares and which names the owner of each listening socket, shows nothing listening on the OpenCode port, so no process of the container is a harness listener;
// the workspaces' harnesses run in their own containers, which cannot reach the Bridge's socket directory (a volume only the Bridge and the console mount). The answer is asked again at
// every request, so a listener that appears later is seen. A listener that IS seen is judged as before (the same uid refuses); a table that cannot be read, a URL that is not a loopback
// one, an init in front of the Bridge, or a Bridge outside a container give the answer the rule always gave. The other write sockets keep prodExtensionsGate as it was.
func prodWorkspacesGate(env func(string) string, uid int, read func(string) ([]byte, error), pid func() int) func() (string, string) {
	base := prodExtensionsGate(env, uid, read)
	return func() (string, string) {
		word, detail := base()
		if word != gateOwnerUnknown || env("CIRAK_IN_CONTAINER") != "1" || pid == nil || pid() != 1 {
			return word, detail
		}
		u := env("OPENCODE_URL")
		if u == "" {
			u = defaultOpenCode
		}
		if openCodeSilent(u, read) {
			return extensionsGateOK, "in a container: nothing listens at the OpenCode address in this network namespace, so there is no harness listener here"
		}
		return word, detail
	}
}

// registryTemplate names a workspace's template for the audit line: the record's, when it can be read and has the template-name shape, else "" (a line without one).
func registryTemplate(get func(context.Context, workspace.ID) (workspace.Record, error)) func(context.Context, workspace.ID) string {
	return func(ctx context.Context, id workspace.ID) string {
		r, err := get(ctx, id)
		if err != nil || !wsTemplateShape.MatchString(r.Template) {
			return ""
		}
		return r.Template
	}
}

// Actions is the manager's five calls, or nil when there is no runtime or no manager.
func (r *workspaceRuntime) Actions() workspaceActor {
	if r == nil || r.life == nil || r.life.mgr == nil {
		return nil
	}
	return r.life.mgr
}

func (s *workspacesService) ownerGate() (word, detail string) {
	if s.userGate == nil {
		return gateOwnerUnknown, "no same-user gate is configured"
	}
	return s.userGate()
}

var (
	wsPath          = regexp.MustCompile(`^/workspaces/(ws_[a-z2-7]{26})/(start|stop|stop-anyway|clear-cache|remove)$`)
	wsTemplateShape = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,31}$`)
	wsReasonShape   = regexp.MustCompile(`^[a-z][a-z0-9_]{0,40}$`)
	// wsAgentPath is AGENT-ARCHIVE's one path: the archive of one agent, its name of the closed shape (ADR-022 A2 2.1)
	wsAgentPath = regexp.MustCompile(`^/workspaces/(ws_[a-z2-7]{26})/agents/([a-z][a-z0-9-]{0,15})/archive$`)
)

// wsArchivePath is ARCHIVE-DELETE's one path: delete one archived export, named by its id of 12 hex digits.
var wsArchivePath = regexp.MustCompile(`^/archived/([0-9a-f]{12})/delete$`)

// wsArchivePolicyPath is the "Delete by itself" choice's one path.
const wsArchivePolicyPath = "/archived/policy"

const wsBodyMax = 4 << 10

// wsActions maps the path's verb to the closed action word of the audit line.
var wsActions = map[string]string{"start": "start", "stop": "stop", "stop-anyway": "stop_anyway", "clear-cache": "clear_cache", "remove": "remove", "archive-agent": "archive_agent", "delete-archive": "archive_delete", "archive-policy": "archive_policy"}

// ServeHTTP is the whole socket: every check before the manager is asked.
func (s *workspacesService) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	a := workspacesAudit{}
	refuse := func(status int, code, reason string, detail ...map[string]any) {
		a.Outcome, a.Reason = "refused", reason
		s.audit(a)
		body := map[string]any{"error_code": code, "reason": reason}
		if len(detail) > 0 && detail[0] != nil {
			body["detail"] = detail[0]
		}
		writeExtJSON(w, status, body)
	}
	if op := r.Header.Get("X-Cirak-Operator"); profOperatorShape.MatchString(op) {
		a.Operator = op
	}
	m := wsPath.FindStringSubmatch(r.URL.Path)
	if am := wsAgentPath.FindStringSubmatch(r.URL.Path); m == nil && am != nil {
		m = []string{am[0], am[1], "archive-agent"}
		a.Agent = am[2]
	}
	if am := wsArchivePath.FindStringSubmatch(r.URL.Path); m == nil && am != nil {
		m = []string{am[0], "", "delete-archive"}
		a.Archive = am[1]
	}
	if m == nil && r.URL.Path == wsArchivePolicyPath {
		m = []string{wsArchivePolicyPath, "", "archive-policy"}
	}
	if m == nil || r.URL.RawQuery != "" || r.URL.RawPath != "" {
		a.Outcome, a.Reason = "refused", "path"
		s.audit(a)
		writeExtJSON(w, http.StatusNotFound, map[string]any{"error_code": "NOT_FOUND", "reason": "path"})
		return
	}
	a.Workspace, a.Action = m[1], wsActions[m[2]]
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", "POST")
		refuse(http.StatusMethodNotAllowed, "METHOD_NOT_ALLOWED", "method")
		return
	}
	if a.Operator == "" {
		refuse(http.StatusForbidden, "FORBIDDEN", "operator")
		return
	}
	// ADR-040 3.1, asked on every action: a deployment that became same-user after the start refuses (fail closed). The harness that could reach this socket is the reason.
	if word, detail := s.ownerGate(); word != "" {
		log.Printf("workspaces socket: action refused (%s): %s", word, detail)
		refuse(http.StatusForbidden, "FORBIDDEN", word)
		return
	}
	if ct := r.Header.Values("Content-Type"); len(ct) != 1 || ct[0] != "application/json" {
		refuse(http.StatusBadRequest, "INVALID_INPUT", "content_type")
		return
	}
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, wsBodyMax))
	if err != nil {
		refuse(http.StatusBadRequest, "INVALID_INPUT", "body")
		return
	}
	if a.Action == "archive_policy" { // {"keep_days":0|90|365} and nothing else
		days, also, ok := decodeKeepDays(raw)
		if !ok {
			refuse(http.StatusBadRequest, "INVALID_INPUT", "keep_days")
			return
		}
		if s.setKeepDays == nil {
			refuse(http.StatusForbidden, "FORBIDDEN", "archive_delete_off")
			return
		}
		if err := s.setKeepDays(days, also); err != nil {
			refuse(http.StatusInternalServerError, "INTERNAL", "archive_storage")
			return
		}
		a.Outcome, a.Reason = "accepted", "keep_"+strconv.Itoa(days)
		s.audit(a)
		writeExtJSON(w, http.StatusOK, map[string]any{})
		return
	}
	if a.Action == "archive_delete" { // ARCHIVE-DELETE: {"confirm":"<the archive's id>"} and nothing else
		if !decodeRemoveConfirm(raw, a.Archive) {
			refuse(http.StatusBadRequest, "INVALID_INPUT", "confirm")
			return
		}
		if s.deleteArchive == nil {
			refuse(http.StatusForbidden, "FORBIDDEN", "archive_delete_off")
			return
		}
		switch err := s.deleteArchive(a.Archive); {
		case errors.Is(err, archives.ErrDeleteUnknown):
			refuse(http.StatusNotFound, "NOT_FOUND", "archive_unknown")
		case errors.Is(err, archives.ErrDeleteBusy):
			refuse(http.StatusConflict, "CONFLICT", "archive_busy")
		case errors.Is(err, archives.ErrDeleteUnverified):
			refuse(http.StatusConflict, "CONFLICT", "archive_unverified")
		case err != nil:
			refuse(http.StatusInternalServerError, "INTERNAL", "archive_storage")
		default:
			a.Outcome = "accepted"
			s.audit(a)
			writeExtJSON(w, http.StatusOK, map[string]any{})
		}
		return
	}
	if a.Action == "archive_agent" { // AGENT-ARCHIVE: {"confirm":"<the agent's name>"} and nothing else, as the removal's confirm
		if !decodeRemoveConfirm(raw, a.Agent) {
			refuse(http.StatusBadRequest, "INVALID_INPUT", "confirm")
			return
		}
	} else if a.Action == "remove" { // D145 (FIX-2063): the removal alone takes {"confirm":"<the workspace's ID>"} and nothing else: a missing, another or an extra value removes nothing
		if !decodeRemoveConfirm(raw, a.Workspace) {
			refuse(http.StatusBadRequest, "INVALID_INPUT", "confirm")
			return
		}
	} else if !profiles.DecodeConnect(raw) { // exactly `{}`
		refuse(http.StatusBadRequest, "INVALID_INPUT", "json")
		return
	}
	id := workspace.ID(a.Workspace)
	// the action runs on a context of its own: a browser or a gate that hangs up must not abort a start half way (its health wait is the manager's own bound)
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), lifeStartTimeout)
	defer cancel()
	if s.template != nil {
		a.Template = s.template(ctx, id)
	}
	switch a.Action {
	case "start":
		err = s.actor.StartNow(ctx, id)
	case "stop":
		err = s.actor.StopNow(ctx, id)
	case "stop_anyway": // STOP-BTN: the manager never stops a run of the Bridge's own by it (workspace_in_use)
		err = s.actor.StopAnyway(ctx, id)
	case "remove": // WS-DELETE-2: export, archive, delete; its own bound (the export's), and never on a context a browser hanging up could cancel
		cancel()
		ctx, cancel = context.WithTimeout(context.WithoutCancel(r.Context()), admin.WorkspaceRemoveTimeout)
		defer cancel()
		err = s.actor.Remove(ctx, id)
	case "archive_agent": // AGENT-ARCHIVE: the export's bound, as the removal, never on a context a browser hanging up could cancel
		cancel()
		ctx, cancel = context.WithTimeout(context.WithoutCancel(r.Context()), admin.WorkspaceRemoveTimeout)
		defer cancel()
		err = s.actor.ArchiveAgent(ctx, id, a.Agent)
	case "clear_cache": // bounded by the same context: a cleaner still running at its end is stopped and removed by the provider, and the answer is workspace_storage
		err = s.actor.ClearCache(ctx, id)
	default:
		err = &workspace.Error{Code: workspace.CodeInvalid, Reason: "path"}
	}
	if err != nil {
		status, code, reason := workspaceErrorAnswer(err)
		refuse(status, code, reason, quotaDetailOf(err, reason))
		return
	}
	a.Outcome = "accepted"
	s.audit(a)
	writeExtJSON(w, http.StatusOK, map[string]any{})
}

// workspaceErrorAnswer maps a manager error to a status, a closed code and a closed reason; an error that is not a workspace error, a code outside the table and a reason of another
// shape are all workspace_unavailable: nothing a daemon or a check said is passed on.
func workspaceErrorAnswer(err error) (int, string, string) {
	var we *workspace.Error
	if !errors.As(err, &we) {
		return http.StatusInternalServerError, "INTERNAL", "workspace_unavailable"
	}
	reason := we.Reason
	if !wsReasonShape.MatchString(reason) {
		reason = "workspace_unavailable"
	}
	switch we.Code {
	case workspace.CodeForbidden:
		if reason == workspace.ReasonUnknown {
			return http.StatusNotFound, "NOT_FOUND", reason
		}
		return http.StatusConflict, "CONFLICT", reason
	case workspace.CodeInvalid:
		return http.StatusBadRequest, "INVALID_INPUT", reason
	case workspace.CodeUpstream:
		return http.StatusServiceUnavailable, "UPSTREAM_FAILURE", reason
	}
	return http.StatusInternalServerError, "INTERNAL", "workspace_unavailable"
}

// decodeRemoveConfirm is true for exactly {"confirm":"<id>"}: one key, once, a string equal to the workspace's ID, nothing after the object.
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
	return dec.Decode(&rest) == io.EOF
}

type workspacesSocket struct{ srv *http.Server }

// openWorkspacesSocket serves the workspaces socket when console.workspaces_socket is set. Unset: nil, nil. Set without a docker runtime: an error (a socket that can start nothing
// is a misconfiguration), except in a read-only process, which opens no write socket and is ignored with a log line, as is a deployment the same-user rule refuses (ADR-040 3.1): the
// gate's POST then answers 502.
func openWorkspacesSocket(env func(string) string, svc *workspacesService, readOnly bool) (*workspacesSocket, error) {
	path := env(console.EnvWorkspacesSocket)
	if path == "" {
		return nil, nil
	}
	if other := sharedSocket(env, console.EnvWorkspacesSocket); other != "" { // FIX-2308: the one list of the schema
		return nil, errors.New("console.workspaces_socket must not be another socket of the Bridge (" + other + "): every write surface has its own socket")
	}
	if readOnly {
		log.Printf("console.workspaces_socket ignored: a read-only process opens no write socket")
		return nil, nil
	}
	if svc == nil {
		return nil, errors.New("console.workspaces_socket is set but workspace.provider is not docker (or its lifecycle manager is not running): nothing can be started")
	}
	if word, detail := svc.ownerGate(); word != "" {
		log.Printf("console.workspaces_socket not opened (%s): %s", word, detail)
		return nil, nil
	}
	ln, err := admin.Listen(path, os.Geteuid())
	if err != nil {
		return nil, err
	}
	// the write bound is longer than the manager's own (a start waits for the health check), so that the answer of a slow start is still written
	srv := &http.Server{Handler: svc, ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 10 * time.Second, WriteTimeout: lifeStartTimeout + 30*time.Second, IdleTimeout: 30 * time.Second, MaxHeaderBytes: 8 << 10}
	go func(ln net.Listener) {
		if err := srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Printf("workspaces socket: %v", err)
		}
	}(ln)
	log.Printf("workspaces socket (ADR-038 A6 TF1c and A12 and STOP-BTN, four POST templates) listening on %s", path)
	return &workspacesSocket{srv: srv}, nil
}

// Close stops serving. It is safe on a nil value.
func (p *workspacesSocket) Close() {
	if p == nil {
		return
	}
	_ = p.srv.Close()
}

// quotaDetailOf is the numbers of a workspace_quota refusal, as closed fields: which bound refused (free, starts or count) and its numbers, so that the console can say "the server has 9 GB
// free; this needs 10 GB" or "10 starts in the last hour are used up" (START-SPACE, task #2505). Nothing else of the error is passed on: no label, no path, no text.
func quotaDetailOf(err error, reason string) map[string]any {
	var we *workspace.Error
	if reason != workspace.ReasonQuota || !errors.As(err, &we) || we.Detail == nil {
		return nil
	}
	d := we.Detail
	switch {
	case d.Quota == reasontext.QuotaFree && d.NeedGiB > 0:
		m := map[string]any{"quota": d.Quota, "free_gib": d.FreeGiB, "need_gib": d.NeedGiB}
		if d.ForStart {
			m["for_start"] = true
		}
		return m
	case d.Quota == reasontext.QuotaStarts && d.Max > 0:
		return map[string]any{"quota": d.Quota, "max": d.Max}
	case d.Quota == reasontext.QuotaCount && d.Max > 0:
		return map[string]any{"quota": d.Quota, "count": d.Count, "max": d.Max}
	}
	return nil
}

// decodeKeepDays reads exactly {"keep_days":N} or {"keep_days":N,"also":M}: N one of 0, 90 and 365, M one of 0 to 3 (the kinds besides agents the choice covers; absent is 0).
func decodeKeepDays(raw []byte) (days, also int, ok bool) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	var v struct {
		KeepDays *int `json:"keep_days"`
		Also     *int `json:"also"`
	}
	if err := dec.Decode(&v); err != nil || v.KeepDays == nil || dec.More() || !archives.ValidKeep(*v.KeepDays) {
		return 0, 0, false
	}
	if v.Also != nil {
		if !archives.ValidAlso(*v.Also) {
			return 0, 0, false
		}
		also = *v.Also
	}
	return *v.KeepDays, also, true
}
