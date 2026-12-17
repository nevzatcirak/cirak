package mcp

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"time"

	"github.com/nevzatcirak/cirak/internal/adapters/claudecode"
	"github.com/nevzatcirak/cirak/internal/audit"
	"github.com/nevzatcirak/cirak/internal/execution"
	"github.com/nevzatcirak/cirak/internal/lifecycle"
	"github.com/nevzatcirak/cirak/internal/overlay"
	"github.com/nevzatcirak/cirak/internal/security"
)

// ADR-036 S2 (D75 item 3, D77): delete_session for a Claude Code session. The guards are S1's, as they apply to a session with no child
// (confirm_tree_size is always 1: projects/<name>/<uuid>/subagents/ is the same session's data), plus the single-writer scan:
//
//	1 mode (Authorize(dir, ModeDelete))                  7 per-call approval (destructiveHint; human_verified=false)
//	2 admission by root (never the static ACL)           8 delete_per_hour: one unit, charged before the intent line
//	3 idle: no Bridge run (the Claude executor's         9 read-only: a call is FORBIDDEN
//	  lifecycle reservation) and no interactive claude  10 the reservation; the last read (the removal's own check) is the last step
//	  (the scan: found -> SESSION_BUSY                  11 the intent line through the attempt writer BEFORE the removal
//	  interactive_holder, else holder_scan_unknown)     12 one removal, never retried, proved by re-reading every target
//	5 archive-first, clock max(archived_at, enabled)
//	6 typed confirmation (the id, and a tree of 1)
//
// Guard 4 (no force path) holds as it does for OpenCode: nothing here releases a guard. The removal (claudewire.RemoveSession) is
// fd-relative under the admitted chain and never follows a symlink; it removes the five documented targets and nothing else.

// claudeRemover is the Claude adapter's removal (claudewire.Harness): the read-only check, then the removal.
type claudeRemover interface {
	CheckRemoval(claudecode.Admitted) error
	RemoveSession(claudecode.Admitted, func(string)) (claudecode.Removal, error)
}

// removalRefusal maps a refused removal check: a component that is not the store's own, or a chain that changed since admission, is
// store_component_unsafe; a store over the removal bound is tree_too_large; a platform without the removal is claude_delete_unsupported.
func removalRefusal(err error) error {
	switch {
	case errors.Is(err, claudecode.ErrRemovalBound):
		return deleteRefusal("FORBIDDEN", reasonTreeTooLarge, "the session's data is larger than the removal walks; nothing was deleted")
	case errors.Is(err, claudecode.ErrRemovalUnsupported):
		return deleteRefusal("FORBIDDEN", reasonClaudeDelete, "this platform has no fd-relative removal; nothing was deleted")
	default:
		return deleteRefusal("FORBIDDEN", reasonStoreUnsafe, "a component of the session's data is a symlink, not the store's own, or changed since admission; nothing was deleted")
	}
}

