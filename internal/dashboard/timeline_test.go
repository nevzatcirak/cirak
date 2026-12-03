package dashboard

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"
)

// ADR-031 slice S3 tests of the timeline merge, cursor and read bounds (fakes only).

var tlBase = time.Date(2026, 12, 2, 10, 0, 0, 0, time.UTC)

func at(sec int) time.Time { return tlBase.Add(time.Duration(sec) * time.Second) }

// fakeNative is a HistoryPage-like source: Messages oldest first; a window is the newest `limit` messages older than
// the `before` message ID; Next is the ID of the oldest message of the window (the opaque native cursor), "" at the
// start. It counts reads, can refuse windows over a byte cap and can fail.
type fakeNative struct {
	msgs     []NativeMessage
	reads    int
	sizes    []int
	maxBytes int
	fail     error
	byteSize func(NativeMessage) int
}

func (f *fakeNative) Window(_ context.Context, limit int, before string) (NativeWindow, error) {
	f.reads++
	f.sizes = append(f.sizes, limit)
	if f.fail != nil {
		return NativeWindow{}, f.fail
	}
	end := len(f.msgs)
	if before != "" {
		end = indexOfMessage(f.msgs, before)
		if end < 0 {
			end = 0
		}
	}
	start := end - limit
	if start < 0 {
		start = 0
	}
	w := f.msgs[start:end]
	if f.maxBytes > 0 {
		total := 0
		for _, m := range w {
			if f.byteSize != nil {
				total += f.byteSize(m)
			} else {
				total += 1000
			}
		}
		if total > f.maxBytes {
			return NativeWindow{}, ErrWindowTooLarge
		}
	}
	out := NativeWindow{Messages: append([]NativeMessage(nil), w...)}
	if start > 0 {
		out.Next = f.msgs[start].ID
	}
	return out, nil
}

func nmsg(n int, sec int, role string) NativeMessage {
	return NativeMessage{ID: fmt.Sprintf("msg_%05d", n), Created: at(sec), Item: MessageItem{Role: role}}
}

func auditE(seq uint64, sec int) AuditEntry {
	return AuditEntry{Seq: seq, Time: at(sec), Message: "prompt submission", Event: "prompt_submission",
		Attrs: []AuditAttr{{Key: "outcome", Value: "new"}, {Key: "principal", Value: "local"}}}
}

func execP(idx uint64, state string, sec int) ExecutionPos {
	return ExecutionPos{Index: idx, Execution: Execution{ID: fmt.Sprintf("exec%04d", idx), State: state, Started: at(sec), Updated: at(sec + 1)}}
}

const tlGen = 0xABCDEF0123456789

func baseIn() TimelineInput { return TimelineInput{Generation: tlGen} }

func build(t *testing.T, in TimelineInput, before string, limit int) Timeline {
	t.Helper()
	tl, err := BuildTimeline(context.Background(), in, TimelinePage{Before: before, Limit: limit})
	if err != nil {
		t.Fatalf("BuildTimeline: %v", err)
	}
	return tl
}

func key(it TimelineItem) string { return it.Source + ":" + it.Pos }

// drain pages through the whole timeline and fails on a duplicate item.
func drain(t *testing.T, in TimelineInput, limit int) ([]TimelineItem, int) {
	t.Helper()
	var all []TimelineItem
	seen := map[string]bool{}
	before, pages := "", 0
	for {
		tl := build(t, in, before, limit)
		pages++
		for _, it := range tl.Items {
			if seen[key(it)] && it.Kind != "gap" {
				t.Fatalf("duplicate item %s on page %d", key(it), pages)
			}
			seen[key(it)] = true
			all = append(all, it)
		}
		if tl.Next == "" {
			return all, pages
		}
		if pages > 500 {
			t.Fatal("paging does not terminate")
		}
		before = tl.Next
	}
}

func keys(items []TimelineItem) []string {
	out := make([]string, len(items))
	for i, it := range items {
		out[i] = key(it)
	}
	return out
}

func sameKeys(t *testing.T, got, want []string) {
	t.Helper()
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("items\n got:  %v\n want: %v", got, want)
	}
}

// ---- merge order ----------------------------------------------------------------------------------------------

func TestMergeEqualSecondsFollowTheRankRule(t *testing.T) {
	in := baseIn()
	in.Audit = []AuditEntry{auditE(1, 5)}
	in.Native = &fakeNative{msgs: []NativeMessage{nmsg(1, 5, "user")}}
	in.Executions = []ExecutionPos{execP(1, "running", 5)}
	tl := build(t, in, "", 50)
	// equal seconds: the audit event, then the native message, then the execution
	sameKeys(t, keys(tl.Items), []string{"audit:1", "native:msg_00001", "execution:1"})
	// a later second of any source goes first, whatever its rank
	in.Executions = []ExecutionPos{execP(1, "running", 9)}
	tl = build(t, in, "", 50)
	sameKeys(t, keys(tl.Items), []string{"execution:1", "audit:1", "native:msg_00001"})
}

func TestEachSourceKeepsItsOwnPosOrderUnderAHostileClock(t *testing.T) {
	in := baseIn()
	// the clocks disagree with the positions: seq 3 is the OLDEST by time, seq 1 the newest
	in.Audit = []AuditEntry{auditE(1, 90), auditE(2, 50), auditE(3, 10)}
	in.Executions = []ExecutionPos{execP(1, "completed", 80), execP(2, "running", 40), execP(3, "failed", 5)}
	in.Native = &fakeNative{msgs: []NativeMessage{nmsg(1, 70, "user"), nmsg(2, 60, "assistant"), nmsg(3, 20, "user")}}
	items, _ := drain(t, in, 3)
	last := map[string]int{}
	for _, it := range items {
		if it.Kind == "gap" {
			continue
		}
		n := posNumber(it)
		if prev, ok := last[it.Source]; ok && n >= prev {
			t.Fatalf("source %s emitted pos %d after %d: not in its own descending pos order", it.Source, n, prev)
		}
		last[it.Source] = n
	}
	// completeness, not only order: every source emits all its items, in exactly descending pos order, even though the
	// clocks say the opposite (a merge that sorted by time would drop or reorder them)
	per := map[string][]string{}
	for _, it := range items {
		per[it.Source] = append(per[it.Source], it.Pos)
	}
	for src, want := range map[string]string{SourceAudit: "3,2,1", SourceExecution: "3,2,1", SourceNative: "msg_00003,msg_00002,msg_00001"} {
		if got := strings.Join(per[src], ","); got != want {
			t.Fatalf("source %s emitted %s, want %s", src, got, want)
		}
	}
	// a clock that steps back between two pages changes nothing: re-time every item of page 2 and compare
	tl1 := build(t, in, "", 4)
	tl2 := build(t, in, tl1.Next, 100)
	in2 := in
	in2.Audit = append([]AuditEntry(nil), in.Audit...)
	for i := range in2.Audit {
		in2.Audit[i].Time = in2.Audit[i].Time.Add(-24 * time.Hour)
	}
	tl2b := build(t, in2, tl1.Next, 100)
	// the cross-source INTERLEAVE is a presentation rule that follows the clocks, so a step may reorder heads of different
	// sources; what must not change is WHICH items page 2 holds and each source's own order (the cursor holds no time)
	sorted := func(items []TimelineItem) string {
		k := keys(items)
		sort.Strings(k)
		return strings.Join(k, ",")
	}
	if sorted(tl2.Items) != sorted(tl2b.Items) {
		t.Fatalf("a clock step changed the SET of items on page 2:\n before %v\n after  %v", keys(tl2.Items), keys(tl2b.Items))
	}
	perSource := func(items []TimelineItem) string {
		var out []string
		for _, src := range []string{SourceAudit, SourceNative, SourceExecution} {
			for _, it := range items {
				if it.Source == src {
					out = append(out, key(it))
				}
			}
		}
		return strings.Join(out, ",")
	}
	if perSource(tl2.Items) != perSource(tl2b.Items) {
		t.Fatalf("a clock step changed a source's own order on page 2:\n before %s\n after  %s", perSource(tl2.Items), perSource(tl2b.Items))
	}
	for _, it := range tl2b.Items {
		for _, o := range tl1.Items {
			if key(o) == key(it) {
				t.Fatalf("item %s repeated on page 2 after a clock step", key(it))
			}
		}
	}
}

