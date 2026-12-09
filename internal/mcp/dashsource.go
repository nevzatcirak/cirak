package mcp

import (
	"context"
	"errors"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/nevzatcirak/cirak/internal/adapters/claudecode"
	"github.com/nevzatcirak/cirak/internal/adapters/opencode"
	"github.com/nevzatcirak/cirak/internal/dashboard"
	"github.com/nevzatcirak/cirak/internal/execution"
	"github.com/nevzatcirak/cirak/internal/security"
	"github.com/nevzatcirak/cirak/internal/version"
)

// maxDashTurns bounds the turns one detail read returns (the newest are kept; the
// history response itself is bounded by the client at 8 MiB). The dashboard shows
// fewer (maxTurnsShown); this is the Source-side ceiling.
const maxDashTurns = 1000

// DashboardSource is the production, read-only data source of the ADR-023 dashboard. It
// reuses the MCP discovery pipeline of this Server over a derived ACL, so the list equals
// what list_sessions shows, and reads turns and diffs with the same directory-scoped
// read-only client calls the tools use. It makes no mutating call and runs no git
// (ADR-023 section 1.3): an OpenCode working tree is read with the native /vcs/diff, and
// a claudecode: session's working tree is never diffed by the Bridge (its diff is
// unavailable with that reason). The native OpenCode harness is never called for a
// claudecode: session: its sessions, detail and executions come from the Claude adapter
// and its read-only history store (see dashsource_timeline.go), and its turns/diffs are
// unavailable.
//
// archive may be nil: the Server's catalog overlay when the lifecycle catalog is configured,
// otherwise nothing is archived (EmptyArchiveOverlay). When the catalog is configured its
// lifecycle roots label the rows (D17 Q6): the label widens nothing, the rows are still exactly
// the ACL-authorized sessions (the rule of list_catalog, ADR-022 6.1).
func (s *Server) DashboardSource(archive ArchiveOverlay) dashboard.Source {
	d := &dashSource{gen: newTimelineGeneration(), claudeH: claudeReaderOf(s.Claude), runs: s.Runs, archive: archive, claude: map[string]bool{}, remote: s.Remote, now: time.Now,
		features: []dashboard.Feature{{Name: "Lifecycle", On: s.Catalog != nil}, {Name: "Permission relay", On: s.PermissionRelay != nil}, {Name: "Claude Code", On: s.Claude != nil}}}
	if s.Catalog != nil {
		d.roots = s.Catalog.Roots
		if d.archive == nil {
			d.archive = s.Catalog.overlay()
		}
	}
	d.srv = &Server{Client: s.Client, Runs: s.Runs, ReadOnly: true}
	if s.Claude != nil {
		// DASH-CLAUDE-LIST: the Claude sessions admitted by root are re-listed through the SAME admission the MCP tools use (the live
		// Policy, not the derived OpenCode copy), so the set is not frozen at construction. Read-only: ListByRoot is a names-only
		// resolution and nothing here sends, interrupts or spawns.
		d.cl = &Server{Claude: s.Claude, Policy: s.Policy}
	}
	if s.Policy != nil {
		p := *s.Policy
		p.Sessions = map[string]bool{}
		for id, allowed := range s.Policy.Sessions {
			if !allowed {
				continue
			}
			if _, err := claudecode.ParseSessionID(id); err == nil {
				// A Claude Code ID never reaches the OpenCode client: it is listed as a
				// pending row only.
				d.claude[strings.TrimPrefix(id, "claudecode:")] = true
				continue
			}
			p.Sessions[id] = true
		}
		d.srv.Policy = &p
	}
	return d
}

