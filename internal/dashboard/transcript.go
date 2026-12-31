package dashboard

import (
	"context"
	"errors"
	"html/template"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

// ADR-041 T1 (D86 item 1): the console's transcript page, GET /session/<harness>/<id>/transcript. The model comes from the Bridge's own history store ONLY (Q1); this file
// turns it into an escaped page. A tool row carries a name and, for a file tool, a path: never a command and never an output (Q6, invariant 8). Thinking is never read (Q3).
// Everything a model string holds is cleaned, redacted (the page's rules plus an e-mail rule, Q2), capped and then escaped by the template. Filters and search (view, q) are T3,
// the run strip T2, the right rail T4, live follow T5: none is here.

// The states of a TranscriptModel.
const (
	TranscriptOK          = "ok"
	TranscriptEmpty       = "empty"        // the session is listed and its history holds no run
	TranscriptNotReadable = "not_readable" // the page cannot show it; Reason says why in one closed word
	// TranscriptTerminalTail is a terminal-run session (ADR-041 T7, D86 Q1b): the page shows the D70 ReadTail tail, labelled as such, and nothing wider.
	TranscriptTerminalTail = "terminal_tail"
)

// The closed reasons of TranscriptNotReadable.
const (
	ReasonTerminalRun = "terminal_run" // a session run in a terminal, whose D70 tail could not be read (T7 shows the tail when it can)
	ReasonUnreadable  = "unreadable"   // the history store could not be read
	// ReasonPartialHistory is a session whose store holds records but no run start (the read bound left the start out, or the store begins mid-run): Cirak ran it, so it is not a
	// terminal run, and its tail is not read (review #1383 P2-1).
	ReasonPartialHistory = "partial_history"
)

// The kinds of a TranscriptItem.
const (
	ItemProse         = "prose"          // an assistant text block of the main thread (or of a record that states no thread)
	ItemTool          = "tool"           // one tool call of the main thread: Tool, and Path for a file tool
	ItemSubagent      = "subagent"       // the collapsed tool calls and text of one subagent thread: Count of them
	ItemUnknownThread = "unknown_thread" // tool calls of records written before the thread id was kept: Count of them, never drawn as the main thread's
)

// TranscriptItem is one entry of a run, in order. Text and Path are raw (the page cleans, redacts and caps them). A tool call's input is NOT a field: the page cannot show what
// the model does not carry.
type TranscriptItem struct {
	Kind  string
	At    time.Time
	Text  string // ItemProse
	Tool  string // ItemTool
	Path  string // ItemTool of a file tool only
	Count int    // ItemSubagent, ItemUnknownThread
	// Seq is the history record's sequence number of a main-thread ItemTool (ADR-041 T3): with the run's ExecutionID it names the call on the per-item
	// route. 0: no link.
	Seq int64
	// Outcome is the closed outcome of a main-thread ItemTool (TOOL-OUTCOME, ADR-041 2.3): OutcomeNoError (is_error false), OutcomeError (is_error true), OutcomeDenied (the run's
	// permission_denials lists this call); "" is not recorded. DurMS is the time from the call to its result, valid only when HasDur.
	Outcome string
	DurMS   int64
	HasDur  bool
}

// The closed outcomes of a tool call.
const (
	OutcomeNoError = "no_error" // the stream said is_error false (D105): "no error reported", never "ok"
	OutcomeError   = "error"
	OutcomeDenied  = "denied"
)

// TranscriptRun is one Cirak run (a turn of the history store): the create bootstrap or one send_prompt.
type TranscriptRun struct {
	ExecutionID string
	State       string // the turn_end state word; "" while the turn has no turn_end
	Started     time.Time
	Ended       time.Time // zero while the turn has no turn_end
	CostUSD     float64   // the run's OWN spend (RUN-COST, D229); 0: not known (not reported, or no total before it to subtract)
	Denials     int       // permission_denials, the COUNT (the entry shape is UNVERIFIED in T0)
	Prompt      string
	// Bootstrap is set by the Source on the create bootstrap: the first run of the whole history, whose prompt is the fixed bootstrap prompt (never set on a partial read).
	Bootstrap bool
	Principal string              // who sent it (the Bridge's principal word), never a key
	Evidence  *StartEvidenceModel // the start evidence of the run, nil when none was recorded
	KeyHash   string              // the idempotency-key hash PREFIX, never the key
	Items     []TranscriptItem
}

// StartEvidenceModel is the closed start evidence of one run (ADR-041 T4): words from a closed set and counts, never a name or any text the CLI reported. A run with none
// recorded has a nil pointer.
type StartEvidenceModel struct {
	Mode    string // a permission-mode word of the closed set, else "other"
	ModeOK  bool
	Login   string // "none" or "other"
	LoginOK bool
	// the checks that had no line of their own: the init's directory, session id and CLI version (review #1389)
	CwdOK, SessionOK, VersionOK bool
	Tools                       int
	ToolsOK                     bool

	ListsKnown, ExtensionsChecked                             bool
	Plugins, PluginsUnapproved, MCP, MCPUnapproved, MCPDenied int
	OK                                                        bool
}

// ToolCount is how many times the main thread called one tool (ADR-041 T4: the rail's tool counts).
type ToolCount struct {
	Name  string
	Count int
}

// FileChange is the summary of the edit tool calls of the session on one path (ADR-041 T4): counts only, never a line of text. Writes are whole-file writes (their lines are
// Added, what they replaced is not known); Unreadable edits could not be counted (an input cut at the store's bound, or of another shape).
type FileChange struct {
	Path                                      string
	Edits, Writes, Added, Removed, Unreadable int
	UnreadableWrites                          int // of Unreadable, the Write calls (the others are Edit calls)
}

// MaxChangedFiles bounds the changed paths of a model; the rest is ChangesMore.
const MaxChangedFiles = 200

// TranscriptModel is the whole read of one session. Runs are in order, oldest first.
type TranscriptModel struct {
	State  string
	Reason string
	// Partial is set when the store read stopped at its byte bound and older history was left out: Runs are the newest ones read.
	Partial bool
	Runs    []TranscriptRun
	// Tail is the D70 ReadTail tail of a terminal-run session (State TranscriptTerminalTail), oldest first. TailTruncated: the file or the record cap left older entries out.
	Tail          []TailEntry
	TailTruncated bool
	// The rail (ADR-041 T4): tool calls of the main thread by tool (most called first), the tool calls of subagent threads and of records that state no thread (counted
	// apart, never as the main thread's), and the changes of the session by path (sorted), at most MaxChangedFiles with ChangesMore left out.
	ToolCounts                        []ToolCount
	SubagentCalls, UnknownThreadCalls int
	Changes                           []FileChange
	ChangesMore                       int
	// WorkerProfile, Sandbox and CLIVersion are the facts of the header chips (task #1617 item 7), each "" when the Bridge does not hold the value: a chip is shown only for a known one.
	WorkerProfile, Sandbox, CLIVersion string
	// UnattributedEdits are Edit and Write calls of the main thread whose input could not be read at all (cut at the store's bound), so they have no path to count under.
	UnattributedEdits int
	// SessionCostUSD is the session's spend so far (the last total the CLI reported); 0: none reported. The runs' own costs do not add up to it when a run's is not known.
	SessionCostUSD float64
}

// TailEntry is one record of the D70 tail as ReadTail gives it. The page re-cleans, re-redacts and re-caps Text, shows a tool_use by Tool only and a tool_result without text;
// a Role or Kind outside the closed sets is dropped.
type TailEntry struct {
	Role, Kind, Tool, Text string
	At                     time.Time
}

// TranscriptModelSource is an optional capability of a Source, read-only and separate from Source (like ClaudeTranscriptSource), so the proof that the dashboard cannot
// mutate is unchanged. ErrNotFound for a session the dashboard does not list (the page then answers like any unknown session).
type TranscriptModelSource interface {
	TranscriptModel(ctx context.Context, harness, id string) (TranscriptModel, error)
}

// transcriptSegment is the path word of the page under a session.
const transcriptSegment = "transcript"

// fileTools are the tools whose row may show a path (ADR-041 section 2.3).
var fileTools = map[string]bool{"Read": true, "Edit": true, "Write": true}

const (
	trKeepRuns     = 3     // the last runs shown in full; older ones are one line
	trMaxItems     = 200   // tool rows (every item counts) shown per run
	trMaxRunBytes  = 65536 // text shown per run: prompt, prose and tool-row summaries
	trMaxProse     = 8192  // runes of one prose block or prompt
	trMaxPath      = 512
	trMaxRuns      = 500 // runs read into one page
	trMaxToolName  = 64
	trMaxWordRunes = 64
)

// emailRule is the e-mail rule of D86 Q2: an address is masked on this page (best effort, like every rule).
var emailRule = regexp.MustCompile(`[A-Za-z0-9._%+\-]+@[A-Za-z0-9.\-]+\.[A-Za-z]{2,}`)

// cleanTranscriptText makes untrusted text safe to show: invalid UTF-8, NUL and other control characters (but not newline and tab) and the bidirectional and zero-width
// format characters become U+FFFD. HTML escaping is the template's job and is done after this.
func cleanTranscriptText(s string) string {
	s = strings.ToValidUTF8(s, "�")
	return strings.Map(func(r rune) rune {
		switch {
		case r == '\n' || r == '\t':
			return r
		case r == '\r':
			return '\n'
		case r < 0x20 || r == 0x7f || (r >= 0x80 && r < 0xa0):
			return utf8.RuneError
		case r >= 0x202a && r <= 0x202e, r >= 0x2066 && r <= 0x2069, r >= 0x2060 && r <= 0x2064, r == 0x180e, r >= 0xfe00 && r <= 0xfe0f, r >= 0xe0000 && r <= 0xe007f, r == 0x200b, r == 0x200c, r == 0x200d, r == 0x200e, r == 0x200f, r == 0x061c, r == 0xfeff, r == 0x2028, r == 0x2029,
			r == 0x00ad, r == 0x115f, r == 0x1160, r == 0x3164, r == 0xffa0, r == 0x2800, r >= 0xe0100 && r <= 0xe01ef: // soft hyphen, Hangul fillers, braille blank, variation selector supplement (review #1351 N3)
			return utf8.RuneError
		}
		return r
	}, s)
}

// transcriptText is the one path a model string takes to the page: clean, redact (the dashboard's rules, then the e-mail rule), cap. The page's template escapes it last.
func (d *dash) transcriptText(s string, maxRunes int) (text string, redacted bool) {
	s = cleanTranscriptText(s)
	s, n := d.red.Redact(s)
	m := 0
	s = emailRule.ReplaceAllStringFunc(s, func(string) string { m++; return redactedText })
	return truncRunes(s, maxRunes), n+m > 0
}

// ---- the view ---------------------------------------------------------------------------------------------------

type trItem struct {
	Prose, Tool, Path, Label bool
	Text, Name, PathText     string
	HTML                     rendered // Prose: the closed Markdown subset of Text (markdown.go), built from the shown text
	Note                     string
	At, AtISO                string
	// InputHref and OutputHref are the per-item route of a tool row (ADR-041 T3): "" without a sequence number or with an execution id that is not an item.
	InputHref, OutputHref string
	// Outcome is the word and OutcomeClass the state colour of a tool row; "outcome not recorded" with no colour class when none was recorded.
	Outcome, OutcomeClass string
}

// outcomeShown is the word and the chip class of a tool row's outcome, and the time to its result when one was recorded.
func outcomeShown(it TranscriptItem) (word, class string) {
	switch it.Outcome {
	case OutcomeNoError:
		word, class = "no error reported", "chip chip--ok"
	case OutcomeError:
		word, class = "error", "chip chip--error"
	case OutcomeDenied:
		word, class = "denied", "chip chip--warn"
	default:
		return "outcome not recorded", ""
	}
	if it.HasDur && it.DurMS >= 0 && it.DurMS < 86400000 {
		word += ", " + fmtDurMS(it.DurMS)
	}
	return word, class
}

func fmtDurMS(ms int64) string {
	if ms < 1000 {
		return strconv.FormatInt(ms, 10) + " ms"
	}
	return strconv.FormatFloat(float64(ms)/1000, 'f', 1, 64) + " s"
}

type trRun struct {
	N                 int
	Anchor            string
	Collapsed         bool
	OnlyHref          string // the ?run=<n> link of a collapsed run
	State, StateText  string
	StateClass        string // the chip class of the state word (the existing state colour pairs)
	DenialClass       string
	Started, StartedI string
	Duration, Cost    string
	Denials           string
	Source            string // "Claude Chat via CIRAK_MCP": the principal and the key-hash prefix
	Prompt            string
	PromptHTML        rendered
	Live              bool // ADR-041 T5: the last run of a following page; its list is the one the script appends to
	Items             []trItem
	More              string
}

type trView struct {
	Harness, ID                string
	BackHref                   string
	TimelineHref               string
	AllHref                    string // set on a single-run view: the link back to every run
	State                      string
	Empty, NotReadable, Single bool
	ReasonText                 string
	Runs                       []trRun
	OlderGroup                 *trOlder // the collapsed runs as one line that opens to their links (task #1617 item 5)
	Note                       string
	NoteShort                  string // the one short line above the transcript; Note and the search note open from its "?" hint
	Partial                    string
	Trimmed                    string // runs before the first listed one, over the page bound (review #1351 N1)
	TerminalTail               bool
	TailNote, TailEmpty        string
	Tail                       []trTailRow
	Rail                       *trRail // ADR-041 T4
	// Task #1455 (the approved design): the session header (nil when the Source gave none), the run strip with its totals and table (T2, "" without a run) and the number of
	// problem runs the Problems filter shows.
	Head         *trHead
	Strip        template.HTML
	ProblemCount int
	// ADR-041 T3: the filter links, the search form's values and the lines of a filtered page.
	Filters             []trFilterLink
	Base                string // the form's action: the page without a query
	View, Q, RunValue   string // the form keeps the view and the run; Q is the applied search ("" when none or refused)
	Problems            bool
	ProblemsNote        string
	NoMatch, NoProblems string
	// ADR-041 T5: follow live, on the unfiltered every-run page only: the tail route and the cursor after the last rendered row of the last run.
	Follow          bool
	TailHref, After string
}

// trFilterLink is one filter of the page: a link that keeps the search and the run.
type trFilterLink struct {
	Label, Href string
	Current     bool
}

// transcriptHref is the page's own path, built from escaped segments.
func transcriptHref(harness, id string) string {
	h := sessionHref(harness, id)
	if h == "" {
		return ""
	}
	return h + "/transcript"
}

// trHead is the header of the session page (the approved design, ADR-041 section 2.1): the breadcrumb, the title, the chips and the buttons. The facts the record does not carry
// (worker profile, sandbox and egress, CLI version) are slots that say "not recorded": a DATA-GAP, never a guess.
type trHead struct {
	Title, ShortID, HarnessName  string
	Repo                         string // the breadcrumb's last part: the repository (the session root's last element), else the harness name
	StateClass, StateLabel, Open string
	TimelineHref, DetailsHref    string
	// Known are the chips of the facts the Bridge holds (task #1617 item 7); Unknown are the names of the facts it does not, listed in one "Start evidence" line.
	Known, Unknown []string
}

// The facts of the header chips, in the order they are shown.
const (
	factWorkerProfile = "Worker profile"
	factSandbox       = "Sandbox"
	factCLIVersion    = "CLI version"
)

// applyFacts fills the header's chips from the model: a fact shows as a chip only when the Source gave a value, and the others are listed once. The value takes the page's one text path.
func (d *dash) applyFacts(h *trHead, m TranscriptModel) {
	h.Known, h.Unknown = nil, nil
	for _, f := range []struct{ name, val string }{{factWorkerProfile, m.WorkerProfile}, {factSandbox, m.Sandbox}, {factCLIVersion, m.CLIVersion}} {
		if v, _ := d.transcriptText(strings.TrimSpace(f.val), trMaxWordRunes); v != "" {
			h.Known = append(h.Known, f.name+": "+v)
		} else {
			h.Unknown = append(h.Unknown, f.name)
		}
	}
}

// bootstrapPromptText is the fixed create-bootstrap prompt (internal/adapters/claudecode.CirakBootstrapPrompt; a test in internal/mcp pins the two together). It is never a title.
const bootstrapPromptText = "This Claude Code session was created by Cirak. Reply with the single word ready."

// titleRunes is the length of the title the pages show; sessionTitle keeps 4*titleRunes and redactRow cuts to titleRunes after redaction.
const titleRunes = 80

// sessionTitle is the one title rule of the session pages (task #1617 item 2): the harness's own title when it is not the bootstrap text, else the first line of the first real prompt
// (capped), else the repository name and the short id. A title that is the bootstrap prompt, or starts with it, is never used.
func sessionTitle(raw, root, id string) string {
	t := strings.TrimSpace(cleanTranscriptText(raw))
	if i := strings.IndexAny(t, "\n"); i >= 0 {
		t = strings.TrimSpace(t[:i])
	}
	if t == "" || strings.HasPrefix(t, bootstrapPromptText) || t == truncRunes(bootstrapPromptText, maxTitleRunes) {
		return repoName(root) + " " + shortSessionID(id)
	}
	// The cut to titleRunes comes AFTER redaction (redactRow): a token that straddles the 80th rune must be matched whole, so the title keeps four times the shown
	// length here (the same order as displayText: cut at 4n, redact, cut at n).
	return truncRunes(t, 4*titleRunes)
}

// repoName is the last element of a session root, else "session".
func repoName(root string) string {
	root = strings.TrimRight(root, "/")
	if i := strings.LastIndexByte(root, '/'); i >= 0 {
		root = root[i+1:]
	}
	root = strings.TrimSpace(cleanTranscriptText(root))
	if root == "" {
		return "session"
	}
	return truncRunes(root, 40)
}

// detailsSegment is the path word of the session's own details page (the page the session URL showed before the transcript became its main view).
const detailsSegment = "details"

func detailsHref(harness, id string) string {
	h := sessionHref(harness, id)
	if h == "" {
		return ""
	}
	return h + "/" + detailsSegment
}

// shortSessionID is the short id chip: the first group of a Claude session UUID, else the id cut to 12 runes.
func shortSessionID(id string) string {
	if strictClaudeID.MatchString(id) {
		return id[:8]
	}
	return truncRunes(id, 12)
}

// sessionHead builds the header from the session the Source lists (its title and state are redacted like every row). ok is false when the Source cannot say.
func (d *dash) sessionHead(ctx context.Context, harness, id string) (*trHead, error) {
	det, err := d.src.SessionDetail(ctx, harness, id)
	if err != nil {
		return nil, err
	}
	if det.Harness != harness || det.ID != id {
		return nil, ErrNotFound // never the header of another session
	}
	row := toRow(det.Session)
	redactRow(d.red, &row)
	title := cleanTranscriptText(row.Title) // the title comes from the first prompt: the page's one text path (review #1471 P2-2)
	if title == "" {
		title = sessionTitle("", row.Root, id)
	}
	repo := repoName(row.Root)
	if strings.TrimSpace(row.Root) == "" {
		repo = row.HarnessName
	}
	return &trHead{Title: title, Repo: repo, ShortID: shortSessionID(id), HarnessName: row.HarnessName, StateClass: row.StateClass, StateLabel: row.StateLabel, Open: row.State,
		TimelineHref: timelineHref(harness, id), DetailsHref: detailsHref(harness, id),
		Unknown: []string{factWorkerProfile, factSandbox, factCLIVersion}}, nil
}

// transcriptPage serves the transcript. strict is the session URL: a session the Source does not list is 404 there, as before; the /transcript route keeps its header best effort.
func (d *dash) transcriptPage(w http.ResponseWriter, r *http.Request, harness, id string, strict bool) {
	src, ok := d.src.(TranscriptModelSource)
	if !ok || harness != harnessClaudeCode {
		http.Error(w, notFoundText, http.StatusNotFound)
		return
	}
	only := 0
	if v := r.URL.Query().Get("run"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 || len(v) > 3 {
			http.Error(w, notFoundText, http.StatusNotFound)
			return
		}
		only = n
	}
	ctx, cancel := context.WithTimeout(r.Context(), requestBound)
	defer cancel()
	// the listing first (review #1471 P3-3): the model of a session the Source does not list is never read
	head, herr := d.sessionHead(ctx, harness, id)
	switch {
	case errors.Is(herr, ErrNotFound):
		http.Error(w, notFoundText, http.StatusNotFound)
		return
	case herr != nil && strict:
		w.Header().Set("Retry-After", "5")
		http.Error(w, unavailableText, http.StatusServiceUnavailable)
		return
	}
	m, err := src.TranscriptModel(ctx, harness, id)
	switch {
	case errors.Is(err, ErrNotFound):
		http.Error(w, notFoundText, http.StatusNotFound)
		return
	case err != nil:
		w.Header().Set("Retry-After", "5")
		http.Error(w, unavailableText, http.StatusServiceUnavailable)
		return
	}
	if only > len(m.Runs) || (only > 0 && only <= len(m.Runs)-trMaxRuns) { // beyond the last run, or a run the page trimmed away
		http.Error(w, notFoundText, http.StatusNotFound)
		return
	}
	v := d.transcriptView(m, harness, id, only, transcriptFilterOf(r.URL.Query()))
	if herr == nil {
		d.applyFacts(head, m)
		v.Head = head
	}
	p := page{Title: "Transcript " + truncRunes(id, 128) + " - Cirak", Active: "sessions", Transcript: v}
	d.render(ctx, w, http.StatusOK, p)
}

// trNoteShort is the one line above the transcript (task #1617 item 6); the longer notes open from its "?" hint.
const trNoteShort = "Tool names and file paths only; no commands or output. Masking is best effort."

func (d *dash) transcriptView(m TranscriptModel, harness, id string, only int, f trFilter) *trView {
	v := &trView{Harness: harness, ID: truncRunes(id, 128), BackHref: sessionHref(harness, id), TimelineHref: timelineHref(harness, id), State: m.State}
	switch m.State {
	case TranscriptNotReadable:
		v.NotReadable = true
		switch m.Reason {
		case ReasonTerminalRun:
			v.ReasonText = "This session was run in a terminal, not by Cirak, so Cirak holds no record of its conversation. The full transcript view is for sessions Cirak runs."
		case ReasonPartialHistory:
			v.ReasonText = "Cirak holds records of this session, but none of them starts a run (the stored history is larger than the read bound, or it begins in the middle of a run), so no run can be drawn."
		default:
			v.ReasonText = "The history of this session could not be read."
		}
		return v
	case TranscriptEmpty:
		v.Empty = true
		return v
	case TranscriptTerminalTail:
		return d.terminalTailView(v, m)
	case TranscriptOK:
	default: // a state outside the closed set is shown as not readable, never guessed
		v.NotReadable = true
		v.ReasonText = "The history of this session could not be read."
		return v
	}
	runs := m.Runs
	if len(runs) == 0 {
		v.Empty = true
		return v
	}
	if len(runs) > trMaxRuns {
		runs = runs[len(runs)-trMaxRuns:]
	}
	offset := len(m.Runs) - len(runs) // run numbers stay the source's
	base := transcriptHref(harness, id)
	if only > 0 {
		v.Single = true
		v.AllHref = base
	}
	for _, r := range runs {
		if problemRun(r) {
			v.ProblemCount++
		}
	}
	d.filterControls(v, base, only, f)
	v.Strip = runStripOf(runs, offset, m.SessionCostUSD)
	var g olderBuilder
	for i, r := range runs {
		n := offset + i + 1
		if only > 0 && only != n {
			continue
		}
		full := only == n || (only == 0 && i >= len(runs)-trKeepRuns)
		switch {
		case f.View == trViewProblems:
			// every problem run of the history read, older ones included, as one line with its link
			if !problemRun(r) {
				continue
			}
			full = false
		case f.Q != "":
			full = true // the search looks into every run; a run with no match is left out below
		}
		tr := d.transcriptRun(r, n, full, base, f)
		if f.Q != "" && f.View != trViewProblems && tr.Prompt == "" && len(tr.Items) == 0 {
			continue
		}
		if tr.Collapsed {
			g.add(tr, r)
			continue
		}
		v.Runs = append(v.Runs, tr)
	}
	v.OlderGroup = g.group()
	switch {
	case f.View == trViewProblems && len(v.Runs) == 0:
		v.NoProblems = "No run ended on a denial or failed."
	case f.Q != "" && f.View != trViewProblems && len(v.Runs) == 0:
		v.NoMatch = "No entry matches this search in the text shown on this page."
	}
	// ADR-041 T4: the rail, with the start evidence of the run shown (the one asked for, else the latest)
	evN, ev := offset+len(runs), runs[len(runs)-1].Evidence
	if only > 0 {
		evN, ev = only, nil
		if i := only - offset - 1; i >= 0 && i < len(runs) {
			ev = runs[i].Evidence
		}
	}
	v.Rail = d.transcriptRail(m, evN, ev)
	if offset > 0 {
		verb := " are"
		if offset == 1 {
			verb = " is"
		}
		v.Trimmed = plural(offset, "earlier run", "earlier runs") + verb + " not listed (the page shows at most " + strconv.Itoa(trMaxRuns) + ")"
	}
	if only == 0 && f.View == trViewAll && f.Q == "" && len(v.Runs) > 0 {
		lr := &v.Runs[len(v.Runs)-1]
		if c := tailCursor(runs[len(runs)-1].ExecutionID, len(lr.Items)); c != "" && !lr.Collapsed {
			v.Follow, v.TailHref, v.After, lr.Live = true, tailHref(harness, id), c, true
		}
	}
	if m.Partial {
		v.Partial = "Older history was not read (the stored history is larger than the read bound). Run numbers are relative to the history that was read, so a run keeps its number only while no older history is added or dropped."
	}
	v.Note = "Tool calls show the tool name and, for Read, Edit and Write, the path. Commands and tool output are not in this page. A tool call shows its outcome only when the stream stated it: \"error\" is the stream's is_error true, \"no error reported\" is is_error false (not a statement that the call did what was asked), \"denied\" is a permission denial of that call. Token counts are not recorded. Masking is best effort."
	v.NoteShort = trNoteShort
	return v
}

// trOlder is the one line of the older runs: "Runs 1-3 · 11 s · $0.08", opening to one line per run with its link.
type trOlder struct {
	Summary string
	Runs    []trRun
}

// olderBuilder collects the collapsed runs: their numbers, the sum of the known durations and the sum of the reported costs.
type olderBuilder struct {
	runs []trRun
	dur  time.Duration
	cost float64
}

func (b *olderBuilder) add(tr trRun, r TranscriptRun) {
	b.runs = append(b.runs, tr)
	if !r.Started.IsZero() && !r.Ended.IsZero() && !r.Ended.Before(r.Started) {
		b.dur += r.Ended.Sub(r.Started)
	}
	if r.CostUSD > 0 {
		b.cost += r.CostUSD
	}
}

func (b *olderBuilder) group() *trOlder {
	if len(b.runs) == 0 {
		return nil
	}
	first, last := b.runs[0].N, b.runs[len(b.runs)-1].N
	var s string
	switch {
	case len(b.runs) == 1:
		s = "Run " + strconv.Itoa(first)
	case last-first+1 == len(b.runs):
		s = "Runs " + strconv.Itoa(first) + "-" + strconv.Itoa(last)
	default:
		s = strconv.Itoa(len(b.runs)) + " runs"
	}
	if b.dur > 0 {
		s += " · " + durationText(b.dur)
	}
	if b.cost > 0 {
		s += " · $" + strconv.FormatFloat(b.cost, 'f', 2, 64)
	}
	return &trOlder{Summary: s, Runs: b.runs}
}

func (d *dash) transcriptRun(r TranscriptRun, n int, full bool, base string, f trFilter) trRun {
	state := ""
	if r.State != "" {
		state = normExecutionState(r.State)
	}
	out := trRun{N: n, Anchor: "run-" + strconv.Itoa(n), Collapsed: !full, State: state, StateText: state}
	tone := stateChip(state).Tone
	if state == "" {
		out.StateText, tone = "open", "info"
	}
	out.StateClass = chipClass(tone)
	out.Started, out.StartedI = fmtTime(r.Started), isoTime(r.Started)
	out.Duration = "-"
	if !r.Started.IsZero() && !r.Ended.IsZero() && !r.Ended.Before(r.Started) {
		out.Duration = durationText(r.Ended.Sub(r.Started))
	}
	out.Cost = "-"
	if r.CostUSD > 0 {
		out.Cost = "$" + strconv.FormatFloat(r.CostUSD, 'f', 4, 64)
	}
	if r.Denials > 0 {
		out.Denials = "denied ×" + strconv.Itoa(r.Denials)
		out.DenialClass = chipClass("error")
	}
	if base != "" {
		out.OnlyHref = base + "?" + url.Values{"run": {strconv.Itoa(n)}}.Encode()
	}
	if !full {
		return out
	}
	budget := trMaxRunBytes
	take := func(t string) string {
		if budget <= 0 {
			return ""
		}
		if len(t) > budget {
			t = strings.ToValidUTF8(t[:budget], "") + "…"
		}
		budget -= len(t)
		return t
	}
	text := func(s string, max int) string { t, _ := d.transcriptText(s, max); return t }
	src := "source not recorded"
	if pw, _ := d.transcriptText(r.Principal, trMaxWordRunes); pw != "" {
		src = "sent by " + pw
		if kh, _ := d.transcriptText(r.KeyHash, 16); kh != "" {
			src += ", key hash " + kh
		}
	}
	out.Source = src
	if f.View != trViewTools {
		if p := text(r.Prompt, trMaxProse); f.Q == "" || trMatch(f.Q, p) {
			out.Prompt = take(p)
			out.PromptHTML = renderMarkdown(out.Prompt)
		}
	}
	// the rows this view and this search keep, each with its shown (redacted, capped) text; the page caps apply to them
	var rows []trItem
	for _, it := range r.Items {
		row := trItem{At: fmtTime(it.At), AtISO: isoTime(it.At)}
		switch it.Kind {
		case ItemProse:
			if f.View == trViewTools {
				continue
			}
			row.Prose = true
			row.Text = text(it.Text, trMaxProse)
			if f.Q != "" && !trMatch(f.Q, row.Text) {
				continue
			}
		case ItemTool:
			if f.View == trViewConversation {
				continue
			}
			row.Tool = true
			row.Name = text(it.Tool, trMaxToolName)
			if fileTools[it.Tool] && it.Path != "" {
				row.PathText = text(it.Path, trMaxPath)
			}
			if f.Q != "" && !trMatch(f.Q, row.Name) && !trMatch(f.Q, row.PathText) {
				continue
			}
			row.InputHref, row.OutputHref = itemHrefs(base, r.ExecutionID, it.Seq)
			row.Outcome, row.OutcomeClass = outcomeShown(it)
		case ItemSubagent, ItemUnknownThread:
			if f.View == trViewConversation || f.Q != "" { // a fixed note, not transcript text: never a search hit
				continue
			}
			row.Label = true
			if it.Kind == ItemSubagent {
				row.Note = "subagent thread collapsed: " + plural(clampItemCount(it.Count), "entry", "entries") + " not shown"
			} else {
				row.Note = "unknown thread: " + plural(clampItemCount(it.Count), "tool call", "tool calls") + " recorded before the thread was kept, not shown"
			}
		default:
			continue
		}
		rows = append(rows, row)
	}
	for i, row := range rows {
		if i >= trMaxItems || budget <= 0 {
			out.More = plural(len(rows)-i, "more entry", "more entries") + " not shown"
			break
		}
		row.Text, row.Name, row.PathText = take(row.Text), take(row.Name), take(row.PathText)
		if row.Prose {
			row.HTML = renderMarkdown(row.Text)
		}
		out.Items = append(out.Items, row)
	}
	return out
}

func clampItemCount(n int) int {
	switch {
	case n < 0:
		return 0
	case n > 1000000:
		return 1000000
	}
	return n
}

// ---- ADR-041 T3: filters and search --------------------------------------------------------------------------------

// The closed words of the view filter (ADR-041 section 2.4; the gate's transcriptViews).
const (
	trViewAll          = "all"
	trViewConversation = "conversation"
	trViewTools        = "tools"
	trViewProblems     = "problems"
)

var trViews = []struct{ word, label string }{{trViewAll, "All"}, {trViewConversation, "Conversation"}, {trViewTools, "Tools"}, {trViewProblems, "Problems"}}

// trFilter is what the page was asked to show: a view word and a search. Both are re-checked here: the gate drops anything else, and a direct request
// that carries a value outside the rules is answered as if it carried none (unfiltered), never with an error that echoes it.
type trFilter struct{ View, Q string }

// trQueryMax and trQueryClass are the gate's bound and class of q (ADR-041 G0: at most 64 bytes of [A-Za-z0-9 ._:/-]).
const trQueryMax = 64

var trQueryClass = regexp.MustCompile(`^[A-Za-z0-9 ._:/-]{1,64}$`)

func transcriptFilterOf(q url.Values) trFilter {
	f := trFilter{View: trViewAll}
	switch v := q.Get("view"); v {
	case trViewConversation, trViewTools, trViewProblems:
		f.View = v
	}
	if v := q.Get("q"); len(v) <= trQueryMax && trQueryClass.MatchString(v) && strings.TrimSpace(v) != "" {
		f.Q = v
	}
	return f
}

// trMatch reports whether the shown text holds q, case-insensitively, in a part of the text that is NOT a redaction marker: the text is split at every
// marker first, so neither the marker's own word nor a span that was masked can ever be a hit (invariant 10). No count is ever computed.
func trMatch(q, shown string) bool {
	if shown == "" {
		return false
	}
	lq := strings.ToLower(q)
	// lower-cased, the dashboard's marker and the adapter's stored one ("[redacted]" and "[REDACTED]", review #1357 P2-1) are the same
	// separator; q cannot hold a bracket (the gate's class), so a hit always lies wholly inside visible text
	for _, seg := range strings.Split(strings.ToLower(shown), trMarkerLower) {
		if strings.Contains(seg, lq) {
			return true
		}
	}
	return false
}

// trMarkerLower is every redaction marker a shown text can hold, lower-cased: the dashboard's redactedText and the claudecode adapter's "[REDACTED]"
// (written into the history store at write time) lower-case to the same string.
var trMarkerLower = strings.ToLower(redactedText)

// problemRun is a run the Problems view lists: it ended on a denial, or its state is failed, interrupted or unknown. A tool call that recorded an error or a denial
// makes its run a problem too; a call with no recorded outcome does not.
func problemRun(r TranscriptRun) bool {
	if r.Denials > 0 {
		return true
	}
	for _, it := range r.Items {
		if it.Kind == ItemTool && (it.Outcome == OutcomeDenied || it.Outcome == OutcomeError) {
			return true // a failed or denied tool call inside a run that completed (TOOL-OUTCOME)
		}
	}
	if r.State == "" {
		return false
	}
	switch normExecutionState(r.State) {
	case "failed", "interrupted", "unknown":
		return true
	}
	return false
}

// itemHrefs are the per-item links of a tool row: only for a sequence number and an execution id that make a valid item (the gate's shape).
func itemHrefs(base, execution string, seq int64) (in, out string) {
	if base == "" || seq < 1 {
		return "", ""
	}
	item := execution + ":" + strconv.FormatInt(seq, 10)
	if _, _, ok := parseTranscriptItem(item); !ok {
		return "", ""
	}
	return base + "/output/" + item + "/" + TranscriptPartInput, base + "/output/" + item + "/" + TranscriptPartOutput
}

// filterControls sets the filter links and the search form's values; every link keeps the applied search and the run.
func (d *dash) filterControls(v *trView, base string, only int, f trFilter) {
	v.Base, v.View, v.Q, v.Problems = base, f.View, f.Q, f.View == trViewProblems
	if only > 0 {
		v.RunValue = strconv.Itoa(only)
	}
	for _, w := range trViews {
		q := url.Values{}
		if w.word != trViewAll {
			q.Set("view", w.word)
		}
		if f.Q != "" {
			q.Set("q", f.Q)
		}
		if only > 0 {
			q.Set("run", strconv.Itoa(only))
		}
		href := base
		if e := q.Encode(); e != "" {
			href += "?" + e
		}
		label := w.label
		if w.word == trViewProblems && v.ProblemCount > 0 {
			label += " " + strconv.Itoa(v.ProblemCount) // the design's count on the Problems segment
		}
		v.Filters = append(v.Filters, trFilterLink{Label: label, Href: href, Current: w.word == f.View})
	}
	if v.Problems {
		v.ProblemsNote = "Problems lists the runs that ended on a denial or failed, were interrupted or are unknown; a run with a tool call that recorded an error or a denial is listed too. A tool call whose outcome was not recorded is not."
	}
}

// trTailRow is one drawn entry of the terminal tail.
type trTailRow struct {
	Who, Time, TimeI string
	HTML             rendered // prose only: the shown text as the closed Markdown subset (the page prints this, never the raw text)
	Tool             string   // a tool use: the name
	Result           bool     // a tool result: a marker, never its text
}

// MaxTailEntries is the entry cap of the page: the same as the D70 reader's (claudecode.MaxTailRecords; a test in internal/mcp pins the two together).
const MaxTailEntries = 400

// terminalTailView draws the D70 tail (ADR-041 T7). Nothing here reads a file or links out of the tail: every text takes the page's one path (clean, redact, cap), a tool use is
// its name only, a tool result is a marker, and the newest entries win when the entry or byte bound is reached.
func (d *dash) terminalTailView(v *trView, m TranscriptModel) *trView {
	v.TerminalTail = true
	v.Note = "Terminal tail: this session was run in a terminal, not by Cirak, so this is the recent conversation text only, not the full transcript. Commands, tool output and questions' tool input are not shown. Masking is best effort."
	if m.TailTruncated {
		v.TailNote = "The transcript holds older entries than this tail shows (the tail window is bounded)."
	}
	entries := m.Tail
	if len(entries) > MaxTailEntries {
		entries = entries[len(entries)-MaxTailEntries:]
		v.TailNote = "The transcript holds older entries than this tail shows (the tail window is bounded)."
	}
	budget := trMaxRunBytes
	var rows []trTailRow
	for i := len(entries) - 1; i >= 0 && budget > 0; i-- {
		e := entries[i]
		who := map[string]string{"user": "You", "assistant": "Assistant", "tool": "Tool"}[e.Role]
		if who == "" {
			continue
		}
		row := trTailRow{Who: who}
		if !e.At.IsZero() {
			row.Time, row.TimeI = fmtTime(e.At), isoTime(e.At)
		}
		switch e.Kind {
		case "text":
			t, _ := d.transcriptText(e.Text, trMaxProse)
			if len(t) > budget {
				t = strings.ToValidUTF8(t[:budget], "") + "…"
			}
			budget -= len(t)
			row.HTML = renderMarkdown(t)
		case "tool_use":
			name, _ := d.transcriptText(e.Tool, trMaxToolName)
			row.Tool = name
			budget -= len(name) + 16
		case "tool_result":
			row.Result = true
			budget -= 16
		default:
			continue
		}
		rows = append(rows, row)
	}
	for i, j := 0, len(rows)-1; i < j; i, j = i+1, j-1 {
		rows[i], rows[j] = rows[j], rows[i]
	}
	if len(rows) < len(entries) && v.TailNote == "" {
		v.TailNote = "The transcript holds older entries than this page shows (the page is bounded)."
	}
	v.Tail = rows
	if len(rows) == 0 {
		v.TailEmpty = "There is no recent conversation text in this session's transcript."
	}
	return v
}

// runStripOf draws the run strip of the page (ADR-041 T2, wired by task #1455): one StripRun per run read, numbered as the page numbers them (offset keeps the source's numbers),
// the cost totalled over the runs that reported one, tokens never given (T0 observed none). Kinds: a run that ended on a denial is denied; a completed run is done; the create
// bootstrap (the run the Source marks, always the first) is bootstrap; every other state, and a run with no end, is unresolved.
func runStripOf(runs []TranscriptRun, offset int, session float64) template.HTML {
	var in []StripRun
	var total float64
	for i, r := range runs {
		n := offset + i + 1
		k := RunUnresolved
		switch {
		case r.Denials > 0:
			k = RunDenied
		case r.Bootstrap && n == 1: // the Source marks the create bootstrap; only the first run of the history can be it
			k = RunBootstrap
		case r.State != "" && normExecutionState(r.State) == "completed":
			k = RunDone
		}
		sr := StripRun{Seq: n, Start: r.Started, End: r.Ended, Kind: k, Denials: r.Denials}
		if r.CostUSD > 0 {
			sr.Cost = "$" + strconv.FormatFloat(r.CostUSD, 'f', 4, 64)
			total += r.CostUSD
		}
		in = append(in, sr)
	}
	if session > 0 { // RUN-COST (D229): the total is the session's spend so far, not the runs' own costs added (a run whose own cost is not known has none to add)
		total = session
	}
	var t StripTotals
	if total > 0 {
		t.Cost = "$" + strconv.FormatFloat(total, 'f', 4, 64)
	}
	return RenderRunStrip(in, t)
}
