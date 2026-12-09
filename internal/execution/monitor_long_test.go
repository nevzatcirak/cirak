package execution

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"strconv"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/nevzatcirak/cirak/internal/adapters/opencode"
)

// BUG-UNKNOWN-BUSY (#993), the part the first PR missed: the monitor ends at 5 minutes, and a run that is still natively busy then
// became UNKNOWN (MONITOR_EXPIRED) although it was working, so every OpenCode turn longer than 5 minutes looked lost.

func TestATurnLongerThanTheMonitorWindowStaysRunningWhileNativeIsBusy(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := &fake{status: "idle"}                // like native: idle, then busy while the prompt has no terminal reply
		m := NewWithLiveness(f, LivenessConfig{}) // the production constructor: the default monitor window
		defer m.Close()
		x, err := m.Send(context.Background(), "ses_test", "prompt", "long-key-0001")
		if err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		time.Sleep(6 * time.Minute) // past the 5 minute window, native still busy, progress arriving
		for i := 0; i < 5; i++ {
			assistant(f, f.mid, int64(10+i), int64(11+i), "tool-calls", "")
		}
		synctest.Wait()
		got, err := m.Get(context.Background(), x.ID)
		if err != nil {
			t.Fatal(err)
		}
		if got.State != "running" || got.Unresolved != nil {
			t.Fatalf("a natively busy turn after 6 minutes: state %q error %q unresolved %+v", got.State, got.Error, got.Unresolved)
		}
		// and it finishes: the final assistant message completes it and frees the session
		assistant(f, f.mid, 100, 101, "stop", "")
		time.Sleep(10 * time.Second)
		synctest.Wait()
		if got, err = m.Get(context.Background(), x.ID); err != nil || got.State != "completed" {
			t.Fatalf("after the final message: %+v %v", got, err)
		}
		if held, _ := m.SessionGuard("ses_test"); held {
			t.Fatal("the session guard was not released")
		}
	})
}

// The admission read (send_prompt) of a session whose history outgrew the unpaged read: it must still admit, from the newest pages.
func TestAdmissionOfALongSessionReadsBoundedPages(t *testing.T) {
	f := &fake{status: "idle"}
	for i := 0; i < 300; i++ {
		old := opencode.Message{}
		old.Info.ID, old.Info.Role, old.Info.SessionID = "msg_old"+strings.Repeat("x", 3)+string(rune('a'+i%26))+string(rune('a'+i/26%26)), "user", "ses_test"
		f.messages = append(f.messages, old)
	}
	p := &pagedRunner{fake: f, tooLarge: 10}
	m := NewWithTiming(p, time.Second, time.Millisecond)
	defer m.Close()
	if _, err := m.Send(context.Background(), "ses_test", "prompt", "admit-key-0001"); err != nil {
		t.Fatalf("a long session cannot be written to: %v", err)
	}
}

// A class is logged once per run, whatever order the failures come in (A, B, A is two lines).
func TestHistoryFailureClassesAreLoggedOncePerRunAcrossAlternation(t *testing.T) {
	var buf bytes.Buffer
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, nil)))
	defer slog.SetDefault(old)
	x := &run{}
	for _, err := range []error{opencode.ErrResponseTooLarge, opencode.ErrTransport, opencode.ErrResponseTooLarge, opencode.ErrTransport} {
		x.noteHistoryFailure("exe_1", err)
	}
	if n := strings.Count(buf.String(), "event=history_read_failed"); n != 2 {
		t.Fatalf("%d log lines for two classes:\n%s", n, buf.String())
	}
}

// followed runs one execution under NewWithLiveness with the given config and returns it after d of virtual time.
func followed(t *testing.T, cfg LivenessConfig, set func(*fake), d time.Duration) (Execution, *Manager) {
	t.Helper()
	var got Execution
	var m *Manager
	synctest.Test(t, func(t *testing.T) {
		f := &fake{status: "idle"}
		m = NewWithLiveness(f, cfg)
		defer m.Close()
		x, err := m.Send(context.Background(), "ses_test", "prompt", "follow-key-0001")
		if err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		if set != nil {
			set(f)
		}
		time.Sleep(d)
		synctest.Wait()
		if got, err = m.Get(context.Background(), x.ID); err != nil {
			t.Fatal(err)
		}
	})
	return got, m
}