func posNumber(it TimelineItem) int {
	if it.Source == SourceNative {
		n, _ := strconv.Atoi(strings.TrimPrefix(it.Pos, "msg_"))
		return n
	}
	n, _ := strconv.Atoi(it.Pos)
	return n
}

func TestEveryItemOfEverySourceHasAUniquePos(t *testing.T) {
	in := baseIn()
	for i := uint64(1); i <= 5; i++ {
		in.Audit = append(in.Audit, auditE(i, int(i)))
	}
	states := []string{"submitting", "running", "waiting_for_permission", "unknown", "completed", "failed", "interrupted"}
	for i, s := range states {
		x := execP(uint64(i+1), s, 10+i)
		x.Execution.Liveness = &Liveness{NativeStatus: "busy"}
		x.Execution.Permission = &PermissionSummary{}
		in.Executions = append(in.Executions, x)
	}
	// one message with many parts and many diff files: ONE item, its lines nested and capped, not 150 items
	parts := make([]PartLine, 80)
	for i := range parts {
		parts[i] = PartLine{ID: fmt.Sprintf("prt_%03d", i), Type: "text", Text: "x"}
	}
	diffs := make([]DiffLine, 130)
	for i := range diffs {
		diffs[i] = DiffLine{File: fmt.Sprintf("f%03d.go", i), Additions: i}
	}
	big := nmsg(1, 30, "user")
	big.Item = NewMessageItem(nil, "user", parts, "changes", diffs)
	in.Native = &fakeNative{msgs: []NativeMessage{big, nmsg(2, 31, "assistant")}}
	items, _ := drain(t, in, 100)
	seen := map[string]bool{}
	for _, it := range items {
		if seen[key(it)] {
			t.Fatalf("two items share the position %s", key(it))
		}
		seen[key(it)] = true
	}
	if len(items) != 5+7+2 {
		t.Fatalf("items = %d, want one per audit entry, execution and message", len(items))
	}
	for _, it := range items {
		if it.ID == "msg_00001" {
			m := it.Message
			if len(m.Parts) != TimelineMaxParts || m.PartsMore != 30 || len(m.Diffs) != TimelineMaxDiffFiles || m.DiffsMore != 30 {
				t.Fatalf("message caps: parts %d more %d, diffs %d more %d", len(m.Parts), m.PartsMore, len(m.Diffs), m.DiffsMore)
			}
		}
	}
	// the position of an execution item is its insertion index, whatever its state
	for _, it := range items {
		if it.Source == SourceExecution && it.Execution.Execution.State != states[posNumber(it)-1] {
			t.Fatalf("execution %s shows state %s", it.Pos, it.Execution.Execution.State)
		}
	}
}

// ---- append between pages --------------------------------------------------------------------------------------

func TestAppendBetweenPagesNeverMovesAnAnchorOrLeaksANewItem(t *testing.T) {
	fn := &fakeNative{}
	for i := 1; i <= 6; i++ {
		fn.msgs = append(fn.msgs, nmsg(i, 100+i, "user"))
	}
	in := baseIn()
	in.Native = fn
	in.Audit = []AuditEntry{auditE(1, 101), auditE(2, 102), auditE(3, 103)}
	in.Executions = []ExecutionPos{execP(1, "running", 104), execP(2, "completed", 105)}
	// a source that is EMPTY at page 1 (no executions here): use a second session-free input below
	page1 := build(t, in, "", 4)
	if page1.Next == "" || len(page1.Items) != 4 {
		t.Fatalf("page 1 = %d items, next %q", len(page1.Items), page1.Next)
	}
	// now append to every source, change an emitted message and an older execution
	fn.msgs = append(fn.msgs, nmsg(7, 200, "assistant"))
	fn.msgs[5].Item.Parts = append(fn.msgs[5].Item.Parts, PartLine{ID: "prt_new", Type: "text", Text: "added later"})
	in.Audit = append(in.Audit, auditE(4, 201))
	in.Executions = append(in.Executions, execP(3, "running", 202))
	in.Executions[0].Execution.State = "completed" // an older execution changed state: no new item
	page2 := build(t, in, page1.Next, 100)
	seen := map[string]bool{}
	for _, it := range page1.Items {
		seen[key(it)] = true
	}
	for _, it := range page2.Items {
		if seen[key(it)] {
			t.Fatalf("page 2 repeats %s", key(it))
		}
		if key(it) == "audit:4" || key(it) == "native:msg_00007" || key(it) == "execution:3" {
			t.Fatalf("page 2 shows the item %s appended after page 1", key(it))
		}
	}
	total := len(page1.Items) + len(page2.Items)
	if total != 3+6+2 {
		t.Fatalf("pages 1+2 hold %d items, want exactly the 11 that existed at page 1 (no gap, no extra)", total)
	}
	// a refreshed page 1 shows the new items
	fresh := build(t, in, "", 100)
	got := strings.Join(keys(fresh.Items), ",")
	for _, want := range []string{"audit:4", "native:msg_00007", "execution:3"} {
		if !strings.Contains(got, want) {
			t.Fatalf("a refreshed first page misses %s: %s", want, got)
		}
	}
}