type dashSource struct {
	srv     *Server // derived: OpenCode ACL only, own discovery slots
	runs    *execution.Manager
	archive ArchiveOverlay
	roots   *security.LifecycleRoots // nil: no lifecycle configuration, no label
	claude  map[string]bool          // claudecode: IDs without the prefix: the explicit acl.sessions entries, fixed at construction
	// cl is the Claude half of the MCP server (the adapter and the live Policy) for the root-admitted listing; nil without the adapter.
	cl  *Server
	now func() time.Time
	// The root-admitted Claude sessions of the last discovery (each with its directory), kept at most claudeRootTTL so a page
	// refresh does not repeat a names-only resolution. claudeMu guards ONLY these fields and the in-flight pointer: it is never
	// held across the discovery (a filesystem walk that can hang), so no reader, Health included, waits on it for more than a
	// few instructions.
	claudeMu     sync.Mutex
	claudeAt     time.Time
	claudeSess   []claudecode.Session
	claudeErr    error
	claudeOK     bool          // a discovery has finished
	claudeFlight *claudeFlight // the discovery in flight, nil when none
	// ADR-031 S3: the read-only audit ring (set by the handler through UseAudit) and the process generation token that
	// ties a timeline cursor to this Bridge process (the ring, the execution records and their positions are memory only).
	audit dashboard.AuditSource
	gen   uint64
	// claudeH is the Claude adapter, read-only here: the timeline reads its history store and the live state of its
	// executions; it is never used to send, interrupt or spawn (R787-FIX-1, #789 P2-2).
	claudeH claudeReader
	// claudeHistMu guards claudeHist, the per-session history-store cache of claudeHistory (bounded, TTL, memory only).
	claudeHistMu sync.Mutex
	claudeHist   map[string]claudeHistEntry

	// What Health reports (ADR-023 A1.8): the Bridge's own settings, fixed at construction, and the outcome of the
	// last session-list read, which every Sessions call records. Health makes no native call of its own.
	remote   *security.Remote
	features []dashboard.Feature
	mu       sync.Mutex
	read     struct {
		at   time.Time
		seen bool
		ok   bool
	}
}

func (d *dashSource) noteRead(err error) {
	d.mu.Lock()
	d.read.at, d.read.seen, d.read.ok = time.Now(), true, err == nil
	d.mu.Unlock()
}

func nonTerminal(state string) bool {
	return state != "completed" && state != "failed" && state != "interrupted"
}

// view is one read-only snapshot of the manager: executions by harness-qualified session
// ID, newest first, and the guard table.
type dashView struct {
	bySession map[string][]execution.Execution
	guards    map[string]execution.GuardView
}

func (d *dashSource) snapshot() dashView {
	v := dashView{bySession: map[string][]execution.Execution{}, guards: map[string]execution.GuardView{}}
	if d.runs == nil {
		return v
	}
	snap := d.runs.DashboardSnapshot()
	for _, e := range snap.Executions { // oldest first
		v.bySession[e.SessionID] = append(v.bySession[e.SessionID], e)
	}
	for k, list := range v.bySession {
		for i, j := 0, len(list)-1; i < j; i, j = i+1, j-1 {
			list[i], list[j] = list[j], list[i]
		}
		v.bySession[k] = list
	}
	v.guards = snap.Guards
	return v
}

func (v dashView) row(harness, id, qualified string) dashboard.Session {
	r := dashboard.Session{Harness: harness, ID: id, State: "unknown"}
	if g, ok := v.guards[qualified]; ok {
		r.Guard = dashboard.Guard{Held: true, State: g.State}
	}
	for _, e := range v.bySession[qualified] {
		if nonTerminal(e.State) {
			r.CurrentExecution = e.ID
			r.Liveness = dashLiveness(e.Liveness)
			r.UnavailableSince = copyTimePtr(e.UnavailableSince)
			break
		}
	}
	return r
}

func copyTimePtr(t *time.Time) *time.Time {
	if t == nil {
		return nil
	}
	v := *t
	return &v
}

func (d *dashSource) openCodeRow(v dashView, m Session, native opencode.Session) dashboard.Session {
	r := v.row("opencode", native.ID, "opencode:"+native.ID)
	r.Title, r.Root, r.State = m.Title, m.Directory, m.State
	r.LifecycleRoot = d.roots.RootOf(m.Directory)
	if t, ok := native.UpdatedAt(); ok {
		r.LastActivity = t
	}
	return r
}

