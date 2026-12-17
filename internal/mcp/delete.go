package mcp

// ADR-036 slice S1 (ACCEPTED, D65): delete_session for OpenCode sessions, and the read-only delete_preview of get_session.
//
// The one native write is DELETE /session/<id>?directory=<the admitted session's canonical directory> on the pinned 1.19.x route.
// It removes the native session records and messages of the whole child tree (O4, O5); it never touches the working directory,
// repository files, Git data, worktrees or snapshots (O6), and this file makes no filesystem call besides deleted.json. Every guard
// of ADR-036 section 4 is fail-closed and is checked at call time and again under the reservation immediately before the write:
//
//	1 mode (Authorize(dir, ModeDelete), every node)     7 per-call approval (destructiveHint; human_verified=false)
//	2 admission (no static-ACL session, every node)     8 delete_per_hour counts SESSIONS, charged before the intent line
//	3 idle tree (status, permission, history, guards)   9 read-only: no tool, a call is FORBIDDEN
//	4 no force path (operator release_guard first)     10 the reservation over the tree; the last tree read is the last step
//	5 archive-first, clock max(archived_at, enabled)   11 the intent line through the attempt writer BEFORE the write
//	6 typed confirmation (id and live tree size)       12 one write, never retried, the outcome proved by NOT_FOUND re-reads
//
// The two live shapes of PR #1005 (comment 7556060585) get no separate path: ADR-036 resolves them through the guards above, so a
// non-Git directory is FORBIDDEN non_git (guard 1 keeps ADR-022 3.2 rule 3) and a native history with an unfinished assistant message
// is SESSION_BUSY (guard 3), exactly as archive_session refuses them.

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/nevzatcirak/cirak/internal/adapters/opencode"
	"github.com/nevzatcirak/cirak/internal/audit"
	"github.com/nevzatcirak/cirak/internal/execution"
	"github.com/nevzatcirak/cirak/internal/lifecycle"
	"github.com/nevzatcirak/cirak/internal/overlay"
	"github.com/nevzatcirak/cirak/internal/security"
)

// Bounds (ADR-036 section 3.1 and guards 3 and 6). Variables only so a test can shorten them.
var (
	// deleteBudget bounds the tree read and the per-node status, permission and history reads of one call (guard 3).
	deleteBudget = 10 * time.Second
	// previewBudget is the smaller budget of the get_session preview (guard 6).
	previewBudget = 2 * time.Second
	// deleteWriteBound bounds the one DELETE; a timeout is UNKNOWN_OUTCOME, never a retry.
	deleteWriteBound = 30 * time.Second
	// deleteHook is a test seam called at named stages ("before_last_read"). Nil in production.
	deleteHook func(stage string)
)

const (
	deleteMaxNodes  = 200
	deleteMaxDepth  = 16
	previewMaxNodes = 50
	previewMaxDepth = 8
	deleteIdemMax   = 1024

	reasonStaticACL      = "static_acl_session"
	reasonArchiveFirst   = "archive_first"
	reasonTreeTooLarge   = "tree_too_large"
	reasonChildOutside   = "child_outside_delete_root"
	reasonTreeChanged    = "tree_changed"
	reasonConfirm        = "confirmation_mismatch"
	reasonClaudeDelete   = "claude_delete_unsupported"
	reasonStoreUnsafe    = "store_component_unsafe"
	reasonDeleteState    = "delete_state_unavailable"
	reasonTreeHidden     = "tree_not_deletable"
	reasonPreviewBusy    = "session_busy"
	previewOK            = "ok"
	previewTooLargeSlow  = "too_large_or_slow"
	previewUnavailable   = "unavailable"
	deleteToolName       = "delete_session"
	deleteNotRemovedNote = "snapshots,logs,remote_share_unverified"
)

// DeleteStore is what delete_session needs of the overlay: the archive entries (guard 5) and deleted.json.
type DeleteStore interface {
	Get(id string) (overlay.Entry, bool)
	CanWrite() bool
	Err() error
	DeleteState() (overlay.DeleteState, error)
	EnableDelete(ctx context.Context, roots []string) error
	Tombstone(ctx context.Context, ids []string) error
	Tombstoned(id string) bool
}

// DeleteConfig enables delete_session (and the get_session delete_preview). A Server whose Delete is nil registers neither.
type DeleteConfig struct {
	cfg      *lifecycle.Config
	auth     *lifecycle.Authorizer
	store    DeleteStore
	attempts execution.AttemptWriter
	now      func() time.Time

	mu    sync.Mutex
	spent []deleteCharge           // the sliding hour of guard 8, in sessions (memory only, like archive_per_hour)
	idem  map[string]*deleteRecord // idempotency records of calls that sent their DELETE (memory only)
	order []string
}

type deleteCharge struct {
	at    time.Time
	units int
}

