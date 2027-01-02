package execution

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/nevzatcirak/cirak/internal/adapters/opencode"
)

// OC-ORPHAN (#3212): a session whose last assistant message never ended (a restart of OpenCode or of the Bridge in the middle of a run) must not stay locked for ever. From what it can prove NOW
// (native idle or absent in two looks apart, nothing written to the session for the no-progress bound, no run of this Bridge, no pending question) the admission calls the message an orphan: it is
// named in words, and one flag (settle_orphan) gives it up. Nothing here is from memory: a fresh Manager (a restart) decides from the native evidence alone.

func orphanFake(age time.Duration, parts ...string) *fake {
	f := &fake{status: "idle", missing: true}
	created := time.Now().Add(-age).UnixMilli()
	msg := opencode.Message{}
	msg.Info.ID, msg.Info.Role, msg.Info.SessionID, msg.Info.ParentID = "msg_orphan_a", "assistant", "ses_test", "msg_orphan_u"
	msg.Info.Time.Created = created
	for _, p := range parts {
		msg.Parts = append(msg.Parts, []byte(p))
	}
	user := opencode.Message{}
	user.Info.ID, user.Info.Role, user.Info.SessionID = "msg_orphan_u", "user", "ses_test"
	user.Info.Time.Created = created - 1000
	f.messages = []opencode.Message{user, msg}
	return f
}

// a restart: a NEW manager, no run, nothing in memory
func orphanManager(f *fake) *Manager {
	m := New(f)
	m.orphanGap = 20 * time.Millisecond
	return m
}

func TestAnOrphanedMessageIsNamedInWordsAndNothingIsSent(t *testing.T) {
	f := orphanFake(10 * time.Minute)
	m := orphanManager(f)
	defer m.Close()
	_, err := m.Send(context.Background(), "ses_test", "next", "orphan-key-0001")
	if err == nil || !strings.Contains(err.Error(), "SESSION_BUSY") || !strings.Contains(err.Error(), "settle_orphan") || !strings.Contains(err.Error(), "no proof") {
		t.Fatalf("the refusal does not name the way out: %v", err)
	}
	if f.sends != 0 {
		t.Fatalf("a prompt was sent: %d", f.sends)
	}
}

func TestTheFlagGivesTheOrphanUpAndTheNextPromptGoesAfterARestart(t *testing.T) {
	f := orphanFake(10 * time.Minute)
	m := orphanManager(f)
	defer m.Close()
	var settled string
	x, _, err := m.SendPrompt(context.Background(), m.r, PromptSpec{Session: "ses_test", Prompt: "next", Key: "orphan-key-0002", SettleOrphan: true, OrphanSettled: &settled})
	if err != nil || x.ID == "" || !waitSends(f, 1) {
		t.Fatalf("settle: %v sends %d", err, f.sends)
	}
	if settled != "msg_orphan_a" {
		t.Errorf("the settled message is not named for the audit: %q", settled)
	}
	// the given-up message does not come back at the next prompt of the same Bridge, and a NEWER unfinished one still refuses
	if !m.abandonedOnly("ses_test", f.messages) {
		t.Error("the given-up orphan refuses the next prompt again")
	}
	newer := opencode.Message{}
	newer.Info.ID, newer.Info.Role, newer.Info.SessionID = "msg_newer_a", "assistant", "ses_test"
	newer.Info.Time.Created = time.Now().UnixMilli()
	if m.abandonedOnly("ses_test", append(append([]opencode.Message(nil), f.messages...), newer)) {
		t.Error("a newer unfinished message was excused")
	}
	// a second restart, and a second orphan, from the evidence alone
	f2 := orphanFake(3 * time.Hour)
	m2 := orphanManager(f2)
	defer m2.Close()
	if _, _, err := m2.SendPrompt(context.Background(), m2.r, PromptSpec{Session: "ses_test", Prompt: "again", Key: "orphan-key-0003", SettleOrphan: true}); err != nil {
		t.Fatalf("second restart: %v", err)
	}
}

