package dashboard

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

// ADR-031 section 4 (slice S3): the session timeline DATA. Three item sources (A: the audit ring, N: the native
// messages, E: the executions) are merged newest first by heads, each source in its own clock-free position order, with
// a position cursor. There is no route, no HTML and no redaction here: the page, the JSON twin and the redactor are
// slice S4, which is why SessionTimeline output is not served anywhere in S3.

// Bounds of ADR-031 section 4.
const (
	// TimelineDefaultLimit and TimelineMaxLimit bound the items of a page.
	TimelineDefaultLimit = 50
	TimelineMaxLimit     = 100
	// TimelinePageBytes caps the JSON size of the items of one page; a page ends BEFORE an item that would exceed it.
	TimelinePageBytes = 512 << 10
	// TimelineTextBytes caps one text, TimelineItemBytes the text of one item.
	TimelineTextBytes = 8 << 10
	TimelineItemBytes = 64 << 10
	// TimelineMaxParts and TimelineMaxDiffFiles cap the nested lines of one message item.
	TimelineMaxParts     = 50
	TimelineMaxDiffFiles = 100
	// TimelineMaxCursorBytes caps the opaque cursor token.
	TimelineMaxCursorBytes = 4 << 10
	// TimelineHeaderBytes caps the MARSHALED working-tree header.
	TimelineHeaderBytes = 64 << 10
	// TimelineItemMarshaledBytes caps one item AFTER marshaling (JSON turns a control byte, "<", ">" and "&" into six bytes, so
	// the raw caps alone do not bound the page). 256 KiB plus the 64 KiB header always fits the page.
	TimelineItemMarshaledBytes = 256 << 10
	// TimelinePageReserve is what the page keeps free for its cursor, its unavailable/incomplete notes and its envelope.
	TimelinePageReserve = 16 << 10
	// TimelineMaxReads is the native read budget of one page, the working-tree diff included: one window, at most three
	// more window reads (the shrink retries and deeper windows), and the single first-page diff read.
	TimelineMaxReads = 5
)

// Source names of the three item sources and their cursor keys.
const (
	SourceAudit     = "audit"
	SourceNative    = "native"
	SourceExecution = "execution"
)

// Errors of the timeline reader. The routes of slice S4 map ErrBadCursor and ErrCursorExpired to 400.
var (
	// ErrBadCursor is a malformed, oversized or incomplete cursor.
	ErrBadCursor = errors.New("dashboard: bad timeline cursor")
	// ErrCursorExpired is a cursor of another Bridge process generation ("cursor_expired").
	ErrCursorExpired = errors.New("dashboard: timeline cursor expired")
	// ErrWindowTooLarge is what a NativeSource returns for a window over the response cap (8 MiB).
	ErrWindowTooLarge = errors.New("dashboard: native message window too large")
)

// TimelinePage is the request: an opaque cursor ("" for the first page) and a limit (clamped to 1..100, default 50).
type TimelinePage struct {
	Before string
	Limit  int
	// Redactor is the dashboard's redactor (the default list plus the operator's patterns). A Source applies it to every
	// text BEFORE truncation (ADR-031 section 4: a pattern cannot be split by the cut). Nil means the default list.
	Redactor *Redactor
	// Expand, when not empty, asks for ONE item's collapsed detail instead of a page: "<message id>" or
	// "<message id>:<part id>" (the per-item expand route). Before and Limit are then ignored.
	Expand string
}

// AuditItem is the shape of one MCP call (item 1): the event, the outcome and error code, the principal and execution
// ID, the prompt LENGTH in bytes and whether an idempotency key was present; never an argument value.
type AuditItem struct {
	Event       string `json:"event"`
	Outcome     string `json:"outcome,omitempty"`
	ErrorCode   string `json:"error_code,omitempty"`
	Principal   string `json:"principal,omitempty"`
	ExecutionID string `json:"execution_id,omitempty"`
	PromptBytes *int   `json:"prompt_bytes,omitempty"`
	Idem        bool   `json:"idem,omitempty"`
	Model       string `json:"model,omitempty"`
	Agent       string `json:"agent,omitempty"`
}

