package execution

import (
	"context"
	"errors"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

// OC-RUN (#3177, #3175 points 1 and 2): past the window a run is followed until monitor_max unless the looks show it is not alive (several in a row, over the no-progress bound); one bad look
// never ends it. A run whose monitor is over and whose native side is idle or absent with a quiet newest message is settled by interrupt_execution; never while native is busy.

func ocRun(t *testing.T, cfg LivenessConfig, body func(f *fake, m *Manager, id string)) {
	t.Helper()
	synctest.Test(t, func(t *testing.T) {
		f := &fake{status: "idle"}
		m := NewWithLiveness(f, cfg)
		defer m.Close()
		x, err := m.Send(context.Background(), "ses_test", "prompt", "ocrun-key-00001")
		if err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		body(f, m, x.ID)
	})
}

func ocGet(t *testing.T, m *Manager, id string) Execution {
	t.Helper()
	got, err := m.Get(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	return got
}

func TestOneBadLookPastTheWindowNeverEndsTheMonitor(t *testing.T) {
	for name, bad := range map[string]func(f *fake, on bool){
		"a status read that failed": func(f *fake, on bool) {
			locked(f, func() {
				f.readErrStatus = nil
				if on {
					f.readErrStatus = errors.New("busy server")
				}
			})
		},
		"a status list that leaves the session out": func(f *fake, on bool) { locked(f, func() { f.missing = on }) },
		"a history read that failed": func(f *fake, on bool) {
			locked(f, func() {
				f.readErrHistory = nil
				if on {
					f.readErrHistory = errors.New("too large")
				}
			})
		},
	} {
		ocRun(t, LivenessConfig{}, func(f *fake, m *Manager, id string) {
			time.Sleep(6 * time.Minute) // past the 5 minute window, native busy
			bad(f, true)
			time.Sleep(12 * time.Second) // two or three looks
			bad(f, false)
			time.Sleep(4 * time.Minute) // longer than the bound: a streak that was not cleared would end the monitor by now
			synctest.Wait()
			got := ocGet(t, m, id)
			if got.State != "running" || got.MonitorEndedAt != nil || got.Unresolved != nil {
				t.Errorf("%s: after one bad look the run is %q (monitor ended %v, unresolved %+v)", name, got.State, got.MonitorEndedAt, got.Unresolved)
			}
		})
	}
}

func TestANativeSideThatStaysQuietForTheNoProgressBoundEndsTheMonitorNotBefore(t *testing.T) {
	ocRun(t, LivenessConfig{}, func(f *fake, m *Manager, id string) {
		time.Sleep(6 * time.Minute)
		locked(f, func() { f.missing = true }) // native leaves the session out and nothing is written
		time.Sleep(90 * time.Second)
		synctest.Wait()
		if got := ocGet(t, m, id); got.MonitorEndedAt != nil {
			t.Fatalf("the monitor ended after 90 s of quiet, under the no-progress bound of %v: %+v", defaultStallThreshold, got)
		}
		time.Sleep(90 * time.Second)
		synctest.Wait()
		got := ocGet(t, m, id)
		if got.MonitorEndedAt == nil || got.State != "unknown" || got.Unresolved == nil || got.Unresolved.Reason != "MONITOR_EXPIRED" {
			t.Fatalf("after 3 minutes of quiet: %+v", got)
		}
		if held, _ := m.SessionGuard("ses_test"); !held {
			t.Fatal("the guard of an unknown run was released by the monitor")
		}
	})
}

func TestAQuietLookWhereTheNewestMessageMovedOnIsProgress(t *testing.T) {
	ocRun(t, LivenessConfig{}, func(f *fake, m *Manager, id string) {
		time.Sleep(6 * time.Minute)
		locked(f, func() { f.missing = true })
		for i := 0; i < 8; i++ { // eight minutes: the messages keep being written to
			assistant(f, f.mid, ms(time.Now()), 0, "", "")
			time.Sleep(time.Minute)
		}
		synctest.Wait()
		if got := ocGet(t, m, id); got.MonitorEndedAt != nil {
			t.Fatalf("the monitor ended while messages were written: %+v", got)
		}
	})
}

// a run whose monitor is over: cap of 10 minutes reached while native was busy, then native says absent
func ocEnded(t *testing.T, body func(f *fake, m *Manager, id string)) {
	t.Helper()
	ocRun(t, LivenessConfig{MonitorMaxS: 600}, func(f *fake, m *Manager, id string) {
		assistant(f, f.mid, ms(time.Now()), 0, "", "") // an assistant message never completed
		time.Sleep(11 * time.Minute)
		synctest.Wait()
		if got := ocGet(t, m, id); got.MonitorEndedAt == nil || got.State != "unknown" {
			t.Fatalf("the fixture did not reach an ended monitor: %+v", got)
		}
		body(f, m, id)
	})
}

func TestInterruptSettlesARunWhoseMonitorIsOverAndNativeIsAbsentAndQuiet(t *testing.T) {
	ocEnded(t, func(f *fake, m *Manager, id string) {
		locked(f, func() { f.missing = true })
		time.Sleep(3 * time.Minute) // the newest message is older than the no-progress bound
		got, err := m.Interrupt(context.Background(), id)
		if err != nil || got.State != "interrupted" || got.Ended == nil || got.Unresolved != nil {
			t.Fatalf("settle: %+v %v", got, err)
		}
		if held, _ := m.SessionGuard("ses_test"); held {
			t.Fatal("the guard is still held")
		}
		if f.aborts != 0 {
			t.Fatalf("a run with nothing native to abort was aborted %d times", f.aborts)
		}
		if _, err := m.Send(context.Background(), "ses_test", "next", "ocrun-key-00002"); err != nil {
			t.Fatalf("the next prompt is not accepted: %v", err)
		}
	})
}

func TestInterruptDoesNotSettleWhileNativeIsBusyOrTheNewestMessageIsFresh(t *testing.T) {
	ocEnded(t, func(f *fake, m *Manager, id string) { // native still busy: the way it was, an Abort
		got, err := m.Interrupt(context.Background(), id)
		if err != nil || got.State == "interrupted" || f.aborts != 1 {
			t.Fatalf("busy: %+v %v aborts %d", got, err, f.aborts)
		}
	})
	ocEnded(t, func(f *fake, m *Manager, id string) { // absent but written to a moment ago
		locked(f, func() { f.missing = true })
		assistant(f, f.mid, ms(time.Now().Add(-10*time.Second)), 0, "", "")
		got, err := m.Interrupt(context.Background(), id)
		if err != nil || got.State == "interrupted" {
			t.Fatalf("fresh message: %+v %v", got, err)
		}
	})
	ocEnded(t, func(f *fake, m *Manager, id string) { // native says absent but a permission waits
		locked(f, func() { f.missing = true; f.permission = true })
		time.Sleep(3 * time.Minute)
		got, err := m.Interrupt(context.Background(), id)
		if err != nil && got.State == "interrupted" || got.State == "interrupted" {
			t.Fatalf("a permission is waiting: %+v %v", got, err)
		}
	})
	ocEnded(t, func(f *fake, m *Manager, id string) { // a read that fails proves nothing
		locked(f, func() { f.missing = true; f.readErrStatus = errors.New("down") })
		time.Sleep(3 * time.Minute)
		got, err := m.Interrupt(context.Background(), id)
		if err == nil || got.State == "interrupted" {
			t.Fatalf("unreadable: %+v %v", got, err)
		}
	})
}

// a run whose monitor is over and that in truth completed becomes completed (late completion, ADR-011)
func TestARunWhoseMonitorIsOverAndThatCompletedBecomesCompleted(t *testing.T) {
	ocEnded(t, func(f *fake, m *Manager, id string) {
		locked(f, func() {
			f.missing = true
			for i := range f.messages { // the turn's last message was finished in truth
				if f.messages[i].Info.Role == "assistant" {
					f.messages[i].Info.Time.Completed, f.messages[i].Info.Finish = ms(time.Now().Add(-30*time.Second)), "stop"
				}
			}
		})
		time.Sleep(time.Second) // past the cooldown of the last read
		got, err := m.Get(context.Background(), id)
		if err != nil || got.State != "completed" {
			t.Fatalf("%+v %v", got, err)
		}
		if held, _ := m.SessionGuard("ses_test"); held {
			t.Fatal("the guard is still held")
		}
	})
}

// SESSION_BUSY says what to do next: a run whose monitor is over and whose outcome is unknown is retryable through interrupt_execution; send_prompt says until when the run is followed.
func TestSessionBusyOfAnUnknownRunNamesTheWayOutAndSendSaysUntilWhen(t *testing.T) {
	ocEnded(t, func(f *fake, m *Manager, id string) {
		_, err := m.Send(context.Background(), "ses_test", "next", "ocrun-key-00009")
		var e *Error
		if !errors.As(err, &e) || e.Code != "SESSION_BUSY" || !e.Retryable || e.ExecutionID != id || !strings.Contains(e.Message, "interrupt_execution") {
			t.Fatalf("%+v", err)
		}
	})
	ocRun(t, LivenessConfig{}, func(f *fake, m *Manager, id string) { // a run that still works: not retryable, wait or interrupt
		_, err := m.Send(context.Background(), "ses_test", "next", "ocrun-key-00008")
		var e *Error
		if !errors.As(err, &e) || e.Code != "SESSION_BUSY" || e.Retryable || e.ExecutionID != id {
			t.Fatalf("%+v", err)
		}
		got := ocGet(t, m, id)
		if got.MonitorUntil == nil || got.MonitorUntil.Sub(got.Started) != DefaultMonitorMaxS*time.Second {
			t.Fatalf("monitor_until %v from %v", got.MonitorUntil, got.Started)
		}
	})
}

// Reads that keep failing for the whole no-progress bound are several quiet looks in a row: the monitor ends (one failed read never did).
func TestReadsThatKeepFailingForTheBoundEndTheMonitor(t *testing.T) {
	ocRun(t, LivenessConfig{}, func(f *fake, m *Manager, id string) {
		time.Sleep(6 * time.Minute)
		locked(f, func() { f.readErrStatus = errors.New("down") })
		time.Sleep(4 * time.Minute)
		synctest.Wait()
		got := ocGet(t, m, id)
		if got.MonitorEndedAt == nil || got.State != "unknown" {
			t.Fatalf("%+v", got)
		}
	})
}
