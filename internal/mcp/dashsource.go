package mcp

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/nevzatcirak/cirak/internal/access"
	"github.com/nevzatcirak/cirak/internal/adapters/claudecode"
	"github.com/nevzatcirak/cirak/internal/adapters/opencode"
	"github.com/nevzatcirak/cirak/internal/dashboard"
	"github.com/nevzatcirak/cirak/internal/execution"
	"github.com/nevzatcirak/cirak/internal/repository"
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
	d.srv = &Server{Client: s.Client, Runs: s.Runs, ReadOnly: true, nativeBudget: s.nativeBudget, Owners: s.Owners}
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
	// holders are the single-writer scan answers of ClaudeHolder, per session, kept at most claudeHolderTTL (ADR-037 S2).
	holderMu sync.Mutex
	holders  map[string]holderEntry
	// ADR-031 S3: the read-only audit ring (set by the handler through UseAudit) and the process generation token that
	// ties a timeline cursor to this Bridge process (the ring, the execution records and their positions are memory only).
	audit dashboard.AuditSource
	gen   uint64
	// claudeH is the Claude adapter, read-only here: the timeline reads its history store and the live state of its
	// executions; it is never used to send, interrupt or spawn (R787-FIX-1, #789 P2-2).
	claudeH claudeReader
	// claudeHistMu guards claudeHist, the per-session history-store cache of claudeSummary (bounded, TTL, memory only, derived values only).
	claudeHistMu sync.Mutex
	claudeHist   map[string]claudeHistEntry
	// ocUsage is the OpenCode usage of the last timeline read per session (ADR-023 A2 S5), memory only, at most openCodeUsageMax entries.
	ocUsageMu sync.Mutex
	ocUsage   map[string]dashboard.Usage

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
	if t, ok := native.CreatedAt(); ok {
		r.Created = t
	}
	// ADR-023 A2 S5: the branch and HEAD the discovery already inspected (no new read) and the usage the timeline last read (no new native call).
	if m.Workspace != nil {
		r.Branch, r.Head = m.Workspace.Branch, m.Workspace.Head
	}
	r.Usage = d.openCodeUsageOf(native.ID)
	return r
}