type deleteRecord struct {
	fingerprint string
	pending     bool
	out         DeleteOutput
	err         error
}

// NewDeleteConfig builds the tool's state. The store must hold the overlay write role and the writer must be the process-wide
// attempt writer (audit.Default() in production: one journal, one latch with reply_permission).
func NewDeleteConfig(cfg *lifecycle.Config, store DeleteStore, attempts execution.AttemptWriter) (*DeleteConfig, error) {
	if !cfg.DeleteEnabled() {
		return nil, errors.New("no lifecycle root grants the delete mode")
	}
	if store == nil || !store.CanWrite() {
		return nil, errors.New("delete_session needs an overlay store that holds the write role")
	}
	if attempts == nil {
		return nil, errors.New("delete_session needs the attempt writer")
	}
	a, err := lifecycle.NewAuthorizer(cfg)
	if err != nil {
		return nil, err
	}
	return &DeleteConfig{cfg: cfg, auth: a, store: store, attempts: attempts, now: time.Now, idem: map[string]*deleteRecord{}}, nil
}

// Enable records delete_enabled_at for every delete root that has none (guard 5, D65 Q6 (a)). It is called once at startup; on an
// error the roots without a stored time stay refused (delete_state_unavailable), never treated as "long ago".
func (c *DeleteConfig) Enable(ctx context.Context) error {
	var roots []string
	for _, r := range c.cfg.Roots {
		if r.Allows(lifecycle.ModeDelete) {
			roots = append(roots, r.Path)
		}
	}
	return c.store.EnableDelete(ctx, roots)
}

// DeleteOutput is the result of delete_session (ADR-036 section 5).
type DeleteOutput struct {
	SessionID     string   `json:"session_id"`
	Deleted       bool     `json:"deleted"`
	TreeSize      int      `json:"tree_size"`
	Root          string   `json:"root"`
	NotRemoved    []string `json:"not_removed"`
	HumanVerified bool     `json:"human_verified"`
	Replay        bool     `json:"replay,omitempty"`
}

// DeletePreview is the read-only hint of get_session for a session under a delete-mode root (guard 6). It is not a grant: the delete
// re-reads everything under its own budget. Children the caller could not authorize are only counted, never named.
type DeletePreview struct {
	State           string   `json:"state"`
	TreeSize        int      `json:"tree_size,omitempty"`
	TreeSizeAtLeast int      `json:"tree_size_at_least,omitempty"`
	ChildIDs        []string `json:"child_ids,omitempty"`
	OtherChildren   int      `json:"other_children,omitempty"`
	EligibleAt      string   `json:"eligible_at,omitempty"`
	BlockedBy       string   `json:"blocked_by,omitempty"`
}

// DeleteInput is the closed input of delete_session: no title, pattern, list, force, directory or harness override.
type DeleteInput struct {
	SessionID        string `json:"session_id"`
	ConfirmSessionID string `json:"confirm_session_id"`
	ConfirmTreeSize  int    `json:"confirm_tree_size"`
	IdempotencyKey   string `json:"idempotency_key"`
}

func deleteRefusal(code, reason, msg string) *execution.Error {
	return &execution.Error{Code: code, Reason: reason, Message: msg}
}

func auditUnavailableErr() *execution.Error {
	return deleteRefusal("UPSTREAM_FAILURE", "audit_unavailable", "the audit record cannot be written; nothing was deleted (the audit is unavailable until restart)")
}

func deleteStateErr(msg string) *execution.Error {
	return deleteRefusal("UPSTREAM_FAILURE", reasonDeleteState, msg+"; nothing was read or deleted")
}

func deleteTimeout() *execution.Error {
	return &execution.Error{Code: "UPSTREAM_TIMEOUT", Message: "the idle-check budget ran out; nothing was deleted", Retryable: true}
}

func (c *DeleteConfig) rootIndex(root string) int {
	for i, r := range c.cfg.Roots {
		if r.Path == root {
			return i
		}
	}
	return -1
}

func (c *DeleteConfig) underDeleteRoot(dir string) bool {
	for _, r := range c.cfg.Roots {
		if r.Allows(lifecycle.ModeDelete) && (dir == r.Path || strings.HasPrefix(dir, strings.TrimSuffix(r.Path, "/")+"/")) {
			return true
		}
	}
	return false
}

// ---- the hourly cap (guard 8) ------------------------------------------------------------------------------------------------

func (c *DeleteConfig) pruneLocked(now time.Time) int {
	kept, used := c.spent[:0], 0
	for _, ch := range c.spent {
		if now.Sub(ch.at) < time.Hour {
			kept, used = append(kept, ch), used+ch.units
		}
	}
	c.spent = kept
	return used
}

