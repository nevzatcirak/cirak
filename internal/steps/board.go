package steps

import (
	"context"
	"regexp"
	"sync"
	"time"
)

// TailBytes is the most bytes of the end of a session's record read to find the latest steps of an agent the Board has not seen: one read, once.
const TailBytes = 256 << 10

var uuidShape = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

const (
	// MaxSteps is the most steps kept for one agent.
	MaxSteps = 40
	// MaxAgents bounds the agents a Board holds; the one touched longest ago goes first.
	MaxAgents  = 512
	maxPending = 128
)

// Step is one thing an agent did. Thread is "main" or "helper" (a subagent). Nothing else of the record is kept.
type Step struct {
	Kind   Kind      `json:"kind"`
	At     time.Time `json:"at"`
	Name   string    `json:"name,omitempty"`
	Failed bool      `json:"failed,omitempty"`
	Thread string    `json:"thread"`
	seq    uint64
}

// End is how the agent's last run ended: Kind is finished, limit (Limit says which: turns, time or budget), failed, interrupted, restart (cut by a restart) or unknown.
type End struct {
	Kind  string    `json:"kind"`
	Limit string    `json:"limit,omitempty"`
	At    time.Time `json:"at"`
}

// EndOf is the end of a run from the run's state and the Bridge's own stop reason.
func EndOf(state, stopReason string) End {
	switch stopReason {
	case "limit_turns":
		return End{Kind: "limit", Limit: "turns"}
	case "limit_budget":
		return End{Kind: "limit", Limit: "budget"}
	case "limit_time":
		return End{Kind: "limit", Limit: "time"}
	}
	switch state {
	case "completed":
		return End{Kind: "finished"}
	case "interrupted":
		return End{Kind: "interrupted"}
	case "failed":
		return End{Kind: "failed"}
	}
	return End{Kind: "unknown"}
}

// Snapshot is a copy of what is known of one agent: nothing in it is shared with the Board.
type Snapshot struct {
	Running bool
	Steps   []Step // newest first, at most MaxSteps
	Counts  map[Kind]int
	Current *Step     // the newest step while the agent works
	Since   time.Time // when the current step began
	End     *End      // the last end of a run that finished
	Model   string    // short and readable; "" when the run's own records did not name one
	// TestsFailed (LIVE-3, #3003 item 2) says tests failed and have not passed since, however many steps came after, in this run or an earlier one: a failed test makes it true, and only the
	// newest test ending well makes it false again (LIVE-NITS, #3100 item 6), not its start: a result that does not say is_error true (D252).
	TestsFailed bool
}

type agent struct {
	steps   []Step // oldest first
	counts  map[Kind]int
	running bool
	end     *End
	model   string
	pending map[string]uint64
	seq     uint64
	testSeq uint64 // the newest test step (LIVE-3), and whether tests failed and have not ended well since
	testBad bool
	touched uint64
}

// Board holds the last steps of each agent, in memory, for as long as the Bridge runs. It is safe for many writers.
type Board struct {
	mu      sync.Mutex
	seeding map[string]chan struct{} // agents whose record is being read now (FIX-3035 P3-5)
	m       map[string]*agent
	clock   uint64
	tailer  func(uuid string, maxBytes int64) (Tail, error)
}

// NewBoard returns an empty Board.
func NewBoard() *Board { return &Board{m: map[string]*agent{}} }

// Len is the number of agents held.
func (b *Board) Len() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return len(b.m)
}

// get returns the agent of key, made when it is not there, and makes room first. Caller holds mu.
func (b *Board) get(key string) *agent {
	b.clock++
	a, ok := b.m[key]
	if !ok {
		if len(b.m) >= MaxAgents {
			var old string
			var oldAt uint64
			for k, v := range b.m {
				if old == "" || v.touched < oldAt {
					old, oldAt = k, v.touched
				}
			}
			delete(b.m, old)
		}
		a = &agent{counts: map[Kind]int{}, pending: map[string]uint64{}}
		b.m[key] = a
	}
	a.touched = b.clock
	return a
}

// Begin says a run of the agent starts: its counters begin again, its last end is gone, the run's model is not known yet. The steps of earlier runs stay as older steps.
func (b *Board) Begin(key string, at time.Time) {
	b.mu.Lock()
	defer b.mu.Unlock()
	a := b.get(key)
	a.counts, a.running, a.end, a.model = map[Kind]int{}, true, nil, ""
	a.add("", Message, "", false, at)
}

// Add records one step. id is the tool use's id, so that a failed result can mark it ("" for a step that has none).
func (b *Board) Add(key, id string, kind Kind, name string, helper bool, at time.Time) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.get(key).add(id, kind, name, helper, at)
}

func (a *agent) add(id string, kind Kind, name string, helper bool, at time.Time) {
	a.seq++
	th := "main"
	if helper {
		th = "helper"
	}
	a.steps = append(a.steps, Step{Kind: kind, At: at, Name: name, Thread: th, seq: a.seq})
	if len(a.steps) > MaxSteps {
		a.steps = append(a.steps[:0:0], a.steps[len(a.steps)-MaxSteps:]...)
	}
	a.counts[kind]++
	if kind == Test {
		a.testSeq = a.seq // the red stays while it runs: only its good end takes it away (Pass)
	}
	if id != "" {
		if len(a.pending) >= maxPending {
			a.pending = map[string]uint64{}
		}
		a.pending[id] = a.seq
	}
}

