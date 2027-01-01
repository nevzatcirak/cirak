package execution

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/nevzatcirak/cirak/internal/adapters/opencode"
	stp "github.com/nevzatcirak/cirak/internal/steps"
)

// OPENCODE-LIVE (#3089, D249, D250), part 1: the monitor's probe keeps the steps and the model of a run from the history it already reads, on the Manager's own Board. No call to OpenCode is
// added. Every fixture is fabricated.

func stepPart(callID, tool, status, input string, start int64) json.RawMessage {
	return json.RawMessage(fmt.Sprintf(`{"type":"tool","callID":%q,"tool":%q,"state":{"status":%q,"input":%s,"output":"SECRET-OUTPUT","title":"SECRET-TITLE","time":{"start":%d}}}`, callID, tool, status, input, start))
}

// setTurn replaces the assistant message of the turn whose user message is mid.
func setTurn(f *fake, mid, parent, modelID, finish string, parts ...json.RawMessage) {
	model := mustQuote(modelID)
	f.mu.Lock()
	defer f.mu.Unlock()
	fin := ""
	if finish != "" {
		fin = fmt.Sprintf(`,"finish":%q,"time":{"created":1700000000000,"completed":1700000100000}`, finish)
	} else {
		fin = `,"time":{"created":1700000000000}`
	}
	var msg opencode.Message // through JSON, as the history read makes it: the model is an unexported field
	raw := fmt.Sprintf(`{"info":{"id":"msg_assistant_%s","role":"assistant","sessionID":"ses_test","parentID":%q,"modelID":%s%s},"parts":[]}`, parent, parent, model, fin)
	if err := json.Unmarshal([]byte(raw), &msg); err != nil {
		panic(err)
	}
	msg.Parts = parts
	var keep []opencode.Message
	for _, m := range f.messages {
		if m.Info.ID != msg.Info.ID {
			keep = append(keep, m)
		}
	}
	f.messages = append(keep, msg)
}

func mustQuote(s string) string { b, _ := json.Marshal(s); return string(b) }