// unitsUsed is the number of sessions charged in the current hour.
func (c *DeleteConfig) unitsUsed() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.pruneLocked(c.now())
}

// charge reserves units for the tree; the returned refund gives them back (every refusal before the DELETE is sent).
func (c *DeleteConfig) charge(units int) (refund func(), err error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	now := c.now()
	used := c.pruneLocked(now)
	if used+units > c.cfg.DeletePerHour {
		return nil, &execution.Error{Code: "SESSION_LIMIT", Retryable: true,
			Message: fmt.Sprintf("delete_per_hour %d sessions: %d used this hour, the tree holds %d; nothing was deleted", c.cfg.DeletePerHour, used, units)}
	}
	ch := &deleteCharge{at: now, units: units}
	c.spent = append(c.spent, *ch)
	once := sync.Once{}
	return func() {
		once.Do(func() {
			c.mu.Lock()
			defer c.mu.Unlock()
			for i, x := range c.spent {
				if x.at.Equal(ch.at) && x.units == ch.units {
					c.spent = append(c.spent[:i], c.spent[i+1:]...)
					return
				}
			}
		})
	}, nil
}

// ---- idempotency (guard 12) --------------------------------------------------------------------------------------------------

func deleteFingerprint(a args) string {
	return a.SessionID + "\x00" + a.ConfirmSessionID + "\x00" + strconv.Itoa(a.ConfirmTreeSize)
}

// claim returns a recorded outcome for the key, or registers the key as in flight. done reports a replayable record.
func (c *DeleteConfig) claim(a args) (rec *deleteRecord, done bool, err error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	fp := deleteFingerprint(a)
	if r, ok := c.idem[a.IdempotencyKey]; ok {
		switch {
		case r.fingerprint != fp:
			return nil, false, execution.Fail("INVALID_INPUT", "idempotency_key was used for a different delete_session request")
		case r.pending:
			return nil, false, &execution.Error{Code: "SESSION_BUSY", Retryable: true, Message: "a delete_session with this idempotency_key is in flight"}
		}
		return r, true, nil
	}
	r := &deleteRecord{fingerprint: fp, pending: true}
	c.idem[a.IdempotencyKey] = r
	c.order = append(c.order, a.IdempotencyKey)
	for len(c.order) > deleteIdemMax {
		if old := c.idem[c.order[0]]; old != nil && !old.pending {
			delete(c.idem, c.order[0])
		}
		c.order = c.order[1:]
	}
	return r, false, nil
}

// settle records the outcome of a call that sent its DELETE, or forgets a refused one (a retry then runs every guard again).
func (c *DeleteConfig) settle(key string, rec *deleteRecord, sent bool, out DeleteOutput, err error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !sent {
		if c.idem[key] == rec {
			delete(c.idem, key)
		}
		return
	}
	rec.pending, rec.out, rec.err = false, out, err
}

// ---- the call ----------------------------------------------------------------------------------------------------------------

// deleteEvidence is what one call learned, for its audit lines.
type deleteEvidence struct {
	sessionID     string
	rootIdx       int
	treeSize      int
	archivedHours int
	keyHash       string
	principal     string
	sent          bool // the intent line was written and the DELETE issued
}

func (ev *deleteEvidence) fields() audit.Fields {
	f := audit.Fields{"tool": deleteToolName, "session_id": ev.sessionID, "root_id": strconv.Itoa(ev.rootIdx),
		"tree_size": strconv.Itoa(ev.treeSize), "archived_hours": strconv.Itoa(ev.archivedHours), "key_hash": ev.keyHash}
	if ev.principal != "" {
		f["principal"] = ev.principal
	}
	return f
}

func auditCtx() (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.Background(), 5*time.Second)
}

// deleteCall is delete_session. Every refusal before the intent line writes one phase=refused line; a call that sent its DELETE
// writes one phase=result line (deleted or unknown).
func (s *Server) deleteCall(ctx context.Context, a args) (any, error) {
	c := s.Delete
	if c == nil {
		return nil, execution.Fail("INVALID_INPUT", "unknown tool")
	}
	sum := sha256.Sum256([]byte(a.IdempotencyKey))
	ev := &deleteEvidence{rootIdx: -1, keyHash: hex.EncodeToString(sum[:8]), principal: s.auditPrincipal()}
	if overlay.ValidID(a.SessionID) {
		ev.sessionID = a.SessionID
	}
	out, err := s.deleteRun(ctx, c, a, ev)
	if err != nil && !ev.sent {
		f := audit.Clean(audit.Fields{"principal": ev.principal})
		f["tool"], f["outcome"], f["error_code"] = deleteToolName, "refused", envelope(err).Code
		if r := envelope(err).Reason; r != "" {
			f["reason"] = r
		}
		if ev.sessionID != "" {
			f["session_id"] = ev.sessionID
		}
		actx, cancel := auditCtx()
		if werr := c.attempts.WritePhase(actx, audit.PhaseRefused, f); werr != nil && !errors.Is(werr, audit.ErrUnavailable) {
			slog.Warn("session delete refused line not written", "error", werr.Error())
		}
		cancel()
	}
	if err != nil {
		return nil, err
	}
	return out, nil
}

