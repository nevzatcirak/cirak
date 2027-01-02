package dashboard

import (
	"context"
	"errors"
	"time"
)

// ErrNotFound is what a Source returns for a session it does not list (not in
// the ACL, or not known). The handler answers 404 with a fixed text and never
// echoes the requested identifier.
var ErrNotFound = errors.New("dashboard: session not found")

// Guard is the Bridge busy guard of one session (ADR-023 section 1.1). It is
// display data: State is the state of the execution that holds it.
type Guard struct {
	Held  bool
	State string
}

// Execution is one execution of a session as the detail view shows it.
type Execution struct {
	ID string
	// Stop is the Source's text of a run the Bridge itself stopped (D93 item 1: the stop reason and the processes that tripped it); "" otherwise.
	Stop string
	// Trouble is the Source's plain sentence of how the run ended when the person must act (OOM-SENTENCE: the workspace ran out of memory during it); "" otherwise.
	Trouble string
	State   string
	Started time.Time
	Updated time.Time
	Ended   *time.Time
	// Current marks the newest non-terminal execution of the session.
	Current bool
	// SessionID is the harness-qualified session ID the execution belongs to ("opencode:ses_..."), copied from the
	// Manager. The /executions page builds its session link by splitting it at the first colon; an ID the routes
	// would refuse renders without a link. Display data: the session detail does not need it and leaves it empty.
	SessionID string
	// Liveness is the ADR-017 report block the Bridge already holds for the execution (A1.8): display data, a
	// copy, never a verdict. nil when the Bridge holds none.
	Liveness *Liveness
	// Permission summarises the pending native permission requests of a waiting execution (ADR-024, A1.8): the
	// count and, only when the Bridge attributes one to the execution, the fields ADR-024 already shows Chat.
	// It never carries a pattern or native text. nil when nothing is pending.
	Permission *PermissionSummary
	// UnavailableSince is the ADR-017 A2 S3 first observation of the current native-read failure window, stored
	// on the execution record (not in the per-probe block). nil when no failure window is open.
	UnavailableSince *time.Time
	// Model and Agent are the per-prompt selection of the execution (execution.Execution carries both), display data for the
	// session header and its JSON twin (ADR-023 A2 section 2). They pass the page's redactor and caps before they are shown.
	Model, Agent string
	// Usage is the execution's declared usage (ADR-023 A2 S5): nil when the harness declares none. Display data.
	Usage *Usage
}

// Liveness is the ADR-017 (A1 and A2) report-only block of one execution, copied from the Manager's record. Every
// word is a closed word of that ADR; a word this package does not know is shown as "Unknown", never as received.
type Liveness struct {
	// NativeStatus is busy, retry, absent or unavailable.
	NativeStatus string
	// RetryAttempt and RetryNextAt accompany a native retry.
	RetryAttempt *int64
	RetryNextAt  *time.Time
	// LastNativeProgressAt is the latest native progress timestamp.
	LastNativeProgressAt *time.Time
	// StallSuspected is carried for completeness; the page keys on StallReason, not on this flag (review #459 P2-1).
	StallSuspected bool
	StallReason    string
	// DegradationReason is ADR-017 A2 Variant A: PROVIDER_RETRYING, PROVIDER_RETRY_OVERDUE or PROVIDER_ERROR.
	// Degraded is its explicit alias from the execution record; a reason always implies the flag.
	DegradationReason string
	Degraded          bool
	RetryOverdue      bool
	// CauseHint is one of network, rate_limit, auth, server, unknown; CauseSource is structured, bounded_text or none.
	CauseHint, CauseSource string
	// Tool is the oldest live running tool (its name is untrusted display text); Explanation is TOOL_RUNNING_LONG
	// once that tool has run for ToolLongS seconds or more.
	Tool        *LivenessTool
	Explanation string
	// RetryMax is the Claude retry budget when the harness exposes it (A2.4 item 7 / A2.7); nil when unknown.
	RetryMax *int64
	// ProgressSource is native (OpenCode progress timestamps) or bridge (Claude's receive clock), when reported.
	ProgressSource string
	// Thresholds are the operator thresholds actually applied (A2.6), nil for a block built without them.
	Thresholds *LivenessThresholds
	// ObservedAt is the Bridge time of the probe that produced the block.
	ObservedAt time.Time
}

// LivenessTool is the running-tool object of a liveness block.
type LivenessTool struct {
	Name         string
	RunningSince time.Time
}

// LivenessThresholds are the A2.6 thresholds in seconds.
type LivenessThresholds struct {
	NoProgressS int
	ToolLongS   int
}

// PermissionSummary is the pending-permission summary of one execution.
type PermissionSummary struct {
	// Count is the number of pending native permission requests the Bridge sees for the session.
	Count int
	// Attributed is true only when the Bridge verified that one request belongs to this execution (ADR-024); only
	// then are Tool, Kind, PatternCount and Digest set. The patterns themselves never reach the dashboard.
	Attributed   bool
	Tool, Kind   string
	PatternCount int
	Digest       string
}

