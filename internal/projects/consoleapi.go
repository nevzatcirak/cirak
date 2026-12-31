package projects

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"regexp"
	"strings"
	"sync"
)

// ADR-033 S5 (D55 Q1, option (c)): the projects socket's handler. The Bridge serves it on a dedicated 0700 Unix socket (console.projects_socket) that exposes only
// this: `POST /projects` (register a project, state "registered") and `POST /projects/<name>/onboard` (start the clone of a registered project through the
// ordinary onboarding service). The console gate is the only intended client, but a same-UID process can connect to the socket directly (ADR-033 section 10,
// a recorded residual), so every rule the gate applies is applied here again: the method, the path, no query, one content type, a body of at most 4 KiB, no
// unknown or duplicate field, a valid operator login and a valid idempotency key. There is no delete, no trust flag, no URL, no path and no credential field.

// consoleBodyMax is the largest body the handler reads.
const consoleBodyMax = 4 << 10

// The two route templates, the audit events and the closed words of an answer.
const (
	routeRegister = "/projects"
	routeOnboard  = "/projects/{name}/onboard"
	// routeLimits (LIMITS-1, ADR-022 A2 section 5.1) sets one project's limits: the operator's, from the console, never Chat's.
	routeLimits = "/projects/{name}/limits"
	// routeRemove (PROJECT-REMOVE, D219 (8)) takes one project off the list: the owner's, from the console, never Chat's.
	routeRemove = "/projects/{name}/remove"
	// routeWorkLimits (LIMITS-IN-CONSOLE, D228) sets how long agents work for every project that has no value of its own: the owner's, from the console, never Chat's.
	routeWorkLimits = "/work-limits"

	eventRegister   = "project_register"
	eventOnboard    = "project_onboard"
	eventLimits     = "project_limits"
	eventRemove     = "project_remove"
	eventWorkLimits = "work_limits"
	eventOther      = "project_console"

	// consoleRecordMax bounds the register idempotency records (in memory, like the onboarding service's: a restart forgets them).
	consoleRecordMax = 1024
)

// ConsoleTemplates lists the route templates the handler serves, in a fixed order.
func ConsoleTemplates() []string {
	return append([]string{routeRegister, routeOnboard, routeLimits, routePublishToken, routePublishSwitch, routePublishProj, routePublishForget, routePublishMerge, routeCloneKey, routeRemove, routePublishKey, routeWorkLimits}, RequestTemplates()...)
}

// ConsoleAudit is one audit record of the projects socket (ADR-033 section 2): event project_register or project_onboard, the operator login the gate
// forwarded, the route template, the validated project name, the outcome (registered, replay, started, refused) and a closed error code and reason. KeyHash
// is the first 16 hex digits of the SHA-256 of the idempotency key. Never a URL, a header or a body value beyond the validated name and <org>/<repo>.
type ConsoleAudit struct {
	Event, Operator, Route, Project, Remote, Outcome, Code, Reason, KeyHash string
}

// Onboarder is the onboarding service as the handler uses it (*Service). A nil Onboarder means this process cannot onboard: onboard is FORBIDDEN.
type Onboarder interface {
	Onboard(ctx context.Context, in OnboardInput) (OnboardResult, error)
}

type consoleHandler struct {
	reg    *Registry
	onb    Onboarder
	audit  func(ConsoleAudit)
	limits LimitsChecker
	apply  LimitsApplier
	pub    PublishAdmin   // PUB-3: the token form and the two switches; nil means those three routes are FORBIDDEN
	ck     CloneKeyAdmin  // CLONE-KEY: the key for reading private projects; nil means that route is FORBIDDEN
	rm     ProjectRemover // PROJECT-REMOVE: nil means the route is FORBIDDEN
	cl     RequestDecider // CLEAN-UP-REQUEST: nil means the six routes of a decision are FORBIDDEN

	mu      sync.Mutex
	records map[string]registerRecord
	order   []string
}

type registerRecord struct {
	fp    [32]byte
	entry Entry
}

// NewConsoleHandler builds the handler over the registry and the onboarding service. audit nil writes the AUDIT-01 line through the process logger.
func NewConsoleHandler(reg *Registry, onb Onboarder, audit func(ConsoleAudit)) http.Handler {
	return NewConsoleHandlerWithLimits(reg, onb, audit, nil)
}

// NewConsoleHandlerWithLimits is NewConsoleHandler with the check of the limits route: the Bridge, which alone knows the templates' ceilings and the host's memory, supplies it. Without
// one (nil) the limits route is FORBIDDEN `limits_disabled`: a process that cannot check a value does not store it.
func NewConsoleHandlerWithLimits(reg *Registry, onb Onboarder, audit func(ConsoleAudit), limits LimitsChecker) http.Handler {
	return NewConsoleHandlerWithLimitsApplied(reg, onb, audit, limits, nil)
}

