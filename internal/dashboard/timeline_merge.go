package dashboard

import (
	"context"
	"encoding/json"
	"errors"
	"sort"
	"strconv"
)

// The newest-first stream merge by heads (ADR-031 section 4, "Ordering rule and cursor"). Each source is a stream
// ordered by its own clock-free `pos`; the page repeatedly emits the head of the stream whose head has the largest
// (own time in whole seconds, source rank). The time only breaks ties between DIFFERENT sources' heads: items of one
// source always come out in their own `pos` order whatever the clocks say, and no time is stored in the cursor.

// maxWindowReads is the window reads of one page: the budget TimelineMaxReads minus the first page's one diff read.
const maxWindowReads = TimelineMaxReads - 1

// nativeWindowSizes are the HistoryPage limits tried in order when a window exceeds the response cap.
var nativeWindowSizes = []int{200, 100, 50, 25}

// errBudget stops a page: the native read budget is spent, so the head of source N is unknown and nothing older than it
// may be emitted. It is not a failure of the source: the cursor resumes where the page ended.
var errBudget = errors.New("dashboard: timeline read budget spent")

// errWindowCap reports that even the smallest window exceeds the response cap: source N is unavailable for the page.
var errWindowCap = errors.New("dashboard: a message window exceeds 8 MiB")

// rank is the emission priority of equal-second heads: the audit event, then the native message, then the execution.
func rank(source string) int {
	switch source {
	case SourceAudit:
		return 3
	case SourceNative:
		return 2
	}
	return 1
}

type stream interface {
	name() string
	// peek returns the head, reading lazily. ok is false when the stream is exhausted.
	peek(ctx context.Context) (TimelineItem, bool, error)
	pop()
	state() srcCursor
	// more reports, without any read, whether the stream may still hold items.
	more() bool
}

// ---- sources A and E: memory lists ----------------------------------------------------------------------------

type posItem struct {
	pos  uint64
	item TimelineItem
}

// listStream serves a memory list of one source newest first, strictly below the anchor and at or below hw.
type listStream struct {
	src   string
	items []posItem // newest first, already filtered
	cur   srcCursor
	// gap is the rotation marker of source A, emitted once when the retained items are exhausted.
	gap     *TimelineItem
	gapDone bool
}

func newListStream(src string, all []posItem, c srcCursor, first bool, gap *TimelineItem) *listStream {
	sort.Slice(all, func(i, j int) bool { return all[i].pos > all[j].pos }) // pos is unique per item of a source
	s := &listStream{src: src, cur: c}
	var hw uint64
	switch {
	case first:
		if len(all) > 0 {
			hw = all[0].pos
			v := strconv.FormatUint(hw, 10)
			s.cur.HW = &v
		}
	case c.HW != nil:
		hw, _ = strconv.ParseUint(*c.HW, 10, 64)
	}
	if s.cur.HW == nil { // a source that was empty at page 1 emits nothing, ever (hw null is not "unbounded")
		s.cur.D = true
		return s
	}
	var below uint64
	hasA := s.cur.A != ""
	if hasA {
		below, _ = strconv.ParseUint(s.cur.A, 10, 64)
	}
	for _, it := range all {
		if it.pos > hw || (hasA && it.pos >= below) {
			continue
		}
		s.items = append(s.items, it)
	}
	if !s.cur.D {
		s.gap = gap
	}
	return s
}

func (s *listStream) name() string { return s.src }

func (s *listStream) peek(context.Context) (TimelineItem, bool, error) {
	if len(s.items) > 0 {
		return s.items[0].item, true, nil
	}
	if !s.cur.D && s.gap != nil && !s.gapDone {
		return *s.gap, true, nil
	}
	return TimelineItem{}, false, nil
}

func (s *listStream) pop() {
	if len(s.items) > 0 {
		s.cur.A = strconv.FormatUint(s.items[0].pos, 10)
		s.items = s.items[1:]
		return
	}
	if s.gap != nil && !s.gapDone {
		s.gapDone, s.cur.D = true, true
	}
}

func (s *listStream) state() srcCursor { return s.cur }

func (s *listStream) more() bool {
	return !s.cur.D && (len(s.items) > 0 || (s.gap != nil && !s.gapDone))
}

// ---- source N: native windows -----------------------------------------------------------------------------------

type nativeStream struct {
	src    NativeSource
	reads  *int
	cur    srcCursor
	first  bool
	queue  []NativeMessage // newest first
	win    NativeWindow
	curH   string
	start  bool
	gapOut bool
	gap    bool
	// skipped counts messages of this page's windows whose ID cannot be a cursor position (never shown).
	skipped int
}

