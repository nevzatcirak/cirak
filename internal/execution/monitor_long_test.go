package execution

import (
	"bytes"
	"context"
	"log/slog"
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
		f := &fake{status: "idle"} // like native: idle, then busy while the prompt has no terminal reply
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