// PartLine is one nested part of a native message (item 4 for a tool part). Text is capped; Title is the tool title.
type PartLine struct {
	ID            string `json:"id"`
	Type          string `json:"type"`
	Tool          string `json:"tool,omitempty"`
	Status        string `json:"status,omitempty"`
	Title         string `json:"title,omitempty"`
	Text          string `json:"text,omitempty"`
	TextTruncated int    `json:"text_truncated_bytes,omitempty"`
	// Redactions counts the values the redactor replaced in this part's texts (ADR-031 section 4: shown per item).
	Redactions int `json:"redactions,omitempty"`
	// Collapsed marks a part whose title is collapsed by default on the page (a bash command line); HasOutput says the
	// native part has a tool output, which is NOT carried here: it is behind the per-item expand route.
	Collapsed bool `json:"collapsed,omitempty"`
	HasOutput bool `json:"has_output,omitempty"`
}

// DiffLine is one file of a turn's diff summary (item 5).
type DiffLine struct {
	File      string `json:"file"`
	Additions int    `json:"additions"`
	Deletions int    `json:"deletions"`
}

// MessageItem is a native message as ONE item with its parts and diff files nested and capped (atomic).
type MessageItem struct {
	Role string `json:"role"`
	// Parts are at most TimelineMaxParts; PartsMore counts the rest ("N more, expand").
	Parts     []PartLine `json:"parts,omitempty"`
	PartsMore int        `json:"parts_more,omitempty"`
	// Truncated is set when nested lines were dropped to keep the item under its marshaled cap.
	Truncated bool `json:"truncated,omitempty"`
	// DiffState is "changes", "computed_empty" or "not_computed" (user messages only); Diffs are at most
	// TimelineMaxDiffFiles, DiffsMore counts the rest.
	DiffState string `json:"diff_state,omitempty"`
	// DiffBranch (TRUTH-1 item 2): the turn changed the working tree with a git command (checkout, switch, reset, ...): the files of the summary include what came with it, and are not all the agent's own work.
	DiffBranch bool       `json:"diff_includes_branch_change,omitempty"`
	Diffs      []DiffLine `json:"diffs,omitempty"`
	DiffsMore  int        `json:"diffs_more,omitempty"`
	// Redactions is the total of the item's replaced values (the parts' and the diff file names').
	Redactions int `json:"redactions,omitempty"`
}

// ExecutionItem is the execution's CURRENT state at read time (items 6 and 7): there is no state history. AsOf is the
// item's own Updated time, shown so a later page never presents an earlier state as current.
type ExecutionItem struct {
	Execution Execution `json:"execution"`
	AsOf      time.Time `json:"as_of"`
}

// TimelineItem is one entry of the merged stream. Pos is the item's clock-free position in its own source: the audit
// seq or the execution insertion index as a decimal string, or the native message ID. Time is display only.
type TimelineItem struct {
	Source     string         `json:"source"`
	Kind       string         `json:"kind"`
	Time       time.Time      `json:"time"`
	TimeSource string         `json:"time_source"`
	ID         string         `json:"id"`
	Pos        string         `json:"pos"`
	Audit      *AuditItem     `json:"audit,omitempty"`
	Message    *MessageItem   `json:"message,omitempty"`
	Execution  *ExecutionItem `json:"execution,omitempty"`
	// Note is the text of a gap or pending marker.
	Note string `json:"note,omitempty"`
}

// Timeline is one page. Next is the opaque cursor of the next (older) page, "" when nothing older exists. WorkingTree is
// the first-page header block (never an item, never an anchor). Unavailable maps a source name to a closed reason.
type Timeline struct {
	Items       []TimelineItem      `json:"items"`
	Next        string              `json:"next,omitempty"`
	WorkingTree *WorkingTreeSummary `json:"working_tree,omitempty"`
	Unavailable map[string]string   `json:"unavailable,omitempty"`
	// NativeSkipped counts native messages not shown because their ID cannot be a cursor position (R787-FIX-1).
	NativeSkipped int `json:"native_skipped,omitempty"`
	// Incomplete maps a source name to a closed text when it was served but is known to be incomplete.
	Incomplete map[string]string `json:"incomplete,omitempty"`
	// Expanded is the answer to TimelinePage.Expand (and then Items is empty).
	Expanded *ExpandedItem `json:"expanded,omitempty"`
}