func newNativeStream(src NativeSource, reads *int, c srcCursor, first bool) *nativeStream {
	if c.R { // the source FAILED on page 1 (not empty): start it from the beginning now, as page 1 would have
		first = true
		c = srcCursor{}
	}
	n := &nativeStream{src: src, reads: reads, cur: c, first: first}
	if !first && c.HW == nil {
		n.cur.D = true
	}
	return n
}

func (n *nativeStream) name() string { return SourceNative }

func (n *nativeStream) readWindow(ctx context.Context, before string) (NativeWindow, error) {
	for _, size := range nativeWindowSizes {
		if *n.reads >= maxWindowReads {
			return NativeWindow{}, errBudget
		}
		*n.reads++
		w, err := n.src.Window(ctx, size, before)
		if errors.Is(err, ErrWindowTooLarge) {
			continue
		}
		return n.usable(w), err
	}
	return NativeWindow{}, errWindowCap
}

// usable drops the messages whose ID cannot be a cursor position (it would make the page-1 cursor unusable on page 2): they are
// counted, never shown (R787-FIX-1, #789 P3-4 / #790 P3-1).
func (n *nativeStream) usable(w NativeWindow) NativeWindow {
	kept := w.Messages[:0:0]
	for _, m := range w.Messages {
		if messageID.MatchString(m.ID) {
			kept = append(kept, m)
		} else {
			n.skipped++
		}
	}
	w.Messages = kept
	return w
}

func indexOfMessage(msgs []NativeMessage, id string) int {
	for i := range msgs {
		if msgs[i].ID == id {
			return i
		}
	}
	return -1
}

func reverseMessages(msgs []NativeMessage) []NativeMessage {
	out := make([]NativeMessage, len(msgs))
	for i := range msgs {
		out[len(msgs)-1-i] = msgs[i]
	}
	return out
}

func (n *nativeStream) begin(ctx context.Context) error {
	switch {
	case n.first:
		w, err := n.readWindow(ctx, "")
		if err != nil {
			return err
		}
		n.win, n.curH = w, ""
		if len(w.Messages) == 0 {
			n.cur.D = true // nothing at page 1: hw stays null
			return nil
		}
		newest := w.Messages[len(w.Messages)-1].ID
		n.cur.HW = &newest
		n.queue = reverseMessages(w.Messages)
	case n.cur.A != "":
		// The anchor is located BY ID in the window that contained it, never by a stored index.
		w, err := n.readWindow(ctx, n.cur.H)
		if err != nil {
			return err
		}
		n.win, n.curH = w, n.cur.H
		i := indexOfMessage(w.Messages, n.cur.A)
		if i < 0 {
			n.gap = true
			return nil
		}
		n.queue = reverseMessages(w.Messages[:i])
	default:
		// Nothing emitted yet from a source that had items at page 1: start at hw (inclusive) in the newest window.
		w, err := n.readWindow(ctx, "")
		if err != nil {
			return err
		}
		n.win, n.curH = w, ""
		i := indexOfMessage(w.Messages, *n.cur.HW)
		if i < 0 {
			n.gap = true
			return nil
		}
		n.queue = reverseMessages(w.Messages[:i+1])
	}
	return nil
}

func (n *nativeStream) peek(ctx context.Context) (TimelineItem, bool, error) {
	if n.cur.D {
		return TimelineItem{}, false, nil
	}
	if !n.start {
		if err := n.begin(ctx); err != nil {
			return TimelineItem{}, false, err
		}
		n.start = true
	}
	if n.gap && !n.gapOut {
		return TimelineItem{Source: SourceNative, Kind: "gap", TimeSource: "none", ID: "gap:history-moved", Pos: "gap",
			Note: "history moved, reload the first page"}, true, nil
	}
	for len(n.queue) == 0 {
		if n.cur.D || n.win.Next == "" {
			return TimelineItem{}, false, nil
		}
		w, err := n.readWindow(ctx, n.win.Next)
		if err != nil {
			return TimelineItem{}, false, err
		}
		n.curH, n.win = n.win.Next, w
		n.queue = reverseMessages(w.Messages)
	}
	m := n.queue[0]
	item := m.Item
	kind := "assistant_message"
	if item.Role == "user" {
		kind = "user_message"
	}
	return TimelineItem{Source: SourceNative, Kind: kind, Time: m.Created, TimeSource: "native_created", ID: m.ID, Pos: m.ID, Message: &item}, true, nil
}

func (n *nativeStream) pop() {
	if n.gap && !n.gapOut {
		n.gapOut, n.cur.D = true, true
		return
	}
	if len(n.queue) > 0 {
		n.cur.A, n.cur.H = n.queue[0].ID, n.curH
		n.queue = n.queue[1:]
	}
}

func (n *nativeStream) state() srcCursor { return n.cur }

func (n *nativeStream) more() bool {
	if n.cur.D {
		return false
	}
	if !n.start {
		return true
	}
	return len(n.queue) > 0 || n.win.Next != "" || (n.gap && !n.gapOut)
}