func TestASourceEmptyAtPage1EmitsNothingLater(t *testing.T) {
	in := baseIn()
	in.Audit = []AuditEntry{auditE(1, 1), auditE(2, 2), auditE(3, 3)}
	in.Native = &fakeNative{}
	page1 := build(t, in, "", 2)
	if page1.Next == "" {
		t.Fatal("expected a second page")
	}
	// executions and messages appear after page 1: source E and N were empty, so they never show up on a later page
	in.Executions = []ExecutionPos{execP(1, "running", 50)}
	in.Native = &fakeNative{msgs: []NativeMessage{nmsg(1, 60, "user")}}
	page2 := build(t, in, page1.Next, 100)
	for _, it := range page2.Items {
		if it.Source != SourceAudit {
			t.Fatalf("a source that was empty at page 1 emitted %s later", key(it))
		}
	}
	// the cursor records hw: null for the empty sources
	tok, _ := base64.RawURLEncoding.DecodeString(page1.Next)
	var raw struct {
		S map[string]map[string]json.RawMessage `json:"s"`
	}
	if err := json.Unmarshal(tok, &raw); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{SourceExecution, SourceNative} {
		if v, ok := raw.S[name]["hw"]; !ok || string(v) != "null" {
			t.Fatalf("%s hw = %s (present %v), want null", name, v, ok)
		}
	}
	// and a cursor WITHOUT hw is malformed, never "unbounded"
	var full map[string]any
	_ = json.Unmarshal(tok, &full)
	delete(full["s"].(map[string]any)[SourceAudit].(map[string]any), "hw")
	b, _ := json.Marshal(full)
	if _, err := BuildTimeline(context.Background(), in, TimelinePage{Before: base64.RawURLEncoding.EncodeToString(b)}); !errors.Is(err, ErrBadCursor) {
		t.Fatalf("a cursor without hw = %v, want ErrBadCursor", err)
	}
}

func TestCursorRoundTripEqualsOneFullMerge(t *testing.T) {
	fn := &fakeNative{}
	in := baseIn()
	for i := 1; i <= 30; i++ {
		fn.msgs = append(fn.msgs, nmsg(i, 3*i, []string{"user", "assistant"}[i%2]))
	}
	for i := uint64(1); i <= 25; i++ {
		in.Audit = append(in.Audit, auditE(i, int(3*i)+1))
	}
	for i := uint64(1); i <= 20; i++ {
		in.Executions = append(in.Executions, execP(i, "completed", int(3*i)+2))
	}
	in.Native = fn
	full := build(t, in, "", 100)
	if full.Next != "" || len(full.Items) != 75 {
		t.Fatalf("full merge: %d items, next %q", len(full.Items), full.Next)
	}
	for _, limit := range []int{1, 7, 10, 33} {
		paged, _ := drain(t, in, limit)
		sameKeys(t, keys(paged), keys(full.Items))
	}
	// before is EXCLUSIVE: the anchor itself never repeats on the next page (drain fails on a duplicate)
}

// ---- atomic items and the page cap -----------------------------------------------------------------------------

func TestAPageEndsBeforeAnItemThatWouldExceedTheCapAndTheCursorAdvances(t *testing.T) {
	fn := &fakeNative{}
	in := baseIn()
	for i := 1; i <= 12; i++ {
		parts := make([]PartLine, 10)
		for j := range parts {
			parts[j] = PartLine{ID: fmt.Sprintf("prt_%d_%d", i, j), Type: "text", Text: strings.Repeat("a", TimelineTextBytes)}
		}
		m := nmsg(i, i, "assistant")
		m.Item = NewMessageItem(nil, "assistant", parts, "", nil) // ~64 KiB of text: capped by the item rule
		fn.msgs = append(fn.msgs, m)
	}
	in.Native = fn
	tl := build(t, in, "", 100)
	if tl.Next == "" {
		t.Fatalf("twelve ~64 KiB items cannot fit one 512 KiB page: next = %q, items %d", tl.Next, len(tl.Items))
	}
	size := 0
	for _, it := range tl.Items {
		size += itemSize(it)
	}
	if size > TimelinePageBytes || len(tl.Items) >= 12 || len(tl.Items) < 2 {
		t.Fatalf("page of %d items is %d bytes (cap %d)", len(tl.Items), size, TimelinePageBytes)
	}
	// every item is atomic: its text is capped by its own rule, never split across pages
	all, _ := drain(t, in, 100)
	if len(all) != 12 {
		t.Fatalf("all pages hold %d items", len(all))
	}
	for _, it := range all {
		total := 0
		for _, p := range it.Message.Parts {
			total += len(p.Text)
		}
		if total > TimelineItemBytes {
			t.Fatalf("item %s holds %d text bytes (cap %d)", it.ID, total, TimelineItemBytes)
		}
	}
	// a single oversized item is truncated by its own caps and the cursor still advances
	one := nmsg(1, 1, "user")
	one.Item = NewMessageItem(nil, "user", []PartLine{{ID: "p", Type: "text", Text: strings.Repeat("z", 4*TimelineTextBytes)}}, "", nil)
	if got := len(one.Item.Parts[0].Text); got != TimelineTextBytes || one.Item.Parts[0].TextTruncated != 3*TimelineTextBytes {
		t.Fatalf("one text: %d bytes shown, %d dropped", got, one.Item.Parts[0].TextTruncated)
	}
}

// ---- executions ----------------------------------------------------------------------------------------------

func TestExecutionItemsAreOnePerExecutionWithTheirInsertionIndex(t *testing.T) {
	in := baseIn()
	in.Executions = []ExecutionPos{execP(1, "running", 10), execP(2, "waiting_for_permission", 20), execP(3, "unknown", 30)}
	tl := build(t, in, "", 50)
	if len(tl.Items) != 3 {
		t.Fatalf("items = %d", len(tl.Items))
	}
	// repeated waiting/running and an unknown promoted to a terminal state change the CONTENT, never pos or count
	before := keys(tl.Items)
	in.Executions[0].Execution.State = "running"
	in.Executions[1].Execution.State = "waiting_for_permission"
	in.Executions[2].Execution.State = "failed"
	in.Executions[2].Execution.Updated = at(99)
	tl2 := build(t, in, "", 50)
	sameKeys(t, keys(tl2.Items), before)
	for _, it := range tl2.Items {
		if it.Pos == "3" && (it.Execution.Execution.State != "failed" || !it.Execution.AsOf.Equal(at(99))) {
			t.Fatalf("the promoted execution shows %+v", it.Execution)
		}
	}
	// the item says when its state is as of: its own Updated time, never a transition history
	for _, it := range tl2.Items {
		if !it.Execution.AsOf.Equal(it.Execution.Execution.Updated) {
			t.Fatalf("item %s as_of %v != its own Updated %v", it.Pos, it.Execution.AsOf, it.Execution.Execution.Updated)
		}
	}
}

