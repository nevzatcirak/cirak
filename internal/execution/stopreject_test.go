package execution

import (
	"context"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/nevzatcirak/cirak/internal/adapters/opencode"
)

// ASK-STUCK (#3217): the questions of a session that nobody can answer are refused by the stop, before the abort, each audited; a refusal that fails never stops the stop.

// ReplyPermission makes the fake able to refuse a question itself (the runner is the replier when the relay installs none): the request leaves the pending list like a real reject.
func (f *fake) ReplyPermission(_ context.Context, session, directory, id, reply string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, "reply:"+reply)
	f.replied = append(f.replied, [2]string{id, reply})
	if f.replyErr != nil {
		return f.replyErr
	}
	var rest []opencode.Permission
	for _, p := range f.permissionList {
		if p.ID != id {
			rest = append(rest, p)
		}
	}
	f.permissionList = rest
	if len(rest) == 0 {
		f.permissionList, f.permission = nil, false
	}
	return nil
}

func askRun(t *testing.T, list []opencode.Permission, body func(f *fake, m *Manager, id string)) {
	t.Helper()
	ocRun(t, LivenessConfig{}, func(f *fake, m *Manager, id string) {
		locked(f, func() { f.permission, f.permissionList = true, list })
		time.Sleep(3 * time.Second)
		synctest.Wait()
		if got := ocGet(t, m, id); got.State != "waiting_for_permission" {
			t.Fatalf("the fixture is not waiting for a permission: %+v", got)
		}
		body(f, m, id)
	})
}

var oneAsk = []opencode.Permission{{ID: "per_askstuck001", SessionID: "ses_test"}}

func TestAStopRefusesTheQuestionsOfItsSessionBeforeTheAbortAndAuditsEach(t *testing.T) {
	for name, withRelay := range map[string]bool{"relay off (the runner replies)": false, "relay on (the installed replier)": true} {
		t.Run(name, func(t *testing.T) {
			askRun(t, []opencode.Permission{{ID: "per_askstuck001", SessionID: "ses_test"}, {ID: "per_otherses01", SessionID: "ses_other"}, {ID: "per_askstuck002", SessionID: "ses_test"}}, func(f *fake, m *Manager, id string) {
				ev := &events{}
				rep, aw := &replierFake{ev: ev}, &attemptFake{ev: ev}
				if withRelay {
					m.SetPermissionReplier(rep)
					m.SetAttemptWriter(aw)
				}
				if _, err := m.Interrupt(context.Background(), id); err != nil {
					t.Fatal(err)
				}
				var ids []string
				if withRelay {
					for _, c := range rep.calls() {
						if c[2] != "reject" || c[0] != "ses_test" {
							t.Errorf("a reply that is not a refusal of this session: %v", c)
						}
						ids = append(ids, c[1])
					}
					if n := len(aw.phaseLines("result")); n != 2 || len(aw.lines) != 2 {
						t.Errorf("attempt lines %d, result lines %d, want 2 and 2", len(aw.lines), n)
					}
					for _, l := range aw.lines {
						if l["policy_rule"] != "stop_rejects_pending" || l["decision"] != "reject" || l["execution_id"] != id {
							t.Errorf("attempt line %v", l)
						}
					}
					if ev.count("attempt") != 2 || ev.snapshot()[0] != "attempt" || ev.snapshot()[1] != "native:reject" {
						t.Errorf("the attempt line does not come before the native write: %v", ev.snapshot())
					}
				} else {
					for _, r := range f.replied {
						if r[1] != "reject" {
							t.Errorf("a reply that is not a refusal: %v", r)
						}
						ids = append(ids, r[0])
					}
				}
				if strings.Join(ids, ",") != "per_askstuck001,per_askstuck002" {
					t.Errorf("refused %v: the other session's question must stay, this one's both go", ids)
				}
				if f.aborts != 1 {
					t.Errorf("aborts %d", f.aborts)
				}
				if !withRelay {
					for i, c := range f.calls {
						if c == "abort" && i == 0 {
							t.Errorf("the abort came before the refusals: %v", f.calls)
						}
					}
				}
			})
		})
	}
}

func TestASecondStopRefusesTheQuestionTheFirstOneLeftBehind(t *testing.T) {
	askRun(t, oneAsk, func(f *fake, m *Manager, id string) {
		locked(f, func() { f.replyErr = context.DeadlineExceeded }) // the first stop's refusal did not go through
		if _, err := m.Interrupt(context.Background(), id); err != nil {
			t.Fatalf("a refusal that fails stopped the stop: %v", err)
		}
		if f.aborts != 1 {
			t.Fatalf("the abort did not go on after a failed refusal: %d", f.aborts)
		}
		locked(f, func() { f.replyErr = nil })
		if _, err := m.Interrupt(context.Background(), id); err != nil {
			t.Fatal(err)
		}
		if f.aborts != 1 || len(f.replied) != 2 || len(f.permissionList) != 0 {
			t.Errorf("the second stop did not refuse what was left: aborts %d replies %v pending %v", f.aborts, f.replied, f.permissionList)
		}
	})
}

