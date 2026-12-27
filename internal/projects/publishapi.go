package projects

import (
	"encoding/json"
	"errors"
	"net/http"
	"regexp"
)

// PUB-3 (ADR-022 A3 section 13, ADR-031 amendment): the three routes of publishing on the projects socket. They carry the console's write-only token form, the operator's switch and one
// project's switch. The rules of the other templates apply again here (method, no query, one content type, 4 KiB, a strict body, a valid operator login); the VALUE of a token passes
// through this handler once, into PublishAdmin.SetToken, and is in no answer, no log and no audit line.

const (
	routePublishToken  = "/publish/token"
	routePublishSwitch = "/publish/switch"
	routePublishProj   = "/projects/{name}/publish"
	routePublishForget = "/projects/{name}/publish/forget"

	eventPublishToken  = "publish_token"
	eventPublishSwitch = "publish_switch"
	eventPublishProj   = "project_publish"
	eventPublishForget = "project_publish_forget"
)

// PublishTemplates lists the three routes, in a fixed order.
func PublishTemplates() []string {
	return []string{routePublishToken, routePublishSwitch, routePublishProj, routePublishForget}
}

// PublishAdmin is what the Bridge supplies: the store of the token and of the two switches. A nil PublishAdmin means this process cannot set them: the three routes are FORBIDDEN `publish_disabled`.
// An error that carries a closed reason (ClosedReason) is answered with it; any other is INTERNAL with no text.
type PublishAdmin interface {
	SetToken(token, expires, operator string) error
	ClearToken(operator string) error
	SetOperator(on, oneRepository, mainRuleset bool, operator string) error
	SetProject(name string, on, publicOK bool, operator string) error
	// Forget removes the Bridge's record of the branch it made for this workspace and agent (the branch on GitHub is not touched) and says how many entries it removed.
	Forget(name, workspace, agent, operator string) (int, error)
}

// ClosedReasoner is implemented by an error with a closed reason word.
type ClosedReasoner interface{ ClosedReason() string }

// PublishTokenRequest is the body of POST /publish/token: {"action":"set","value":"…","expires":"YYYY-MM-DD"} or {"action":"clear"}.
type PublishTokenRequest struct {
	Action  string `json:"action"`
	Value   string `json:"value,omitempty"`
	Expires string `json:"expires,omitempty"`
}

var (
	tokenShape   = regexp.MustCompile(`^[A-Za-z0-9_]{20,300}$`)
	expiresShape = regexp.MustCompile(`^[0-9]{4}-[0-9]{2}-[0-9]{2}$`)
)

// DecodePublishToken is the strict decoding shared by the gate and the handler. reason is "" or a closed word: body, action, value, expires. The token's own shape (fine-grained or not) is
// checked by the store, which knows it; this only bounds the bytes.
func DecodePublishToken(raw []byte) (PublishTokenRequest, string) {
	obj, err := strictObject(raw, "action", "value", "expires")
	if err != nil {
		return PublishTokenRequest{}, "body"
	}
	var req PublishTokenRequest
	req.Action, _ = str(obj, "action")
	switch req.Action {
	case "clear":
		if len(obj) != 1 {
			return PublishTokenRequest{}, "body"
		}
		return req, ""
	case "set":
	default:
		return PublishTokenRequest{}, "action"
	}
	v, ok := str(obj, "value")
	if !ok || !tokenShape.MatchString(v) {
		return PublishTokenRequest{}, "value"
	}
	e, ok := str(obj, "expires")
	if !ok || !expiresShape.MatchString(e) {
		return PublishTokenRequest{}, "expires"
	}
	req.Value, req.Expires = v, e
	return req, ""
}

// EncodePublishToken re-encodes a decoded request in a fixed order.
func EncodePublishToken(r PublishTokenRequest) []byte {
	b, _ := json.Marshal(r)
	return b
}

// PublishSwitchRequest is the body of POST /publish/switch: {"on":false} or {"on":true} with, where the Bridge asks it, both statements of D156.
type PublishSwitchRequest struct {
	On            bool `json:"on"`
	OneRepository bool `json:"one_repository,omitempty"`
	MainRuleset   bool `json:"main_ruleset,omitempty"`
}