// Sessions lists the ACL-authorized OpenCode sessions exactly as list_sessions discovers
// them (sorted by ID), then the pending claudecode: rows sorted by ID.
func (d *dashSource) Sessions(ctx context.Context) ([]dashboard.Session, error) {
	all, err := d.srv.discoverNative(ctx)
	d.noteRead(err)
	if err != nil {
		return nil, err
	}
	v := d.snapshot()
	out := make([]dashboard.Session, 0, len(all)+len(d.claude))
	for _, x := range all {
		archived, err := d.archivedState(ctx, "opencode:"+x.native.ID)
		if err != nil {
			return nil, err
		}
		if archived && !dashboard.ArchivedShown(ctx) {
			continue
		}
		row := d.openCodeRow(v, x.view, x.native)
		row.Archived = archived
		out = append(out, row)
	}
	for _, sess := range d.claudeSessions(ctx) { // a failed discovery keeps the explicit rows and drops the root ones (Health says why)
		out = append(out, d.claudeRow(v, sess))
	}
	return out, nil
}

// claudeSessions lists the Claude sessions the dashboard shows: the explicit ACL entries (the two-user allowlist the ACL
// authorizes) and, in the single-user mode, the sessions admitted by root. Each is a claudecode.Session with its directory. The
// directory and label of an explicit entry come from the adapter's own Session lookup, so a misconfigured entry without a
// matching allowlist line is a row with no directory, never a guess. A failed root discovery returns the explicit list only.
func (d *dashSource) claudeSessions(ctx context.Context) []claudecode.Session {
	var out []claudecode.Session
	seen := map[string]bool{}
	for id := range d.claude {
		qualified := "claudecode:" + id
		sess := claudecode.Session{ID: qualified}
		if d.cl != nil && d.cl.Claude != nil {
			if s, ok := d.cl.Claude.Session(qualified); ok {
				sess = s
			}
		}
		out = append(out, sess)
		seen[sess.ID] = true
	}
	roots, err := d.rootClaude(ctx)
	if err != nil {
		return out
	}
	for _, sess := range roots {
		if !seen[sess.ID] {
			out = append(out, sess)
			seen[sess.ID] = true
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

// claudeSessionByID returns the listed Claude session (with its directory) for an unprefixed ID, or !ok when it is not one the
// dashboard lists.
func (d *dashSource) claudeSessionByID(ctx context.Context, id string) (claudecode.Session, bool) {
	for _, sess := range d.claudeSessions(ctx) {
		if sess.UUID() == id {
			return sess, true
		}
	}
	return claudecode.Session{}, false
}

// claudeHistEntry is one cached history-store read of a session.
type claudeHistEntry struct {
	res claudecode.ReadResult
	err error
	at  time.Time
}

// claudeHistory reads the Claude history store of one session, cached per session for claudeHistoryTTL (bounded to
// claudeHistoryMax entries). The title and the executions of a detail page share this one read, and a list refresh reads
// each session at most once per TTL.
func (d *dashSource) claudeHistory(session string) (claudecode.ReadResult, error) {
	if d.claudeH == nil {
		return claudecode.ReadResult{}, errors.New(claudeNotEnabled)
	}
	d.claudeHistMu.Lock()
	if e, ok := d.claudeHist[session]; ok && d.now().Sub(e.at) < claudeHistoryTTL {
		d.claudeHistMu.Unlock()
		return e.res, e.err
	}
	d.claudeHistMu.Unlock()
	res, err := d.claudeH.History(session)
	d.claudeHistMu.Lock()
	if d.claudeHist == nil {
		d.claudeHist = map[string]claudeHistEntry{}
	}
	if len(d.claudeHist) >= claudeHistoryMax {
		var oldest string
		var oldestAt time.Time
		for k, e := range d.claudeHist {
			if oldest == "" || e.at.Before(oldestAt) {
				oldest, oldestAt = k, e.at
			}
		}
		delete(d.claudeHist, oldest)
	}
	d.claudeHist[session] = claudeHistEntry{res: res, err: err, at: d.now()}
	d.claudeHistMu.Unlock()
	return res, err
}

// claudeExecutions lists the executions of one Claude session from the history store and the adapter's live view, newest first
// (the same reconciliation the timeline reader uses, reduced to the execution list).
func (d *dashSource) claudeExecutions(session string) []dashboard.Execution {
	res, err := d.claudeHistory(session)
	if err != nil {
		return nil
	}
	recs := append([]claudecode.Record(nil), res.Records...)
	sort.Slice(recs, func(i, j int) bool { return recs[i].Seq < recs[j].Seq })
	starts := map[string]claudecode.Record{}
	ends := map[string]claudecode.Record{}
	var order []string
	for _, r := range recs {
		switch r.Kind {
		case claudecode.KindTurnStart:
			if _, dup := starts[r.ExecutionID]; !dup {
				starts[r.ExecutionID] = r
				order = append(order, r.ExecutionID)
			}
		case claudecode.KindTurnEnd:
			ends[r.ExecutionID] = r
		}
	}
	var out []dashboard.Execution
	for _, exec := range order {
		st := starts[exec]
		x := dashboard.Execution{ID: exec, SessionID: session, State: "unknown", Started: st.At, Updated: st.At}
		if e, ok := ends[exec]; ok {
			t := e.At
			x.State, x.Updated, x.Ended = e.State, e.At, &t
		}
		if d.claudeH.Owns(exec) {
			if live, err := d.claudeH.Get(exec); err == nil && live.SessionID == session {
				x.State, x.Updated, x.Ended = live.State, live.Updated, copyTimePtr(live.Ended)
				x.Liveness, x.UnavailableSince = dashLiveness(live.Liveness), copyTimePtr(live.UnavailableSince)
				if !live.Started.IsZero() {
					x.Started = live.Started
				}
			}
		}
		out = append(out, x)
	}
	return out
}

// claudeTitleAndActivity reads the Claude history store (bounded, redacted at write time) for one session and returns the first
// turn's prompt (the title) and the newest record time (the last activity). A missing reader or an unreadable store is "none".
func (d *dashSource) claudeTitleAndActivity(session string) (title string, at time.Time) {
	res, err := d.claudeHistory(session)
	if err != nil {
		return "", time.Time{}
	}
	for _, r := range res.Records {
		if r.At.After(at) {
			at = r.At
		}
		if title == "" && r.Kind == claudecode.KindTurnStart {
			title = r.Prompt
		}
	}
	return title, at
}

// claudeRow builds one Claude dashboard row: the directory, the title (the native label, else the first prompt), the live state,
// the lifecycle root and the last activity, over the manager snapshot for the guard and the current execution.
func (d *dashSource) claudeRow(v dashView, sess claudecode.Session) dashboard.Session {
	r := v.row("claudecode", sess.UUID(), sess.ID)
	r.Root = sess.Root
	r.Title = sess.Label
	if title, at := d.claudeTitleAndActivity(sess.ID); !at.IsZero() {
		if r.Title == "" {
			r.Title = title
		}
		r.LastActivity = at
	}
	if d.roots != nil {
		r.LifecycleRoot = d.roots.RootOf(sess.Root)
	}
	if d.cl != nil && d.cl.Claude != nil {
		r.State = d.cl.Claude.State(sess.ID)
	}
	return r
}

// archivedState reads the overlay. An error means the answer is unknown: it fails the call, as
// list_catalog does, so a session is never listed or hidden by a guess.
func (d *dashSource) archivedState(ctx context.Context, id string) (bool, error) {
	if d.archive == nil {
		return false, nil
	}
	return d.archive.Archived(ctx, id)
}

// notListed maps the denials that mean "not in this dashboard" to ErrNotFound.
func notListed(err error) error {
	switch envelope(err).Code {
	case "FORBIDDEN", "NOT_FOUND", "INVALID_INPUT":
		return dashboard.ErrNotFound
	}
	return err
}

// authorizedOpenCode resolves an OpenCode session only if the ACL lists it; an unlisted
// or invalid ID makes no native call.
func (d *dashSource) authorizedOpenCode(ctx context.Context, harness, id string) (opencode.Session, *opencode.Client, error) {
	if harness != "opencode" || !opencode.ValidID(id, "ses") || !d.srv.Policy.Admits(id) {
		return opencode.Session{}, nil, dashboard.ErrNotFound
	}
	v, c, err := d.srv.authorized(ctx, id)
	if err != nil {
		return v, nil, notListed(err)
	}
	return v, c, nil
}

// SessionDetail returns one listed session with its executions, newest first.
func (d *dashSource) SessionDetail(ctx context.Context, harness, id string) (dashboard.SessionDetail, error) {
	snap := d.snapshot()
	if harness == "claudecode" {
		sess, ok := d.claudeSessionByID(ctx, id)
		if !ok {
			return dashboard.SessionDetail{}, dashboard.ErrNotFound
		}
		return dashboard.SessionDetail{Session: d.claudeRow(snap, sess), Executions: d.claudeExecutions(sess.ID)}, nil
	}
	v, _, err := d.authorizedOpenCode(ctx, harness, id)
	if err != nil {
		return dashboard.SessionDetail{}, err
	}
	archived, err := d.archivedState(ctx, "opencode:"+id)
	if err != nil {
		return dashboard.SessionDetail{}, err
	}
	if archived && !dashboard.ArchivedShown(ctx) {
		return dashboard.SessionDetail{}, dashboard.ErrNotFound
	}
	m := d.srv.describe(ctx, v, nil)
	row := d.openCodeRow(snap, m, v)
	row.Archived = archived
	return detail(snap, row, "opencode:"+id), nil
}

func detail(v dashView, r dashboard.Session, qualified string) dashboard.SessionDetail {
	out := dashboard.SessionDetail{Session: r}
	for _, e := range v.bySession[qualified] {
		x := dashboard.Execution{ID: e.ID, State: e.State, Started: e.Started, Updated: e.Updated, Ended: e.Ended, Current: e.ID == r.CurrentExecution,
			Liveness: dashLiveness(e.Liveness), Permission: dashPermission(e), UnavailableSince: copyTimePtr(e.UnavailableSince),
			Model: e.Model, Agent: e.Agent}
		// SessionID is carried by the /executions page only; the detail of one session does not need it
		out.Executions = append(out.Executions, x)
	}
	return out
}

// dashLiveness copies the ADR-017 report block into the dashboard's own type. The copy shares no pointer with the
// Manager's record (T10): every pointer field is copied by value. The block is report-only; nothing here reads or
// changes a state.
func dashLiveness(l *execution.Liveness) *dashboard.Liveness {
	if l == nil {
		return nil
	}
	out := &dashboard.Liveness{
		NativeStatus: l.NativeStatus, StallSuspected: l.StallSuspected, StallReason: l.StallReason,
		DegradationReason: l.DegradationReason, Degraded: l.Degraded || l.DegradationReason != "", RetryOverdue: l.RetryOverdue,
		CauseHint: l.CauseHint, CauseSource: l.CauseSource, Explanation: l.Explanation, ObservedAt: l.ObservedAt,
		ProgressSource: l.ProgressSource,
	}
	if l.RetryAttempt != nil {
		v := *l.RetryAttempt
		out.RetryAttempt = &v
	}
	if l.RetryMax != nil {
		v := *l.RetryMax
		out.RetryMax = &v
	}
	if l.RetryNextAt != nil {
		v := *l.RetryNextAt
		out.RetryNextAt = &v
	}
	if l.LastNativeProgressAt != nil {
		v := *l.LastNativeProgressAt
		out.LastNativeProgressAt = &v
	}
	if l.Tool != nil {
		out.Tool = &dashboard.LivenessTool{Name: l.Tool.ToolName, RunningSince: l.Tool.RunningSince}
	}
	if l.Thresholds != nil {
		out.Thresholds = &dashboard.LivenessThresholds{NoProgressS: l.Thresholds.NoProgressS, ToolLongS: l.Thresholds.ToolLongS}
	}
	return out
}

// dashPermission is what ADR-024 already shows Chat about a pending native permission, reduced further: the count
// and, when the Bridge verified that one request belongs to this execution, its tool, kind, pattern count and
// scope digest. It never carries the permission ID, the call or message ID, a pattern or any native text.
func dashPermission(e execution.Execution) *dashboard.PermissionSummary {
	if e.PendingPermissionCount == nil && e.PendingPermission == nil {
		return nil
	}
	p := &dashboard.PermissionSummary{}
	if e.PendingPermissionCount != nil {
		p.Count = *e.PendingPermissionCount
	}
	if e.PendingPermission != nil {
		p.Attributed = true
		p.Tool, p.Kind, p.PatternCount, p.Digest = e.PendingPermission.Tool, e.PendingPermission.Kind, e.PendingPermission.PatternCount, e.PendingPermission.ScopeDigest
		if p.Count < 1 {
			p.Count = 1
		}
	}
	return p
}

func turnState(s opencode.DiffState) dashboard.TurnState {
	switch s {
	case opencode.DiffComputedEmpty:
		return dashboard.TurnComputedEmpty
	case opencode.DiffChanges:
		return dashboard.TurnChanges
	}
	return dashboard.TurnNotComputed
}

// SessionTurns lists the user turns of an OpenCode session, newest last, from the native
// history (read only).
func (d *dashSource) SessionTurns(ctx context.Context, harness, id string) ([]dashboard.Turn, error) {
	if harness == "claudecode" {
		sess, ok := d.claudeSessionByID(ctx, id)
		if !ok {
			return nil, dashboard.ErrNotFound
		}
		return d.claudeTurns(sess.ID), nil
	}
	_, c, err := d.authorizedOpenCode(ctx, harness, id)
	if err != nil {
		return nil, err
	}
	msgs, err := c.History(ctx, id)
	if err != nil {
		return nil, notListed(err)
	}
	turns := []dashboard.Turn{}
	for _, m := range msgs {
		if m.Info.Role != "user" {
			continue
		}
		turns = append(turns, dashboard.Turn{MessageID: m.Info.ID, Created: time.UnixMilli(m.Info.Time.Created), State: turnState(m.Info.DiffState())})
	}
	if len(turns) > maxDashTurns {
		turns = turns[len(turns)-maxDashTurns:]
	}
	return turns, nil
}

// claudeTurns lists the user turns of a Claude session from the history store (the turn_start records), newest last. A
// Claude turn has no per-message diff (the store keeps no diff), so every turn is "not computed".
func (d *dashSource) claudeTurns(session string) []dashboard.Turn {
	if d.claudeH == nil {
		return nil
	}
	res, err := d.claudeH.History(session)
	if err != nil {
		return nil
	}
	recs := append([]claudecode.Record(nil), res.Records...)
	sort.Slice(recs, func(i, j int) bool { return recs[i].Seq < recs[j].Seq })
	turns := []dashboard.Turn{}
	for _, r := range recs {
		if r.Kind != claudecode.KindTurnStart {
			continue
		}
		turns = append(turns, dashboard.Turn{MessageID: r.ExecutionID, Created: r.At, State: dashboard.TurnNotComputed})
	}
	if len(turns) > maxDashTurns {
		turns = turns[len(turns)-maxDashTurns:]
	}
	return turns
}

func diffResult(files []opencode.FileDiff) dashboard.DiffResult {
	out := dashboard.DiffResult{Files: make([]dashboard.DiffFile, 0, len(files))}
	for _, f := range files {
		x := dashboard.DiffFile{Status: f.Status, Additions: f.Additions, Deletions: f.Deletions}
		if f.File != nil {
			x.Path, x.HasPath = *f.File, true
		}
		if f.Patch != nil {
			x.Patch, x.HasPatch = *f.Patch, true
		}
		out.Files = append(out.Files, x)
	}
	return out
}

// TurnDiff reads GET /session/:id/diff?messageID=... of one turn. A Claude turn has no per-message diff (the history record
// keeps no diff), so it is unavailable.
func (d *dashSource) TurnDiff(ctx context.Context, harness, id, messageID string) (dashboard.DiffResult, error) {
	if harness == "claudecode" {
		if !d.claudeListed(ctx, id) {
			return dashboard.DiffResult{}, dashboard.ErrNotFound
		}
		return dashboard.DiffResult{}, dashboard.ErrUnavailable
	}
	_, c, err := d.authorizedOpenCode(ctx, harness, id)
	if err != nil {
		return dashboard.DiffResult{}, err
	}
	files, err := c.SessionDiff(ctx, id, messageID)
	if err != nil {
		return dashboard.DiffResult{}, notListed(err)
	}
	return diffResult(files), nil
}

// WorkingTreeDiff reads the native GET /vcs/diff?mode=git of the session's approved
// directory (D17 Q2, Q9). The Bridge runs no git (ADR-023 section 1.3 / F1), so a
// Claude session's working tree is never diffed by the Bridge: it is unavailable
// with that reason, and no git is executed over agent-writable content.
func (d *dashSource) WorkingTreeDiff(ctx context.Context, harness, id string) (dashboard.DiffResult, error) {
	if harness == "claudecode" {
		if _, ok := d.claudeSessionByID(ctx, id); !ok {
			return dashboard.DiffResult{}, dashboard.ErrNotFound
		}
		return dashboard.DiffResult{}, dashboard.ErrNoGit
	}
	_, c, err := d.authorizedOpenCode(ctx, harness, id)
	if err != nil {
		return dashboard.DiffResult{}, err
	}
	files, err := c.VCSDiff(ctx, opencode.VCSModeGit, -1)
	if err != nil {
		return dashboard.DiffResult{}, notListed(err)
	}
	return diffResult(files), nil
}

// maxDashExecutions is the cap of the /executions list, applied AFTER the scope filter (A1.4 item 3): a hidden
// session's executions can neither appear nor crowd a visible one out.
const maxDashExecutions = 200

// Executions lists the executions of exactly the sessions the Sessions call lists for this request: the scope set is
// the one Sessions produces (the ACL, the archived flag in the request context, the claudecode: rows), taken BEFORE
// the Sessions page's 200-row display cap because the cap belongs to the page, not to Sessions. The Manager's
// snapshot holds every execution (no cap, no native read); one whose session is not in the scope set is dropped,
// never shown. The result is newest first and capped at maxDashExecutions after the filter. The rows are copies.
func (d *dashSource) Executions(ctx context.Context) ([]dashboard.Execution, error) {
	scope, err := d.Sessions(ctx)
	if err != nil {
		return nil, err
	}
	current := make(map[string]string, len(scope)) // harness-qualified ID -> the session's current execution
	for _, r := range scope {
		current[r.Harness+":"+r.ID] = r.CurrentExecution
	}
	if d.runs == nil {
		return []dashboard.Execution{}, nil
	}
	var out []dashboard.Execution
	for _, e := range d.runs.DashboardSnapshot().Executions {
		cur, in := current[e.SessionID]
		if !in {
			continue
		}
		out = append(out, dashboard.Execution{ID: e.ID, State: e.State, Started: e.Started, Updated: e.Updated, Ended: e.Ended,
			Current: cur != "" && cur == e.ID, SessionID: e.SessionID, Liveness: dashLiveness(e.Liveness),
			UnavailableSince: copyTimePtr(e.UnavailableSince)})
	}
	sort.SliceStable(out, func(i, j int) bool {
		if !out[i].Started.Equal(out[j].Started) {
			return out[i].Started.After(out[j].Started)
		}
		return out[i].ID > out[j].ID
	})
	if len(out) > maxDashExecutions {
		out = out[:maxDashExecutions]
	}
	if out == nil {
		out = []dashboard.Execution{}
	}
	return out, nil
}

// Health reports the Bridge's own facts and the outcome of the last session-list read (ADR-023 A1.8). It makes no
// native call: a harness that has not been read yet is "not read", never guessed. The connector token's expiry is a
// timestamp from the remote settings' read-only getter; the token, the origin and the principal never reach it.
func (d *dashSource) Health(context.Context) (dashboard.Health, error) {
	h := dashboard.Health{Version: version.Version(), Features: append([]dashboard.Feature(nil), d.features...)}
	if rev, _ := version.Build(); rev != "" {
		h.Build = rev
	}
	if d.remote != nil {
		if t := d.remote.Expires(); !t.IsZero() {
			h.TokenExpires = &t
		}
	}
	d.mu.Lock()
	read := d.read
	d.mu.Unlock()
	oc := dashboard.Reachability{Harness: "opencode", State: "not read"}
	if read.seen {
		oc.At, oc.State = read.at, "unreachable"
		if read.ok {
			oc.State = "reachable"
		}
	}
	// Claude Code sessions are listed as pending rows (the explicit list) and, when root admission is on, from the names-only
	// resolution (rootClaude): the state says whether that discovery last worked, as a bounded word, never an error text.
	h.Reach = []dashboard.Reachability{oc, d.claudeReach()}
	return h, nil
}

// claudeRootTTL bounds how long one root discovery is reused. A page's detail and timeline trust the cached IDs, so a session whose
// admission was revoked (its directory moved) stays listed and served for at most this long, never beyond (the MCP tools re-check
// on every call); it is the detail poll interval of the dashboard (CONTRACTS), the list polls less often.
const claudeRootTTL = 2 * time.Second

// claudeHistoryTTL bounds how long one session's history-store read is reused, so a list refresh or a detail page does not
// re-read a session's store (up to 16 MiB) on every poll; the detail page's title and executions share the same read.
const claudeHistoryTTL = 2 * time.Second

// claudeHistoryMax bounds the number of cached session history reads (one entry per session, the oldest dropped when full).
const claudeHistoryMax = 256

// claudeDiscoveryBudget bounds the detached discovery (the same ten seconds as the OpenCode discovery).
const claudeDiscoveryBudget = 10 * time.Second

// claudeFlight is one root discovery in flight: every caller that needs it waits on done (or on its own context) and reads the result
// after done is closed.
type claudeFlight struct {
	done     chan struct{}
	started  time.Time
	sessions []claudecode.Session
	err      error
}

// rootClaude returns the Claude sessions admitted by root (each with its directory), from the discovery shared with the MCP
// tools (Server.claudeRootSessions), re-run when the last one is older than claudeRootTTL. It never returns a partial set: a
// failed discovery returns the error and no sessions, and the failure is itself kept for the TTL.
//
// The discovery is SINGLE-FLIGHT and runs in its own goroutine under a detached, bounded context, with the mutex released: a caller
// waits on the result AND on its own context, so a hung filesystem call cannot block another request, and one client's
// disconnect cannot cancel or poison the discovery the others share. A caller that gives up gets the context's error and no
// sessions (fail closed); the discovery is not restarted while one is in flight, so a hang costs one goroutine, not one per request.
func (d *dashSource) rootClaude(ctx context.Context) ([]claudecode.Session, error) {
	if d.cl == nil || !d.cl.Policy.ClaudeRootAdmission() {
		return nil, nil
	}
	d.claudeMu.Lock()
	if d.claudeOK && d.now().Sub(d.claudeAt) < claudeRootTTL {
		sess, err := d.claudeSess, d.claudeErr
		d.claudeMu.Unlock()
		return sess, err
	}
	f := d.claudeFlight
	if f == nil {
		f = &claudeFlight{done: make(chan struct{}), started: d.now()}
		d.claudeFlight = f
		go d.runClaudeDiscovery(f)
	}
	d.claudeMu.Unlock()
	select {
	case <-f.done:
		return f.sessions, f.err
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// runClaudeDiscovery is the one discovery of a flight. It owns its context (detached from every caller, bounded) and publishes the
// result under the mutex only after the native call has returned.
func (d *dashSource) runClaudeDiscovery(f *claudeFlight) {
	ctx, cancel := context.WithTimeout(context.Background(), claudeDiscoveryBudget)
	defer cancel()
	listed, err := d.cl.claudeRootSessions(ctx)
	if err != nil {
		listed = nil
	}
	f.sessions, f.err = listed, err
	d.claudeMu.Lock()
	d.claudeAt, d.claudeSess, d.claudeErr, d.claudeOK = d.now(), listed, err, true
	d.claudeFlight = nil
	d.claudeMu.Unlock()
	close(f.done)
}

// claudeListed reports whether a Claude session is one the dashboard lists: an explicit acl.sessions entry or a root-admitted
// one. Detail, timeline and expand go through it, so a page is served for exactly the sessions the list shows.
func (d *dashSource) claudeListed(ctx context.Context, id string) bool {
	for _, sess := range d.claudeSessions(ctx) {
		if sess.UUID() == id {
			return true
		}
	}
	return false
}

// claudeReach is the Claude row of Health: "not read" until a root discovery has run (or without root admission), then
// "reachable" or "unavailable (budget|error)".
func (d *dashSource) claudeReach() dashboard.Reachability {
	r := dashboard.Reachability{Harness: "claudecode", State: "not read"}
	d.claudeMu.Lock()
	defer d.claudeMu.Unlock()
	if f := d.claudeFlight; f != nil && d.now().Sub(f.started) > claudeDiscoveryBudget {
		// the discovery in flight has outlived its budget (a hung filesystem call): say so, whatever the last finished one said
		r.At, r.State = f.started, "unavailable (budget)"
		return r
	}
	if !d.claudeOK {
		return r // no discovery has finished yet
	}
	r.At = d.claudeAt
	switch {
	case d.claudeErr == nil:
		r.State = "reachable"
	case errors.Is(d.claudeErr, claudecode.ErrBudget):
		r.State = "unavailable (budget)"
	default:
		r.State = "unavailable (error)"
	}
	return r
}
