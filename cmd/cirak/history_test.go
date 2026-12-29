package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nevzatcirak/cirak/internal/adapters/opencode"
	"github.com/nevzatcirak/cirak/internal/execution"
	"github.com/nevzatcirak/cirak/internal/history"
)

// CONSOLE-S5a (task #2388): the Bridge's History wiring.

func TestTheHistoryStoreIsBesideTheProfileStoreAndOffWithoutAStateDirectory(t *testing.T) {
	env := func(m map[string]string) func(string) string { return func(k string) string { return m[k] } }
	if d := historyStoreDir(env(map[string]string{"CIRAK_WORKSPACE_STATE_DIR": "/srv/cirak/wsstate"})); d != "/srv/cirak/wsstate/history" {
		t.Errorf("dir %q", d)
	}
	for _, v := range []string{"", "relative/state"} {
		if d := historyStoreDir(env(map[string]string{"CIRAK_WORKSPACE_STATE_DIR": v})); d != "" {
			t.Errorf("state_dir %q gave %q", v, d)
		}
	}
}

func TestTheHistoryStoreIsInTheClaudeDenyListWhereverTheProfileStoreIs(t *testing.T) {
	home := t.TempDir()
	sys := func(string) string { return "" }
	got := claudeDenyList(denyEnv(map[string]string{"CIRAK_WORKSPACE_STATE_DIR": "/srv/cirak/wsstate"}), sys, home, "")
	found := false
	for _, p := range got {
		found = found || p == "/srv/cirak/wsstate/history"
	}
	if !found {
		t.Fatalf("not denied: %v", got)
	}
}

func TestTheObserverStoresTheStateAndTheTitleAndNothingOfTheConversation(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "history")
	st, err := history.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	rec := history.StartRecorder(st)
	obs := historyObserver(rec)
	at := time.Now().UTC().Truncate(time.Second)
	obs(execution.Event{Execution: execution.Execution{ID: "exe_1", SessionID: "opencode:ses_1", State: "running", Updated: at, Model: "m", Agent: "build", Error: "secret words"}, Title: "Fix retry"})
	rec.Close()
	res, err := st.Read(at.Add(-time.Minute), at.Add(time.Minute), "")
	if err != nil || len(res.Entries) != 1 {
		t.Fatalf("%v %+v", err, res)
	}
	e := res.Entries[0]
	if e.Exec != "exe_1" || e.Session != "opencode:ses_1" || e.Title != "Fix retry" || e.State != "running" || !e.T.Equal(at) {
		t.Fatalf("%+v", e)
	}
	b, _ := os.ReadFile(filepath.Join(dir, at.Format("2006-01-02")+".jsonl"))
	for _, w := range []string{"secret words", "build", `"m"`} {
		if strings.Contains(string(b), w) {
			t.Errorf("the file holds %q: %s", w, b)
		}
	}
}

func TestAStoreThatCannotBeOpenedNeverStopsTheStartOrAJob(t *testing.T) {
	state := t.TempDir()
	if err := os.WriteFile(filepath.Join(state, "history"), []byte("a file where the store should be"), 0o600); err != nil {
		t.Fatal(err)
	}
	env := func(k string) string {
		if k == "CIRAK_WORKSPACE_STATE_DIR" {
			return state
		}
		return ""
	}
	runs := execution.New(nil)
	defer runs.Close()
	closeFn := openHistory(env, runs) // returns, logs, and does nothing
	closeFn()
	closeFn = openHistory(func(string) string { return "" }, runs) // no state dir: off
	closeFn()
}

// idleRunner is the smallest harness: a session that exists and an idle status.
type idleRunner struct{ dir string }

func (r idleRunner) Get(_ context.Context, id string) (opencode.Session, error) {
	return opencode.Session{ID: id, Directory: r.dir, Title: "Fix retry"}, nil
}
func (idleRunner) Permissions(context.Context) ([]opencode.Permission, error)  { return nil, nil }
func (idleRunner) History(context.Context, string) ([]opencode.Message, error) { return nil, nil }
func (idleRunner) Status(context.Context) (map[string]opencode.Status, error)  { return nil, nil }
func (idleRunner) Prompt(context.Context, string, string, string) error        { return nil }
func (idleRunner) Abort(context.Context, string) error                         { return nil }

func TestARunOfTheBridgeLeavesItsStatesInTheHistory(t *testing.T) {
	state, work := t.TempDir(), t.TempDir()
	env := func(k string) string {
		if k == "CIRAK_WORKSPACE_STATE_DIR" {
			return state
		}
		return ""
	}
	runs := execution.NewWithTiming(idleRunner{dir: work}, 300*time.Millisecond, 2*time.Millisecond)
	defer runs.Close()
	closeFn := openHistory(env, runs)
	x, err := runs.Send(context.Background(), "ses_test", "a prompt that must not be stored", "hist-key-1")
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(50 * time.Millisecond)
	closeFn()
	st, err := history.Open(filepath.Join(state, "history"))
	if err != nil {
		t.Fatal(err)
	}
	res, err := st.Read(time.Now().Add(-time.Hour), time.Now().Add(time.Hour), "")
	if err != nil || len(res.Entries) == 0 {
		t.Fatalf("no entry: %v %+v", err, res)
	}
	first := res.Entries[0]
	if first.Exec != x.ID || first.State != "submitting" || first.Session != "opencode:ses_test" {
		t.Fatalf("%+v", first)
	}
	if last := res.Entries[len(res.Entries)-1]; last.Title != "Fix retry" {
		t.Fatalf("the title did not arrive: %+v", res.Entries)
	}
	b, _ := os.ReadFile(filepath.Join(state, "history", time.Now().UTC().Format("2006-01-02")+".jsonl"))
	if strings.Contains(string(b), "must not be stored") {
		t.Fatalf("the prompt was stored: %s", b)
	}
}

// CONSOLE-S5: the console reads the store through a reader of its own that carries entries, gaps and the start, and nothing else; it is nil while the History is off or cannot be opened.
func TestTheConsoleReadsTheStoreThroughAReaderThatCarriesNothingMore(t *testing.T) {
	if openHistoryReader(func(string) string { return "" }) != nil || openHistoryReader(func(string) string { return "relative/dir" }) != nil {
		t.Fatal("a reader without a state directory")
	}
	state := t.TempDir()
	env := func(k string) string {
		if k == "CIRAK_WORKSPACE_STATE_DIR" {
			return state
		}
		return ""
	}
	st, err := history.Open(filepath.Join(state, "history"))
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	if err := st.Append(history.Entry{T: now, Exec: "ex1", Session: "opencode:ses_a", Title: "Sign-in", State: "running"}); err != nil {
		t.Fatal(err)
	}
	r := openHistoryReader(env)
	if r == nil {
		t.Fatal("no reader")
	}
	got, err := r.ReadHistory(context.Background(), now.Add(-time.Hour), now.Add(time.Hour))
	if err != nil || len(got.Entries) != 1 || got.Entries[0].Session != "opencode:ses_a" || got.Entries[0].Title != "Sign-in" || got.Entries[0].State != "running" || got.Since.IsZero() {
		t.Fatalf("%v %+v", err, got)
	}
}