func (s *Server) deleteRun(ctx context.Context, c *DeleteConfig, a args, ev *deleteEvidence) (DeleteOutput, error) {
	if s.ReadOnly {
		return DeleteOutput{}, execution.Fail("FORBIDDEN", "mutations disabled on this bridge")
	}
	if strings.HasPrefix(a.SessionID, "claudecode:") {
		// ADR-036 S2 (D75 item 3, D77): a canonical id with the Claude adapter enabled takes the Claude path; anything else is refused.
		cid, ok := s.claudeID(a.SessionID)
		if !ok {
			return DeleteOutput{}, deleteRefusal("FORBIDDEN", reasonClaudeDelete, "a Claude Code session can be deleted only through the enabled Claude adapter, by its canonical id")
		}
		return s.deleteGuarded(ctx, c, a, ev, func() (DeleteOutput, error) { return s.deleteClaudeOnce(ctx, c, a, cid, ev) })
	}
	id, e := native(a.SessionID)
	if e != nil {
		return DeleteOutput{}, e
	}
	return s.deleteGuarded(ctx, c, a, ev, func() (DeleteOutput, error) { return s.deleteOnce(ctx, c, a, id, ev) })
}

// deleteGuarded is the part of delete_session both harnesses share: the typed id confirmation (guard 6) and the idempotency record of a call
// that sent its write (a replay makes no second write and writes no line).
func (s *Server) deleteGuarded(_ context.Context, c *DeleteConfig, a args, ev *deleteEvidence, once func() (DeleteOutput, error)) (DeleteOutput, error) {
	if a.ConfirmSessionID != a.SessionID {
		return DeleteOutput{}, deleteRefusal("INVALID_INPUT", reasonConfirm, "confirm_session_id must equal session_id byte for byte")
	}
	rec, done, err := c.claim(a)
	if err != nil {
		return DeleteOutput{}, err
	}
	if done {
		out := rec.out
		out.Replay = true
		ev.sent = true // a replay writes no second line and makes no native call
		if rec.err != nil {
			return DeleteOutput{}, rec.err
		}
		return out, nil
	}
	out, err := once()
	c.settle(a.IdempotencyKey, rec, ev.sent, out, err)
	return out, err
}