// WorkingTreeFile is one file of the working-tree summary: never a patch (ADR-031 section 4, W row).
type WorkingTreeFile struct {
	Path      string `json:"path"`
	Status    string `json:"status,omitempty"`
	Additions int    `json:"additions"`
	Deletions int    `json:"deletions"`
}

// WorkingTreeSummary is the first-page header block: the /vcs/diff SUMMARY, at most TimelineMaxDiffFiles files shown and the
// rest counted. The patch is only ever reached through the existing diff view on demand.
type WorkingTreeSummary struct {
	Files []WorkingTreeFile `json:"files"`
	More  int               `json:"more,omitempty"`
}

func summarizeWorkingTree(d DiffResult) WorkingTreeSummary {
	out := WorkingTreeSummary{Files: []WorkingTreeFile{}}
	for i, f := range d.Files {
		if i >= TimelineMaxDiffFiles {
			out.More = len(d.Files) - TimelineMaxDiffFiles
			break
		}
		p, _ := CapText(f.Path, 1024)
		st, _ := CapText(f.Status, 32)
		out.Files = append(out.Files, WorkingTreeFile{Path: p, Status: st, Additions: int(f.Additions), Deletions: int(f.Deletions)})
	}
	// the header is bounded AFTER marshaling too: files go into `more` until it fits (control bytes marshal six-fold)
	for len(out.Files) > 0 {
		b, err := json.Marshal(out)
		if err == nil && len(b) <= TimelineHeaderBytes {
			break
		}
		out.Files = out.Files[:len(out.Files)-1]
		out.More++
	}
	return out
}

// ExecutionPos is an execution with its insertion index (the `pos` of source E).
type ExecutionPos struct {
	Index     uint64
	Execution Execution
}

// NativeMessage is one native message as read: its ID, its created time and its item (capped by NewMessageItem).
type NativeMessage struct {
	ID      string
	Created time.Time
	Item    MessageItem
}

// NativeWindow is one HistoryPage read: Messages oldest first (the native list order), Next the cursor of the next
// older window ("" at the oldest).
type NativeWindow struct {
	Messages []NativeMessage
	Next     string
}

// NativeSource reads one native window. before is the native cursor ("" for the newest window). It returns
// ErrWindowTooLarge for a window over the response cap.
type NativeSource interface {
	Window(ctx context.Context, limit int, before string) (NativeWindow, error)
}

// TimelineInput is everything the merge reads for ONE admitted session.
type TimelineInput struct {
	// Generation is the Bridge process's random 64-bit token: the ring, the execution records and their positions are
	// memory only, so a cursor of another generation is refused.
	Generation uint64
	// Audit are the session's ring entries (any order); OldestSeq is the oldest retained ring seq overall (0: empty).
	Audit      []AuditEntry
	OldestSeq  uint64
	OldestTime time.Time // the record time of the oldest retained ring entry (the gap marker's own time)
	// Executions are the session's executions with their insertion indexes.
	Executions []ExecutionPos
	// Native is nil for a harness whose history is not read (an adapter that is not enabled in this process);
	// NativePending is then shown as one explicit row.
	Native        NativeSource
	NativePending string
	// NativeIncomplete, when set, marks the served native source as incomplete (a truncated or corrupt store).
	NativeIncomplete string
	// WorkingTree reads the /vcs/diff summary; called only for the first page.
	WorkingTree func(ctx context.Context) (DiffResult, error)
}

// ---- cursor ---------------------------------------------------------------------------------------------------

