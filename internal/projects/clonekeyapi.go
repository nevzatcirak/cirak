package projects

import "net/http"

// CLONE-KEY (D210): the one route of the key for reading private projects on the projects socket. The rules of the other templates apply (method, no query, one content type, 4 KiB, a strict
// body, a valid operator login); the VALUE of the key passes through this handler once, into CloneKeyAdmin.SetToken, and is in no answer, no log and no audit line.

const (
	routeCloneKey = "/clone-key"
	eventCloneKey = "clone_key"
)

// CloneKeyAdmin is what the Bridge supplies: the store of the key. nil: the route is FORBIDDEN `clone_key_disabled`. An error with a closed reason (ClosedReasoner) is answered with it.
type CloneKeyAdmin interface {
	SetToken(token, expires, operator string) error
	ClearToken(operator string) error
}

func (h *consoleHandler) cloneKey(w http.ResponseWriter, a ConsoleAudit, raw []byte) {
	req, reason := DecodePublishToken(raw) // the same body as the publishing key's: {"action":"set","value":"...","expires":"YYYY-MM-DD"} or {"action":"clear"}
	if reason != "" {
		h.refuse(w, a, cerr("INVALID_INPUT", reason))
		return
	}
	if h.ck == nil {
		h.refuse(w, a, cerr("FORBIDDEN", "clone_key_disabled"))
		return
	}
	var err error
	if req.Action == "clear" {
		err = h.ck.ClearToken(a.Operator)
		a.Outcome = "key_cleared"
	} else {
		err = h.ck.SetToken(req.Value, req.Expires, a.Operator)
		a.Outcome = "key_set"
	}
	if err != nil {
		h.refuse(w, a, publishReason(err))
		return
	}
	h.audit(a)
	h.write(w, http.StatusOK, map[string]any{"key": req.Action})
}