func TestNothingIsSettledWhenTheEvidenceIsNotAllThere(t *testing.T) {
	settle := func(f *fake) error {
		m := orphanManager(f)
		defer m.Close()
		_, _, err := m.SendPrompt(context.Background(), m.r, PromptSpec{Session: "ses_test", Prompt: "next", Key: "orphan-key-0004", SettleOrphan: true})
		return err
	}
	cases := map[string]func() *fake{
		"still written to": func() *fake { return orphanFake(30 * time.Second) },
		"a part written a moment ago": func() *fake {
			return orphanFake(10*time.Minute, `{"type":"text","text":"x","time":{"start":`+msNow(-5*time.Second)+`,"end":`+msNow(-2*time.Second)+`}}`)
		},
		"native busy": func() *fake {
			f := orphanFake(10 * time.Minute)
			f.missing, f.status = false, "busy"
			f.nativeStatus = &opencode.Status{Type: "busy"}
			return f
		},
		"status unreadable": func() *fake {
			f := orphanFake(10 * time.Minute)
			f.readErrStatus = context.DeadlineExceeded
			return f
		},
		"a question pending": func() *fake {
			f := orphanFake(10 * time.Minute)
			f.permission = true
			return f
		},
	}
	for name, mk := range cases {
		f := mk()
		if err := settle(f); err == nil || f.sends != 0 {
			t.Errorf("%s: the orphan was given up (%v, sends %d)", name, err, f.sends)
		}
	}
}

func TestAMessageThatStartsBeingWrittenBetweenTheTwoLooksIsNotSettled(t *testing.T) {
	f := orphanFake(10 * time.Minute)
	m := orphanManager(f)
	m.orphanGap = 200 * time.Millisecond
	defer m.Close()
	go func() {
		time.Sleep(60 * time.Millisecond) // between the looks: OpenCode writes to the message again
		f.mu.Lock()
		f.messages[1].Info.Time.Created = time.Now().UnixMilli()
		f.mu.Unlock()
	}()
	_, _, err := m.SendPrompt(context.Background(), m.r, PromptSpec{Session: "ses_test", Prompt: "next", Key: "orphan-key-0005", SettleOrphan: true})
	if err == nil || f.sends != 0 {
		t.Fatalf("a message that moved between the looks was settled: %v sends %d", err, f.sends)
	}
}

func TestARunOfThisBridgeIsNeverAnOrphan(t *testing.T) {
	f := &fake{status: "idle"}
	m := New(f)
	m.orphanGap = 10 * time.Millisecond
	defer m.Close()
	x, err := m.Send(context.Background(), "ses_test", "first", "orphan-key-0006")
	if err != nil {
		t.Fatal(err)
	}
	_ = x
	// the run is in memory and holds the guard: the flag does not take its session
	_, _, err = m.SendPrompt(context.Background(), m.r, PromptSpec{Session: "ses_test", Prompt: "second", Key: "orphan-key-0007", SettleOrphan: true})
	if err == nil {
		t.Fatal("the flag took a session that a run of this Bridge holds")
	}
}

func msNow(d time.Duration) string { return itoa64(time.Now().Add(d).UnixMilli()) }
func itoa64(v int64) string {
	const digits = "0123456789"
	if v == 0 {
		return "0"
	}
	var b [20]byte
	i := len(b)
	for v > 0 {
		i--
		b[i] = digits[v%10]
		v /= 10
	}
	return string(b[i:])
}

// the prompt goes out from the run's own goroutine: wait for it
func waitSends(f *fake, n int) bool {
	for i := 0; i < 200; i++ {
		f.mu.Lock()
		got := f.sends
		f.mu.Unlock()
		if got >= n {
			return true
		}
		time.Sleep(5 * time.Millisecond)
	}
	return false
}