// NewConsoleHandlerWithLimitsApplied is NewConsoleHandlerWithLimits with what happens after a setting is stored (LIMITS-2): the Bridge brings the project's existing workspaces to it in place
// and the answer says how many were changed at once, how many wait (a lower memory waits for a stop) and how many could not be changed. Nil: nothing is applied to a workspace that exists.
func NewConsoleHandlerWithLimitsApplied(reg *Registry, onb Onboarder, audit func(ConsoleAudit), limits LimitsChecker, apply LimitsApplier) http.Handler {
	return NewConsoleHandlerWithPublish(reg, onb, audit, limits, apply, nil)
}

// NewConsoleHandlerWithPublish is NewConsoleHandlerWithLimitsApplied with the three routes of publishing (PUB-3). A nil PublishAdmin (a typed nil included) leaves them FORBIDDEN `publish_disabled`.
func NewConsoleHandlerWithPublish(reg *Registry, onb Onboarder, audit func(ConsoleAudit), limits LimitsChecker, apply LimitsApplier, pub PublishAdmin) http.Handler {
	return NewConsoleHandlerWithKeys(reg, onb, audit, limits, apply, pub, nil)
}

// NewConsoleHandlerWithKeys is NewConsoleHandlerWithPublish with the route of the key for reading private projects (CLONE-KEY). A nil CloneKeyAdmin leaves it FORBIDDEN `clone_key_disabled`.
func NewConsoleHandlerWithKeys(reg *Registry, onb Onboarder, audit func(ConsoleAudit), limits LimitsChecker, apply LimitsApplier, pub PublishAdmin, ck CloneKeyAdmin) http.Handler {
	if audit == nil {
		audit = slogConsoleAudit
	}
	if o, ok := onb.(*Service); ok && o == nil {
		onb = nil // a typed nil pointer is not "enabled"
	}
	return &consoleHandler{reg: reg, onb: onb, audit: audit, limits: limits, apply: apply, pub: pub, ck: ck, records: map[string]registerRecord{}}
}

func slogConsoleAudit(a ConsoleAudit) {
	attrs := []any{"event", a.Event, "source", "console_socket", "operator", a.Operator, "route", a.Route, "outcome", a.Outcome, "accepted", a.Outcome != "refused"}
	for _, kv := range [][2]string{{"project", a.Project}, {"remote", a.Remote}, {"error_code", a.Code}, {"reason", a.Reason}, {"key_hash", a.KeyHash}} {
		if kv[1] != "" {
			attrs = append(attrs, kv[0], kv[1])
		}
	}
	slog.Info("project console", attrs...)
}

var (
	operatorShape = regexp.MustCompile(`^[A-Za-z0-9](?:[A-Za-z0-9-]{0,38})$`) // a GitHub login, as the gate's identity allowlist
	reasonShape   = regexp.MustCompile(`^[a-z][a-z0-9_]{0,40}$`)
)

// codeStatus is the closed set of error codes an answer may carry, and the HTTP status of each.
var codeStatus = map[string]int{
	"INVALID_INPUT": http.StatusBadRequest, "FORBIDDEN": http.StatusForbidden, "NOT_FOUND": http.StatusNotFound,
	"METHOD_NOT_ALLOWED": http.StatusMethodNotAllowed, "CONFLICT": http.StatusConflict, "IDEMPOTENCY_CONFLICT": http.StatusConflict,
	"SESSION_LIMIT": http.StatusTooManyRequests, "UPSTREAM_FAILURE": http.StatusBadGateway, "UNKNOWN_OUTCOME": http.StatusBadGateway,
	"INTERNAL": http.StatusInternalServerError,
}

type consoleError struct {
	status       int
	code, reason string
}

func cerr(code, reason string) *consoleError {
	return &consoleError{status: codeStatus[code], code: code, reason: reason}
}

// fromServiceError maps an error of the onboarding service to the closed words; the message is never carried.
func fromServiceError(err error) *consoleError {
	var e *Error
	if !errors.As(err, &e) {
		return cerr("INTERNAL", "")
	}
	if _, ok := codeStatus[e.Code]; !ok {
		return cerr("INTERNAL", "")
	}
	r := e.Reason
	if !reasonShape.MatchString(r) {
		r = ""
	}
	return cerr(e.Code, r)
}