func boolVal(m map[string]json.RawMessage, k string) (val, has, ok bool) {
	v, has := m[k]
	if !has {
		return false, false, true
	}
	if string(v) == "true" {
		return true, true, true
	}
	if string(v) == "false" {
		return false, true, true
	}
	return false, true, false
}

// DecodePublishSwitch decodes the operator's switch. A statement is allowed only with on=true; a field that is present must be a JSON boolean.
func DecodePublishSwitch(raw []byte) (PublishSwitchRequest, string) {
	obj, err := strictObject(raw, "on", "one_repository", "main_ruleset")
	if err != nil {
		return PublishSwitchRequest{}, "body"
	}
	on, has, ok := boolVal(obj, "on")
	if !ok || !has {
		return PublishSwitchRequest{}, "on"
	}
	one, _, ok1 := boolVal(obj, "one_repository")
	main, _, ok2 := boolVal(obj, "main_ruleset")
	if !ok1 || !ok2 {
		return PublishSwitchRequest{}, "body"
	}
	if !on && (one || main || len(obj) != 1) {
		return PublishSwitchRequest{}, "body"
	}
	return PublishSwitchRequest{On: on, OneRepository: one, MainRuleset: main}, ""
}

// EncodePublishSwitch re-encodes a decoded request.
func EncodePublishSwitch(r PublishSwitchRequest) []byte {
	b, _ := json.Marshal(r)
	return b
}

// PublishProjectRequest is the body of POST /projects/{name}/publish: {"on":bool} and, with on=true, optionally {"public_ok":true}, the project's own yes to a public repository.
type PublishProjectRequest struct {
	On       bool `json:"on"`
	PublicOK bool `json:"public_ok,omitempty"`
}

// DecodePublishProject decodes one project's switch.
func DecodePublishProject(raw []byte) (PublishProjectRequest, string) {
	obj, err := strictObject(raw, "on", "public_ok")
	if err != nil {
		return PublishProjectRequest{}, "body"
	}
	on, has, ok := boolVal(obj, "on")
	if !ok || !has {
		return PublishProjectRequest{}, "on"
	}
	pub, _, okp := boolVal(obj, "public_ok")
	if !okp || (!on && (pub || len(obj) != 1)) {
		return PublishProjectRequest{}, "body"
	}
	return PublishProjectRequest{On: on, PublicOK: pub}, ""
}

// EncodePublishProject re-encodes a decoded request.
func EncodePublishProject(r PublishProjectRequest) []byte {
	b, _ := json.Marshal(r)
	return b
}

// publishReason maps a store's refusal to the answer's code and closed reason; an error with no closed reason is INTERNAL with none.
func publishReason(err error) *consoleError {
	var cr ClosedReasoner
	if !errors.As(err, &cr) {
		return cerr("INTERNAL", "")
	}
	r := cr.ClosedReason()
	if !reasonShape.MatchString(r) {
		return cerr("INTERNAL", "")
	}
	switch r {
	case "project_unknown":
		return cerr("NOT_FOUND", r)
	case "no_store":
		return cerr("FORBIDDEN", r)
	case "store":
		return cerr("INTERNAL", r)
	case "busy":
		return cerr("CONFLICT", r)
	}
	return cerr("INVALID_INPUT", r)
}

func (h *consoleHandler) publishToken(w http.ResponseWriter, a ConsoleAudit, raw []byte) {
	req, reason := DecodePublishToken(raw)
	if reason != "" {
		h.refuse(w, a, cerr("INVALID_INPUT", reason))
		return
	}
	if h.pub == nil {
		h.refuse(w, a, cerr("FORBIDDEN", "publish_disabled"))
		return
	}
	var err error
	if req.Action == "clear" {
		err = h.pub.ClearToken(a.Operator)
		a.Outcome = "token_cleared"
	} else {
		err = h.pub.SetToken(req.Value, req.Expires, a.Operator)
		a.Outcome = "token_set"
	}
	if err != nil {
		h.refuse(w, a, publishReason(err))
		return
	}
	h.audit(a)
	h.write(w, http.StatusOK, map[string]any{"token": req.Action})
}