// pendingStream is the explicit "history pending" row of a harness whose messages are not readable yet.
type pendingStream struct {
	note string
	done bool
}

func (p *pendingStream) name() string { return SourceNative }
func (p *pendingStream) peek(context.Context) (TimelineItem, bool, error) {
	if p.done {
		return TimelineItem{}, false, nil
	}
	return TimelineItem{Source: SourceNative, Kind: "pending", TimeSource: "none", ID: "pending:history", Pos: "pending", Note: p.note}, true, nil
}
func (p *pendingStream) pop() { p.done = true }
func (p *pendingStream) state() srcCursor {
	v := "pending"
	return srcCursor{HW: &v, D: p.done}
}
func (p *pendingStream) more() bool { return !p.done }

// ---- the merge ------------------------------------------------------------------------------------------------

func timelineUnavailable(err error) string {
	switch {
	case errors.Is(err, errWindowCap):
		return "unavailable: a message window exceeds 8 MiB"
	case errors.Is(err, context.DeadlineExceeded), errors.Is(err, context.Canceled):
		return "unavailable: timed out"
	}
	return "unavailable"
}

// BuildTimeline merges the three item sources of ONE admitted session into one page. It makes at most TimelineMaxReads
// native reads and never reads a whole list. The caller has already checked that the session is admitted (an unlisted
// session never reaches here: ErrNotFound before any native call).
func BuildTimeline(ctx context.Context, in TimelineInput, page TimelinePage) (Timeline, error) {
	limit := clampLimit(page.Limit)
	first := page.Before == ""
	var cursors map[string]srcCursor
	if !first {
		var err error
		if cursors, err = decodeCursor(page.Before, in.Generation); err != nil {
			return Timeline{}, err
		}
	}
	tl := Timeline{Items: []TimelineItem{}}
	reads := 0

	// Source A: the session's ring entries, one item each, `pos` = seq.
	var aItems []posItem
	for _, e := range in.Audit {
		if e.Seq == 0 {
			continue
		}
		aItems = append(aItems, posItem{pos: e.Seq, item: auditItem(e)})
	}
	// The rotation marker is about THIS session: lo is its oldest retained seq at page 1 (carried in the cursor); the marker
	// appears only when the ring's oldest retained seq has moved past it (R787-FIX-1, #789 P3-2). A session that started after
	// the ring rotated has no marker.
	var lo uint64
	for _, p := range aItems {
		if lo == 0 || p.pos < lo {
			lo = p.pos
		}
	}
	if !first {
		lo, _ = strconv.ParseUint(cursors[SourceAudit].Lo, 10, 64)
	}
	var gap *TimelineItem
	if lo > 0 && in.OldestSeq > lo {
		gap = &TimelineItem{Source: SourceAudit, Kind: "gap", Time: in.OldestTime, TimeSource: "ring_oldest", ID: "audit:gap", Pos: "gap",
			Note: gapText(lo, in.OldestSeq)}
	}
	// Source E: the session's executions, one item each, `pos` = the insertion index.
	var eItems []posItem
	for _, x := range in.Executions {
		x := x
		eItems = append(eItems, posItem{pos: x.Index, item: executionItem(x)})
	}

	auditStream := newListStream(SourceAudit, aItems, cursors[SourceAudit], first, gap)
	if first && lo > 0 {
		auditStream.cur.Lo = strconv.FormatUint(lo, 10)
	}
	streams := []stream{
		auditStream,
		nil,
		newListStream(SourceExecution, eItems, cursors[SourceExecution], first, nil),
	}
	switch {
	case in.Native != nil:
		streams[1] = newNativeStream(in.Native, &reads, cursors[SourceNative], first)
	case in.NativePending == "":
		// no native source and nothing to say (an OpenCode timeline built without messages): the source is empty
		streams[1] = newListStream(SourceNative, nil, cursors[SourceNative], first, nil)
	default:
		p := &pendingStream{note: in.NativePending}
		if !first && cursors[SourceNative].D {
			p.done = true
		}
		streams[1] = p
	}

	// The first page carries the working-tree summary as a header block: one read, never an item, never an anchor.
	bytes := 0
	if first && in.WorkingTree != nil {
		if d, err := in.WorkingTree(ctx); err != nil {
			setUnavailable(&tl, "working_tree", "unavailable")
		} else {
			sum := summarizeWorkingTree(d) // a summary: no patch, at most 100 files; it counts against the page cap
			tl.WorkingTree = &sum
			if b, err := json.Marshal(sum); err == nil {
				bytes = len(b)
			}
		}
	}

	dead := map[string]bool{}
	budgetStop := false
	for len(tl.Items) < limit {
		best, bestSec := -1, int64(0)
		var heads [3]TimelineItem
		stop := false
		for i, s := range streams {
			if dead[s.name()] {
				continue
			}
			it, ok, err := s.peek(ctx)
			if err != nil {
				if errors.Is(err, errBudget) {
					budgetStop, stop = true, true
					break
				}
				dead[s.name()] = true
				setUnavailable(&tl, s.name(), timelineUnavailable(err))
				continue
			}
			if !ok {
				continue
			}
			heads[i] = it
			sec := it.Time.Unix()
			if it.Time.IsZero() {
				sec = -1 << 62
			}
			if best < 0 || sec > bestSec || (sec == bestSec && rank(it.Source) > rank(heads[best].Source)) {
				best, bestSec = i, sec
			}
		}
		if stop || best < 0 {
			break
		}
		size := itemSize(heads[best])
		if size > TimelineItemMarshaledBytes { // an item of ANY kind that is oversized after marshaling is never emitted whole
			heads[best] = tooLarge(heads[best])
			size = itemSize(heads[best])
		}
		if len(tl.Items) > 0 && bytes+size > TimelinePageBytes-TimelinePageReserve {
			budgetStop = true // the page ends BEFORE an item that would exceed the cap; the cursor still advances
			break
		}
		tl.Items = append(tl.Items, heads[best])
		bytes += size
		streams[best].pop()
	}

	for _, st := range streams {
		if ns, ok := st.(*nativeStream); ok {
			tl.NativeSkipped = ns.skipped
		}
	}
	if in.NativeIncomplete != "" && in.Native != nil && !dead[SourceNative] {
		tl.Incomplete = map[string]string{SourceNative: in.NativeIncomplete}
	}
	more := budgetStop
	states := map[string]srcCursor{}
	for _, s := range streams {
		st := s.state()
		if dead[s.name()] {
			// a failed source keeps its previous position so a later page can retry; on page 1 it never started
			if first {
				st = srcCursor{R: true} // failed, not empty: a later page retries it (hw stays null until it has read)
			} else if prev, ok := cursors[s.name()]; ok {
				st = prev
			}
		} else if s.more() {
			more = true
		}
		states[s.name()] = st
	}
	if len(tl.Items) >= limit {
		// the loop ended on the limit: something may remain in any live stream
		for _, s := range streams {
			if !dead[s.name()] && s.more() {
				more = true
			}
		}
	}
	if more {
		tok, err := encodeCursor(in.Generation, states)
		if err != nil {
			return Timeline{}, err
		}
		tl.Next = tok
	}
	return tl, nil
}