func TestALaterPageNeverPresentsAnEarlierStateAsCurrent(t *testing.T) {
	in := baseIn()
	in.Executions = []ExecutionPos{execP(1, "running", 10), execP(2, "running", 20), execP(3, "running", 30)}
	page1 := build(t, in, "", 1) // emits execution 3 as running
	if page1.Items[0].Execution.Execution.State != "running" {
		t.Fatal("setup")
	}
	// before page 2 is read, executions 1 and 2 complete: page 2 shows each as read NOW with its own Updated time
	in.Executions[0].Execution.State, in.Executions[0].Execution.Updated = "completed", at(500)
	in.Executions[1].Execution.State, in.Executions[1].Execution.Updated = "failed", at(501)
	page2 := build(t, in, page1.Next, 50)
	if len(page2.Items) != 2 {
		t.Fatalf("page 2 = %d items", len(page2.Items))
	}
	want := map[string]string{"2": "failed", "1": "completed"}
	for _, it := range page2.Items {
		if it.Execution.Execution.State != want[it.Pos] {
			t.Fatalf("execution %s shown as %s on a later page (a stale state)", it.Pos, it.Execution.Execution.State)
		}
		if !it.Execution.AsOf.After(at(400)) {
			t.Fatalf("execution %s does not show its own Updated time: %v", it.Pos, it.Execution.AsOf)
		}
	}
}

func TestAnExecutionCreatedAfterPage1IsNotOnPage2(t *testing.T) {
	in := baseIn()
	in.Executions = []ExecutionPos{execP(1, "completed", 10), execP(2, "completed", 20), execP(3, "completed", 30)}
	page1 := build(t, in, "", 1)
	in.Executions = append(in.Executions, execP(4, "running", 40))
	page2 := build(t, in, page1.Next, 50)
	sameKeys(t, keys(page2.Items), []string{"execution:2", "execution:1"})
}

// ---- working tree, generation, cursor validity -----------------------------------------------------------------

func TestWorkingTreeIsAFirstPageHeaderOnly(t *testing.T) {
	calls := 0
	in := baseIn()
	in.Audit = []AuditEntry{auditE(1, 1), auditE(2, 2), auditE(3, 3)}
	in.WorkingTree = func(context.Context) (DiffResult, error) {
		calls++
		return DiffResult{Files: []DiffFile{{Path: "w.go"}}}, nil
	}
	p1 := build(t, in, "", 2)
	if p1.WorkingTree == nil || len(p1.WorkingTree.Files) != 1 || calls != 1 {
		t.Fatalf("first page header = %+v, calls %d", p1.WorkingTree, calls)
	}
	for _, it := range p1.Items {
		if it.Kind == "working_tree" || strings.Contains(it.Kind, "diff") {
			t.Fatalf("the working tree appeared as an item: %+v", it)
		}
	}
	p2 := build(t, in, p1.Next, 2)
	if p2.WorkingTree != nil || calls != 1 {
		t.Fatalf("a later page carries the working tree (calls %d)", calls)
	}
	// the cursor never names it
	tok, _ := base64.RawURLEncoding.DecodeString(p1.Next)
	if strings.Contains(string(tok), "working") || strings.Contains(string(tok), "w.go") {
		t.Fatalf("the cursor names the working tree: %s", tok)
	}
	// a failing working-tree read leaves the rest of the page served
	in.WorkingTree = func(context.Context) (DiffResult, error) { return DiffResult{}, errors.New("boom") }
	p := build(t, in, "", 2)
	if p.WorkingTree != nil || p.Unavailable["working_tree"] == "" || len(p.Items) != 2 {
		t.Fatalf("failing diff: %+v", p)
	}
}

func TestCursorGenerationLimitAndMalformedTokens(t *testing.T) {
	in := baseIn()
	for i := uint64(1); i <= 10; i++ {
		in.Audit = append(in.Audit, auditE(i, int(i)))
	}
	p1 := build(t, in, "", 3)
	// another generation (a Bridge restart): cursor_expired
	other := in
	other.Generation = tlGen + 1
	if _, err := BuildTimeline(context.Background(), other, TimelinePage{Before: p1.Next}); !errors.Is(err, ErrCursorExpired) {
		t.Fatalf("a cursor of another generation = %v", err)
	}
	for name, tok := range map[string]string{
		"not base64":  "!!!not base64!!!",
		"not json":    base64.RawURLEncoding.EncodeToString([]byte("{")),
		"oversized":   strings.Repeat("A", TimelineMaxCursorBytes+1),
		"unknown key": base64.RawURLEncoding.EncodeToString([]byte(`{"g":"1","s":{},"t":"2026-01-01T00:00:00Z"}`)),
		"empty s":     base64.RawURLEncoding.EncodeToString([]byte(`{"g":"` + generationString(tlGen) + `","s":{}}`)),
	} {
		if _, err := BuildTimeline(context.Background(), in, TimelinePage{Before: tok}); !errors.Is(err, ErrBadCursor) {
			t.Errorf("%s: err = %v, want ErrBadCursor", name, err)
		}
	}
	// the clamp: limit 0 -> default 50, 1000 -> 100
	big := baseIn()
	for i := uint64(1); i <= 150; i++ {
		big.Audit = append(big.Audit, auditE(i, int(i)))
	}
	if n := len(build(t, big, "", 0).Items); n != TimelineDefaultLimit {
		t.Fatalf("limit 0 returned %d items", n)
	}
	if n := len(build(t, big, "", 1000).Items); n != TimelineMaxLimit {
		t.Fatalf("limit 1000 returned %d items", n)
	}
	// the cursor holds no time and no list index: only the generation, IDs and counters
	tok, _ := base64.RawURLEncoding.DecodeString(p1.Next)
	var f struct {
		G string                    `json:"g"`
		S map[string]map[string]any `json:"s"`
	}
	if err := json.Unmarshal(tok, &f); err != nil {
		t.Fatal(err)
	}
	for src, c := range f.S {
		for k := range c {
			if k != "hw" && k != "a" && k != "h" && k != "d" && k != "r" && k != "lo" {
				t.Errorf("%s cursor field %q", src, k)
			}
		}
	}
	if strings.Contains(string(tok), "20") && strings.Contains(string(tok), ":") && strings.Contains(string(tok), "T") && strings.Contains(string(tok), "Z\"") {
		t.Errorf("the cursor looks like it holds a time: %s", tok)
	}
}

// ---- audit ring rotation ----------------------------------------------------------------------------------------

func TestRingRotationBetweenPagesEndsTheAuditSourceWithAGapMarker(t *testing.T) {
	in := baseIn()
	in.OldestSeq, in.OldestTime = 1, at(1)
	for i := uint64(1); i <= 6; i++ {
		in.Audit = append(in.Audit, auditE(i, int(i)))
	}
	p1 := build(t, in, "", 2) // seq 6 and 5
	// the ring rotates: seq 1..4 are gone, the anchor (5) is still above the oldest retained (5)
	in.Audit = in.Audit[4:]
	in.OldestSeq, in.OldestTime = 5, at(5)
	items, _ := func() ([]TimelineItem, int) {
		var out []TimelineItem
		before := p1.Next
		for pages := 0; pages < 20; pages++ {
			tl := build(t, in, before, 2)
			out = append(out, tl.Items...)
			if tl.Next == "" {
				return out, pages
			}
			before = tl.Next
		}
		t.Fatal("no end")
		return nil, 0
	}()
	if len(items) != 1 || items[0].Kind != "gap" || !strings.Contains(items[0].Note, "rotated out") || !strings.Contains(items[0].Note, "1 to 4") {
		t.Fatalf("after rotation the source must end with one explicit gap marker, got %+v", items)
	}
	// without any rotation there is no marker
	clean := baseIn()
	clean.OldestSeq, clean.Audit = 1, []AuditEntry{auditE(1, 1), auditE(2, 2)}
	all, _ := drain(t, clean, 1)
	for _, it := range all {
		if it.Kind == "gap" {
			t.Fatal("a gap marker without a rotation")
		}
	}
}