// srcCursor is one source's resume state: hw the high-water position captured at page 1 (null: the source was empty,
// emit nothing), a the last emitted position, h (source N) the native cursor of the window that contained a, d the
// source is finished (its gap marker, if any, was emitted).
type srcCursor struct {
	HW *string `json:"hw"`
	A  string  `json:"a,omitempty"`
	H  string  `json:"h,omitempty"`
	D  bool    `json:"d,omitempty"`
	// R (R787-FIX-1): the source FAILED on page 1, which is not "empty": a later page retries it from the start.
	R bool `json:"r,omitempty"`
	// Lo (source A): the session's oldest retained ring seq at page 1; the rotation marker compares the ring's oldest to it.
	Lo string `json:"lo,omitempty"`
}

type cursorToken struct {
	G string               `json:"g"`
	S map[string]srcCursor `json:"s"`
}

var (
	decimalPos = regexp.MustCompile(`^[0-9]{1,20}$`)
	messageID  = regexp.MustCompile(`^[A-Za-z0-9_-]{1,256}$`) // the adapter's ID bound (opencode.ValidID: [A-Za-z0-9_-], at most 256)
	nativeCur  = regexp.MustCompile(`^[A-Za-z0-9_=-]+$`)
)

func generationString(g uint64) string { return strconv.FormatUint(g, 16) }

// encodeCursor returns the opaque token. It holds only the generation, IDs, counters and a native cursor: no time, no
// ring index, no list index, no session content.
func encodeCursor(g uint64, s map[string]srcCursor) (string, error) {
	b, err := json.Marshal(cursorToken{G: generationString(g), S: s})
	if err != nil {
		return "", err
	}
	tok := base64.RawURLEncoding.EncodeToString(b)
	if len(tok) > TimelineMaxCursorBytes {
		return "", fmt.Errorf("%w: cursor too large", ErrBadCursor)
	}
	return tok, nil
}

// decodeCursor validates and decodes a token for the generation g: length, charset, strict JSON, the three sources, a
// PRESENT hw for each (null allowed; a missing hw is malformed), and per-source field shapes.
func decodeCursor(tok string, g uint64) (map[string]srcCursor, error) {
	if len(tok) == 0 || len(tok) > TimelineMaxCursorBytes {
		return nil, ErrBadCursor
	}
	raw, err := base64.RawURLEncoding.DecodeString(tok)
	if err != nil {
		return nil, ErrBadCursor
	}
	var presence struct {
		G string                                `json:"g"`
		S map[string]map[string]json.RawMessage `json:"s"`
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&presence); err != nil || !tokenEnds(dec, raw) {
		return nil, ErrBadCursor
	}
	if len(presence.S) != 3 {
		return nil, ErrBadCursor
	}
	var full cursorToken
	d2 := json.NewDecoder(bytes.NewReader(raw))
	d2.DisallowUnknownFields()
	if err := d2.Decode(&full); err != nil || !tokenEnds(d2, raw) {
		return nil, ErrBadCursor
	}
	for _, name := range []string{SourceAudit, SourceNative, SourceExecution} {
		p, ok := presence.S[name]
		if !ok {
			return nil, ErrBadCursor
		}
		if _, has := p["hw"]; !has { // a missing hw would read as "no upper bound": refused, never defaulted
			return nil, ErrBadCursor
		}
		c := full.S[name]
		if !validSrcCursor(name, c) {
			return nil, ErrBadCursor
		}
	}
	if presence.G != generationString(g) {
		if _, err := strconv.ParseUint(presence.G, 16, 64); err != nil {
			return nil, ErrBadCursor
		}
		return nil, ErrCursorExpired
	}
	return full.S, nil
}

// tokenEnds reports that nothing but the end of input follows the decoded JSON value (a stray "}", "]" or white space is
// not canonical and is refused).
func tokenEnds(dec *json.Decoder, raw []byte) bool {
	return int(dec.InputOffset()) == len(raw) // the value ends exactly at the end of the token (no "}", "]" or white space after it)
}