// The hard cap: a run still busy at monitor_max is unknown (MONITOR_EXPIRED), and never earlier than the cap.
func TestTheMonitorFollowsABusyRunUpToTheConfiguredCapOnly(t *testing.T) {
	cfg := LivenessConfig{MonitorMaxS: 600} // 10 minutes
	if got, _ := followed(t, cfg, nil, 9*time.Minute); got.State != "running" {
		t.Fatalf("at 9 minutes of a 10 minute cap: %q (%s)", got.State, got.Error)
	}
	got, m := followed(t, cfg, nil, 11*time.Minute)
	if got.State != "unknown" || got.Unresolved == nil || got.Unresolved.Reason != "MONITOR_EXPIRED" {
		t.Fatalf("at 11 minutes of a 10 minute cap: %+v", got)
	}
	if held, _ := m.SessionGuard("ses_test"); !held {
		t.Fatal("the guard of an unknown run was released")
	}
}

// A run that is not busy at the window ends its monitor there exactly as before (unknown, MONITOR_EXPIRED): only native busy is followed.
func TestARunThatIsNotBusyAtTheWindowStillExpires(t *testing.T) {
	got, _ := followed(t, LivenessConfig{}, func(f *fake) { locked(f, func() { f.quiesced = f.mid }) }, 6*time.Minute) // idle without a reply
	if got.State != "unknown" {
		t.Fatalf("an idle run without proof was followed: %+v", got)
	}
	if got.MonitorEndedAt == nil || got.MonitorEndedAt.Sub(got.Started) > 6*time.Minute {
		t.Fatalf("monitor ended %v", got.MonitorEndedAt)
	}
}

// A run waiting for a permission is followed too: the permission may still be answered.
func TestARunWaitingForAPermissionIsFollowedPastTheWindow(t *testing.T) {
	got, _ := followed(t, LivenessConfig{}, func(f *fake) { locked(f, func() { f.permission = true }) }, 7*time.Minute)
	if got.State != "waiting_for_permission" || got.Unresolved != nil {
		t.Fatalf("%+v", got)
	}
}

// New keeps the single 5 minute window (the smoke tools and the tests): no extension without NewWithLiveness.
func TestWithoutAMonitorMaxTheWindowIsTheCap(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := &fake{status: "idle"}
		m := NewWithTiming(f, 2*time.Second, 500*time.Millisecond)
		defer m.Close()
		x, _ := m.Send(context.Background(), "ses_test", "prompt", "plain-key-0001")
		synctest.Wait()
		time.Sleep(10 * time.Second)
		synctest.Wait()
		if got, _ := m.Get(context.Background(), x.ID); got.State != "unknown" || got.Unresolved == nil || got.Unresolved.Reason != "MONITOR_EXPIRED" {
			t.Fatalf("%+v", got)
		}
	})
}

// The extended phase polls less often: hours of 500 ms probes would hammer the native server.
func TestTheExtendedMonitorPollsLessOften(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := &fake{status: "idle"}
		m := NewWithLiveness(f, LivenessConfig{MonitorMaxS: 3600})
		defer m.Close()
		if _, err := m.Send(context.Background(), "ses_test", "prompt", "poll-key-00001"); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		time.Sleep(5*time.Minute + time.Second)
		synctest.Wait()
		before := f.reads()[1] // status reads at the window
		time.Sleep(10 * time.Minute)
		synctest.Wait()
		if n := f.reads()[1] - before; n > 130 { // 600 s at 5 s is 120 probes; at 500 ms it would be 1200
			t.Fatalf("%d probes in 10 minutes of the extended phase", n)
		}
	})
}

