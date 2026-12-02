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
	// DiffState is "changes", "computed_empty" or "not_computed" (user messages only); Diffs are at most
	// TimelineMaxDiffFiles, DiffsMore counts the rest.
	DiffState string     `json:"diff_state,omitempty"`
	Diffs     []DiffLine `json:"diffs,omitempty"`
	DiffsMore int        `json:"diffs_more,omitempty"`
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
	Items       []TimelineItem    `json:"items"`
	Next        string            `json:"next,omitempty"`
	WorkingTree *DiffResult       `json:"working_tree,omitempty"`
	Unavailable map[string]string `json:"unavailable,omitempty"`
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
	// Native is nil for a harness whose history is not readable (Claude, until ADR-021 gains a read-only query);
	// NativePending is then shown as one explicit row.
	Native        NativeSource
	NativePending string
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
}

type cursorToken struct {
	G string               `json:"g"`
	S map[string]srcCursor `json:"s"`
}

var (
	decimalPos = regexp.MustCompile(`^[0-9]{1,20}$`)
	messageID  = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.:-]{0,127}$`)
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
	if err := dec.Decode(&presence); err != nil || dec.More() {
		return nil, ErrBadCursor
	}
	if len(presence.S) != 3 {
		return nil, ErrBadCursor
	}
	var full cursorToken
	d2 := json.NewDecoder(bytes.NewReader(raw))
	d2.DisallowUnknownFields()
	if err := d2.Decode(&full); err != nil {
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

func validSrcCursor(name string, c srcCursor) bool {
	pos := func(v string) bool {
		if name == SourceNative {
			return messageID.MatchString(v)
		}
		return decimalPos.MatchString(v)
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

// NewMessageItem builds an atomic message item: at most TimelineMaxParts parts and TimelineMaxDiffFiles files shown
// (the rest counted), each text at most TimelineTextBytes, and the texts of the whole item at most TimelineItemBytes, so
// one item always fits the page cap. Redaction is slice S4's: it runs BEFORE this truncation there.
func NewMessageItem(role string, parts []PartLine, diffState string, diffs []DiffLine) MessageItem {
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
		var dropped int
		p.Text, dropped = CapText(p.Text, room)
		if dropped > 0 {
			p.TextTruncated += dropped
		}
		budget -= len(p.Text)
		t, _ := CapText(p.Title, 512)
		p.Title = t
		m.Parts = append(m.Parts, p)
	}
	for i, d := range diffs {
		if i >= TimelineMaxDiffFiles {
			m.DiffsMore = len(diffs) - TimelineMaxDiffFiles
			break
		}
		f, _ := CapText(d.File, 1024)
		d.File = f
		m.Diffs = append(m.Diffs, d)
	}
	return m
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