// ---- native paging --------------------------------------------------------------------------------------------

func manyMessages(n int) []NativeMessage {
	out := make([]NativeMessage, n)
	for i := range out {
		out[i] = nmsg(i+1, i+1, "user")
	}
	return out
}

func TestNativeWindowsPageALongSessionWithoutAWholeListRead(t *testing.T) {
	fn := &fakeNative{msgs: manyMessages(450)}
	in := baseIn()
	in.Native = fn
	items, pages := drain(t, in, 100)
	if len(items) != 450 || pages != 5 {
		t.Fatalf("%d items on %d pages", len(items), pages)
	}
	for _, s := range fn.sizes {
		if s > 200 {
			t.Fatalf("a window of %d messages was requested (cap 200)", s)
		}
	}
	// strictly newest first and every message exactly once
	for i, it := range items {
		if want := fmt.Sprintf("msg_%05d", 450-i); it.ID != want {
			t.Fatalf("item %d = %s, want %s", i, it.ID, want)
		}
	}
}

func TestAWindowOverTheCapIsRetriedSmallerThenReportedUnavailableForNativeOnly(t *testing.T) {
	fn := &fakeNative{msgs: manyMessages(300), maxBytes: 60_000} // 1000 bytes each: 200 -> 100 -> 50 fits (50_000)
	in := baseIn()
	in.Audit = []AuditEntry{auditE(1, 9999)}
	in.Native = fn
	tl := build(t, in, "", 10)
	if len(tl.Items) != 10 || tl.Unavailable[SourceNative] != "" {
		t.Fatalf("retry did not serve the window: %d items, unavailable %v", len(tl.Items), tl.Unavailable)
	}
	if got := fmt.Sprint(fn.sizes); got != "[200 100]" && got != "[200 100 50]" {
		t.Fatalf("window sizes tried = %s", got)
	}
	// even the smallest window too large: native is unavailable for that source ONLY, the others are served
	fn2 := &fakeNative{msgs: manyMessages(300), maxBytes: 10_000} // 25 * 1000 = 25_000 > 10_000
	in.Native = fn2
	tl = build(t, in, "", 10)
	if fmt.Sprint(fn2.sizes) != "[200 100 50 25]" {
		t.Fatalf("shrink sequence = %v", fn2.sizes)
	}
	if tl.Unavailable[SourceNative] == "" || len(tl.Items) != 1 || tl.Items[0].Source != SourceAudit {
		t.Fatalf("native over cap: %+v unavailable %v", keys(tl.Items), tl.Unavailable)
	}
	// a failing source leaves the others
	fn3 := &fakeNative{msgs: manyMessages(5), fail: errors.New("upstream down")}
	in.Native = fn3
	tl = build(t, in, "", 10)
	if tl.Unavailable[SourceNative] == "" || len(tl.Items) != 1 {
		t.Fatalf("failing native: %v %v", keys(tl.Items), tl.Unavailable)
	}
}

func TestTheNativeAnchorIsLocatedByIDInTheReReadWindow(t *testing.T) {
	fn := &fakeNative{msgs: manyMessages(450)}
	in := baseIn()
	in.Native = fn
	p1 := build(t, in, "", 5) // 450..446
	// head appends: 20 newer messages arrive; the re-read window shifts but the anchor is found by its ID
	for i := 451; i <= 470; i++ {
		fn.msgs = append(fn.msgs, nmsg(i, i, "assistant"))
	}
	p2 := build(t, in, p1.Next, 5)
	var ids []string
	for _, it := range p2.Items {
		ids = append(ids, it.ID)
	}
	sameKeys(t, ids, []string{"msg_00445", "msg_00444", "msg_00443", "msg_00442", "msg_00441"})
	// the cursor stores no list index: its native part is the opaque native cursor and message IDs only
	tok, _ := base64.RawURLEncoding.DecodeString(p2.Next)
	if strings.Contains(string(tok), `"idx"`) || strings.Contains(string(tok), `"index"`) {
		t.Fatalf("the cursor stores an index: %s", tok)
	}
}

func TestAVanishedOrTooDeepAnchorGivesHistoryMovedAndNeverADuplicate(t *testing.T) {
	// the anchor message was reverted/deleted between the pages
	fn := &fakeNative{msgs: manyMessages(30)}
	in := baseIn()
	in.Native = fn
	p1 := build(t, in, "", 5)                       // 30..26, anchor msg_00026
	fn.msgs = append(fn.msgs[:25], fn.msgs[26:]...) // msg_00026 vanished
	p2 := build(t, in, p1.Next, 5)
	if len(p2.Items) != 1 || p2.Items[0].Kind != "gap" || !strings.Contains(p2.Items[0].Note, "history moved") {
		t.Fatalf("a vanished anchor: %+v", keys(p2.Items))
	}
	if p2.Next != "" {
		t.Fatalf("the source must end after the marker, next %q", p2.Next)
	}
	// the anchor sits more than 200 messages below the head when `h` is empty
	fn = &fakeNative{msgs: manyMessages(30)}
	in.Native = fn
	q1 := build(t, in, "", 2) // 30, 29
	// 250 messages arrive above the anchor while h is still empty
	for i := 31; i <= 280; i++ {
		fn.msgs = append(fn.msgs, nmsg(i, i, "user"))
	}
	q2 := build(t, in, q1.Next, 2)
	if len(q2.Items) != 1 || q2.Items[0].Kind != "gap" {
		t.Fatalf("a too-deep anchor: %+v", keys(q2.Items))
	}
}

func TestAtMostFiveNativeReadsPerPage(t *testing.T) {
	fn := &fakeNative{msgs: manyMessages(5000), maxBytes: 60_000}
	in := baseIn()
	in.Native = fn
	in.WorkingTree = func(context.Context) (DiffResult, error) { fn.reads++; return DiffResult{}, nil }
	before := ""
	for page := 0; page < 8; page++ {
		fn.reads = 0
		tl := build(t, in, before, 100)
		if fn.reads > TimelineMaxReads {
			t.Fatalf("page %d made %d native reads (max %d)", page, fn.reads, TimelineMaxReads)
		}
		if tl.Next == "" {
			break
		}
		before = tl.Next
	}
}