func validSrcCursor(name string, c srcCursor) bool {
	pos := func(v string) bool {
		if name == SourceNative {
			return messageID.MatchString(v)
		}
		if !decimalPos.MatchString(v) {
			return false
		}
		_, err := strconv.ParseUint(v, 10, 64) // 20 digits can overflow: refused, never read as 0
		return err == nil
	}
	if c.Lo != "" && (name != SourceAudit || !pos(c.Lo)) {
		return false
	}
	if c.HW != nil && !pos(*c.HW) {
		return false
	}
	if c.A != "" && !pos(c.A) {
		return false
	}
	if c.H != "" && (name != SourceNative || len(c.H) > 2048 || !nativeCur.MatchString(c.H)) {
		return false
	}
	return true
}

// ---- capped message items ---------------------------------------------------------------------------------------

// CapText cuts s to max bytes at a character boundary and reports how many bytes were dropped.
func CapText(s string, max int) (string, int) {
	if len(s) <= max {
		return s, 0
	}
	cut := max
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut], len(s) - cut
}

// TimelineRedactWindow bounds the work of the redactor on one text: a text longer than this is cut to it BEFORE redaction
// (so a hostile 8 MiB part costs one 64 KiB scan, not a scan of the whole body). The kept 8 KiB lie wholly inside the
// redacted window; a match that starts there and runs past the window is replaced by what the window holds of it (the
// default patterns that can be unbounded, the private-key block and the bearer token, match their prefix).
const TimelineRedactWindow = 64 << 10

var defaultRedactorOnce = sync.OnceValue(DefaultRedactor)

// redactCap is redact-then-truncate (ADR-031 section 4): the text passes the redactor first, then it is cut to max bytes
// at a character boundary. It returns the text, the bytes dropped (the cut and, for a very long text, the part left out of
// the redaction window) and the number of replaced values. A nil redactor is the default list, never "no redaction".
func redactCap(red *Redactor, s string, max int) (string, int, int) {
	if red == nil {
		red = defaultRedactorOnce()
	}
	left := 0
	if len(s) > TimelineRedactWindow {
		w, _ := CapText(s, TimelineRedactWindow)
		left, s = len(s)-len(w), w
	}
	s, n := red.Redact(s)
	out, dropped := CapText(s, max)
	return out, dropped + left, n
}

// NewMessageItem builds an atomic message item: at most TimelineMaxParts parts and TimelineMaxDiffFiles files shown
// (the rest counted), each text at most TimelineTextBytes, and the texts of the whole item at most TimelineItemBytes, so
// one item always fits the page cap. Every text, tool name, title and file name passes red (nil: the default list) BEFORE
// its cap, so a pattern cannot be split by the cut; the number of replaced values is kept per part and per item. A bash
// part's title is marked collapsed. A tool OUTPUT is never part of an item.
func NewMessageItem(red *Redactor, role string, parts []PartLine, diffState string, diffs []DiffLine) MessageItem {
	role, _ = CapText(role, 32)
	diffState, _ = CapText(diffState, 32)
	m := MessageItem{Role: role, DiffState: diffState}
	budget := TimelineItemBytes
	for i, p := range parts {
		if i >= TimelineMaxParts {
			m.PartsMore = len(parts) - TimelineMaxParts
			break
		}
		room := TimelineTextBytes
		if budget < room {
			room = budget
		}
		var dropped, n int
		p.Text, dropped, n = redactCap(red, p.Text, room)
		p.Redactions = n
		if dropped > 0 {
			p.TextTruncated += dropped
		}
		budget -= len(p.Text)
		var k int
		p.Title, _, k = redactCap(red, p.Title, 512)
		p.Redactions += k
		p.Tool, _, k = redactCap(red, p.Tool, 128)
		p.Redactions += k
		p.Collapsed = p.Type == "tool" && strings.EqualFold(p.Tool, "bash")
		p.ID, _ = CapText(p.ID, 128)
		p.Type, _ = CapText(p.Type, 64)
		p.Status, _, k = redactCap(red, p.Status, 64)
		p.Redactions += k
		m.Redactions += p.Redactions
		m.Parts = append(m.Parts, p)
	}
	for i, d := range diffs {
		if i >= TimelineMaxDiffFiles {
			m.DiffsMore = len(diffs) - TimelineMaxDiffFiles
			break
		}
		f, _, k := redactCap(red, d.File, 1024)
		d.File = f
		m.Redactions += k
		m.Diffs = append(m.Diffs, d)
	}
	fitMarshaled(&m)
	return m
}