type matched struct {
	route, event, name string
	kind               string // a clean-up request's kind (CLEAN-UP-REQUEST)
	yes                bool
}

// match is the closed route table: exactly the two templates, the name taken from the path only when it is a valid project name.
func match(p string) (matched, bool) {
	if m, ok := matchRequest(p); ok {
		return m, true
	}
	if p == "/projects" {
		return matched{route: routeRegister, event: eventRegister}, true
	}
	if p == routeCloneKey {
		return matched{route: routeCloneKey, event: eventCloneKey}, true
	}
	if p == routeWorkLimits {
		return matched{route: routeWorkLimits, event: eventWorkLimits}, true
	}
	if p == routePublishToken {
		return matched{route: routePublishToken, event: eventPublishToken}, true
	}
	if p == routePublishSwitch {
		return matched{route: routePublishSwitch, event: eventPublishSwitch}, true
	}
	if rest, ok := strings.CutPrefix(p, "/projects/"); ok {
		if name, ok := strings.CutSuffix(rest, "/onboard"); ok && ValidName(name) == nil {
			return matched{route: routeOnboard, event: eventOnboard, name: name}, true
		}
		if name, ok := strings.CutSuffix(rest, "/remove"); ok && ValidName(name) == nil {
			return matched{route: routeRemove, event: eventRemove, name: name}, true
		}
		if name, ok := strings.CutSuffix(rest, "/limits"); ok && ValidName(name) == nil {
			return matched{route: routeLimits, event: eventLimits, name: name}, true
		}
		if name, ok := strings.CutSuffix(rest, "/publish"); ok && ValidName(name) == nil {
			return matched{route: routePublishProj, event: eventPublishProj, name: name}, true
		}
		if name, ok := strings.CutSuffix(rest, "/publish/forget"); ok && ValidName(name) == nil {
			return matched{route: routePublishForget, event: eventPublishForget, name: name}, true
		}
		if name, ok := strings.CutSuffix(rest, "/publish/key"); ok && ValidName(name) == nil {
			return matched{route: routePublishKey, event: eventPublishKey, name: name}, true
		}
		if name, ok := strings.CutSuffix(rest, "/publish/merge"); ok && ValidName(name) == nil {
			return matched{route: routePublishMerge, event: eventPublishMerge, name: name}, true
		}
	}
	return matched{}, false
}

func (h *consoleHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	m, ok := match(r.URL.Path)
	if !ok {
		h.refuse(w, ConsoleAudit{Event: eventOther}, cerr("NOT_FOUND", ""))
		return
	}
	a := ConsoleAudit{Event: m.event, Route: m.route, Project: m.name}
	if m.event == eventRequestDecide {
		a.Project = "" // the name of a request's match is its id: never in a line
	}
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		h.refuse(w, a, cerr("METHOD_NOT_ALLOWED", ""))
		return
	}
	if r.URL.RawQuery != "" || r.URL.ForceQuery {
		h.refuse(w, a, cerr("INVALID_INPUT", "query"))
		return
	}
	ops := r.Header.Values("X-Cirak-Operator")
	if len(ops) != 1 || !operatorShape.MatchString(ops[0]) {
		h.refuse(w, a, cerr("FORBIDDEN", "operator"))
		return
	}
	a.Operator = ops[0]
	if ct := r.Header.Values("Content-Type"); len(ct) != 1 || ct[0] != "application/json" {
		h.refuse(w, a, &consoleError{status: http.StatusUnsupportedMediaType, code: "INVALID_INPUT", reason: "content_type"})
		return
	}
	raw, err := readBody(w, r)
	if err != nil {
		var tooBig *http.MaxBytesError
		if errors.As(err, &tooBig) {
			h.refuse(w, a, &consoleError{status: http.StatusRequestEntityTooLarge, code: "INVALID_INPUT", reason: "body_too_large"})
			return
		}
		h.refuse(w, a, cerr("INVALID_INPUT", "body"))
		return
	}
	if m.route == routeRegister {
		h.register(w, a, raw)
		return
	}
	if m.route == routeLimits {
		h.setLimits(w, a, m.name, raw)
		return
	}
	if m.event == eventRequestDecide {
		h.decideRequest(r.Context(), w, a, m, raw)
		return
	}
	if m.route == routeWorkLimits {
		h.setWorkLimits(w, a, raw)
		return
	}
	if m.route == routeRemove {
		h.removeProject(r.Context(), w, a, m.name, raw)
		return
	}
	switch m.route {
	case routeCloneKey:
		h.cloneKey(w, a, raw)
		return
	case routePublishToken:
		h.publishToken(w, a, raw)
		return
	case routePublishSwitch:
		h.publishSwitch(w, a, raw)
		return
	case routePublishProj:
		h.publishProject(w, a, m.name, raw)
		return
	case routePublishForget:
		h.publishForget(w, a, m.name, raw)
		return
	case routePublishMerge:
		h.publishMerge(r.Context(), w, a, m.name, raw)
		return
	case routePublishKey:
		h.publishKey(w, a, m.name, raw)
		return
	}
	h.onboard(w, a, m.name, raw)
}