// Fail marks the step of tool use id as failed; an id it does not know changes nothing.
func (b *Board) Fail(key, id string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	a, ok := b.m[key]
	if !ok {
		return
	}
	a.fail(id)
}

func (a *agent) fail(id string) {
	seq, ok := a.pending[id]
	if !ok {
		return
	}
	delete(a.pending, id)
	if seq == a.testSeq {
		a.testBad = true
	}
	for i := range a.steps {
		if a.steps[i].seq == seq {
			a.steps[i].Failed = true
		}
	}
}

// Pass marks the tool use id as ended well (its result did not say is_error true, D252); when it is the newest test, tests have passed. An id it does not know changes nothing.
func (b *Board) Pass(key, id string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	a, ok := b.m[key]
	if !ok {
		return
	}
	seq, ok := a.pending[id]
	if !ok {
		return
	}
	delete(a.pending, id)
	if seq == a.testSeq {
		a.testBad = false
	}
}

// SetModel keeps the model the run's own records named, in short form; an id that cannot be read keeps nothing.
func (b *Board) SetModel(key, id string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.get(key).model = ShortModel(id)
}

// Finish says the run ended, and how.
func (b *Board) Finish(key string, e End, at time.Time) {
	b.mu.Lock()
	defer b.mu.Unlock()
	a := b.get(key)
	e.At = at
	a.running, a.end = false, &e
}

// Snapshot is what is known of the agent; ok is false when the Board has never heard of it.
func (b *Board) Snapshot(key string) (Snapshot, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	a, ok := b.m[key]
	if !ok {
		return Snapshot{}, false
	}
	s := Snapshot{Running: a.running, Model: a.model, Counts: map[Kind]int{}, TestsFailed: a.testBad}
	for k, n := range a.counts {
		s.Counts[k] = n
	}
	for i := len(a.steps) - 1; i >= 0; i-- {
		s.Steps = append(s.Steps, a.steps[i])
	}
	if a.running && len(s.Steps) > 0 {
		c := s.Steps[0]
		s.Current, s.Since = &c, c.At
	}
	if a.end != nil {
		e := *a.end
		s.End = &e
	}
	return s, true
}

// Seed gives an agent the Board has never heard of what its record says (after a restart, or for an agent that finished). An agent already known is left as it is, so the record is read once.
func (b *Board) Seed(key string, t Tail) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if _, ok := b.m[key]; ok {
		return
	}
	a := b.get(key)
	a.model, a.end = t.Model, t.End
	for _, s := range t.Steps {
		a.add(s.id, s.Kind, s.Name, s.Thread == "helper", s.At)
		if s.Failed {
			a.steps[len(a.steps)-1].Failed = true
		}
		if s.Kind == Test && (s.Failed || s.passed) { // add made this step the newest test; one with no result yet changes nothing
			a.testBad = s.Failed
		}
	}
	a.counts = map[Kind]int{}
	for k, n := range t.Counts {
		a.counts[k] = n
	}
}

// SetTailer says how the end of a session's record is read (claudecode.Store.TailSteps); without it the Board knows only what it saw.
func (b *Board) SetTailer(f func(uuid string, maxBytes int64) (Tail, error)) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.tailer = f
}

// AgentLive is what is known of the agent called agent in workspace ws, whose newest session is session. An agent the Board has not seen gets what the end of its session's record says, read once (the
// Board then knows it, even when the record says nothing or cannot be read, so a poll does not read it again). ok is false when nothing is known and nothing can be read.
func (b *Board) AgentLive(ctx context.Context, ws, agent, session string) (Snapshot, bool) {
	key := AgentKey(ws, agent)
	if key == "" {
		return Snapshot{}, false
	}
	if s, ok := b.Snapshot(key); ok {
		return s, true
	}
	b.mu.Lock()
	f := b.tailer
	if f == nil || !uuidShape.MatchString(session) {
		b.mu.Unlock()
		return Snapshot{}, false
	}
	if ch, busy := b.seeding[key]; busy { // FIX-3035 P3-5: a poll that finds the agent's record being read waits for that read; the record is read once, not once per poll in flight
		b.mu.Unlock()
		select {
		case <-ch:
		case <-ctx.Done():
			return Snapshot{}, false
		}
		return b.Snapshot(key)
	}
	if b.seeding == nil {
		b.seeding = map[string]chan struct{}{}
	}
	ch := make(chan struct{})
	b.seeding[key] = ch
	b.mu.Unlock()
	defer func() {
		b.mu.Lock()
		delete(b.seeding, key)
		b.mu.Unlock()
		close(ch)
	}()
	if s, ok := b.Snapshot(key); ok { // seeded between the first look and the claim
		return s, true
	}
	t, err := f(session, TailBytes)
	if err != nil {
		t = Tail{}
	}
	b.Seed(key, t)
	return b.Snapshot(key)
}