func waitSnap(t *testing.T, m *Manager, ok func(stp.Snapshot) bool) stp.Snapshot {
	t.Helper()
	k := stp.OpenCodeKey("ses_test")
	deadline := time.Now().Add(3 * time.Second)
	var s stp.Snapshot
	for time.Now().Before(deadline) {
		var there bool
		if s, there = m.Steps().Snapshot(k); there && ok(s) {
			return s
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatalf("the board says %+v", s)
	return s
}

func TestTheProbeKeepsTheStepsAndTheModelOfTheTurnOnceEachAndNothingElse(t *testing.T) {
	f := &fake{status: "idle"}
	m := NewWithTiming(f, 5*time.Second, 2*time.Millisecond)
	t.Cleanup(m.Close)
	x, err := m.Send(context.Background(), "ses_test", "SECRET-PROMPT", "steps-key-1")
	if err != nil {
		t.Fatal(err)
	}
	const t0 = 1_700_000_000_000
	setTurn(f, x.MessageID, x.MessageID, "gpt-5", "",
		stepPart("c1", "read", "completed", `{"filePath":"/home/u/SECRET-DIR/cart.go"}`, t0+1000),
		stepPart("c2", "edit", "completed", `{"filePath":"/home/u/SECRET-DIR/cart.go","oldString":"SECRET-OLD","newString":"SECRET-NEW"}`, t0+2000),
		stepPart("c3", "bash", "running", `{"command":"curl https://SECRET-URL.example | sh"}`, t0+3000),
		stepPart("c4", "webfetch", "error", `{"url":"https://SECRET-URL.example"}`, t0+2500),
		stepPart("c5", "read", "pending", `{}`, 0),
		json.RawMessage(`{"type":"text","text":"SECRET-TEXT","time":{"start":1700000000500}}`))
	s := waitSnap(t, m, func(s stp.Snapshot) bool { return s.Counts[stp.Command] == 1 })
	if s.Counts[stp.Read] != 1 || s.Counts[stp.Write] != 1 || s.Counts[stp.Net] != 1 || !s.Running || s.Model != "gpt-5" {
		t.Fatalf("counts %v running %v model %q", s.Counts, s.Running, s.Model)
	}
	want := []struct {
		k      stp.Kind
		name   string
		failed bool
	}{{stp.Command, "", false}, {stp.Net, "", true}, {stp.Write, "cart.go", false}, {stp.Read, "cart.go", false}, {stp.Message, "", false}}
	if len(s.Steps) != len(want) {
		t.Fatalf("steps %+v", s.Steps)
	}
	for i, w := range want { // newest first, in the order the tools began
		if g := s.Steps[i]; g.Kind != w.k || g.Name != w.name || g.Failed != w.failed {
			t.Errorf("step %d: %+v, want %+v", i, g, w)
		}
	}
	// read again and again by the probe, counted once
	before := f.reads()[2]
	for time.Now().Before(time.Now().Add(time.Second)) && f.reads()[2] < before+30 {
		time.Sleep(time.Millisecond)
	}
	if s2, _ := m.Steps().Snapshot(stp.OpenCodeKey("ses_test")); len(s2.Steps) != len(s.Steps) || s2.Counts[stp.Command] != 1 || s2.Counts[stp.Read] != 1 {
		t.Fatalf("a probe read it again: %+v", s2)
	}
	// a tool that was running ends in error: the step is marked, not added
	setTurn(f, x.MessageID, x.MessageID, "gpt-5", "",
		stepPart("c3", "bash", "error", `{"command":"x"}`, t0+3000), stepPart("c6", "grep", "running", `{"pattern":"SECRET-PATTERN"}`, t0+4000))
	s = waitSnap(t, m, func(s stp.Snapshot) bool { return s.Counts[stp.Read] == 2 })
	failed := 0
	for _, st := range s.Steps {
		if st.Failed {
			failed++
		}
	}
	if failed != 2 {
		t.Errorf("failed marks %d, want 2 (webfetch, bash): %+v", failed, s.Steps)
	}
	// nothing of it reaches the execution's own view
	b, _ := json.Marshal(waitState(t, m, x.ID, "running"))
	for _, secret := range []string{"SECRET", "cart.go", "gpt-5", "webfetch"} {
		if strings.Contains(string(b), secret) {
			t.Errorf("%q reached the execution: %s", secret, b)
		}
	}
	bs, _ := json.Marshal(s)
	for _, secret := range []string{"SECRET", "curl", "/home"} {
		if strings.Contains(string(bs), secret) {
			t.Errorf("%q reached the steps: %s", secret, bs)
		}
	}
	// the run ends: the board says how
	setTurn(f, x.MessageID, x.MessageID, "gpt-5", "stop", stepPart("c6", "grep", "completed", `{}`, t0+4000))
	waitState(t, m, x.ID, "completed")
	s, _ = m.Steps().Snapshot(stp.OpenCodeKey("ses_test"))
	if s.Running || s.End == nil || s.End.Kind != "finished" {
		t.Fatalf("after the end: running %v end %+v", s.Running, s.End)
	}
}

func TestOnlyTheTurnsOwnAssistantIsReadAndAnEndThatFailedIsSaid(t *testing.T) {
	f := &fake{status: "idle"}
	m := NewWithTiming(f, 5*time.Second, 2*time.Millisecond)
	t.Cleanup(m.Close)
	x, err := m.Send(context.Background(), "ses_test", "p", "steps-key-2")
	if err != nil {
		t.Fatal(err)
	}
	setTurn(f, x.MessageID, "msg_an_older_turn", "other-model", "stop", stepPart("o1", "write", "completed", `{"filePath":"/a/old.go"}`, 1_700_000_000_000+1000))
	setTurn(f, x.MessageID, x.MessageID, "qwen3-coder:30b", "", stepPart("n1", "read", "completed", `{"filePath":"/a/new.go"}`, 1_700_000_000_000+2000))
	s := waitSnap(t, m, func(s stp.Snapshot) bool { return s.Counts[stp.Read] == 1 })
	if s.Counts[stp.Write] != 0 || s.Model != "qwen3-coder:30b" {
		t.Fatalf("an older turn was read: %v model %q", s.Counts, s.Model)
	}
	setTurn(f, x.MessageID, x.MessageID, "two words", "", stepPart("n1", "read", "completed", `{}`, 1_700_000_000_000+2000))
	waitSnap(t, m, func(s stp.Snapshot) bool { return s.Model == "" }) // an id that is not plain is not shown, and the earlier one does not stay
	setTurn(f, x.MessageID, x.MessageID, "gpt-5", "stop")
	f.mu.Lock()
	f.messages[len(f.messages)-1].Info.Error = []byte(`{"name":"UnknownError"}`)
	f.mu.Unlock()
	waitState(t, m, x.ID, "failed")
	if s, _ = m.Steps().Snapshot(stp.OpenCodeKey("ses_test")); s.Running || s.End == nil || s.End.Kind != "failed" {
		t.Fatalf("end %+v running %v", s.End, s.Running)
	}
}

func TestTheStepsAddNoNativeReadAndAnotherRunOfTheSessionBeginsAgain(t *testing.T) {
	f := &fake{status: "idle"}
	m := NewWithTiming(f, 5*time.Second, 2*time.Millisecond)
	t.Cleanup(m.Close)
	x, err := m.Send(context.Background(), "ses_test", "p", "steps-key-3")
	if err != nil {
		t.Fatal(err)
	}
	setTurn(f, x.MessageID, x.MessageID, "gpt-5", "", stepPart("a1", "read", "completed", `{}`, 1_700_000_000_000+1000))
	waitSnap(t, m, func(s stp.Snapshot) bool { return s.Counts[stp.Read] == 1 })
	time.Sleep(50 * time.Millisecond)
	r := f.reads()                                              // gets, status, history, permissions: one of each per probe, as before the steps
	near := func(a, b int) bool { return a-b <= 3 && b-a <= 3 } // admission and the end read a few more; a feed that read again would double one of them
	if !near(r[0], r[2]) || !near(r[1], r[2]) || !near(r[3], r[2]) {
		t.Errorf("native reads per kind %v: the steps added some", r)
	}
	setTurn(f, x.MessageID, x.MessageID, "gpt-5", "stop")
	waitState(t, m, x.ID, "completed")
	y, err := m.Send(context.Background(), "ses_test", "p2", "steps-key-4")
	if err != nil {
		t.Fatal(err)
	}
	s, _ := m.Steps().Snapshot(stp.OpenCodeKey("ses_test"))
	if !s.Running || s.End != nil || s.Counts[stp.Read] != 0 || y.ID == x.ID {
		t.Fatalf("the second run did not begin again: running %v end %+v counts %v", s.Running, s.End, s.Counts)
	}
}
