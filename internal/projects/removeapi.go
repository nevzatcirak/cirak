package projects

import (
	"context"
	"net/http"
	"regexp"
	"time"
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
// RemoveTimeout bounds one removal at the Bridge: the archive of the clone, then the removal of the entry and of the clone. The gate waits a little longer.
const RemoveTimeout = 10 * time.Minute

// archiveStamp is the shape of the name of an archive (a UTC time), the one thing of it the answer carries.
var archiveStamp = regexp.MustCompile(`^[0-9]{8}T[0-9]{6}Z$`)

// nestedPathShape is the shape of a path named in a refusal: a closed set of characters and a bound, so a path read from a clone carries no markup, no control character and no more than 200 bytes.
var nestedPathShape = regexp.MustCompile(`^[A-Za-z0-9._/+@=,~ -]{1,200}$`)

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
	// the archive of a big clone takes longer than the socket's ordinary write bound: this one answer gets its own, and a browser that goes away does not stop a removal half way
	_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(RemoveTimeout + 30*time.Second))
	rctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), RemoveTimeout)
	defer cancel()
	res, err := h.rm.Remove(rctx, name)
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
		if ce.reason == ReasonNestedRepository {
			paths := []string{}
			for _, n := range res.Nested {
				if nestedPathShape.MatchString(n) && len(paths) < maxRemoveNames {
					paths = append(paths, n)
				}
			}
			a.Outcome, a.Code, a.Reason = "refused", ce.code, ce.reason
			h.audit(a)
			h.write(w, ce.status, map[string]any{"error_code": ce.code, "reason": ce.reason, "paths": paths})
			return
		}
		h.refuse(w, a, ce)
		return
	}
	kept := res.CloneKept
	if kept != "" && kept != CloneKeptFailed {
		kept = CloneKeptFailed // a word that is not one of ours is never passed on as it is
	}
	stamp := res.Archive
	if !archiveStamp.MatchString(stamp) {
		stamp = ""
	}
	a.Outcome, a.Reason = "removed", kept
	h.audit(a)
	h.write(w, http.StatusOK, map[string]any{"project": name, "removed": true, "archive": stamp, "clone_kept": kept, "key_removed": res.KeyRemoved})
}