func (s *Server) deleteClaudeOnce(ctx context.Context, c *DeleteConfig, a args, id string, ev *deleteEvidence) (DeleteOutput, error) {
	// Guard 11 first: a latched writer means no audited mutation and no read.
	if c.attempts.Unavailable() {
		return DeleteOutput{}, auditUnavailableErr()
	}
	if err := c.store.Err(); err != nil || !c.store.CanWrite() {
		return DeleteOutput{}, deleteStateErr("the archive overlay is unavailable")
	}
	st, err := c.store.DeleteState()
	if err != nil {
		return DeleteOutput{}, deleteStateErr("deleted.json cannot be used")
	}
	// Guard 2: the operator's static list is immutable for Chat.
	if s.Policy.Admission(id) == security.AdmittedByACL {
		return DeleteOutput{}, deleteRefusal("FORBIDDEN", reasonStaticACL, "the session is on the operator's static ACL; Chat cannot delete it")
	}
	remover, removes := s.Claude.(claudeRemover)
	scan, scans := s.Claude.(claudeHolderScan)
	reserver, reserves := s.Claude.(claudeLifecycleReserver)
	if !removes || !scans || !reserves {
		return DeleteOutput{}, deleteRefusal("FORBIDDEN", reasonClaudeDelete, "this Claude adapter cannot delete a session (no removal, single-writer scan or lifecycle reservation)")
	}
	bctx, cancel := context.WithTimeout(ctx, deleteBudget)
	defer cancel()
	sess, e := s.claudeSession(bctx, id)
	if e != nil {
		return DeleteOutput{}, e
	}
	if sess.Admitted == nil || sess.Admitted.Transcript == "" {
		return DeleteOutput{}, deleteRefusal("FORBIDDEN", reasonClaudeDelete, "only a session admitted by root (with its resolved transcript) can be deleted")
	}
	// Guard 1.
	grant, err := c.auth.Authorize(bctx, sess.Root, lifecycle.ModeDelete)
	if err != nil {
		return DeleteOutput{}, archiveAuthRefusal(deleteToolName, err)
	}
	ev.rootIdx = c.rootIndex(grant.Root)
	// Guard 5.
	hours, eerr := c.archiveFirst(st, id, grant.Root)
	if eerr != nil {
		return DeleteOutput{}, eerr
	}
	ev.archivedHours = hours
	ev.treeSize = 1
	// Guard 6.
	if a.ConfirmTreeSize != 1 {
		return DeleteOutput{}, deleteRefusal("INVALID_INPUT", reasonConfirm, fmt.Sprintf("confirm_tree_size %d does not match a Claude Code session (always 1); read get_session delete_preview again", a.ConfirmTreeSize))
	}
	// Guards 10 and 3: the Bridge's reservation, then no interactive claude.
	release, rerr := reserver.ReserveLifecycle(id)
	if rerr != nil {
		return DeleteOutput{}, rerr
	}
	defer release()
	uuid := sess.UUID()
	if e := claudeHolderRefusal(holderWord(bctx, scan, uuid, sess.Root)); e != nil {
		return DeleteOutput{}, e
	}
	if err := remover.CheckRemoval(*sess.Admitted); err != nil {
		return DeleteOutput{}, removalRefusal(err)
	}
	// Guard 8.
	refund, cerr := c.charge(1)
	if cerr != nil {
		return DeleteOutput{}, cerr
	}
	defer func() {
		if !ev.sent {
			refund()
		}
	}()
	if deleteHook != nil {
		deleteHook("before_last_read")
	}
	// The re-check under the reservation: guards 1, 2 (the admission, same directory and transcript), 5 and 3, then the removal's own check
	// on the fresh admission as the last step before the intent line.
	if err := grant.Recheck(bctx); err != nil {
		return DeleteOutput{}, archiveAuthRefusal(deleteToolName, err)
	}
	again, e := s.claudeSession(bctx, id)
	if e != nil {
		return DeleteOutput{}, e
	}
	if again.Admitted == nil || again.Root != sess.Root || again.Admitted.Transcript != sess.Admitted.Transcript {
		return DeleteOutput{}, deleteRefusal("INVALID_INPUT", reasonTreeChanged, "the session's directory or transcript changed since it was confirmed; nothing was deleted")
	}
	if st, err = c.store.DeleteState(); err != nil {
		return DeleteOutput{}, deleteStateErr("deleted.json cannot be used")
	}
	if _, eerr := c.archiveFirst(st, id, grant.Root); eerr != nil {
		return DeleteOutput{}, eerr
	}
	if e := claudeHolderRefusal(holderWord(bctx, scan, uuid, sess.Root)); e != nil {
		return DeleteOutput{}, e
	}
	if err := remover.CheckRemoval(*again.Admitted); err != nil {
		return DeleteOutput{}, removalRefusal(err)
	}
	if bctx.Err() != nil {
		return DeleteOutput{}, deleteTimeout()
	}
	// Guard 11: the intent line, or no removal.
	actx, acancel := auditCtx()
	werr := c.attempts.WritePhase(actx, audit.PhaseAttempt, ev.fields())
	acancel()
	if werr != nil {
		if errors.Is(werr, audit.ErrInvalid) {
			return DeleteOutput{}, execution.Fail("INTERNAL", "the audit record was refused; nothing was deleted")
		}
		return DeleteOutput{}, auditUnavailableErr()
	}
	// Guard 12: one removal, never retried, then the proof (every target read again by the removal itself).
	ev.sent = true
	removal, rmErr := remover.RemoveSession(*again.Admitted, nil)
	out := DeleteOutput{SessionID: id, TreeSize: 1, Root: grant.Root, NotRemoved: append([]string(nil), claudecode.NotRemoved...), HumanVerified: false}
	res := ev.fields()
	var result error
	if rmErr == nil && removal.Present == 0 {
		out.Deleted = true
		res["outcome"] = "deleted"
		tctx, tcancel := auditCtx()
		if err := c.store.Tombstone(tctx, []string{id}); err != nil {
			slog.Warn("session delete: the tombstone was not written", "session_id", id, "error", overlay.KindOf(err))
		}
		tcancel()
	} else {
		present := removal.Present
		if present == 0 {
			present = 1 // an error with no target left unread still proves nothing
		}
		res["outcome"], res["error_code"], res["still_present"] = "unknown", "UNKNOWN_OUTCOME", strconv.Itoa(present)
		result = &execution.Error{Code: "UNKNOWN_OUTCOME", Message: fmt.Sprintf("the removal ran once and was not proved (%d of the session's paths still present or unreadable); it is never retried: read the audit", present)}
	}
	rctx, rcancel := auditCtx()
	_ = c.attempts.WritePhase(rctx, audit.PhaseResult, res)
	rcancel()
	if result != nil {
		return DeleteOutput{}, result
	}
	return out, nil
}

// claudeDeletePreview is the get_session hint for a Claude session under a delete-mode root (guard 6): a tree of 1, the archive-first time,
// and what blocks the delete from what the Bridge knows without a process scan or a filesystem walk (the delete runs both). Not a grant.
func (s *Server) claudeDeletePreview(sess claudecode.Session) *DeletePreview {
	c := s.Delete
	if c == nil || !c.underDeleteRoot(sess.Root) {
		return nil
	}
	st, err := c.store.DeleteState()
	if err != nil || c.store.Err() != nil {
		return &DeletePreview{State: previewUnavailable}
	}
	p := &DeletePreview{State: previewOK, TreeSize: 1}
	if eligible, _, eerr := c.eligibleAt(st, sess.ID, rootOfDelete(c, sess.Root)); eerr == nil {
		p.EligibleAt = eligible.UTC().Format(time.RFC3339)
		if c.now().Before(eligible) {
			p.BlockedBy = reasonArchiveFirst
		}
	} else {
		p.BlockedBy = reasonArchiveFirst
	}
	if p.BlockedBy == "" && s.Claude.State(sess.ID) != "idle" {
		p.BlockedBy = reasonPreviewBusy
	}
	if sess.Admitted == nil {
		p.BlockedBy = reasonClaudeDelete // only a session admitted by root can be deleted
	}
	if s.Policy.Admission(sess.ID) == security.AdmittedByACL {
		p.BlockedBy = reasonStaticACL
	}
	return p
}