func (h *consoleHandler) publishSwitch(w http.ResponseWriter, a ConsoleAudit, raw []byte) {
	req, reason := DecodePublishSwitch(raw)
	if reason != "" {
		h.refuse(w, a, cerr("INVALID_INPUT", reason))
		return
	}
	if h.pub == nil {
		h.refuse(w, a, cerr("FORBIDDEN", "publish_disabled"))
		return
	}
	if err := h.pub.SetOperator(req.On, req.OneRepository, req.MainRuleset, a.Operator); err != nil {
		h.refuse(w, a, publishReason(err))
		return
	}
	a.Outcome = "switched_off"
	if req.On {
		a.Outcome = "switched_on"
	}
	h.audit(a)
	h.write(w, http.StatusOK, map[string]any{"on": req.On})
}

func (h *consoleHandler) publishProject(w http.ResponseWriter, a ConsoleAudit, name string, raw []byte) {
	req, reason := DecodePublishProject(raw)
	if reason != "" {
		h.refuse(w, a, cerr("INVALID_INPUT", reason))
		return
	}
	if h.pub == nil {
		h.refuse(w, a, cerr("FORBIDDEN", "publish_disabled"))
		return
	}
	if _, ok := h.reg.Get(name); !ok {
		h.refuse(w, a, cerr("NOT_FOUND", "project_unknown"))
		return
	}
	if err := h.pub.SetProject(name, req.On, req.PublicOK, a.Operator); err != nil {
		h.refuse(w, a, publishReason(err))
		return
	}
	a.Outcome = "switched_off"
	if req.On {
		a.Outcome = "switched_on"
	}
	h.audit(a)
	h.write(w, http.StatusOK, map[string]any{"project": name, "on": req.On, "public_ok": req.On && req.PublicOK})
}

// PublishForgetRequest is the body of POST /projects/{name}/publish/forget: the workspace and the agent whose branch the Bridge stops calling its own.
type PublishForgetRequest struct {
	Workspace string `json:"workspace"`
	Agent     string `json:"agent"`
}

var (
	forgetWorkspaceShape = regexp.MustCompile(`^[a-z][a-z0-9-]{0,31}$`)
	forgetAgentShape     = regexp.MustCompile(`^[a-z][a-z0-9-]{0,15}$`)
)

// DecodePublishForget decodes the forget body: both names, in the shapes of a workspace and of an agent, nothing else.
func DecodePublishForget(raw []byte) (PublishForgetRequest, string) {
	obj, err := strictObject(raw, "workspace", "agent")
	if err != nil || len(obj) != 2 {
		return PublishForgetRequest{}, "body"
	}
	var req PublishForgetRequest
	ws, ok1 := str(obj, "workspace")
	ag, ok2 := str(obj, "agent")
	if !ok1 || !ok2 || !forgetWorkspaceShape.MatchString(ws) || !forgetAgentShape.MatchString(ag) {
		return PublishForgetRequest{}, "name"
	}
	req.Workspace, req.Agent = ws, ag
	return req, ""
}

// EncodePublishForget re-encodes a decoded request.
func EncodePublishForget(r PublishForgetRequest) []byte {
	b, _ := json.Marshal(r)
	return b
}

func (h *consoleHandler) publishForget(w http.ResponseWriter, a ConsoleAudit, name string, raw []byte) {
	req, reason := DecodePublishForget(raw)
	if reason != "" {
		h.refuse(w, a, cerr("INVALID_INPUT", reason))
		return
	}
	if h.pub == nil {
		h.refuse(w, a, cerr("FORBIDDEN", "publish_disabled"))
		return
	}
	if _, ok := h.reg.Get(name); !ok {
		h.refuse(w, a, cerr("NOT_FOUND", "project_unknown"))
		return
	}
	n, err := h.pub.Forget(name, req.Workspace, req.Agent, a.Operator)
	if err != nil {
		h.refuse(w, a, publishReason(err))
		return
	}
	if n <= 0 {
		h.refuse(w, a, cerr("NOT_FOUND", "not_recorded"))
		return
	}
	a.Outcome = "forgotten"
	h.audit(a)
	h.write(w, http.StatusOK, map[string]any{"project": name, "forgotten": n})
}