func TestAClaudeSessionShowsAnExplicitHistoryPendingRow(t *testing.T) {
	in := baseIn()
	in.NativePending = "history pending (ADR-021)"
	in.Audit = []AuditEntry{auditE(1, 5)}
	items, _ := drain(t, in, 10)
	var pending int
	for _, it := range items {
		if it.Kind == "pending" && strings.Contains(it.Note, "ADR-021") {
			pending++
		}
	}
	if pending != 1 || len(items) != 2 {
		t.Fatalf("items %v", keys(items))
	}
}

// ---- R787-FIX-1 ---------------------------------------------------------------------------------------------

// #789 P2-1: the first-page working-tree header is a SUMMARY (file, status, additions, deletions; never a patch), bounded
// like items, and it counts against the 512 KiB page cap.
func TestWorkingTreeHeaderIsASummaryWithoutPatchesAndCountsAgainstThePageCap(t *testing.T) {
	huge := strings.Repeat("PATCHMARKER\n", 200_000) // ~2.6 MiB
	var files []DiffFile
	for i := 0; i < 400; i++ {
		files = append(files, DiffFile{Path: fmt.Sprintf("dir/file%03d.go", i), HasPath: true, Status: "modified", Additions: 3, Deletions: 1, Patch: huge[:1000], HasPatch: true})
	}
	files[0].Patch = huge
	in := baseIn()
	for i := uint64(1); i <= 60; i++ {
		in.Audit = append(in.Audit, auditE(i, int(i)))
	}
	in.WorkingTree = func(context.Context) (DiffResult, error) { return DiffResult{Files: files}, nil }
	tl := build(t, in, "", 100)
	b, err := json.Marshal(tl)
	if err != nil {
		t.Fatal(err)
	}
	if len(b) > TimelinePageBytes {
		t.Fatalf("the first page is %d bytes (cap %d): the header bypassed the cap", len(b), TimelinePageBytes)
	}
	if strings.Contains(string(b), "PATCHMARKER") {
		t.Fatal("a patch reached the working-tree header")
	}
	if !strings.Contains(string(b), "dir/file000.go") || !strings.Contains(string(b), `"additions":3`) {
		t.Fatalf("the summary lost its file, additions or deletions: %.300s", b)
	}
	// bounded like items: at most 100 files shown, the rest counted
	var wt struct {
		Files []json.RawMessage `json:"files"`
		More  int               `json:"more"`
	}
	raw, _ := json.Marshal(tl.WorkingTree)
	if err := json.Unmarshal(raw, &wt); err != nil || len(wt.Files) != TimelineMaxDiffFiles || wt.More != 300 {
		t.Fatalf("header files %d more %d (%v)", len(wt.Files), wt.More, err)
	}
}

// #789 P3-1: a source that FAILED on page 1 is not "empty": a later page retries it and shows it once it recovers.
func TestASourceThatFailedOnPage1IsRetriedOnALaterPage(t *testing.T) {
	fn := &fakeNative{msgs: manyMessages(5), fail: errors.New("upstream down")}
	in := baseIn()
	in.Native = fn
	for i := uint64(1); i <= 6; i++ {
		in.Audit = append(in.Audit, auditE(i, int(100+i)))
	}
	p1 := build(t, in, "", 2)
	if p1.Unavailable[SourceNative] == "" || p1.Next == "" {
		t.Fatalf("page 1: unavailable %v next %q", p1.Unavailable, p1.Next)
	}
	fn.fail = nil // the native source recovers before page 2
	var got []string
	before := p1.Next
	for pages := 0; before != "" && pages < 20; pages++ {
		tl := build(t, in, before, 2)
		for _, it := range tl.Items {
			got = append(got, key(it))
		}
		before = tl.Next
	}
	nativeSeen := 0
	for _, k := range got {
		if strings.HasPrefix(k, "native:") {
			nativeSeen++
		}
	}
	if nativeSeen != 5 {
		t.Fatalf("the recovered native source showed %d of 5 messages on later pages: %v", nativeSeen, got)
	}
	// and while it still fails, every later page says so (it is never silently dropped)
	fn.fail = errors.New("still down")
	p2 := build(t, in, p1.Next, 2)
	if p2.Unavailable[SourceNative] == "" {
		t.Fatalf("a still-failing source is silent on page 2: %v", p2.Unavailable)
	}
}

// #789 P3-2: the rotation marker follows the SESSION's own oldest entry: a session that started after the ring rotated has
// no marker; one whose first-page entries rotated out between pages does.
func TestTheRotationMarkerIsAboutTheSessionNotTheWholeRing(t *testing.T) {
	in := baseIn()
	in.OldestSeq, in.OldestTime = 5, at(5) // the ring rotated long ago
	for i := uint64(10); i <= 13; i++ {
		in.Audit = append(in.Audit, auditE(i, int(i)))
	}
	all, _ := drain(t, in, 2)
	for _, it := range all {
		if it.Kind == "gap" {
			t.Fatalf("a session that started after the rotation got a gap marker: %+v", it)
		}
	}
	if len(all) != 4 {
		t.Fatalf("items = %d", len(all))
	}
	// the session's oldest entry (10) rotates out between pages: now the marker is honest
	p1 := build(t, in, "", 2)
	in.Audit = in.Audit[2:] // seq 10 and 11 gone
	in.OldestSeq, in.OldestTime = 12, at(12)
	tail := build(t, in, p1.Next, 10)
	var sawGap bool
	for _, it := range tail.Items {
		sawGap = sawGap || it.Kind == "gap"
	}
	if !sawGap {
		t.Fatalf("entries of this session rotated out between pages but no marker: %v", keys(tail.Items))
	}
}

// #789 P3-3: an invalid or oversized native cursor `h`, `h` on a non-native source and an overflowing position are refused.
func TestAHostileNativeCursorFieldIsRefused(t *testing.T) {
	in := baseIn()
	in.Native = &fakeNative{msgs: manyMessages(30)}
	p1 := build(t, in, "", 3)
	raw, _ := base64.RawURLEncoding.DecodeString(p1.Next)
	mutate := func(f func(s map[string]map[string]any)) string {
		var tok struct {
			G string                    `json:"g"`
			S map[string]map[string]any `json:"s"`
		}
		if err := json.Unmarshal(raw, &tok); err != nil {
			t.Fatal(err)
		}
		f(tok.S)
		b, _ := json.Marshal(tok)
		return base64.RawURLEncoding.EncodeToString(b)
	}
	for name, tok := range map[string]string{
		"h with a space":        mutate(func(s map[string]map[string]any) { s[SourceNative]["h"] = "bad cursor" }),
		"h over 2048 bytes":     mutate(func(s map[string]map[string]any) { s[SourceNative]["h"] = strings.Repeat("a", 2049) }),
		"h on the audit source": mutate(func(s map[string]map[string]any) { s[SourceAudit]["h"] = "abc" }),
		"overflowing a":         mutate(func(s map[string]map[string]any) { s[SourceExecution]["a"] = "99999999999999999999" }),
		"overflowing hw":        mutate(func(s map[string]map[string]any) { s[SourceAudit]["hw"] = "18446744073709551616" }),
	} {
		if _, err := BuildTimeline(context.Background(), in, TimelinePage{Before: tok}); !errors.Is(err, ErrBadCursor) {
			t.Errorf("%s: err = %v, want ErrBadCursor", name, err)
		}
	}
	if _, err := BuildTimeline(context.Background(), in, TimelinePage{Before: p1.Next}); err != nil {
		t.Fatalf("the genuine cursor: %v", err)
	}
}