func TestAStopRefusesNothingWhenThereIsNothingToRefuseOrNoLineCanBeWritten(t *testing.T) {
	ocRun(t, LivenessConfig{}, func(f *fake, m *Manager, id string) { // nothing pending
		if _, err := m.Interrupt(context.Background(), id); err != nil || len(f.replied) != 0 || f.aborts != 1 {
			t.Fatalf("nothing pending: %v replies %v aborts %d", err, f.replied, f.aborts)
		}
	})
	askRun(t, oneAsk, func(f *fake, m *Manager, id string) { // the journal is not available: no line, no native write, and still the abort
		ev := &events{}
		aw := &attemptFake{ev: ev}
		aw.latch()
		m.SetAttemptWriter(aw)
		if _, err := m.Interrupt(context.Background(), id); err != nil || len(f.replied) != 0 || f.aborts != 1 {
			t.Fatalf("no journal: %v replies %v aborts %d", err, f.replied, f.aborts)
		}
	})
	askRun(t, []opencode.Permission{{ID: "not-an-id", SessionID: "ses_test"}, {SessionID: "ses_test"}}, func(f *fake, m *Manager, id string) { // an id that is not a native id is never sent
		if _, err := m.Interrupt(context.Background(), id); err != nil || len(f.replied) != 0 {
			t.Fatalf("bad ids: %v replies %v", err, f.replied)
		}
	})
}

// the status of a run that waits for a question it cannot name says what can be done (ASK-STUCK #3217); a run that does not wait says nothing
func TestTheStatusOfAWaitingRunWithNoVerifiedIdSaysWhatToDo(t *testing.T) {
	askRun(t, oneAsk, func(f *fake, m *Manager, id string) {
		got := ocGet(t, m, id)
		if got.PendingPermission != nil || got.PendingPermissionCount == nil || got.PendingPermissionNote != PendingNotVerifiedNote || !strings.Contains(got.PendingPermissionNote, "interrupt_execution") {
			t.Fatalf("waiting: %+v", got)
		}
		locked(f, func() { f.permission, f.permissionList = false, nil })
		time.Sleep(3 * time.Second)
		synctest.Wait()
		if got := ocGet(t, m, id); got.State == "waiting_for_permission" || got.PendingPermissionNote != "" {
			t.Errorf("the question is gone but the note stays: %+v", got)
		}
	})
}

// a question whose run ended (the stop settled it, the question stayed) does not hold the session for the next prompt: it is refused and audited, then the prompt is admitted; with a question of
// ANOTHER state (the refusal fails) the prompt stays refused as it was
func TestAQuestionOfAFinishedRunDoesNotHoldTheNextPrompt(t *testing.T) {
	askRun(t, oneAsk, func(f *fake, m *Manager, id string) {
		if _, err := m.Interrupt(context.Background(), id); err != nil {
			t.Fatal(err)
		}
		locked(f, func() { f.permission, f.permissionList, f.missing, f.replied = true, oneAsk, true, nil }) // the question is back (it stayed) and the session reads idle/absent
		m.mu.Lock()
		x := m.runs[id]
		delete(m.busy, "ses_test") // the run is over: it holds nothing
		m.mu.Unlock()
		_ = x
		if _, err := m.Send(context.Background(), "ses_test", "next", "ocrun-key-00009"); err != nil {
			t.Fatalf("the question of the finished run held the prompt: %v", err)
		}
		if len(f.replied) != 1 || f.replied[0][1] != "reject" {
			t.Errorf("the orphaned question was not refused: %v", f.replied)
		}
	})
	askRun(t, oneAsk, func(f *fake, m *Manager, id string) {
		m.mu.Lock()
		delete(m.busy, "ses_test")
		m.mu.Unlock()
		locked(f, func() { f.replyErr, f.missing = context.DeadlineExceeded, true })
		if _, err := m.Send(context.Background(), "ses_test", "next", "ocrun-key-00010"); err == nil || !strings.Contains(err.Error(), "permission pending") {
			t.Errorf("a question that cannot be refused must still hold the session: %v", err)
		}
	})
}

// a session with more questions than a person could be waiting on is refused only up to the bound
func TestAStopRefusesAtMostTheBoundOfQuestions(t *testing.T) {
	var many []opencode.Permission
	for i := 0; i < maxStopRejects+4; i++ {
		many = append(many, opencode.Permission{ID: "per_many" + strings.Repeat("a", 3) + string(rune('a'+i)), SessionID: "ses_test"})
	}
	askRun(t, many, func(f *fake, m *Manager, id string) {
		if _, err := m.Interrupt(context.Background(), id); err != nil || len(f.replied) != maxStopRejects {
			t.Fatalf("%v: %d refusals, want %d", err, len(f.replied), maxStopRejects)
		}
	})
}
