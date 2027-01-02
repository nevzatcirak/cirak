package dashboard

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

// ADR-031 slice S4: the session timeline page, its JSON twin and the per-item expand route. They render what a Source's
// SessionTimeline returns (slice S3 built it) and add nothing to the write surface: three read-only GET routes, no script
// of their own (the page needs none: the collapses are <details> elements and the paging is a link), the A1.6 policy
// unchanged. Every text is escaped by html/template (the template converts nothing to template.HTML) or by encoding/json
// (which turns < > & into < > &). Every text was redacted by the Source before it was cut and is redacted
// again here on the way out, so a Source that forgot it cannot leak through the page.

const (
	// timelineNoteChat and timelineNoteRedaction are the two sentences ADR-031 section 4 requires on the page.
	timelineNoteChat      = "Cirak does not see the chat text: what a person types in Claude Chat is not visible here until it arrives as a send_prompt call, so this page is not a full chat transcript."
	timelineNoteRedaction = "Redaction is a convenience: a secret that matches no pattern is still shown, and a secret split across two parts or messages is not caught. Tool outputs and bash command text are collapsed by default."
	// redactionLine is the one visible line of the redaction caveat (ADR-023 A2 section 5): it is the first sentence of
	// timelineNoteRedaction, which stays whole inside the page's hint and in the JSON twin.
	redactionLine     = "Redaction is a convenience: a secret that matches no pattern is still shown."
	timelineNoteOrder = "Newest first. Items come from three sources (the audit ring, the native messages and the executions); each source keeps its own order, and the times are display only."
	workingTreeLabel  = "working tree, not per turn"
	// timelineExecNote says what the execution item is: a current record, not a history.
	timelineExecNote = "state as of the page that emitted this item"
)

// timelineSegment is the one path segment of the timeline routes under a session.
const timelineSegment = "timeline"