// Session is one row the dashboard may show.
//
// Q6 (D17): the scope is every ACL-authorized session plus, later, the ADR-022
// lifecycle roots. The lifecycle roots are NOT wired yet: no source supplies
// them (TODO(ADR-022 lifecycle roots, after its slice S2)), and a Source must
// not invent them. Q7 (D17): archived sessions are hidden by default with a
// filter; no archive overlay exists yet (ADR-022 S8, S6), so there is no
// filter and no archived row in this slice.
type Session struct {
	Harness string // "opencode" or "claudecode"
	ID      string // the harness-native session ID
	Title   string
	Root    string
	// LifecycleRoot is the ADR-022 lifecycle root that contains the session directory, as a
	// LABEL only (D17 Q6): it widens nothing. Empty when no lifecycle root contains it.
	LifecycleRoot string
	// Rights is what a Claude session of a Docker workspace may do (WS-WRITE, D119): "read" or "work"; empty for every other session. The detail page only.
	Rights string
	// Archived marks an overlay-archived session (D17 Q7); such sessions are listed only
	// when the request asks for them (WithArchived).
	Archived bool
	State    string // idle|running|waiting_for_permission|unknown
	Guard    Guard
	// CurrentExecution is the ID of the newest non-terminal execution, if any.
	CurrentExecution string
	// Liveness is the current execution's ADR-017 report block, a copy for the sessions list and its JSON twin.
	// nil when there is no current execution or the Bridge holds no block.
	Liveness *Liveness
	// UnavailableSince is the current execution's A2 S3 native-read failure window, a copy.
	UnavailableSince *time.Time
	LastActivity     time.Time
	// Created is when the session began (OpenCode: the native time.created; Claude Code: the start of its first run the Bridge knows); zero when not known. Only the order of naming reads it (ONE-AGENT).
	Created time.Time
	// WaitingQuestion and WaitingSince are the question a Claude session waits on and when it was asked (D70, task #1124), only with state waiting_for_input: the text is
	// from a transcript, already redacted and capped by the source and redacted and capped again here. Read-only: Cirak never answers it.
	WaitingQuestion string
	WaitingSince    time.Time
	// Usage is the session's declared tokens and cost (ADR-023 A2 S5), nil when none is declared; Branch and Head are the workspace's branch
	// and HEAD revision from the read-only repository inspection (empty when unavailable). Display data only: the page shows the dash for
	// what is absent and never guesses.
	Usage        *Usage
	Branch, Head string
}

// SessionDetail is one session with its executions, newest first.
type SessionDetail struct {
	Session
	Executions []Execution
}

// TranscriptLine is one line of the Claude transcript: a role ("user" or "assistant") and the raw text of one turn
// start prompt or assistant text block, with its record time.
type TranscriptLine struct {
	Role string
	Text string
	At   time.Time
}

// ClaudeTranscriptSource is an optional capability of a Source: it can read the compact transcript of one Claude
// session's history (the read_session_history source), newest last, so the detail page lists the conversation even
// when this Bridge process ran nothing. It is read on the HTML detail route only, never on the detail JSON poll
// (buildDetail), so the poll does not hold the store lock for a transcript it discards. The text is raw
// (write-time redacted) and is redacted and capped by the page before it is rendered. ErrNotFound for a session
// that is not listed. A Source that does not implement it simply has no transcript section.
type ClaudeTranscriptSource interface {
	ClaudeTranscript(ctx context.Context, harness, id string) ([]TranscriptLine, error)
}

// ClaudeHolderSource is an optional capability of a Source (ADR-037 S2, gated on ADR-035 section 4 S3; D74 in single_user): the answer of the Bridge's
// single-writer process scan for one Claude session, as one closed word: "none" (the scan completed and found no interactive claude holding the session),
// "found" (with the holders' pids), or "unknown" (the scan cannot say none). The session detail JSON carries it as human_holder (and human_holder_pids with
// "found"), for the "Cirak attach" extension, which opens a writer terminal only on "none"; the console detail page shows the same verdict. It is a read: it
// starts nothing, takes no guard and reads no environ. It is separate from Source, so the Source method set (the proof that the dashboard cannot mutate) is
// unchanged. Any other word is read as "unknown".
type ClaudeHolderSource interface {
	ClaudeHolder(ctx context.Context, harness, id string) (string, []int)
}

// Health is what the About and health page shows (ADR-023 A1.4 item 6, A1.8): facts about the process and the
// outcome of the last session-list read. It has no secret: the connector token's EXPIRY is a timestamp, the token
// itself, the Host and the origin never reach it. A field that is not known is left out, never defaulted.
type Health struct {
	// Version is the version of the binary; Build is its VCS revision ("" when the binary carries none).
	Version, Build string
	// TokenExpires is the connector token's expiry in remote mode; nil in local mode (ADR-019: no runtime expiry).
	TokenExpires *time.Time
	// Features are the on/off settings the page lists, one row each.
	Features []Feature
	// Reach is the reachability of each harness, taken from the outcome of the last session-list read: no extra
	// native probe is made for it.
	Reach []Reachability
}