// deleteOnce runs the guards and, if they all pass, the one write and its proof.
func (s *Server) deleteOnce(ctx context.Context, c *DeleteConfig, a args, id string, ev *deleteEvidence) (DeleteOutput, error) {
	// Guard 11 first: a latched writer means no audited native mutation at all, and no native read either.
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
	// Guard 2: the operator's static list is immutable for Chat, even under a delete root. No native read is needed to know it.
	if s.Policy.Admission(id) == security.AdmittedByACL {
		return DeleteOutput{}, deleteRefusal("FORBIDDEN", reasonStaticACL, "the session is on the operator's static ACL; Chat cannot delete it")
	}
	start := c.now()
	bctx, cancel := context.WithTimeout(ctx, deleteBudget)
	defer cancel()
	over := func() bool { return bctx.Err() != nil || c.now().Sub(start) > deleteBudget }

	// The root's own read: a NOT_FOUND here ends the call and wins over an empty children answer (O11).
	v, client, err := s.authorized(bctx, id)
	if err != nil {
		var he *opencode.HTTPError
		switch {
		case errors.As(err, &he) && he.Status == 404:
			return DeleteOutput{}, execution.Fail("NOT_FOUND", "the session does not exist (already deleted or never existed; see the audit)")
		case over():
			return DeleteOutput{}, deleteTimeout()
		}
		return DeleteOutput{}, err
	}
	// Guard 1 on the root.
	grant, err := c.auth.Authorize(bctx, v.Directory, lifecycle.ModeDelete)
	if err != nil {
		return DeleteOutput{}, archiveAuthRefusal(deleteToolName, err)
	}
	ev.rootIdx = c.rootIndex(grant.Root)
	// Guard 5.
	hours, eerr := c.archiveFirst(st, "opencode:"+id, grant.Root)
	if eerr != nil {
		return DeleteOutput{}, eerr
	}
	ev.archivedHours = hours
	// The tree, read the way the native remove walks it, and guards 1 and 2 on every child.
	tree, terr := s.deleteTree(bctx, client, v, deleteMaxNodes, deleteMaxDepth, over)
	if terr != nil {
		return DeleteOutput{}, terr
	}
	grants, gerr := s.checkChildren(bctx, c, tree, over)
	if gerr != nil {
		return DeleteOutput{}, gerr
	}
	ev.treeSize = len(tree)
	// Guard 6.
	if a.ConfirmTreeSize != len(tree) {
		return DeleteOutput{}, deleteRefusal("INVALID_INPUT", reasonConfirm, fmt.Sprintf("confirm_tree_size %d does not match the live tree (%d sessions); read get_session delete_preview again", a.ConfirmTreeSize, len(tree)))
	}
	// Guard 3, with the Bridge guards (an execution or a reservation holds a node).
	if e := s.deleteIdle(bctx, tree, true, over); e != nil {
		return DeleteOutput{}, e
	}
	// Guard 10: the reservation over the whole tree.
	for _, n := range tree {
		release, rerr := s.Runs.ReserveLifecycle(n.ID)
		if rerr != nil {
			return DeleteOutput{}, rerr
		}
		defer release()
	}
	// Guard 8: charged before the intent line, given back on every refusal before the DELETE.
	refund, cerr := c.charge(len(tree))
	if cerr != nil {
		return DeleteOutput{}, cerr
	}
	defer func() {
		if !ev.sent {
			refund()
		}
	}()
	// The re-check under the reservation: guards 1, 2, 5 and 3 again, then the last tree read as the last step before the write.
	if err := grant.Recheck(bctx); err != nil {
		return DeleteOutput{}, archiveAuthRefusal(deleteToolName, err)
	}
	for _, g := range grants {
		if err := g.Recheck(bctx); err != nil {
			return DeleteOutput{}, deleteRefusal("FORBIDDEN", reasonChildOutside, "a child session's directory changed; nothing was deleted")
		}
	}
	if st, err = c.store.DeleteState(); err != nil {
		return DeleteOutput{}, deleteStateErr("deleted.json cannot be used")
	}
	if _, eerr := c.archiveFirst(st, "opencode:"+id, grant.Root); eerr != nil {
		return DeleteOutput{}, eerr
	}
	if e := s.deleteIdle(bctx, tree, false, over); e != nil {
		return DeleteOutput{}, e
	}
	if deleteHook != nil {
		deleteHook("before_last_read")
	}
	last, terr := s.deleteTree(bctx, client, v, deleteMaxNodes, deleteMaxDepth, over)
	if terr != nil {
		return DeleteOutput{}, terr
	}
	if !sameTree(tree, last) {
		return DeleteOutput{}, deleteRefusal("INVALID_INPUT", reasonTreeChanged, "the session tree changed since it was confirmed; nothing was deleted")
	}
	if over() {
		return DeleteOutput{}, deleteTimeout()
	}
	// Guard 11: the intent line, or no write.
	actx, acancel := auditCtx()
	werr := c.attempts.WritePhase(actx, audit.PhaseAttempt, ev.fields())
	acancel()
	if werr != nil {
		if errors.Is(werr, audit.ErrInvalid) {
			return DeleteOutput{}, execution.Fail("INTERNAL", "the audit record was refused; nothing was deleted")
		}
		return DeleteOutput{}, auditUnavailableErr()
	}
	// Guard 12: exactly one DELETE, never retried, then the proof.
	ev.sent = true
	dctx, dcancel := context.WithTimeout(context.Background(), deleteWriteBound)
	ok, derr := client.DeleteSession(dctx, id)
	dcancel()
	present := s.provedAbsent(tree)
	out := DeleteOutput{SessionID: "opencode:" + id, TreeSize: len(tree), Root: grant.Root, NotRemoved: strings.Split(deleteNotRemovedNote, ","), HumanVerified: false}
	res := ev.fields()
	var result error
	if derr == nil && ok && present == 0 {
		out.Deleted = true
		res["outcome"] = "deleted"
		ids := make([]string, 0, len(tree))
		for _, n := range tree {
			ids = append(ids, "opencode:"+n.ID)
		}
		tctx, tcancel := auditCtx()
		if err := c.store.Tombstone(tctx, ids); err != nil {
			// The sessions are gone and the native row with them; only a stale copy could show. Logged, never hidden.
			slog.Warn("session delete: the tombstone was not written", "session_id", out.SessionID, "error", overlay.KindOf(err))
		}
		tcancel()
	} else {
		res["outcome"], res["error_code"], res["still_present"] = "unknown", "UNKNOWN_OUTCOME", strconv.Itoa(present)
		result = &execution.Error{Code: "UNKNOWN_OUTCOME", Message: fmt.Sprintf("the delete was sent once and not proved (%d of %d sessions still present or unreadable); it is never retried: read the session and the audit", present, len(tree))}
	}
	rctx, rcancel := auditCtx()
	_ = c.attempts.WritePhase(rctx, audit.PhaseResult, res) // a failure latches; the result is still returned (guard 11)
	rcancel()
	if result != nil {
		return DeleteOutput{}, result
	}
	return out, nil
}