// fitMarshaled drops nested lines (counting them) until the item is at most TimelineItemMarshaledBytes after marshaling. It
// is linear (#804 P3-1): every part and every diff line is marshaled ONCE and the sizes are summed, instead of marshaling
// the whole item again after each dropped line. The envelope is measured with its worst-case markers (Truncated set and
// the largest counts), so the sum never under-estimates; a last whole-item marshal confirms the result. Parts go first,
// from the last, then diff files, from the last, exactly as before.
func fitMarshaled(m *MessageItem) {
	if n, ok := marshaledLen(m); ok && n <= TimelineItemMarshaledBytes {
		return
	}
	partSize := make([]int, len(m.Parts))
	diffSize := make([]int, len(m.Diffs))
	total := 0
	for i := range m.Parts {
		n, _ := marshaledLen(m.Parts[i])
		partSize[i] = n + 1 // the comma
		total += partSize[i]
	}
	for i := range m.Diffs {
		n, _ := marshaledLen(m.Diffs[i])
		diffSize[i] = n + 1
		total += diffSize[i]
	}
	env := *m
	env.Parts, env.Diffs = nil, nil
	env.Truncated = true
	env.PartsMore = m.PartsMore + len(m.Parts)
	env.DiffsMore = m.DiffsMore + len(m.Diffs)
	n, _ := marshaledLen(env)
	// the envelope's own "parts":[] / "diffs":[] keys are absent (omitempty) while a non-empty list adds them
	total += n + len(`,"parts":[],"diffs":[]`)
	np, nd := len(m.Parts), len(m.Diffs)
	for total > TimelineItemMarshaledBytes && (np > 0 || nd > 0) {
		if np > 0 {
			np--
			total -= partSize[np]
		} else {
			nd--
			total -= diffSize[nd]
		}
	}
	if np != len(m.Parts) || nd != len(m.Diffs) {
		m.PartsMore += len(m.Parts) - np
		m.DiffsMore += len(m.Diffs) - nd
		m.Parts, m.Diffs = m.Parts[:np], m.Diffs[:nd]
		m.Truncated = true
	}
	// the estimate is an upper bound; the confirming marshal keeps the cap a hard guarantee
	for {
		if n, ok := marshaledLen(m); ok && n <= TimelineItemMarshaledBytes {
			return
		}
		switch {
		case len(m.Parts) > 0:
			m.Parts = m.Parts[:len(m.Parts)-1]
			m.PartsMore++
		case len(m.Diffs) > 0:
			m.Diffs = m.Diffs[:len(m.Diffs)-1]
			m.DiffsMore++
		default:
			return
		}
		m.Truncated = true
	}
}

// countWriter counts the bytes written and keeps none.
type countWriter struct{ n int }

func (c *countWriter) Write(p []byte) (int, error) { c.n += len(p); return len(p), nil }

// marshaledLen is len(json.Marshal(v)) without keeping the bytes: the encoder reuses a pooled buffer, so measuring a
// large escape-heavy value does not allocate its size again. ok is false when v cannot be marshaled.
func marshaledLen(v any) (n int, ok bool) {
	var c countWriter
	if json.NewEncoder(&c).Encode(v) != nil {
		return 0, false
	}
	return c.n - 1, true // Encode appends one newline
}

func clampLimit(n int) int {
	switch {
	case n <= 0:
		return TimelineDefaultLimit
	case n > TimelineMaxLimit:
		return TimelineMaxLimit
	}
	return n
}

func itemID(src, pos string) string {
	if src == SourceAudit {
		return "audit:" + pos
	}
	return pos
}

func joinNonEmpty(sep string, parts ...string) string {
	var out []string
	for _, p := range parts {
		if p != "" {
			out = append(out, p)
		}
	}
	return strings.Join(out, sep)
}