// DataNotice is one row of a host check on the Health page (Options.DataNotice; it is not part of Health, whose fields a test pins): a label, a level (ok, warn, refuse or unverified) and a closed one-line text with no path.
type DataNotice struct {
	Label, Level, Text string
}

// Feature is one on/off setting of the Bridge: lifecycle, permission relay, Claude Code.
type Feature struct {
	Name string
	On   bool
}

// Reachability is the outcome of the last session-list read of one harness: "reachable", "unreachable", or "not
// read" when no read has happened yet (or the harness is not read at all). At is the time of that read.
type Reachability struct {
	Harness string
	State   string
	At      time.Time
}

// Source is the dashboard's only path to data, and it is read-only: every
// method is a reader and none can mutate (ADR-023 T11). A test pins the method
// set. Nothing in this package depends on the execution manager or the MCP
// server; a Source implementation lives outside it.
type Source interface {
	Sessions(ctx context.Context) ([]Session, error)
	// SessionDetail returns ErrNotFound for a session that is not listed.
	SessionDetail(ctx context.Context, harness, id string) (SessionDetail, error)
	// SessionTurns lists the user turns of a session, newest last, with the presence
	// state of each native info.summary.diffs. ErrNotFound for an unlisted session.
	SessionTurns(ctx context.Context, harness, id string) ([]Turn, error)
	// TurnDiff reads the per-turn diff of one user message, on demand. It is called
	// only for a turn whose state is TurnChanges. ErrNotFound for an unlisted session.
	TurnDiff(ctx context.Context, harness, id, messageID string) (DiffResult, error)
	// WorkingTreeDiff reads the native working-tree diff (/vcs/diff) of the session's
	// approved root: the default source (D17 Q2, Q9). The Bridge runs no git for it.
	WorkingTreeDiff(ctx context.Context, harness, id string) (DiffResult, error)
	// Executions lists the executions of the sessions in the SAME scope set the Sessions list produces (the ACL
	// scope of D17 Q6, the archived flag of D17 Q7 read from the request context), BEFORE the Sessions page's
	// 200-row display cap, newest first, then capped at 200 AFTER the filter (A1.4 item 3, A1.8). An execution
	// whose session is not in that set is dropped, never shown. It makes no native read beyond the discovery
	// the Sessions list already makes.
	Executions(ctx context.Context) ([]Execution, error)
	// Health reports the process facts and the reachability taken from the last session-list read (A1.8). It
	// makes no native call.
	Health(ctx context.Context) (Health, error)
	// SessionTimeline reads one page of the session's timeline (ADR-031 section 4, slice S3): the audit ring, the native
	// messages and the executions merged newest first with a position cursor. It is a reader: it mutates nothing.
	// ErrNotFound for a session that is not listed, BEFORE any native call; ErrBadCursor and ErrCursorExpired for a
	// bad token. S3 adds no route: the page, the JSON twin and the redaction are slice S4.
	SessionTimeline(ctx context.Context, harness, id string, page TimelinePage) (Timeline, error)
}

// NullSource is the source used when no data source is connected.
type NullSource struct{}

// Sessions returns no rows.
func (NullSource) Sessions(context.Context) ([]Session, error) { return nil, nil }

// SessionDetail finds nothing.
func (NullSource) SessionDetail(context.Context, string, string) (SessionDetail, error) {
	return SessionDetail{}, ErrNotFound
}

// SessionTimeline finds nothing.
func (NullSource) SessionTimeline(context.Context, string, string, TimelinePage) (Timeline, error) {
	return Timeline{}, ErrNotFound
}

// SessionTurns finds nothing.
func (NullSource) SessionTurns(context.Context, string, string) ([]Turn, error) {
	return nil, ErrNotFound
}

// TurnDiff finds nothing.
func (NullSource) TurnDiff(context.Context, string, string, string) (DiffResult, error) {
	return DiffResult{}, ErrNotFound
}

// WorkingTreeDiff finds nothing.
func (NullSource) WorkingTreeDiff(context.Context, string, string) (DiffResult, error) {
	return DiffResult{}, ErrNotFound
}

// Executions lists nothing.
func (NullSource) Executions(context.Context) ([]Execution, error) { return nil, nil }

// Health knows nothing: no data source is connected.
func (NullSource) Health(context.Context) (Health, error) { return Health{}, nil }

type archivedKey struct{}

// WithArchived marks a request context as asking for archived sessions too (D17 Q7: hidden by
// default, with a filter). The handler sets it from the query "archived=1"; a Source reads it
// with ArchivedShown. It is a filter, never an authority: a Source still lists only what the
// existing authorization lists.
func WithArchived(ctx context.Context) context.Context {
	return context.WithValue(ctx, archivedKey{}, true)
}

// ArchivedShown reports whether the request asked for archived sessions.
func ArchivedShown(ctx context.Context) bool {
	v, _ := ctx.Value(archivedKey{}).(bool)
	return v
}