// archiveFirst is guard 5: archived, and max(archived_at, delete_enabled_at(root)) + delete_min_archived_hours has passed. It returns
// the hours since archived_at for the audit.
func (c *DeleteConfig) archiveFirst(st overlay.DeleteState, sessionID, root string) (int, error) {
	eligible, entry, err := c.eligibleAt(st, sessionID, root)
	if err != nil {
		return 0, err
	}
	now := c.now()
	if now.Before(eligible) {
		return 0, deleteRefusal("FORBIDDEN", reasonArchiveFirst, "archive-first: the session becomes eligible for delete at "+eligible.UTC().Format(time.RFC3339))
	}
	return int(now.Sub(entry.ArchivedAt) / time.Hour), nil
}

func (c *DeleteConfig) eligibleAt(st overlay.DeleteState, sessionID, root string) (time.Time, overlay.Entry, error) {
	enabled, ok := st.EnabledAt[root]
	if !ok {
		// Never "long ago": a root without a stored time refuses until startup records one.
		return time.Time{}, overlay.Entry{}, deleteStateErr("delete_enabled_at is not recorded for this root")
	}
	entry, archived := c.store.Get(sessionID)
	if !archived {
		return time.Time{}, entry, deleteRefusal("FORBIDDEN", reasonArchiveFirst, fmt.Sprintf("archive-first: archive the session with archive_session, then delete it at least %d h later", c.cfg.DeleteMinArchivedHours))
	}
	clock := entry.ArchivedAt
	if enabled.After(clock) {
		clock = enabled
	}
	return clock.Add(time.Duration(c.cfg.DeleteMinArchivedHours) * time.Hour), entry, nil
}

// errTreeTooLarge marks a tree over a bound (nodes, depth, or a node seen twice).
var errTreeTooLarge = errors.New("tree over its bound")

// readTree reads the tree the way the native remove walks it (O11): GET /session/<id>/children for the root and every child found,
// breadth first, through the children relation (no limit, no directory filter), never through GET /session. It returns the nodes
// (root first) or errTreeTooLarge with at least that many nodes seen.
func readTree(ctx context.Context, client *opencode.Client, root opencode.Session, maxNodes, maxDepth int, over func() bool) ([]opencode.Session, error) {
	type item struct {
		id    string
		depth int
	}
	nodes := []opencode.Session{root}
	seen := map[string]bool{root.ID: true}
	for queue := []item{{root.ID, 0}}; len(queue) > 0; queue = queue[1:] {
		if over() {
			return nodes, context.DeadlineExceeded
		}
		kids, err := client.Children(ctx, queue[0].id)
		if err != nil {
			if over() {
				return nodes, context.DeadlineExceeded
			}
			return nodes, err
		}
		for _, k := range kids {
			if !opencode.ValidID(k.ID, "ses") {
				return nodes, opencode.ErrInvalidResponse
			}
			if seen[k.ID] || queue[0].depth+1 > maxDepth {
				return nodes, errTreeTooLarge
			}
			seen[k.ID] = true
			nodes = append(nodes, k)
			if len(nodes) > maxNodes {
				return nodes, errTreeTooLarge
			}
			queue = append(queue, item{k.ID, queue[0].depth + 1})
		}
	}
	return nodes, nil
}

func (s *Server) deleteTree(ctx context.Context, client *opencode.Client, root opencode.Session, maxNodes, maxDepth int, over func() bool) ([]opencode.Session, error) {
	nodes, err := readTree(ctx, client, root, maxNodes, maxDepth, over)
	switch {
	case err == nil:
		return nodes, nil
	case errors.Is(err, errTreeTooLarge):
		return nil, deleteRefusal("FORBIDDEN", reasonTreeTooLarge, fmt.Sprintf("the session tree is over its bound (%d sessions, depth %d, no cycle); nothing was deleted", maxNodes, maxDepth))
	case errors.Is(err, context.DeadlineExceeded):
		return nil, deleteTimeout()
	}
	return nil, &execution.Error{Code: "UPSTREAM_FAILURE", Message: "the native session tree could not be read completely; nothing was deleted"}
}