// #790 P3-2: the token must end after the JSON object.
func TestACursorWithTrailingBytesIsRefused(t *testing.T) {
	in := baseIn()
	for i := uint64(1); i <= 5; i++ {
		in.Audit = append(in.Audit, auditE(i, int(i)))
	}
	p1 := build(t, in, "", 2)
	raw, _ := base64.RawURLEncoding.DecodeString(p1.Next)
	for name, tail := range map[string]string{"closing brace": "}", "closing bracket": "]", "space": " ", "newline": "\n", "second object": "{}"} {
		tok := base64.RawURLEncoding.EncodeToString(append(append([]byte(nil), raw...), tail...))
		if _, err := BuildTimeline(context.Background(), in, TimelinePage{Before: tok}); !errors.Is(err, ErrBadCursor) {
			t.Errorf("trailing %s: err = %v, want ErrBadCursor", name, err)
		}
	}
}

// #789 P3-4 / #790 P3-1: a native message ID that cannot be a cursor position is not shown (and counted), a long valid ID
// (up to the adapter's 256) round-trips through the cursor, and one huge ID can never push a page past the cap.
func TestNativeMessageIDsAreBoundedAtIngestionAndRoundTripThroughTheCursor(t *testing.T) {
	long := "msg_" + strings.Repeat("a", 250) // 254 bytes, valid for the adapter
	fn := &fakeNative{}
	fn.msgs = append(fn.msgs, nmsg(1, 1, "user"), nmsg(2, 2, "user"))
	fn.msgs = append(fn.msgs, NativeMessage{ID: long, Created: at(3), Item: MessageItem{Role: "user"}})
	fn.msgs = append(fn.msgs, NativeMessage{ID: "msg with space/slash", Created: at(4), Item: MessageItem{Role: "user"}})
	fn.msgs = append(fn.msgs, NativeMessage{ID: "msg_" + strings.Repeat("b", 5000), Created: at(5), Item: MessageItem{Role: "assistant"}})
	fn.msgs = append(fn.msgs, nmsg(6, 6, "assistant"))
	in := baseIn()
	in.Native = fn
	items, _ := drain(t, in, 1)
	var ids []string
	for _, it := range items {
		ids = append(ids, it.ID)
	}
	want := []string{"msg_00006", long, "msg_00002", "msg_00001"}
	sameKeys(t, ids, want)
	tl := build(t, in, "", 100)
	if tl.NativeSkipped != 2 {
		t.Fatalf("skipped native messages = %d, want the 2 unusable IDs counted", tl.NativeSkipped)
	}
	if b, _ := json.Marshal(tl); len(b) > TimelinePageBytes {
		t.Fatalf("page of %d bytes", len(b))
	}
}

// #789 P2-1 (mutant "the header is not counted"): with a page full of large items AND a header at its largest, the whole
// first page still fits the 512 KiB cap: the header's bytes are taken from the items' budget.
func TestTheHeaderTakesItsBytesFromTheItemBudget(t *testing.T) {
	fn := &fakeNative{}
	for i := 1; i <= 12; i++ {
		parts := make([]PartLine, 10)
		for j := range parts {
			parts[j] = PartLine{ID: fmt.Sprintf("prt_%d_%d", i, j), Type: "text", Text: strings.Repeat("a", TimelineTextBytes)}
		}
		m := nmsg(i, i, "assistant")
		m.Item = NewMessageItem(nil, "assistant", parts, "", nil)
		fn.msgs = append(fn.msgs, m)
	}
	var files []DiffFile
	for i := 0; i < 150; i++ {
		files = append(files, DiffFile{Path: strings.Repeat("d", 1000) + fmt.Sprint(i), HasPath: true, Status: "modified", Additions: 1})
	}
	in := baseIn()
	in.Native = fn
	in.WorkingTree = func(context.Context) (DiffResult, error) { return DiffResult{Files: files}, nil }
	tl := build(t, in, "", 100)
	b, _ := json.Marshal(tl)
	if len(b) > TimelinePageBytes {
		t.Fatalf("a full first page with its header is %d bytes (cap %d)", len(b), TimelinePageBytes)
	}
	hb, _ := json.Marshal(tl.WorkingTree)
	if tl.WorkingTree == nil || len(tl.WorkingTree.Files)+tl.WorkingTree.More != 150 || len(hb) > TimelineHeaderBytes || len(tl.WorkingTree.Files) == 0 || len(tl.Items) < 2 || tl.Next == "" {
		t.Fatalf("header %v, %d items, next %q", tl.WorkingTree != nil, len(tl.Items), tl.Next)
	}
}

// ---- R787-FIX-2 ---------------------------------------------------------------------------------------------

// #795 F1 (P2): the 512 KiB cap is on the MARSHALED page. JSON escapes a control byte to six bytes and "<", ">", "&" to six
// too, so raw byte caps are not enough: the header and every item are bounded after marshaling.
func TestTheMarshaledPageNeverExceedsTheCapWhateverTheBytes(t *testing.T) {
	ctrl := strings.Repeat("\x01", 1024)
	var files []DiffFile
	for i := 0; i < 100; i++ {
		files = append(files, DiffFile{Path: ctrl, HasPath: true, Status: "modified"})
	}
	// one message whose parts are all escape-heavy: 50 parts x 8 KiB of "<" (64 KiB raw per item, ~390 KiB marshaled)
	parts := make([]PartLine, 50)
	for i := range parts {
		parts[i] = PartLine{ID: fmt.Sprintf("p%d", i), Type: "text", Text: strings.Repeat("<", TimelineTextBytes), Title: strings.Repeat("\x02", 600)}
	}
	diffs := make([]DiffLine, 100)
	for i := range diffs {
		diffs[i] = DiffLine{File: strings.Repeat("\x01", 2000)}
	}
	fn := &fakeNative{}
	for i := 1; i <= 6; i++ {
		m := nmsg(i, i, "assistant")
		m.Item = NewMessageItem(nil, "assistant", parts, "changes", diffs)
		fn.msgs = append(fn.msgs, m)
	}
	in := baseIn()
	in.Native = fn
	in.WorkingTree = func(context.Context) (DiffResult, error) { return DiffResult{Files: files}, nil }
	for _, limit := range []int{1, 3, 100} {
		before := ""
		for page := 0; page < 20; page++ {
			tl := build(t, in, before, limit)
			b, _ := json.Marshal(tl)
			if len(b) > TimelinePageBytes {
				t.Fatalf("limit %d page %d is %d bytes (cap %d)", limit, page, len(b), TimelinePageBytes)
			}
			if len(tl.Items) == 0 && tl.Next != "" {
				t.Fatalf("limit %d page %d: an empty page with a cursor never advances", limit, page)
			}
			if page == 0 && tl.WorkingTree != nil {
				hb, _ := json.Marshal(tl.WorkingTree)
				if len(hb) > TimelineHeaderBytes {
					t.Fatalf("the marshaled header is %d bytes (max %d)", len(hb), TimelineHeaderBytes)
				}
			}
			if tl.Next == "" {
				break
			}
			before = tl.Next
		}
	}
	// an item of ANY kind that is oversized after marshaling is replaced by a marker, never emitted whole
	huge := ExecutionPos{Index: 1, Execution: Execution{ID: strings.Repeat("\x01", 400_000), State: "running", Started: at(1), Updated: at(2)}}
	in2 := baseIn()
	in2.Executions = []ExecutionPos{huge}
	tl := build(t, in2, "", 10)
	b, _ := json.Marshal(tl)
	if len(b) > TimelinePageBytes || len(tl.Items) != 1 || tl.Items[0].Note == "" {
		t.Fatalf("an oversized item: %d bytes, %d items, note %q", len(b), len(tl.Items), tl.Items[0].Note)
	}
}