func readBody(w http.ResponseWriter, r *http.Request) ([]byte, error) {
	var buf bytes.Buffer
	_, err := buf.ReadFrom(http.MaxBytesReader(w, r.Body, consoleBodyMax))
	return buf.Bytes(), err
}

// strictObject decodes a JSON object whose keys are all in allowed, with no duplicate key and no data after it, into its raw values.
func strictObject(raw []byte, allowed ...string) (map[string]json.RawMessage, error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	if t, err := dec.Token(); err != nil || t != json.Delim('{') {
		return nil, errors.New("not an object")
	}
	out := map[string]json.RawMessage{}
	for dec.More() {
		kt, err := dec.Token()
		k, ok := kt.(string)
		if err != nil || !ok {
			return nil, errors.New("bad key")
		}
		if _, dup := out[k]; dup {
			return nil, errors.New("duplicate key")
		}
		known := false
		for _, a := range allowed {
			known = known || a == k
		}
		if !known {
			return nil, errors.New("unknown field")
		}
		var v json.RawMessage
		if err := dec.Decode(&v); err != nil {
			return nil, err
		}
		out[k] = v
	}
	if t, err := dec.Token(); err != nil || t != json.Delim('}') {
		return nil, errors.New("unterminated object")
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return nil, errors.New("data after the object")
	}
	return out, nil
}

func str(m map[string]json.RawMessage, k string) (string, bool) {
	var s string
	v, ok := m[k]
	if !ok || json.Unmarshal(v, &s) != nil {
		return "", false
	}
	return s, true
}

func auditKeyHash(key string) string {
	sum := sha256.Sum256([]byte(key))
	return hex.EncodeToString(sum[:])[:16]
}

// RegisterRequest is the body of POST /projects: the only fields a console request may carry (no URL, path, credential or trust flag).
type RegisterRequest struct {
	Name           string   `json:"name"`
	Remote         string   `json:"remote"`
	Harnesses      []string `json:"harnesses,omitempty"`
	IdempotencyKey string   `json:"idempotency_key"`
}

// DecodeRegister is the one strict decoding of a register body, shared by the gate and the handler: one JSON object, no unknown field, no duplicate key, no
// data after it, a valid idempotency key and a valid project name. The returned request holds what was readable even when reason is not empty (the audit
// line takes a name and a key hash only when they are valid); reason is "" or a closed word: body, harnesses, idempotency_key, name. The remote and the
// harnesses are checked against the allowlist and the enabled set by the Bridge, which alone knows them.
func DecodeRegister(raw []byte) (RegisterRequest, string) {
	var req RegisterRequest
	obj, err := strictObject(raw, "name", "remote", "harnesses", "idempotency_key")
	if err != nil {
		return req, "body"
	}
	req.Name, _ = str(obj, "name")
	req.Remote, _ = str(obj, "remote")
	req.IdempotencyKey, _ = str(obj, "idempotency_key")
	if v, ok := obj["harnesses"]; ok && json.Unmarshal(v, &req.Harnesses) != nil {
		return req, "harnesses"
	}
	if ValidKey(req.IdempotencyKey) != nil {
		return req, "idempotency_key"
	}
	if ValidName(req.Name) != nil {
		return req, "name"
	}
	return req, ""
}

// DecodeOnboard is the strict decoding of an onboard body: one object with the idempotency key and nothing else.
func DecodeOnboard(raw []byte) (key, reason string) {
	obj, err := strictObject(raw, "idempotency_key")
	if err != nil {
		return "", "body"
	}
	key, _ = str(obj, "idempotency_key")
	if ValidKey(key) != nil {
		return key, "idempotency_key"
	}
	return key, ""
}