// checkChildren applies guards 1 and 2 to every child: not on the static ACL, inside the caller's ACL scope, and authorized for the
// delete mode on its own canonical directory. Any child that fails refuses the whole tree: nothing is ever deleted partly.
func (s *Server) checkChildren(ctx context.Context, c *DeleteConfig, tree []opencode.Session, over func() bool) ([]*lifecycle.Grant, error) {
	var grants []*lifecycle.Grant
	for _, n := range tree[1:] {
		if s.Policy.Admission(n.ID) == security.AdmittedByACL {
			return nil, deleteRefusal("FORBIDDEN", reasonStaticACL, "a child session is on the operator's static ACL; nothing was deleted")
		}
		allowed, err := s.Policy.AllowsContext(ctx, n.ID, n.Directory)
		if err != nil {
			if over() {
				return nil, deleteTimeout()
			}
			return nil, workspaceCheckUnavailable()
		}
		if !allowed || !s.Policy.Admits(n.ID) {
			return nil, deleteRefusal("FORBIDDEN", reasonChildOutside, "a child session lies outside every delete root; nothing was deleted")
		}
		g, err := c.auth.Authorize(ctx, n.Directory, lifecycle.ModeDelete)
		if err != nil {
			if errors.Is(err, security.ErrCheckUnavailable) {
				return nil, workspaceCheckUnavailable()
			}
			return nil, deleteRefusal("FORBIDDEN", reasonChildOutside, "a child session lies outside every delete root; nothing was deleted")
		}
		grants = append(grants, g)
	}
	return grants, nil
}

// deleteIdle is guard 3 over the whole tree: native status idle or absent, no pending permission, no unfinished assistant message,
// and (before the reservation) no Bridge execution or reservation holding a node. The status and permission lists are read once.
func (s *Server) deleteIdle(ctx context.Context, tree []opencode.Session, bridgeGuards bool, over func() bool) error {
	failed := func(msg string) error {
		if over() {
			return deleteTimeout()
		}
		return &execution.Error{Code: "UPSTREAM_FAILURE", Message: msg + "; nothing was deleted"}
	}
	if bridgeGuards {
		for _, n := range tree {
			if held, _ := s.Runs.SessionGuard(n.ID); held {
				return execution.Fail("SESSION_BUSY", "a Bridge execution or lifecycle change holds a session of the tree (an unknown one is released by the operator's release_guard first)")
			}
		}
	}
	client := s.Client.WithDirectory(tree[0].Directory)
	statuses, err := client.Status(ctx)
	if err != nil || statuses == nil {
		return failed("the native session status could not be read")
	}
	if over() {
		return deleteTimeout()
	}
	perms, err := client.Permissions(ctx)
	if err != nil {
		return failed("the pending permissions could not be read")
	}
	if over() {
		return deleteTimeout()
	}
	pending := map[string]bool{}
	for _, p := range perms {
		pending[p.SessionID] = true
	}
	for _, n := range tree {
		if st, listed := statuses[n.ID]; listed && st.Type != "idle" {
			return execution.Fail("SESSION_BUSY", "a session of the tree is not idle")
		}
		if pending[n.ID] {
			return execution.Fail("SESSION_BUSY", "a permission request is pending in the tree")
		}
	}
	for _, n := range tree {
		h := s.checkUnfinished(ctx, n, 0)
		if over() {
			return deleteTimeout()
		}
		if !h.checked || h.unfinished {
			return execution.Fail("SESSION_BUSY", "the native history of a session of the tree has an unfinished message or could not be read")
		}
	}
	return nil
}

// provedAbsent re-reads GET /session/<id> for every node of the confirmed tree and returns how many are still present or unreadable.
// The DELETE response is not the proof (O1, O4): only NOT_FOUND counts as gone.
func (s *Server) provedAbsent(tree []opencode.Session) int {
	ctx, cancel := context.WithTimeout(context.Background(), deleteBudget)
	defer cancel()
	present := 0
	for _, n := range tree {
		_, err := s.Client.WithDirectory(n.Directory).Get(ctx, n.ID)
		var he *opencode.HTTPError
		if !(errors.As(err, &he) && he.Status == 404) {
			present++
		}
	}
	return present
}

func sameTree(a, b []opencode.Session) bool {
	if len(a) != len(b) {
		return false
	}
	ids := func(x []opencode.Session) []string {
		out := make([]string, 0, len(x))
		for _, n := range x {
			out = append(out, n.ID)
		}
		sort.Strings(out)
		return out
	}
	x, y := ids(a), ids(b)
	for i := range x {
		if x[i] != y[i] {
			return false
		}
	}
	return true
}

// ---- the preview (guard 6) ---------------------------------------------------------------------------------------------------