// #796 P3-5: every string of a part line is capped, not only Text and Title.
func TestEveryPartLineFieldIsCapped(t *testing.T) {
	long := strings.Repeat("z", 5_000_000)
	m := NewMessageItem(nil, "assistant", []PartLine{{ID: long, Type: long, Tool: long, Status: long, Title: long, Text: long}}, long, []DiffLine{{File: long}})
	b, _ := json.Marshal(m)
	if len(b) > 64<<10 {
		t.Fatalf("one capped message item is %d bytes", len(b))
	}
	// the part is KEPT with every field cut to its own cap (not merely dropped by the marshaled-size fit)
	if len(m.Parts) != 1 || len(m.Parts[0].ID) > 128 || len(m.Parts[0].Type) > 64 || len(m.Parts[0].Tool) > 128 ||
		len(m.Parts[0].Status) > 64 || len(m.Parts[0].Title) > 512 || len(m.DiffState) > 32 || len(m.Diffs[0].File) > 1024 {
		t.Fatalf("a part field escaped its cap: %d %d %d %d", len(m.Parts[0].ID), len(m.Parts[0].Type), len(m.Parts[0].Tool), len(m.Parts[0].Status))
	}
}

// the marshaled fit keeps as much of an escape-heavy message as fits, with a marker, instead of replacing it by the generic
// "too large" item.
func TestAnEscapeHeavyMessageIsFittedNotReplaced(t *testing.T) {
	parts := make([]PartLine, 8)
	for i := range parts {
		parts[i] = PartLine{ID: fmt.Sprintf("p%d", i), Type: "text", Text: strings.Repeat("<", TimelineTextBytes)} // ~48 KiB marshaled each
	}
	m := NewMessageItem(nil, "assistant", parts, "", nil)
	b, _ := json.Marshal(m)
	if len(b) > TimelineItemMarshaledBytes || !m.Truncated || len(m.Parts) == 0 || len(m.Parts) >= 8 || m.PartsMore+len(m.Parts) != 8 {
		t.Fatalf("fit: %d bytes, truncated %v, %d parts shown, %d more", len(b), m.Truncated, len(m.Parts), m.PartsMore)
	}
}

// the page keeps a reserve for its cursor and notes: 16 items that fill the item budget exactly plus a 17th leave a page
// (items, header, cursor, envelope) that is still under the cap.
func TestThePageKeepsAReserveForItsCursor(t *testing.T) {
	mk := func(n, textLen int) NativeMessage {
		m := nmsg(n, n, "assistant")
		m.Item = MessageItem{Role: "assistant", Parts: []PartLine{{ID: "p", Type: "text", Text: strings.Repeat("a", textLen)}}}
		return m
	}
	// measure the real marshaled size of one such item through the engine, then size 16 of them to sum to just under the cap
	probeIn := baseIn()
	probeIn.Native = &fakeNative{msgs: []NativeMessage{mk(1, 1000)}}
	one := build(t, probeIn, "", 10)
	overhead := itemSize(one.Items[0]) - 1000
	target := (TimelinePageBytes - 100) / 16
	fn := &fakeNative{}
	for i := 1; i <= 17; i++ {
		fn.msgs = append(fn.msgs, mk(i, target-overhead))
	}
	in := baseIn()
	in.Native = fn
	tl := build(t, in, "", 100)
	b, _ := json.Marshal(tl)
	if len(tl.Items) != 16 && len(tl.Items) != 15 {
		t.Fatalf("calibration: %d items on the page", len(tl.Items))
	}
	if len(b) > TimelinePageBytes || tl.Next == "" {
		t.Fatalf("page of %d items is %d bytes (cap %d), next %q", len(tl.Items), len(b), TimelinePageBytes, tl.Next)
	}
}

// #796 P3-3: `lo` validation.
func TestAHostileLoIsRefused(t *testing.T) {
	in := baseIn()
	in.Audit = []AuditEntry{auditE(1, 1), auditE(2, 2), auditE(3, 3)}
	in.Native = &fakeNative{msgs: manyMessages(3)}
	p1 := build(t, in, "", 1)
	raw, _ := base64.RawURLEncoding.DecodeString(p1.Next)
	mutate := func(src, v string) string {
		var tok struct {
			G string                    `json:"g"`
			S map[string]map[string]any `json:"s"`
		}
		_ = json.Unmarshal(raw, &tok)
		tok.S[src]["lo"] = v
		b, _ := json.Marshal(tok)
		return base64.RawURLEncoding.EncodeToString(b)
	}
	for name, tok := range map[string]string{
		"lo on the native source":    mutate(SourceNative, "1"),
		"lo on the execution source": mutate(SourceExecution, "1"),
		"lo not numeric":             mutate(SourceAudit, "abc"),
		"lo overflowing":             mutate(SourceAudit, "99999999999999999999"),
	} {
		if _, err := BuildTimeline(context.Background(), in, TimelinePage{Before: tok}); !errors.Is(err, ErrBadCursor) {
			t.Errorf("%s: err = %v, want ErrBadCursor", name, err)
		}
	}
}

// #795 P3-2 / #796 P3-4: a native source that says its history is incomplete is shown with an explicit marker.
func TestAnIncompleteNativeSourceIsMarked(t *testing.T) {
	in := baseIn()
	in.Native = &fakeNative{msgs: manyMessages(3)}
	in.NativeIncomplete = "history incomplete: only the newest part of the stored history was read"
	tl := build(t, in, "", 10)
	if tl.Incomplete[SourceNative] == "" || len(tl.Items) != 3 {
		t.Fatalf("incomplete = %v, items %d", tl.Incomplete, len(tl.Items))
	}
	in.NativeIncomplete = ""
	if tl := build(t, in, "", 10); len(tl.Incomplete) != 0 {
		t.Fatalf("a complete history is marked: %v", tl.Incomplete)
	}
}
