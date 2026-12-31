package projects

import (
	"context"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/nevzatcirak/cirak/internal/cleanup"
)

// CLEAN-UP-REQUEST (task #2780): the person's yes or no to a request that Chat made. The kind is in the PATH, so the gate's row of the route is the row of the removal itself (the yes of an agent
// and of a workspace is `act: start`, as their own removal; the yes of a project is `act: remove a project`): the class of the yes is that of the removal. The body is exactly `{}`; the request is
// the one named in the path and nothing else can be said. Only the owner, only from the console, never a tool.

// The six route templates of a decision.
const (
	routeRequestYesAgent     = "/requests/agent/{id}/yes"
	routeRequestNoAgent      = "/requests/agent/{id}/no"
	routeRequestYesWorkspace = "/requests/workspace/{id}/yes"
	routeRequestNoWorkspace  = "/requests/workspace/{id}/no"
	routeRequestYesProject   = "/requests/project/{id}/yes"
	routeRequestNoProject    = "/requests/project/{id}/no"

	eventRequestDecide = "cleanup_decide"

	// cleanupDecideTimeout bounds one yes at the Bridge: the export of a workspace comes first (admin.WorkspaceRemoveTimeout is 50 minutes); the gate waits a little longer.
	cleanupDecideTimeout = 52 * time.Minute
)

var requestIDShape = regexp.MustCompile(`^[0-9a-f]{32}$`)

// RequestTemplates are the six templates, in a fixed order.
func RequestTemplates() []string {
	return []string{routeRequestYesAgent, routeRequestNoAgent, routeRequestYesWorkspace, routeRequestNoWorkspace, routeRequestYesProject, routeRequestNoProject}
}

// RequestDecider is the service of requests as the handler uses it. A nil one means this process cannot decide: the routes are FORBIDDEN `cleanup_disabled`.
type RequestDecider interface {
	Decide(ctx context.Context, kind, id string, yes bool, operator string) (cleanup.Result, *cleanup.Error)
}

// WithRequests gives the console handler h the decision of clean-up requests. A handler that is not the projects console's, or a nil (typed nil included) service, is returned as it is.
func WithRequests(h http.Handler, d RequestDecider) http.Handler {
	ch, ok := h.(*consoleHandler)
	if !ok {
		return h
	}
	if s, isS := d.(*cleanup.Service); isS && s == nil {
		d = nil
	}
	ch.cl = d
	return ch
}

// matchRequest recognises /requests/<kind>/<id>/<yes|no> with a request id of its shape.
func matchRequest(p string) (m matched, ok bool) {
	rest, found := strings.CutPrefix(p, "/requests/")
	if !found {
		return matched{}, false
	}
	parts := strings.Split(rest, "/")
	if len(parts) != 3 || !requestIDShape.MatchString(parts[1]) || (parts[2] != "yes" && parts[2] != "no") {
		return matched{}, false
	}
	switch parts[0] {
	case cleanup.KindAgent, cleanup.KindWorkspace, cleanup.KindProject:
	default:
		return matched{}, false
	}
	return matched{route: "/requests/" + parts[0] + "/{id}/" + parts[2], event: eventRequestDecide, name: parts[1], kind: parts[0], yes: parts[2] == "yes"}, true
}

func (h *consoleHandler) decideRequest(ctx context.Context, w http.ResponseWriter, a ConsoleAudit, m matched, raw []byte) {
	a.Project = "" // the name field of the match is the request's id: it is never in the line
	if _, err := strictObject(raw); err != nil {
		h.refuse(w, a, cerr("INVALID_INPUT", "json"))
		return
	}
	if h.cl == nil {
		h.refuse(w, a, cerr("FORBIDDEN", "cleanup_disabled"))
		return
	}
	_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(cleanupDecideTimeout + 30*time.Second))
	dctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), cleanupDecideTimeout) // a browser that goes away does not stop a removal half way
	defer cancel()
	res, e := h.cl.Decide(dctx, m.kind, m.name, m.yes, a.Operator)
	if e != nil {
		reason := e.Reason
		if !reasonShape.MatchString(reason) {
			reason = ""
		}
		code := e.Code
		if _, known := codeStatus[code]; !known {
			code = "INTERNAL"
		}
		h.refuse(w, a, cerr(code, reason))
		return
	}
	state, word := res.Record.State, res.Record.Word
	if !reasonShape.MatchString(state) {
		state = ""
	}
	if !reasonShape.MatchString(word) {
		word = ""
	}
	a.Outcome, a.Reason = state, word
	h.audit(a)
	out := map[string]any{"state": state}
	if word != "" {
		out["word"] = word
	}
	h.write(w, http.StatusOK, out)
}