// deletePreview is the get_session hint for a session under a delete-mode root. It never fails get_session, never names a child the
// caller could not authorize (only a count, one generic reason), and runs under its own smaller budget.
func (s *Server) deletePreview(ctx context.Context, v opencode.Session) *DeletePreview {
	c := s.Delete
	if c == nil || !c.underDeleteRoot(v.Directory) {
		return nil
	}
	st, err := c.store.DeleteState()
	if err != nil || c.store.Err() != nil {
		return &DeletePreview{State: previewUnavailable}
	}
	start := c.now()
	pctx, cancel := context.WithTimeout(ctx, previewBudget)
	defer cancel()
	over := func() bool { return pctx.Err() != nil || c.now().Sub(start) > previewBudget }
	client := s.Client.WithDirectory(v.Directory)
	tree, err := readTree(pctx, client, v, previewMaxNodes, previewMaxDepth, over)
	switch {
	case errors.Is(err, errTreeTooLarge) || errors.Is(err, context.DeadlineExceeded):
		return &DeletePreview{State: previewTooLargeSlow, TreeSizeAtLeast: len(tree)}
	case err != nil:
		return &DeletePreview{State: previewUnavailable}
	}
	p := &DeletePreview{State: previewOK, TreeSize: len(tree)}
	for _, n := range tree[1:] {
		ok := s.Policy.Admission(n.ID) == security.AdmittedByRoot
		if ok {
			allowed, aerr := s.Policy.AllowsContext(pctx, n.ID, n.Directory)
			ok = aerr == nil && allowed
		}
		if ok {
			_, aerr := c.auth.Authorize(pctx, n.Directory, lifecycle.ModeDelete)
			ok = aerr == nil
		}
		if over() {
			return &DeletePreview{State: previewTooLargeSlow, TreeSizeAtLeast: len(tree)}
		}
		if ok && len(p.ChildIDs) < deleteMaxNodes {
			p.ChildIDs = append(p.ChildIDs, "opencode:"+n.ID)
		} else {
			p.OtherChildren++
		}
	}
	sort.Strings(p.ChildIDs)
	if eligible, _, eerr := c.eligibleAt(st, "opencode:"+v.ID, rootOfDelete(c, v.Directory)); eerr == nil {
		p.EligibleAt = eligible.UTC().Format(time.RFC3339)
		if c.now().Before(eligible) {
			p.BlockedBy = reasonArchiveFirst
		}
	} else {
		p.BlockedBy = reasonArchiveFirst
	}
	if p.BlockedBy == "" && s.previewBusy(pctx, client, tree) {
		p.BlockedBy = reasonPreviewBusy
	}
	if p.OtherChildren > 0 {
		p.BlockedBy = reasonTreeHidden
	}
	if s.Policy.Admission(v.ID) == security.AdmittedByACL {
		p.BlockedBy = reasonStaticACL
	}
	return p
}

func rootOfDelete(c *DeleteConfig, dir string) string {
	for _, r := range c.cfg.Roots {
		if dir == r.Path || strings.HasPrefix(dir, strings.TrimSuffix(r.Path, "/")+"/") {
			return r.Path
		}
	}
	return ""
}

// previewBusy reads the status and permission lists once; an unreadable list is reported as busy (a hint, never "idle" by guess).
func (s *Server) previewBusy(ctx context.Context, client *opencode.Client, tree []opencode.Session) bool {
	statuses, err := client.Status(ctx)
	if err != nil || statuses == nil {
		return true
	}
	perms, err := client.Permissions(ctx)
	if err != nil {
		return true
	}
	pending := map[string]bool{}
	for _, p := range perms {
		pending[p.SessionID] = true
	}
	for _, n := range tree {
		if st, listed := statuses[n.ID]; (listed && st.Type != "idle") || pending[n.ID] {
			return true
		}
		if held, _ := s.Runs.SessionGuard(n.ID); held {
			return true
		}
	}
	return false
}

// deleteSessionDescription is the tool description (ADR-036 sections 3.1, 4 and 5).
const deleteSessionDescription = "Permanently delete one OpenCode session tree natively (irreversible): it removes the native session records and messages of the session and of its whole child tree, and never the working directory, repository files, Git data, worktrees or snapshots (not_removed lists what stays). Refused unless: the session is under a lifecycle root with the delete mode and is not on the operator's static ACL; it was archived with archive_session at least delete_min_archived_hours (default 24) before, counted from no earlier than delete was enabled for the root; confirm_session_id equals session_id and confirm_tree_size equals the live tree size (read get_session delete_preview); every session of the tree is idle with no pending permission, no unfinished message and no Bridge execution (a stuck unknown one is released by the operator first; there is no force). Capped by delete_per_hour in sessions removed. Makes exactly one native DELETE after an audit record and never retries it: an unproved outcome is UNKNOWN_OUTCOME, and the same idempotency_key returns the recorded outcome. A claudecode: session (the Claude adapter enabled, admitted by root) is deleted by removing its documented local files once (the transcript and its projects/, file-history/, uploads/ and dev-mods/ entries; fd-relative, never following a symlink), with confirm_tree_size 1, and is also refused while an interactive claude may hold it (found: SESSION_BUSY interactive_holder; cannot tell: FORBIDDEN holder_scan_unknown). Configure per-call approval for this tool: the server cannot verify a human approved (human_verified=false). Unavailable under CIRAK_READ_ONLY."
