package mcp

import (
	"context"
	"time"

	"github.com/nevzatcirak/cirak/internal/execution"
	"github.com/nevzatcirak/cirak/internal/lifecycle"
)

// ADR-025 A1 (D77): archive_session and unarchive_session for a Claude Code session. The overlay entry is the canonical claudecode:<uuid>; the
// guards are those of an OpenCode session (read-only Bridge, ACL and root admission, the lifecycle root's archive mode, the overlay write role,
// the cap, the re-check before the write) with the Claude meaning of "idle":
//   - the Bridge holds no guard and runs no child (ADR-021 section 6): the Claude executor's lifecycle reservation, which refuses while a run
//     holds the session and keeps a new run out until the write is done;
//   - no human claude holds the session: the single-writer scan (ADR-035 S3a, D74). "found" is SESSION_BUSY interactive_holder, without the
//     pid; anything but "none" is FORBIDDEN holder_scan_unknown (the two-user mode has no scan, so it never archives a Claude session).
// The native transcript is not read: a session whose transcript ends with an unanswered question is idle once nothing runs or holds it.

// claudeLifecycleReserver is the Claude executor's lifecycle reservation (claudewire.Harness).
type claudeLifecycleReserver interface {
	ReserveLifecycle(session string) (func(), error)
}

// claudeHolderRefusal maps the scan's word to a refusal: nil only for a completed scan that found no holder.
func claudeHolderRefusal(word string) error {
	switch word {
	case "none":
		return nil
	case "found":
		return &execution.Error{Code: "SESSION_BUSY", Message: "an interactive claude holds the session", Reason: "interactive_holder"}
	default:
		return &execution.Error{Code: "FORBIDDEN", Message: "the single-writer scan could not tell whether an interactive claude holds the session", Reason: "holder_scan_unknown"}
	}
}

func (s *Server) claudeArchiveCall(ctx context.Context, name, id string, ev *archiveEvidence) (any, error) {
	c := s.Archive
	ev.sessionID = id
	sess, e := s.claudeSession(ctx, id)
	if e != nil {
		return nil, e
	}
	grant, err := c.auth.Authorize(ctx, sess.Root, lifecycle.ModeArchive)
	if err != nil {
		ev.rootIdx = c.rootIndex(sess.Root)
		return nil, archiveAuthRefusal(name, err)
	}
	ev.rootIdx = c.rootIndex(grant.Root)
	scan, scans := s.Claude.(claudeHolderScan)
	reserver, reserves := s.Claude.(claudeLifecycleReserver)
	if !scans || !reserves {
		return nil, &execution.Error{Code: "FORBIDDEN", Message: "this Claude adapter cannot archive a session (no single-writer scan or lifecycle reservation)", Reason: "holder_scan_unknown"}
	}
	if err := c.store.Err(); err != nil {
		return nil, overlayError(err)
	}
	if !c.store.CanWrite() {
		return nil, overlayError(nil)
	}
	release, err := reserver.ReserveLifecycle(id)
	if err != nil {
		return nil, err
	}
	defer release()
	uuid := sess.UUID()
	if e := claudeHolderRefusal(holderWord(ctx, scan, uuid, sess.Root)); e != nil {
		return nil, e
	}
	if archiveHook != nil {
		archiveHook()
	}
	if err := c.charge(ev); err != nil {
		return nil, err
	}
	// The re-check immediately before the write: the authorization, the admission (same directory) and the scan again.
	if err := grant.Recheck(ctx); err != nil {
		return nil, archiveAuthRefusal(name, err)
	}
	again, e := s.claudeSession(ctx, id)
	if e != nil {
		return nil, e
	}
	if again.Root != sess.Root {
		return nil, execution.Fail("SESSION_BUSY", "the session's directory changed during the call; nothing changed")
	}
	if e := claudeHolderRefusal(holderWord(ctx, scan, uuid, sess.Root)); e != nil {
		return nil, e
	}
	out := ArchiveOutput{SessionID: id}
	if name == "unarchive_session" {
		removed, err := c.store.Unarchive(ctx, id)
		if err != nil {
			return nil, overlayError(err)
		}
		ev.changed, out.Changed = removed, removed
		return out, nil
	}
	entry, archived, err := c.store.Archive(ctx, id, s.principalFor(ctx))
	if err != nil {
		return nil, overlayError(err)
	}
	ev.changed, out.Changed = archived, archived
	out.Archived, out.ArchivedAt = true, entry.ArchivedAt.UTC().Format(time.RFC3339)
	return out, nil
}

// holderWord runs the scan within the archive bound; the answer is one of the three words or it counts as "unknown".
func holderWord(ctx context.Context, scan claudeHolderScan, uuid, dir string) string {
	rctx, cancel := context.WithTimeout(ctx, archiveBound)
	defer cancel()
	word, _ := scan.HolderState(rctx, uuid, dir)
	return word
}
