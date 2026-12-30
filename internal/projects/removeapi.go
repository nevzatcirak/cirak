package projects

import (
	"context"
	"net/http"
	"regexp"
)

// PROJECT-REMOVE: the route of the console. The body is the empty object (the gate's canonical body): the project is the one named in the path, and nothing else can be said. Only the owner,
// only from the console; every closed word of the answer is from the Remover.

// ProjectRemover is the Remover as the handler uses it. A nil one means this process cannot remove: the route is FORBIDDEN `remove_disabled`.
type ProjectRemover interface {
	Remove(ctx context.Context, name string) (RemoveResult, *Error)
}

// WithRemover gives the console handler h the removal of projects. A handler that is not the projects console's, or a nil (typed nil included) remover, is returned as it is.
func WithRemover(h http.Handler, rm ProjectRemover) http.Handler {
	ch, ok := h.(*consoleHandler)
	if !ok {
		return h
	}
	if r, isR := rm.(*Remover); isR && r == nil {
		rm = nil
	}
	ch.rm = rm
	return ch
}

// refusedName is the shape of a workspace or an agent named in a refusal: a closed shape, so a name read from a record can carry nothing else.
var refusedName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)

func (h *consoleHandler) removeProject(ctx context.Context, w http.ResponseWriter, a ConsoleAudit, name string, raw []byte) {
	if _, err := strictObject(raw); err != nil {
		h.refuse(w, a, cerr("INVALID_INPUT", "json"))
		return
	}
	if h.rm == nil {
		h.refuse(w, a, cerr("FORBIDDEN", "remove_disabled"))
		return
	}
	res, err := h.rm.Remove(ctx, name)
	if err != nil {
		ce := fromServiceError(err)
		if ce.reason == ReasonWorkspacesExist {
			names := []string{}
			for _, n := range res.Names {
				if refusedName.MatchString(n) && len(names) < maxRemoveNames {
					names = append(names, n)
				}
			}
			a.Outcome, a.Code, a.Reason = "refused", ce.code, ce.reason
			h.audit(a)
			h.write(w, ce.status, map[string]any{"error_code": ce.code, "reason": ce.reason, "names": names})
			return
		}
		h.refuse(w, a, ce)
		return
	}
	kept := res.CloneKept
	if kept != "" && kept != CloneKeptUnsaved && kept != CloneKeptUnread && kept != CloneKeptFailed {
		kept = CloneKeptUnread
	}
	a.Outcome, a.Reason = "removed", kept
	h.audit(a)
	h.write(w, http.StatusOK, map[string]any{"project": name, "removed": true, "clone_kept": kept})
}