// Sessions lists the ACL-authorized OpenCode sessions exactly as list_sessions discovers
// them (sorted by ID), then the pending claudecode: rows sorted by ID.
func (d *dashSource) Sessions(ctx context.Context) ([]dashboard.Session, error) {
	all, err := d.srv.discoverNative(ctx)
	d.noteRead(err)
	if err != nil {
		// Task #1694: as list_sessions (discover), a slow or absent OpenCode leaves the Claude rows on the page; the health line (noteRead) says what failed.
		if d.cl == nil || ctx.Err() != nil || envelope(err).Code != "UPSTREAM_FAILURE" {
			return nil, err
		}
		all = nil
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
		if !d.mine(ctx, sess.ID, access.RowSeeState) {
			continue
		}
		// ADR-025 A1 (D77): an archived Claude session follows the OpenCode rule (hidden by default, flagged with the filter, fail closed).
		archived, err := d.archivedState(ctx, sess.ID)
		if err != nil {
			return nil, err
		}
		if archived && !dashboard.ArchivedShown(ctx) {
			continue
		}
		row := d.claudeRow(v, sess)
		row.Archived = archived
		out = append(out, row)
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

// claudeHolderTTL keeps one single-writer scan answer per Claude session, so that the detail poll (one build a second per open page) does not repeat a
// process scan; the extension reads the field once before it opens a writer terminal and again just before, so a few seconds is the most it can be stale.
const claudeHolderTTL = 3 * time.Second

// claudeHolderScan is the optional scan of the Claude adapter (the production Harness has it; ADR-035 section 4 S3, D74): "none", "found" with the
// holders' pids, or "unknown".
type claudeHolderScan interface {
	HolderState(ctx context.Context, uuid, dir string) (string, []int)
}

type holderEntry struct {
	word string
	pids []int
	at   time.Time
}

// ClaudeHolder is dashboard.ClaudeHolderSource (ADR-037 S2, D74): the adapter's single-writer scan for a LISTED Claude session (its id and its own
// directory), or "unknown" for whatever it cannot check (another harness, an unlisted or malformed id, an adapter without the scan, an answer that is not
// one of the three words). Pids come only with "found". It never answers "none" without a completed scan, starts nothing and takes no guard.
func (d *dashSource) ClaudeHolder(ctx context.Context, harness, id string) (string, []int) {
	if !d.mine(ctx, harness+":"+id, access.RowSeeState) { // before the cache: another person's holder is the same "unknown" as a session that is not there
		return "unknown", nil
	}
	if harness != "claudecode" || d.cl == nil || d.cl.Claude == nil {
		return "unknown", nil
	}
	scan, ok := d.cl.Claude.(claudeHolderScan)
	if !ok {
		return "unknown", nil
	}
	if _, err := claudecode.ParseSessionID("claudecode:" + id); err != nil {
		return "unknown", nil
	}
	d.holderMu.Lock()
	if e, ok := d.holders[id]; ok && d.now().Sub(e.at) < claudeHolderTTL {
		d.holderMu.Unlock()
		return e.word, e.pids
	}
	d.holderMu.Unlock()
	sess, ok := d.claudeSessionByID(ctx, id)
	if !ok || sess.Root == "" {
		return "unknown", nil
	}
	word, pids := scan.HolderState(ctx, id, sess.Root)
	switch word {
	case "found":
	case "none":
		pids = nil
	default:
		word, pids = "unknown", nil
	}
	d.holderMu.Lock()
	if d.holders == nil {
		d.holders = map[string]holderEntry{}
	}
	if len(d.holders) >= 256 {
		d.holders = map[string]holderEntry{} // bounded: a Bridge lists far fewer sessions than this
	}
	d.holders[id] = holderEntry{word: word, pids: pids, at: d.now()}
	d.holderMu.Unlock()
	return word, pids
}

// claudeSessionByID returns the listed Claude session (with its directory) for an unprefixed ID, or !ok when it is not one the
// dashboard lists.
func (d *dashSource) claudeSessionByID(ctx context.Context, id string) (claudecode.Session, bool) {
	for _, sess := range d.claudeSessions(ctx) {
		if sess.UUID() == id && d.mine(ctx, "claudecode:"+id, access.RowSeeConversation) { // ADR-044 P1: a session that is not the person's is not listed: the same miss
			return sess, true
		}
	}
	return claudecode.Session{}, false
}

// claudeHistEntry is one cached history-store read of a session, reduced to the small derived values the dashboard
// actually shows (the title, the last activity and the execution list). The full claudecode.ReadResult is NOT cached:
// its Records can be up to MaxReadBytes (16 MiB) of prompts, assistant text and tool inputs, and claudeHistoryMax such
// entries would keep ~4 GiB resident. The entry holds no Record, so an expired or evicted entry retains nothing beyond
// those small values.
type claudeHistEntry struct {
	title  string
	lastAt time.Time
	execs  []dashboard.Execution
	// cost is the sum of the reported cost of every turn of the session (nil: no turn reported one), cached with the entry.
	cost *float64
	err  error
	at   time.Time
}

// claudeSummary reads the Claude history store of one session, cached per session for claudeHistoryTTL (bounded to
// claudeHistoryMax entries), and returns only the small derived values (title, last activity, the reduced execution
// list). The title and the executions of a detail page share this one read, and a list refresh reads each session at
// most once per TTL. The full Record payloads are derived and dropped here, never cached.
func (d *dashSource) claudeSummary(session string) (title string, lastAt time.Time, execs []dashboard.Execution, err error) {
	if d.claudeH == nil {
		return "", time.Time{}, nil, errors.New(claudeNotEnabled)
	}
	d.claudeHistMu.Lock()
	if e, ok := d.claudeHist[session]; ok && d.now().Sub(e.at) < claudeHistoryTTL {
		d.claudeHistMu.Unlock()
		return e.title, e.lastAt, e.execs, e.err
	}
	d.claudeHistMu.Unlock()
	title, lastAt, execs, cost, err := d.readClaudeSummary(session)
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
	d.claudeHist[session] = claudeHistEntry{title: title, lastAt: lastAt, execs: execs, cost: cost, err: err, at: d.now()}
	d.claudeHistMu.Unlock()
	return title, lastAt, execs, err
}

// readClaudeSummary is the one history-store read behind claudeSummary: it derives the small values the dashboard
// shows and drops the full Records. The title is the first turn_start prompt (bounded to the page's title cap), the last
// activity the newest record time, and the execution list the turn_start/turn_end pairs reduced to ID, state and times
// (bounded to the newest maxClaudeDetailExecs).
func (d *dashSource) readClaudeSummary(session string) (string, time.Time, []dashboard.Execution, *float64, error) {
	res, err := d.claudeH.History(session)
	if err != nil {
		return "", time.Time{}, nil, nil, err
	}
	title := ""
	lastAt := time.Time{}
	recs := append([]claudecode.Record(nil), res.Records...)
	sort.Slice(recs, func(i, j int) bool { return recs[i].Seq < recs[j].Seq })
	starts := map[string]claudecode.Record{}
	ends := map[string]claudecode.Record{}
	var order []string
	for _, r := range recs {
		if r.At.After(lastAt) {
			lastAt = r.At
		}
		// the title is the first REAL prompt: the create bootstrap prompt is never one (task #1617 item 2)
		if title == "" && r.Kind == claudecode.KindTurnStart && r.Prompt != claudecode.CirakBootstrapPrompt {
			title = r.Prompt
		}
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
	title = boundedRunes(title, maxClaudeTitleRunes)
	execs := make([]dashboard.Execution, 0, len(order))
	costs := claudecode.RunCosts(recs) // RUN-COST (D229): each total is the SESSION's, not the run's; a run's own cost is a difference
	total, anyCost := 0.0, false
	for _, exec := range order {
		st := starts[exec]
		x := dashboard.Execution{ID: exec, SessionID: session, State: "unknown", Started: st.At, Updated: st.At}
		if e, ok := ends[exec]; ok {
			t := e.At
			x.State, x.Updated, x.Ended = e.State, e.At, &t
			// ADR-023 A2 S5: the cost the turn reported (total_cost_usd). The record stores a plain number, so zero means "not reported";
			// it is never shown as a cost of 0.
			// A resumed session's total is its whole spend (RUN-COST): the run shows its own difference when it is known and nothing otherwise; the session shows the last total, never the sum.
			if rc, ok := costs[exec]; ok {
				if rc.RunKnown {
					c := rc.Run
					x.Usage = &dashboard.Usage{Cost: &c, CostUnit: "USD"}
				}
				total, anyCost = rc.Session, true
			}
		}
		execs = append(execs, x)
	}
	if len(execs) > maxClaudeDetailExecs {
		execs = execs[len(execs)-maxClaudeDetailExecs:]
	}
	var cost *float64
	if anyCost {
		cost = &total
	}
	return title, lastAt, execs, cost, nil
}

// claudeUsage is the session's reported cost (the sum over every turn of the history store, the cached read the row already makes), nil when no turn
// reported one. Claude Code's history carries no token counts, so the token figures stay undeclared.
func (d *dashSource) claudeUsage(session string) *dashboard.Usage {
	if _, _, _, err := d.claudeSummary(session); err != nil {
		return nil
	}
	d.claudeHistMu.Lock()
	e, ok := d.claudeHist[session]
	d.claudeHistMu.Unlock()
	if !ok || e.cost == nil {
		return nil
	}
	c := *e.cost
	return &dashboard.Usage{Cost: &c, CostUnit: "USD"}
}

// claudeBranchHead reads the branch and HEAD of a Claude session's directory through the same bounded, policy-checked repository inspection the
// discovery uses (it opens only HEAD, the ref and packed-refs under the admitted root; a failure is "unavailable", shown as the dash).
func (d *dashSource) claudeBranchHead(sess claudecode.Session) (branch, head string) {
	if d.cl == nil || d.cl.Policy == nil || sess.Root == "" {
		return "", ""
	}
	ctx, cancel := context.WithTimeout(context.Background(), claudeInspectBudget)
	defer cancel()
	_, w, err := repository.Inspect(ctx, sess.Root, d.cl.Policy, sess.ID)
	if err != nil {
		return "", ""
	}
	return w.Branch, w.Head
}

// claudeInspectBudget bounds one branch and HEAD inspection of a list row.
const claudeInspectBudget = 2 * time.Second

// openCodeUsageOf is the usage the timeline last read for an OpenCode session (nil before any timeline read of it: the list makes no native call).
func (d *dashSource) openCodeUsageOf(id string) *dashboard.Usage {
	d.ocUsageMu.Lock()
	defer d.ocUsageMu.Unlock()
	u, ok := d.ocUsage[id]
	if !ok {
		return nil
	}
	c := u
	return &c
}

// noteOpenCodeUsage records the usage summed over the assistant messages of one timeline window. complete is true only when the window reached the
// oldest message (no older page): otherwise the sum covers the newest messages only and is marked Partial. At most openCodeUsageMax sessions are kept.
func (d *dashSource) noteOpenCodeUsage(id string, msgs []opencode.Message, complete bool) {
	var sum dashboard.Usage
	any := false
	addI := func(dst **int64, v *int64) {
		if v == nil {
			return
		}
		if *dst == nil {
			z := int64(0)
			*dst = &z
		}
		**dst += *v
	}
	for _, m := range msgs {
		u, ok := m.Usage()
		if !ok {
			continue
		}
		any = true
		addI(&sum.Input, u.Input)
		addI(&sum.Output, u.Output)
		addI(&sum.Reasoning, u.Reasoning)
		addI(&sum.CacheRead, u.CacheRead)
		addI(&sum.CacheWrite, u.CacheWrite)
		if u.Cost != nil {
			if sum.Cost == nil {
				z := 0.0
				sum.Cost = &z
			}
			*sum.Cost += *u.Cost
		}
	}
	d.ocUsageMu.Lock()
	defer d.ocUsageMu.Unlock()
	if !any {
		delete(d.ocUsage, id)
		return
	}
	sum.Partial = !complete
	if d.ocUsage == nil {
		d.ocUsage = map[string]dashboard.Usage{}
	}
	if _, ok := d.ocUsage[id]; !ok && len(d.ocUsage) >= openCodeUsageMax {
		for k := range d.ocUsage {
			delete(d.ocUsage, k)
			break
		}
	}
	d.ocUsage[id] = sum
}

const openCodeUsageMax = 256

// boundedRunes cuts s to at most n runes on a rune boundary, marking the cut (the same shape the dashboard renders
// with), so a cached value keeps only what the page can show and never a full 32 KiB prompt.
func boundedRunes(s string, n int) string {
	s = strings.ToValidUTF8(s, "�")
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	r := []rune(s)
	return string(r[:n]) + "…"
}

// claudeExecutions lists the executions of one Claude session from the history store and the adapter's live view, newest first
// (the same reconciliation the timeline reader uses, reduced to the execution list).
func (d *dashSource) claudeExecutions(session string) []dashboard.Execution {
	_, _, execs, err := d.claudeSummary(session)
	if err != nil {
		return nil
	}
	out := make([]dashboard.Execution, 0, len(execs))
	for _, x := range execs {
		if d.claudeH.Owns(x.ID) {
			if live, err := d.claudeH.Get(x.ID); err == nil && live.SessionID == session {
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

// ClaudeTranscript builds the compact transcript of one Claude session from the history store (the read_session_history
// source), newest last: the turn_start prompts and the assistant text blocks, with the tool_use/tool output blocks dropped.
// It is the dashboard's optional ClaudeTranscriptSource: the HTML detail route reads it once per page load, and the detail
// JSON poll (buildDetail) never calls it, so the poll does not hold the store lock for a transcript it discards. The full
// read is NOT cached (it is made once per detail page and dropped after rendering), so it does not keep Record payloads
// resident; the page redacts and caps each line. ErrNotFound for a session the dashboard does not list.
func (d *dashSource) ClaudeTranscript(ctx context.Context, harness, id string) ([]dashboard.TranscriptLine, error) {
	if harness != "claudecode" || d.claudeH == nil {
		return nil, dashboard.ErrNotFound
	}
	sess, ok := d.claudeSessionByID(ctx, id)
	if !ok {
		return nil, dashboard.ErrNotFound
	}
	res, err := d.claudeH.History(sess.ID)
	if err != nil {
		return nil, nil
	}
	recs := append([]claudecode.Record(nil), res.Records...)
	sort.Slice(recs, func(i, j int) bool { return recs[i].Seq < recs[j].Seq })
	out := make([]dashboard.TranscriptLine, 0, len(recs))
	for _, r := range recs {
		switch r.Kind {
		case claudecode.KindTurnStart:
			out = append(out, dashboard.TranscriptLine{Role: "user", Text: r.Prompt, At: r.At})
		case claudecode.KindAssistantBlock:
			if r.Block == nil || r.Block.Type != "text" {
				continue
			}
			out = append(out, dashboard.TranscriptLine{Role: "assistant", Text: r.Block.Text, At: r.At})
		}
	}
	if len(out) > maxClaudeTranscript {
		out = out[len(out)-maxClaudeTranscript:]
	}
	return out, nil
}

// clientDir is the directory a dashboard page is told for a Claude session directory: a workspace's session is shown under its lifecycle root, never under the state directory (task #1842).
// The bound is the registry read of the adapter's translation; a directory that cannot be translated is shown as nothing.
func (d *dashSource) clientDir(dir string) string {
	if d.cl == nil || d.cl.Claude == nil {
		return dir
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	return d.cl.claudeClientDir(ctx, dir)
}

// claudeRow builds one Claude dashboard row: the directory, the title (the native label, else the first prompt), the live state,
// the lifecycle root and the last activity, over the manager snapshot for the guard and the current execution.
func (d *dashSource) claudeRow(v dashView, sess claudecode.Session) dashboard.Session {
	r := v.row("claudecode", sess.UUID(), sess.ID)
	r.Root = d.clientDir(sess.Root)
	r.Title = sess.Label
	title, at, execs, sumErr := d.claudeSummary(sess.ID)
	if !at.IsZero() {
		if r.Title == "" {
			r.Title = title
		}
		r.LastActivity = at
	}
	for _, e := range execs { // the session began with the first run the Bridge knows of; a session of a terminal has none: zero
		if !e.Started.IsZero() && (r.Created.IsZero() || e.Started.Before(r.Created)) {
			r.Created = e.Started
		}
	}
	// A session the Bridge never ran (one started in a terminal) has no record in its own history store. The names-only resolution already carries the
	// transcript's modification time (an lstat; the transcript is never opened): the later of the two signals is the row's last activity (task #1099).
	if sess.Admitted != nil && sess.Admitted.MTime.After(r.LastActivity) {
		r.LastActivity = sess.Admitted.MTime
	}
	if d.roots != nil {
		r.LifecycleRoot = d.roots.RootOf(r.Root) // the told directory: a workspace's session counts under its lifecycle root
	}
	r.Usage = d.claudeUsage(sess.ID)
	r.Branch, r.Head = d.claudeBranchHead(sess)
	if d.cl != nil && d.cl.Claude != nil {
		r.State = d.cl.Claude.State(sess.ID)
	}
	// An idle Claude session with a readable transcript shows Idle, not Unknown (ADR-032 S3 desk item 4): "unknown" is the
	// adapter's answer while an unreaped execution holds the guard; when the history store answers and no execution is
	// running (every turn has ended), the session is idle.
	if r.State == "unknown" && sumErr == nil && !hasNonTerminalExec(execs) {
		r.State = "idle"
	}
	// D70: an idle session whose native transcript ends with an unanswered question is waiting for input. The same bounded, cached read as the MCP tools; a run of this Bridge or
	// an unknown outcome is already a stronger statement, so only "idle" is refined, and a read that fails leaves the row as it was.
	if r.State == "idle" && d.cl != nil && d.cl.Claude != nil {
		tl, ok := d.cl.claudeNative(context.Background(), sess)
		if t := claudeLastActivity(sess, tl, ok); t.After(r.LastActivity) {
			r.LastActivity = t // the transcript's own modification time (task #1237): the file may have changed since the listing
		}
		if ok && tl.Waiting == nil && d.cl.claudeActive(tl, d.cl.nativeClock()) {
			r.State = activeWord
		}
		if ok && tl.Waiting != nil {
			r.State, r.WaitingQuestion, r.WaitingSince = waitingForInputWord, tl.Waiting.Question, tl.Waiting.At
		}
	}
	return r
}

// hasNonTerminalExec reports whether any execution of the history store has not ended (turn_start without a turn_end).
func hasNonTerminalExec(execs []dashboard.Execution) bool {
	for _, e := range execs {
		if nonTerminal(e.State) {
			return true
		}
	}
	return false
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
	if harness != "opencode" || !opencode.ValidID(id, "ses") || !d.srv.Policy.Admits(id) || !d.mine(ctx, "opencode:"+id, access.RowSeeConversation) { // ADR-044 P1: not the person's is the miss, before any native read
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
		archived, err := d.archivedState(ctx, sess.ID)
		if err != nil {
			return dashboard.SessionDetail{}, err
		}
		if archived && !dashboard.ArchivedShown(ctx) {
			return dashboard.SessionDetail{}, dashboard.ErrNotFound
		}
		row := d.claudeRow(snap, sess)
		row.Archived = archived
		row.Rights = d.srv.sessionRights(sess.Root) // WS-WRITE: the detail page says it; the list does not ask the provider once per row
		return dashboard.SessionDetail{Session: row, Executions: d.claudeExecutions(sess.ID)}, nil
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
			Model: e.Model, Agent: e.Agent, Stop: stopText(e), Trouble: troubleText(e)}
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
	users, err := userTurns(ctx, c, id)
	if err != nil {
		return nil, notListed(err)
	}
	turns := []dashboard.Turn{}
	for _, m := range users {
		turns = append(turns, dashboard.Turn{MessageID: m.Info.ID, Created: time.UnixMilli(m.Info.Time.Created), State: turnState(m.Info.DiffState())})
	}
	return turns, nil
}

const (
	turnPage     = 100 // messages in one page of the turn list read
	turnMaxPages = 100 // pages read at most (10000 messages): a session longer than that lists its newest turns
)

// userTurns reads the user messages of a session through the history pages, newest first, until maxDashTurns of them are found or the history ends (OC-UNKNOWN #3214, item 4: the one unpaged
// read of a long session outgrows the response cap, and the session page said "turn list unavailable"). A page that is too large is read again in half the size. The result is chronological.
func userTurns(ctx context.Context, c *opencode.Client, id string) ([]opencode.Message, error) {
	var rev []opencode.Message // newest first
	before, limit := "", turnPage
	for n := 0; n < turnMaxPages; n++ {
		page, next, err := c.HistoryPage(ctx, id, limit, before)
		for tooLargeRead(err) && limit > 1 {
			limit /= 2
			page, next, err = c.HistoryPage(ctx, id, limit, before)
		}
		if err != nil {
			return nil, err
		}
		for i := len(page) - 1; i >= 0; i-- {
			if page[i].Info.Role == "user" {
				rev = append(rev, page[i])
			}
		}
		if len(rev) >= maxDashTurns || next == "" || next == before {
			break
		}
		before = next
	}
	if len(rev) > maxDashTurns {
		rev = rev[:maxDashTurns]
	}
	out := make([]opencode.Message, len(rev))
	for i, m := range rev {
		out[len(rev)-1-i] = m
	}
	return out, nil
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
// Each entry is the derived values only (title, last activity, execution list), never the full Record payloads, so the
// cache is bounded by entry count and by its small per-entry size (CONTRACTS).
const claudeHistoryMax = 256

// maxClaudeTranscript bounds the transcript the Claude detail page lists (the newest lines), so the page stays compact
// and the transient read never grows unbounded. The full read is NOT cached: it is made once per detail page.
const maxClaudeTranscript = 40

// maxClaudeTitleRunes bounds the cached title of one Claude session (the dashboard shows at most maxTitleRunes = 120
// runes of it, cut after redaction, so the cache keeps four times that), and maxClaudeDetailExecs bounds the cached execution list (the detail page shows at most
// maxDetailRows = 100 executions). Both keep a cache entry small regardless of a session's turn count or prompt length.
const (
	maxClaudeTitleRunes  = 480 // four times the 120 the page may show: the dashboard redacts before it cuts, so a token across the shown cut is matched whole
	maxClaudeDetailExecs = 100
)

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
		if sess.UUID() == id && d.mine(ctx, "claudecode:"+id, access.RowSeeConversation) {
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

// troubleText is the console's sentence of a run whose end the person must act on: today the out-of-memory end of ADR-022 A2 5.5 (OOM-SENTENCE), whose error the runner wrote as
// "<code>: workspace_out_of_memory: <sentence>". Only that closed word is looked for, and only the sentence after it is shown; every other error stays where it was.
func troubleText(e execution.Execution) string {
	const w = "workspace_out_of_memory: "
	if e.OutOfMemory != nil && (e.State == "completed" || e.State == "interrupted") { // OUT-OF-MEMORY (task #2753): the run went on, a process of it was ended for memory
		return e.OutOfMemory.Sentence
	}
	if e.State != "failed" && e.State != "unknown" {
		return ""
	}
	if i := strings.Index(e.Error, ": "+w); i >= 0 {
		return "The workspace ran out of memory: " + e.Error[i+2+len(w):]
	}
	return ""
}

// stopText is the console's text of a run the Bridge itself stopped (D93 item 1): the closed stop reason and, for concurrent_writer, each tripping
// process as "pid <n> (<comm>, <reason>)"; "" for a run the Bridge did not stop. The comm and the reason are closed or cleaned by the scan.
func stopText(e execution.Execution) string {
	if e.StopReason == "" {
		return ""
	}
	var parts []string
	for _, h := range e.StopDetail {
		if h.Comm == "" {
			parts = append(parts, fmt.Sprintf("pid %d (%s)", h.PID, h.Reason))
			continue
		}
		parts = append(parts, fmt.Sprintf("pid %d (%s, %s)", h.PID, h.Comm, h.Reason))
	}
	if len(parts) == 0 {
		return e.StopReason
	}
	return e.StopReason + ": " + strings.Join(parts, "; ")
}

// mine says the request's person may see the session (its qualified id "harness:id") on row. With no Owners (the Bridge of one person, nothing switched on) every session is the
// person's; with Owners, a context without a person sees nothing (closed by default): the console's handler sets the person once per request (ADR-044 P1).
func (d *dashSource) mine(ctx context.Context, qualified string, row access.Row) bool {
	if d.srv.Owners == nil {
		return true
	}
	person, ok := access.PersonFrom(ctx)
	return ok && d.srv.seesSessionID(ctx, person, qualified, row)
}

// tooLargeRead says that a native read failed for its size: the client's own response cap, or the server's 413.
func tooLargeRead(err error) bool {
	var h *opencode.HTTPError
	return errors.Is(err, opencode.ErrResponseTooLarge) || (errors.As(err, &h) && h.Status == 413)
}
