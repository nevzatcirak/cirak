package mcp

import (
	"context"
	"log/slog"
	"sort"
	"strings"
	"time"

	"github.com/nevzatcirak/cirak/internal/adapters/opencode"
	"github.com/nevzatcirak/cirak/internal/lifecycle"
)

// ADR-036 slice S3 (section 7 and section 9 S3; D65 Q4): auto-archive of idle sessions, never auto-removal.
//
// When lifecycle.auto_archive_idle_days is set, the Bridge's timer (cmd/cirak) runs one pass at a time. A pass lists the
// sessions of every root that grants the archive mode (one scoped native READ per root), keeps the TOP-LEVEL sessions
// whose native time.updated is at least that many days old and that are not archived yet, and archives them, the most idle
// first, each through archive_session's OWN path (s.call): the static ACL, the lifecycle authorization with the archive
// mode (a non-git directory is refused there), the overlay checks, the lifecycle reservation, the preconditions (idle, no
// pending permission, no unfinished native message, no running child; every unreadable state is a refusal), archive_per_hour
// (one budget with the manual tools; the pass stops at the cap), the pre-write re-check and the one overlay write. Each
// call writes the same session_archive audit line as a manual archive, with trigger auto_archive_idle and the principal
// bridge:auto_archive.
//
// The pass makes no native write and has no path to one: archive is an overlay label. Removal stays an explicit call of
// the Chat tool and only that (section 7: "No timer deletes anything"); the proof is the counting fake of the
// tests (zero native writes); an AST check of this file is only a tripwire against an obvious edit.
// A session without a usable native time is never taken as idle.

const (
	autoArchiveTrigger   = "auto_archive_idle"
	autoArchivePrincipal = "bridge:auto_archive"
)

type autoArchiveKey struct{}

func isAutoArchive(ctx context.Context) bool {
	v, _ := ctx.Value(autoArchiveKey{}).(bool)
	return v
}

// principalFor is the audit principal of a call: the Bridge's own timer for an auto-archive pass, else the caller.
func (s *Server) principalFor(ctx context.Context) string {
	if isAutoArchive(ctx) {
		return autoArchivePrincipal
	}
	return s.auditPrincipal()
}

// AutoArchiveResult is what one pass did: the idle candidates it found, how many it archived, how many archive_session
// refused (busy, waiting, unauthorized, the cap...), and whether the hourly cap (or a full overlay) ended the pass early.
type AutoArchiveResult struct {
	Considered int
	Archived   int
	Refused    int
	Stopped    bool
}

type autoCandidate struct {
	id      string
	updated time.Time
}

// AutoArchiveIdle is one auto-archive pass at now. It does nothing on a read-only Bridge, without the archive tools or
// when auto_archive_idle_days is not set.
func (s *Server) AutoArchiveIdle(ctx context.Context, now time.Time) AutoArchiveResult {
	var res AutoArchiveResult
	c := s.Archive
	if c == nil || s.ReadOnly || s.Runs == nil || s.Client == nil || s.Policy == nil || !c.cfg.AutoArchiveEnabled() {
		return res
	}
	// An operator's unarchive is honoured (review #1136 P2): a record that cannot be read stops the pass, since it could undo one.
	unarchived, err := c.store.UnarchiveRecords()
	if err != nil {
		slog.Warn("auto-archive: the record of operators' unarchives cannot be read; nothing is archived this pass")
		return res
	}
	cands := s.autoArchiveCandidates(ctx, c, now, unarchived)
	res.Considered = len(cands)
	actx := context.WithValue(ctx, autoArchiveKey{}, true)
	for _, x := range cands {
		if ctx.Err() != nil {
			break
		}
		_, err := s.call(actx, "archive_session", args{SessionID: "opencode:" + x.id})
		if err == nil {
			res.Archived++
			continue
		}
		res.Refused++
		if envelope(err).Code == "SESSION_LIMIT" {
			// archive_per_hour reached (or the overlay is full): every later call would be refused the same way.
			res.Stopped = true
			break
		}
	}
	if res.Considered > 0 {
		slog.Info("auto-archive pass", "considered", res.Considered, "archived", res.Archived, "refused", res.Refused, "stopped_at_cap", res.Stopped)
	}
	return res
}

// autoArchiveCandidates lists the idle, not yet archived, top-level sessions of the archive-mode roots, the most idle first.
// A root whose list cannot be read completely is skipped for this pass (never guessed).
//
// A session an operator unarchived is skipped while its native time.updated is not after the time recorded at that unarchive.
func (s *Server) autoArchiveCandidates(ctx context.Context, c *ArchiveConfig, now time.Time, unarchived map[string]time.Time) []autoCandidate {
	threshold := time.Duration(c.cfg.AutoArchiveIdleDays) * 24 * time.Hour
	seen := map[string]bool{}
	var out []autoCandidate
	for i, r := range c.cfg.Roots {
		if !r.Allows(lifecycle.ModeArchive) {
			continue
		}
		lctx, cancel := context.WithTimeout(ctx, archiveBound)
		sessions, err := s.Client.WithDirectory(r.Path).ListScoped(lctx, createCountWindow+1)
		cancel()
		if err != nil || len(sessions) > createCountWindow {
			slog.Warn("auto-archive: the sessions of a root could not be listed completely; the root is skipped this pass", "root_id", i)
			continue
		}
		prefix := strings.TrimSuffix(r.Path, "/") + "/"
		for _, v := range sessions {
			if seen[v.ID] || v.ParentID != "" || !opencode.ValidID(v.ID, "ses") {
				continue
			}
			if v.Directory != r.Path && !strings.HasPrefix(v.Directory, prefix) {
				continue
			}
			up, ok := v.UpdatedAt()
			if !ok || now.Sub(up) < threshold {
				continue
			}
			if !s.Policy.Admits(v.ID) || c.store.ArchivedKnown("opencode:"+v.ID) {
				continue
			}
			if rec, ok := unarchived["opencode:"+v.ID]; ok && !up.After(rec) {
				continue // the operator unarchived it and it has not been used since
			}
			seen[v.ID] = true
			out = append(out, autoCandidate{id: v.ID, updated: up})
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if !out[i].updated.Equal(out[j].updated) {
			return out[i].updated.Before(out[j].updated)
		}
		return out[i].id < out[j].id
	})
	return out
}