func (h *consoleHandler) register(w http.ResponseWriter, a ConsoleAudit, raw []byte) {
	req, reason := DecodeRegister(raw)
	name, remote, key, harnesses := req.Name, req.Remote, req.IdempotencyKey, req.Harnesses
	if ValidKey(key) == nil {
		a.KeyHash = auditKeyHash(key)
	}
	if ValidName(name) == nil {
		a.Project = name
	}
	if reason != "" {
		h.refuse(w, a, cerr("INVALID_INPUT", reason))
		return
	}
	rem, err := ParseRemote(remote, h.reg.cfg.RemoteAllow)
	if err != nil {
		h.refuse(w, a, cerr("INVALID_INPUT", "remote"))
		return
	}
	hs := harnesses
	if len(hs) == 0 {
		hs = h.reg.cfg.DefaultHarnesses
	}
	hs, err = ParseHarnesses(hs, h.reg.enabled)
	if err != nil || len(hs) == 0 {
		h.refuse(w, a, cerr("INVALID_INPUT", "harnesses"))
		return
	}
	a.Remote = rem.String()
	if !h.reg.Writable() {
		h.refuse(w, a, cerr("FORBIDDEN", "read_only"))
		return
	}
	fp := sha256.Sum256([]byte(strings.Join([]string{name, rem.String(), strings.Join(hs, ",")}, "\x00")))
	h.mu.Lock()
	defer h.mu.Unlock()
	if rec, ok := h.records[a.KeyHash]; ok {
		if rec.fp != fp {
			h.refuse(w, a, cerr("IDEMPOTENCY_CONFLICT", ""))
			return
		}
		a.Outcome = "replay"
		h.audit(a)
		h.write(w, http.StatusOK, map[string]any{"project": rec.entry, "replay": true})
		return
	}
	if _, exists := h.reg.Get(name); exists {
		h.refuse(w, a, cerr("CONFLICT", "project_exists"))
		return
	}
	if h.reg.Len() >= h.reg.cfg.MaxProjects {
		h.refuse(w, a, cerr("SESSION_LIMIT", "max_projects"))
		return
	}
	// trust_instructions is never a console field: a new project is untrusted, the operator sets it in the registry file
	keyForgotten := false
	if kf, ok := h.rm.(interface{ ForgetOwnKey(string) bool }); ok { // PROJECT-KEY (D211): a key an earlier project of this name left is not inherited, and it is said
		keyForgotten = kf.ForgetOwnKey(name)
	}
	e, err := h.reg.Add(name, rem.String(), hs, false)
	if err != nil {
		if _, exists := h.reg.Get(name); exists {
			h.refuse(w, a, cerr("CONFLICT", "project_exists"))
			return
		}
		h.refuse(w, a, cerr("INTERNAL", "registry_write"))
		return
	}
	if len(h.order) >= consoleRecordMax {
		delete(h.records, h.order[0])
		h.order = h.order[1:]
	}
	h.records[a.KeyHash] = registerRecord{fp: fp, entry: e}
	h.order = append(h.order, a.KeyHash)
	a.Outcome = "registered"
	h.audit(a)
	h.write(w, http.StatusOK, map[string]any{"project": e, "replay": false, "key_forgotten": keyForgotten})
}

func (h *consoleHandler) onboard(w http.ResponseWriter, a ConsoleAudit, name string, raw []byte) {
	key, reason := DecodeOnboard(raw)
	if reason != "" {
		h.refuse(w, a, cerr("INVALID_INPUT", reason))
		return
	}
	a.KeyHash = auditKeyHash(key)
	if h.onb == nil {
		h.refuse(w, a, cerr("FORBIDDEN", "onboarding_disabled"))
		return
	}
	e, ok := h.reg.Get(name)
	if !ok {
		h.refuse(w, a, cerr("NOT_FOUND", "project_unknown"))
		return
	}
	a.Remote = e.Remote
	// the remote, the name and the harnesses are the registered entry's, never the request's
	res, err := h.onb.Onboard(context.Background(), OnboardInput{Name: e.Name, Remote: e.Remote, Harnesses: e.Harnesses, IdempotencyKey: key})
	if err != nil {
		h.refuse(w, a, fromServiceError(err))
		return
	}
	a.Outcome = "started"
	if res.Replay {
		a.Outcome = "replay"
	}
	h.audit(a)
	h.write(w, http.StatusOK, map[string]any{"project": res.Entry, "cloned": res.Cloned, "replay": res.Replay, "key_forgotten": res.KeyForgotten})
}

// refuse answers with the closed code and reason only, and writes the audit line of the refusal.
func (h *consoleHandler) refuse(w http.ResponseWriter, a ConsoleAudit, e *consoleError) {
	a.Outcome, a.Code, a.Reason = "refused", e.code, e.reason
	h.audit(a)
	body := map[string]any{"error_code": e.code}
	if e.reason != "" {
		body["reason"] = e.reason
	}
	h.write(w, e.status, body)
}

func (h *consoleHandler) write(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(body)
}