// itemPartPattern is the shape of a message ID and of a part ID in the expand route (an OpenCode msg_ and prt_ identifier,
// or a Claude history record "rec_N").
var itemPartPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{0,127}$`)

// validItemID accepts "<message id>" and "<message id>:<part id>", nothing else.
func validItemID(v string) bool {
	m, p, hasPart := strings.Cut(v, ":")
	if !itemPartPattern.MatchString(m) {
		return false
	}
	return !hasPart || itemPartPattern.MatchString(p)
}

// cursorPattern is the alphabet of the opaque cursor token (URL-safe base64).
var cursorPattern = regexp.MustCompile(`^[A-Za-z0-9_=-]+$`)

// timelineQuery reads the two query values of the timeline: before (an opaque cursor, at most TimelineMaxCursorBytes of
// URL-safe base64) and limit (1 to 3 digits; the engine clamps it to 1..100). Anything else is a bad request.
func timelineQuery(r *http.Request) (before string, limit int, ok bool) {
	q := r.URL.Query()
	before = q.Get("before")
	if before != "" && (len(before) > TimelineMaxCursorBytes || !cursorPattern.MatchString(before)) {
		return "", 0, false
	}
	if v := q.Get("limit"); v != "" {
		if len(v) > 3 {
			return "", 0, false
		}
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 {
			return "", 0, false
		}
		limit = n
	}
	return before, limit, true
}

// timelineHref is the timeline page of a session; "" for an identifier the routes would refuse.
func timelineHref(harness, id string) string {
	h := sessionHref(harness, id)
	if h == "" {
		return ""
	}
	return h + "/" + timelineSegment
}

// ---- second redaction pass ------------------------------------------------------------------------------------

// redactTimeline redacts every text of tl again with the dashboard's redactor, before anything is rendered or marshaled.
// A Source that already redacted (as the production one does, before its cut) loses nothing: the pass is idempotent for
// the shipped patterns. The count of replaced values is added per part and per item.
//
// The pass works on copies: the Source's own slices and items are never written, so a Source that caches or shares what it
// returns cannot race with a concurrent request.
func (d *dash) redactTimeline(tl *Timeline) {
	tl.Items = append([]TimelineItem(nil), tl.Items...)
	for i := range tl.Items {
		it := &tl.Items[i]
		if it.Audit != nil {
			c := *it.Audit
			it.Audit = &c
		}
		if it.Message != nil {
			c := *it.Message
			c.Parts = append([]PartLine(nil), c.Parts...)
			c.Diffs = append([]DiffLine(nil), c.Diffs...)
			it.Message = &c
		}
		if a := it.Audit; a != nil {
			a.Outcome, _, _ = redactCap(d.red, a.Outcome, 64)
			a.ErrorCode, _, _ = redactCap(d.red, a.ErrorCode, 128)
			a.Principal, _, _ = redactCap(d.red, a.Principal, 128)
			a.ExecutionID, _, _ = redactCap(d.red, a.ExecutionID, 128)
			a.Model, _, _ = redactCap(d.red, a.Model, 128)
			a.Agent, _, _ = redactCap(d.red, a.Agent, 128)
		}
		if m := it.Message; m != nil {
			for j := range m.Parts {
				p := &m.Parts[j]
				var dropped, n, k int
				p.Text, dropped, n = redactCap(d.red, p.Text, TimelineTextBytes)
				p.TextTruncated += dropped
				p.Title, _, k = redactCap(d.red, p.Title, 512)
				n += k
				p.Tool, _, k = redactCap(d.red, p.Tool, 128)
				n += k
				p.Status, _, k = redactCap(d.red, p.Status, 64)
				n += k
				p.Redactions += n
				m.Redactions += n
				// collapsed is decided here, whatever the Source said: a bash command line is never open by default
				p.Collapsed = p.Type == "tool" && strings.EqualFold(p.Tool, "bash")
			}
			for j := range m.Diffs {
				f, _, k := redactCap(d.red, m.Diffs[j].File, 1024)
				m.Diffs[j].File = f
				m.Redactions += k
			}
		}
	}
	if w := tl.WorkingTree; w != nil {
		c := *w
		c.Files = append([]WorkingTreeFile(nil), w.Files...)
		tl.WorkingTree = &c
		for i := range c.Files {
			c.Files[i].Path, _, _ = redactCap(d.red, c.Files[i].Path, 1024)
		}
	}
	if tl.Expanded != nil {
		c := *tl.Expanded
		c.Parts = append([]ExpandedPart(nil), c.Parts...)
		tl.Expanded = &c
		e := tl.Expanded
		for i := range e.Parts {
			p := &e.Parts[i]
			var dropped, n, k int
			p.Text, dropped, n = redactCap(d.red, p.Text, TimelineTextBytes)
			p.TruncatedBytes += dropped
			p.Title, _, k = redactCap(d.red, p.Title, 512)
			n += k
			p.Tool, _, k = redactCap(d.red, p.Tool, 128)
			n += k
			p.Status, _, k = redactCap(d.red, p.Status, 64)
			p.Redactions += n + k
		}
	}
}

// ---- errors ----------------------------------------------------------------------------------------------------

// timelineFail answers a failed read: a bad or expired cursor is 400 (an expired one says cursor_expired), an unlisted
// session is 404, everything else is the dashboard's 503 with Retry-After. The error text never reaches the client.
func timelineFail(w http.ResponseWriter, err error, asJSON bool) {
	body := func(code int, text string) {
		if asJSON {
			w.Header().Set("Content-Type", "application/json; charset=utf-8")
			w.WriteHeader(code)
			b, _ := json.Marshal(map[string]string{"error": text})
			_, _ = w.Write(b)
			return
		}
		http.Error(w, text, code)
	}
	switch {
	case errors.Is(err, ErrCursorExpired):
		body(http.StatusBadRequest, "cursor_expired")
	case errors.Is(err, ErrBadCursor):
		body(http.StatusBadRequest, "bad cursor")
	case errors.Is(err, ErrNotFound):
		if asJSON {
			writeJSONError(w, ErrNotFound)
			return
		}
		http.Error(w, notFoundText, http.StatusNotFound)
	default:
		if asJSON {
			writeJSONError(w, err)
			return
		}
		w.Header().Set("Retry-After", "5")
		http.Error(w, unavailableText, http.StatusServiceUnavailable)
	}
}

// readTimeline asks the Source for one page (or, with expand, for one item) and redacts it again.
func (d *dash) readTimeline(ctx context.Context, harness, id string, page TimelinePage) (Timeline, error) {
	page.Redactor = d.red
	tl, err := d.src.SessionTimeline(ctx, harness, id, page)
	if err != nil {
		return Timeline{}, err
	}
	d.redactTimeline(&tl)
	return tl, nil
}

// ---- the HTML page ------------------------------------------------------------------------------------------

type tlAudit struct {
	Event, Outcome, ErrorCode, Principal, ExecutionID string
	PromptBytes                                       string
	Idem                                              string
}

type tlPart struct {
	ID, Type, Tool, Status, Title, Text string
	HTML                                rendered // Text as the closed Markdown subset (markdown.go)
	IsTool, IsText                      bool
	Collapsed                           bool
	Truncated                           string
	Redacted                            string
	ExpandHref                          string
}

type tlDiff struct {
	File               string
	Additions, Deletes int
}

type tlMessage struct {
	Parts     []tlPart
	PartsMore string
	Cut       string
	DiffLabel string
	Diffs     []tlDiff
	DiffsMore string
	Redacted  string
}

type tlItem struct {
	Source, Kind, Label, ID, Pos string
	Time, TimeISO, TimeRel       string
	TimeSource                   string
	Audit                        *tlAudit
	Msg                          *tlMessage
	Exec                         *execRow
	AsOf, AsOfISO                string
	ExecNote                     string
	Note                         string
}

type tlFile struct {
	Path, Status string
	Additions    int
	Deletions    int
}

type tlView struct {
	Harness, ID, SessionHref string
	Items                    []tlItem
	OlderHref                string
	FirstHref                string
	WorkingLabel             string
	Files                    []tlFile
	FilesMore                string
	HasWorking               bool
	Unavailable              []string
	Incomplete               []string
	Skipped                  string
	NoteChat, NoteRedaction  string
	NoteOrder                string
}

type tlExpand struct {
	BackHref, Harness, ID string
	ItemID                string
	Role                  string
	Parts                 []tlExpPart
	More                  string
	NoteRedaction         string
}

type tlExpPart struct {
	ID, Type, Tool, Status, Title, Kind, KindLabel, Text string
	Truncated, Redacted                                  string
}

func plural(n int, one, many string) string {
	if n == 1 {
		return "1 " + one
	}
	return strconv.Itoa(n) + " " + many
}

func redactionCountText(n int) string {
	if n <= 0 {
		return ""
	}
	return plural(n, "value", "values") + " redacted"
}

func truncatedText(n int) string {
	if n <= 0 {
		return ""
	}
	return "truncated, " + plural(n, "byte", "bytes") + " more"
}

// itemLabel is the legend entry of an item.
func itemLabel(it TimelineItem) string {
	switch {
	case it.Audit != nil:
		return "MCP call from Chat"
	case it.Execution != nil:
		return "Execution"
	case it.Message != nil && it.Message.Role == "user":
		return "User message"
	case it.Message != nil:
		return "Assistant message"
	}
	return "Note"
}

func timeSourceText(s string) string {
	switch s {
	case "audit_record":
		return "audit record time"
	case "message_created":
		return "message created"
	case "execution_started":
		return "execution started"
	}
	return s
}

func (d *dash) timelineView(tl Timeline, harness, id, query string, now time.Time) *tlView {
	v := &tlView{Harness: harness, ID: truncRunes(id, 128), SessionHref: sessionHref(harness, id),
		NoteChat: timelineNoteChat, NoteRedaction: timelineNoteRedaction, NoteOrder: timelineNoteOrder}
	base := timelineHref(harness, id)
	if tl.Next != "" && base != "" {
		q := url.Values{}
		if query != "" { // keep the filter and the limit of this request
			pq, _ := url.ParseQuery(query)
			for _, k := range []string{"archived", "limit"} {
				if x := pq.Get(k); x != "" {
					q.Set(k, x)
				}
			}
		}
		q.Set("before", tl.Next)
		v.OlderHref = base + "?" + q.Encode()
	}
	if w := tl.WorkingTree; w != nil {
		v.HasWorking, v.WorkingLabel = true, workingTreeLabel
		for _, f := range w.Files {
			v.Files = append(v.Files, tlFile{Path: truncRunes(f.Path, 1024), Status: truncRunes(f.Status, 32), Additions: f.Additions, Deletions: f.Deletions})
		}
		if w.More > 0 {
			v.FilesMore = plural(w.More, "more file", "more files")
		}
	}
	for _, k := range sortedKeys(tl.Unavailable) {
		v.Unavailable = append(v.Unavailable, truncRunes(k, 32)+": "+truncRunes(tl.Unavailable[k], 128))
	}
	for _, k := range sortedKeys(tl.Incomplete) {
		v.Incomplete = append(v.Incomplete, truncRunes(k, 32)+": "+truncRunes(tl.Incomplete[k], 256))
	}
	if tl.NativeSkipped > 0 {
		v.Skipped = plural(tl.NativeSkipped, "native message is", "native messages are") + " not shown: the ID cannot be used as a position"
	}
	for _, it := range tl.Items {
		row := tlItem{Source: it.Source, Kind: it.Kind, Label: itemLabel(it), ID: truncRunes(it.ID, 256), Pos: truncRunes(it.Pos, 256),
			Time: fmtTime(it.Time), TimeISO: isoTime(it.Time), TimeRel: relTime(now, it.Time), TimeSource: timeSourceText(it.TimeSource), Note: truncRunes(it.Note, 512)}
		if a := it.Audit; a != nil {
			ta := &tlAudit{Event: truncRunes(a.Event, 64), Outcome: truncRunes(a.Outcome, 64), ErrorCode: truncRunes(a.ErrorCode, 128),
				Principal: truncRunes(a.Principal, 128), ExecutionID: truncRunes(a.ExecutionID, 128)}
			if a.PromptBytes != nil {
				ta.PromptBytes = strconv.Itoa(*a.PromptBytes) + " bytes"
			}
			if a.Idem {
				ta.Idem = "yes"
			}
			row.Audit = ta
		}
		if m := it.Message; m != nil {
			row.Msg = d.messageView(*m, harness, id, it.ID)
		}
		if x := it.Execution; x != nil {
			e := x.Execution
			e.Current = true // the nested liveness report and permission wait are shown for the item's own state
			rows, _ := execRows([]Execution{e}, d.red)
			clockRows(rows, now)
			if len(rows) == 1 {
				row.Exec = &rows[0]
			}
			row.AsOf, row.AsOfISO, row.ExecNote = fmtTime(x.AsOf), isoTime(x.AsOf), timelineExecNote
		}
		v.Items = append(v.Items, row)
	}
	return v
}

func sortedKeys(m map[string]string) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func diffStateLabel(s string) string {
	switch s {
	case "changes":
		return "diff summary"
	case "computed_empty":
		return "diff computed, no changes"
	case "not_computed":
		return "diff not computed"
	}
	return ""
}

// expandItemID is the expand target of a part: "<message id>:<part id>", or the message ID alone when the part IS the message
// (a Claude history record is both: its part ID is its record ID, #814 P3-1), the one form the source answers for it.
func expandItemID(msgID, partID string) string {
	if partID == msgID {
		return msgID
	}
	return msgID + ":" + partID
}

func (d *dash) messageView(m MessageItem, harness, id, msgID string) *tlMessage {
	out := &tlMessage{DiffLabel: diffStateLabel(m.DiffState), Redacted: redactionCountText(m.Redactions)}
	if m.DiffBranch && m.DiffState == "changes" {
		out.DiffLabel = "diff summary: includes files that came with a branch change, not only the agent's own work"
	}
	if m.PartsMore > 0 {
		out.PartsMore = plural(m.PartsMore, "more part", "more parts") + ", expand"
	}
	if m.Truncated {
		out.Cut = "some lines were left out to keep this item within its size cap"
	}
	base := timelineHref(harness, id)
	for _, p := range m.Parts {
		tp := tlPart{ID: truncRunes(p.ID, 128), Type: truncRunes(p.Type, 64), Tool: truncRunes(p.Tool, 128), Status: truncRunes(p.Status, 64),
			Title: truncRunes(p.Title, 512), Text: p.Text, HTML: renderMarkdown(p.Text), IsTool: p.Type == "tool", IsText: p.Type == "text" || p.Type == "reasoning",
			Collapsed: p.Collapsed, Truncated: truncatedText(p.TextTruncated), Redacted: redactionCountText(p.Redactions)}
		if item := expandItemID(msgID, p.ID); p.HasOutput && base != "" && validItemID(item) {
			tp.ExpandHref = base + "/item/" + item
		}
		out.Parts = append(out.Parts, tp)
	}
	for _, f := range m.Diffs {
		out.Diffs = append(out.Diffs, tlDiff{File: truncRunes(f.File, 1024), Additions: f.Additions, Deletes: f.Deletions})
	}
	if m.DiffsMore > 0 {
		out.DiffsMore = plural(m.DiffsMore, "more file", "more files") + ", expand"
	}
	return out
}

// timelinePage serves GET /session/<harness>/<id>/timeline.
func (d *dash) timelinePage(w http.ResponseWriter, r *http.Request, harness, id string) {
	before, limit, ok := timelineQuery(r)
	if !ok {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	ctx := r.Context()
	tl, err := d.readTimeline(ctx, harness, id, TimelinePage{Before: before, Limit: limit})
	if err != nil {
		timelineFail(w, err, false)
		return
	}
	p := page{Title: "Timeline " + truncRunes(id, 128) + " - Cirak", Active: "sessions", Timeline: d.timelineView(tl, harness, id, r.URL.RawQuery, d.now().UTC())}
	d.render(ctx, w, http.StatusOK, p)
}

// itemPage serves GET /session/<harness>/<id>/timeline/item/<message id>[:<part id>]: the collapsed detail of one item,
// through the same redactor and cap as the page.
func (d *dash) itemPage(w http.ResponseWriter, r *http.Request, harness, id, item string) {
	ctx := r.Context()
	tl, err := d.readTimeline(ctx, harness, id, TimelinePage{Expand: item})
	if err != nil {
		timelineFail(w, err, false)
		return
	}
	e := tl.Expanded
	if e == nil {
		http.Error(w, notFoundText, http.StatusNotFound)
		return
	}
	v := &tlExpand{BackHref: timelineHref(harness, id), Harness: harness, ID: truncRunes(id, 128), ItemID: truncRunes(item, 256), Role: truncRunes(e.Role, 32),
		NoteRedaction: timelineNoteRedaction}
	if e.More > 0 {
		v.More = plural(e.More, "more part", "more parts") + " not shown"
	}
	for _, p := range e.Parts {
		kind := "Output"
		if p.Kind == "input" {
			kind = "Input (the Claude history store keeps no tool output)"
		}
		v.Parts = append(v.Parts, tlExpPart{ID: truncRunes(p.ID, 128), Type: truncRunes(p.Type, 64), Tool: truncRunes(p.Tool, 128), Status: truncRunes(p.Status, 64),
			Title: truncRunes(p.Title, 512), Kind: p.Kind, KindLabel: kind, Text: p.Text, Truncated: truncatedText(p.TruncatedBytes), Redacted: redactionCountText(p.Redactions)})
	}
	pg := page{Title: "Timeline item " + truncRunes(item, 128) + " - Cirak", Active: "sessions", TimelineItem: v}
	d.render(ctx, w, http.StatusOK, pg)
}

// ---- the JSON twin ----------------------------------------------------------------------------------------------

type apiTimelineExec struct {
	apiExec
	AsOf string `json:"as_of"`
	Note string `json:"note"`
}

type apiTimelineItem struct {
	Source     string           `json:"source"`
	Kind       string           `json:"kind"`
	Time       string           `json:"time"`
	TimeSource string           `json:"time_source"`
	ID         string           `json:"id"`
	Pos        string           `json:"pos"`
	Audit      *AuditItem       `json:"audit,omitempty"`
	Message    *MessageItem     `json:"message,omitempty"`
	Execution  *apiTimelineExec `json:"execution,omitempty"`
	Note       string           `json:"note,omitempty"`
}

type apiTimeline struct {
	Kind          string              `json:"kind"`
	Harness       string              `json:"harness"`
	Session       string              `json:"session"`
	Items         []apiTimelineItem   `json:"items"`
	Next          string              `json:"next,omitempty"`
	WorkingTree   *WorkingTreeSummary `json:"working_tree,omitempty"`
	WorkingLabel  string              `json:"working_tree_label,omitempty"`
	Unavailable   map[string]string   `json:"unavailable,omitempty"`
	Incomplete    map[string]string   `json:"incomplete,omitempty"`
	NativeSkipped int                 `json:"native_skipped,omitempty"`
	Notes         []string            `json:"notes"`
}

func (d *dash) timelineJSON(tl Timeline, harness, id string) apiTimeline {
	m := apiTimeline{Kind: "timeline", Harness: harness, Session: id, Items: []apiTimelineItem{}, Next: tl.Next, WorkingTree: tl.WorkingTree,
		Unavailable: tl.Unavailable, Incomplete: tl.Incomplete, NativeSkipped: tl.NativeSkipped,
		Notes: []string{timelineNoteChat, timelineNoteRedaction, timelineNoteOrder}}
	if tl.WorkingTree != nil {
		m.WorkingLabel = workingTreeLabel
	}
	for _, it := range tl.Items {
		a := apiTimelineItem{Source: it.Source, Kind: it.Kind, Time: isoTime(it.Time), TimeSource: it.TimeSource, ID: it.ID, Pos: it.Pos,
			Audit: it.Audit, Message: it.Message, Note: it.Note}
		if x := it.Execution; x != nil {
			e := x.Execution
			e.Current = true
			rows, _ := execRows([]Execution{e}, d.red)
			if len(rows) == 1 {
				r := rows[0]
				a.Execution = &apiTimelineExec{apiExec: apiExec{ID: r.ID, State: r.State, Started: r.Started, Updated: r.Updated, Ended: r.Ended, Current: r.Current,
					Report: r.Report, Permission: r.Perm, Liveness: apiLivenessFor(r.Liveness, r.UnavailableSince, r.Live)}, AsOf: isoTime(x.AsOf), Note: timelineExecNote}
			}
		}
		m.Items = append(m.Items, a)
	}
	return m
}

// timelineJSONHandler serves GET /api/session/<harness>/<id>/timeline.
func (d *dash) timelineJSONHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		parts := strings.Split(strings.TrimPrefix(r.URL.Path, apiSessionPrefix), "/")
		if len(parts) != 3 || parts[2] != timelineSegment || !knownHarness[parts[0]] || !idPattern.MatchString(parts[1]) {
			writeJSONError(w, ErrNotFound)
			return
		}
		harness, id := parts[0], parts[1]
		before, limit, ok := timelineQuery(r)
		if !ok {
			timelineFail(w, ErrBadCursor, true)
			return
		}
		tl, err := d.readTimeline(r.Context(), harness, id, TimelinePage{Before: before, Limit: limit})
		if err != nil {
			timelineFail(w, err, true)
			return
		}
		b, err := json.Marshal(d.timelineJSON(tl, harness, id))
		if err != nil {
			timelineFail(w, err, true)
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_, _ = w.Write(b)
	})
}

// apiSessionPrefix is the JSON twin's prefix: GET /api/session/<harness>/<id>/timeline.
const apiSessionPrefix = "/api/session/"