// Admission scans the newest pages: an unfinished assistant message there refuses; a page read that fails refuses; older is not scanned.
func TestAdmissionScansTheNewestPagesFailClosed(t *testing.T) {
	mk := func(n int) *fake {
		f := &fake{status: "idle"}
		for i := 0; i < n; i++ {
			old := opencode.Message{}
			old.Info.ID, old.Info.Role, old.Info.SessionID = "msg_"+strings.Repeat("0", 6)+strconv.Itoa(1000+i), "user", "ses_test"
			f.messages = append(f.messages, old)
		}
		return f
	}
	send := func(p *pagedRunner) error {
		m := NewWithTiming(p, time.Second, time.Millisecond)
		defer m.Close()
		_, err := m.Send(context.Background(), "ses_test", "prompt", "adm-key-000001")
		return err
	}
	// unfinished in the newest page: refused
	f := mk(120)
	unfinished := opencode.Message{}
	unfinished.Info.ID, unfinished.Info.Role, unfinished.Info.SessionID = "msg_zzzzzz", "assistant", "ses_test"
	f.messages = append(f.messages, unfinished)
	if err := send(&pagedRunner{fake: f, tooLarge: 10}); err == nil || !strings.Contains(err.Error(), "SESSION_BUSY") {
		t.Fatalf("an unfinished assistant in the newest page: %v", err)
	}
	// unfinished on the third page of four: still scanned, refused
	f = mk(10)
	f.messages = append(f.messages, unfinished)
	for i := 0; i < 2*probeHistoryPage; i++ {
		m := opencode.Message{}
		m.Info.ID, m.Info.Role, m.Info.SessionID = "msg_mid"+strconv.Itoa(100000+i), "user", "ses_test"
		f.messages = append(f.messages, m)
	}
	if err := send(&pagedRunner{fake: f, tooLarge: 10}); err == nil || !strings.Contains(err.Error(), "SESSION_BUSY") {
		t.Fatalf("an unfinished assistant on the third page: %v", err)
	}
	// unfinished older than the scanned window: not scanned (the documented bound)
	f = mk(10)
	f.messages = append(f.messages, unfinished)
	for i := 0; i < admissionHistoryPages*probeHistoryPage; i++ {
		m := opencode.Message{}
		m.Info.ID, m.Info.Role, m.Info.SessionID = "msg_new"+strconv.Itoa(100000+i), "user", "ses_test"
		f.messages = append(f.messages, m)
	}
	if err := send(&pagedRunner{fake: f, tooLarge: 10}); err != nil {
		t.Fatalf("a message beyond the scanned window blocked admission: %v", err)
	}
	// a failed page read: refused, nothing sent
	p := &pagedRunner{fake: mk(5), tooLarge: 0, pageErr: opencode.ErrTransport}
	p.armed.Store(true)
	if err := send(p); err == nil {
		t.Fatal("admission went ahead after a failed page read")
	}
	if p.fake.sends != 0 {
		t.Fatalf("%d prompts sent", p.fake.sends)
	}
}

// The window is exactly probeHistoryMaxPages pages: the user message on the last allowed page is found, one page further is not.
func TestTheWalkBoundIsExact(t *testing.T) {
	old := probeHistoryMaxPages
	probeHistoryMaxPages = 3
	defer func() { probeHistoryMaxPages = old }()
	build := func(pagesAfterUser int) *pagedRunner {
		f := &fake{status: "idle"}
		user := opencode.Message{}
		user.Info.ID, user.Info.Role, user.Info.SessionID = "msg_user", "user", "ses_test"
		f.messages = append(f.messages, user)
		for i := 0; i < pagesAfterUser*probeHistoryPage; i++ {
			a := opencode.Message{}
			a.Info.ID, a.Info.Role, a.Info.SessionID, a.Info.ParentID = "msg_a"+strconv.Itoa(100000+i), "assistant", "ses_test", "msg_user"
			f.messages = append(f.messages, a)
		}
		return &pagedRunner{fake: f}
	}
	// 2 full pages after the user message: the user message is the oldest item of page 3: found on the third page
	p := build(2)
	if _, err := readTurnHistory(context.Background(), p, "ses_test", "msg_user"); err != nil || p.pageCalls.Load() != 3 {
		t.Fatalf("user on the last allowed page: %d reads, %v", p.pageCalls.Load(), err)
	}
	// 3 full pages after it: it sits on page 4, beyond the bound: unavailable after exactly 3 reads
	p = build(3)
	if _, err := readTurnHistory(context.Background(), p, "ses_test", "msg_user"); !errors.Is(err, errHistoryDepth) || p.pageCalls.Load() != 3 {
		t.Fatalf("user one page beyond: %d reads, %v", p.pageCalls.Load(), err)
	}
}

// A cursor that does not move is not walked to the bound: it ends the walk at once as unavailable.
type stuckPager struct{ calls int }

func (s *stuckPager) History(context.Context, string) ([]opencode.Message, error) { return nil, nil }
func (s *stuckPager) Get(context.Context, string) (opencode.Session, error) {
	return opencode.Session{}, nil
}
func (s *stuckPager) Permissions(context.Context) ([]opencode.Permission, error) { return nil, nil }
func (s *stuckPager) Status(context.Context) (map[string]opencode.Status, error) { return nil, nil }
func (s *stuckPager) Prompt(context.Context, string, string, string) error       { return nil }
func (s *stuckPager) Abort(context.Context, string) error                        { return nil }
func (s *stuckPager) HistoryPage(_ context.Context, _ string, _ int, before string) ([]opencode.Message, string, error) {
	s.calls++
	return nil, "msg_cursor", nil // the same cursor for ever
}

func TestAStuckCursorEndsTheWalkAtOnce(t *testing.T) {
	s := &stuckPager{}
	if _, err := readTurnHistory(context.Background(), s, "ses_test", "msg_user"); !errors.Is(err, errHistoryDepth) || s.calls != 2 {
		t.Fatalf("%d reads, %v", s.calls, err)
	}
}