func setUnavailable(tl *Timeline, source, reason string) {
	if tl.Unavailable == nil {
		tl.Unavailable = map[string]string{}
	}
	tl.Unavailable[source] = reason
}

// tooLarge keeps the identity of an item (source, kind, time, ID, pos) and drops its payload.
func tooLarge(it TimelineItem) TimelineItem {
	id, _ := CapText(it.ID, 256)
	pos, _ := CapText(it.Pos, 256)
	return TimelineItem{Source: it.Source, Kind: it.Kind, Time: it.Time, TimeSource: it.TimeSource, ID: id, Pos: pos,
		Note: "item too large to show: its content was dropped"}
}

func itemSize(it TimelineItem) int {
	b, err := json.Marshal(it)
	if err != nil {
		return TimelinePageBytes
	}
	return len(b)
}

func gapText(lo, oldest uint64) string {
	return "older audit events have rotated out of the ring (seq " + strconv.FormatUint(lo, 10) + " to " + strconv.FormatUint(oldest-1, 10) + ")"
}

func auditItem(e AuditEntry) TimelineItem {
	a := &AuditItem{Event: e.Event, Outcome: e.Attr("outcome"), ErrorCode: e.Attr("error_code"), Principal: e.Attr("principal"),
		ExecutionID: e.Attr("execution_id"), Idem: e.Attr("idem") != "", Model: e.Attr("model"), Agent: e.Attr("agent")}
	if v := e.Attr("prompt_bytes"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n >= 0 {
			a.PromptBytes = &n
		}
	}
	pos := strconv.FormatUint(e.Seq, 10)
	return TimelineItem{Source: SourceAudit, Kind: "mcp_call", Time: e.Time, TimeSource: "audit_record", ID: itemID(SourceAudit, pos), Pos: pos, Audit: a}
}

func executionItem(x ExecutionPos) TimelineItem {
	pos := strconv.FormatUint(x.Index, 10)
	return TimelineItem{Source: SourceExecution, Kind: "execution", Time: x.Execution.Started, TimeSource: "execution_started", ID: x.Execution.ID, Pos: pos,
		Execution: &ExecutionItem{Execution: x.Execution, AsOf: x.Execution.Updated}}
}
