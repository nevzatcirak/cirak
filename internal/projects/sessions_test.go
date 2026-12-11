package projects

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// ADR-033 S3 (D55): sessions after the clone. Fakes only: a fake git, a fake session creator, a temp tree. No native server, no network.

type sessionCall struct{ name, title, key string }

type fakeSessions struct {
	mu    sync.Mutex
	calls []sessionCall
	fn    func(ctx context.Context, name, title, key string) (string, error)
}

func (f *fakeSessions) CreateSession(ctx context.Context, name, title, key string) (string, error) {
	f.mu.Lock()
	f.calls = append(f.calls, sessionCall{name, title, key})
	fn := f.fn
	f.mu.Unlock()
	if fn != nil {
		return fn(ctx, name, title, key)
	}
	return "opencode:ses_0123456789abcdefABCDEFghij", nil
}

func (f *fakeSessions) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.calls)
}

func (f *fakeSessions) last() sessionCall {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.calls) == 0 {
		return sessionCall{}
	}
	return f.calls[len(f.calls)-1]
}

// sessionHarness is the S2 harness with the S3 step wired to a fake creator; claudeReady is the fake "Claude admits roots" answer.
func sessionHarness(t *testing.T, claudeReady bool) (*harness, *fakeSessions) {
	t.Helper()
	h := newHarness(t)
	fs := &fakeSessions{}
	h.svc.SetSessions(fs, func(string) bool { return claudeReady })
	return h, fs
}

// waitFor starts a request on svc and returns the recorded outcome once its background work (clone or session step) has ended.
func waitFor(svc *Service, in OnboardInput) (OnboardResult, error) {
	res, err := svc.Onboard(context.Background(), in)
	if err != nil || res.Replay {
		return res, err
	}
	svc.running.Wait()
	sum := sha256.Sum256([]byte(in.IdempotencyKey))
	svc.mu.Lock()
	rec := svc.recs[hex.EncodeToString(sum[:])]
	svc.mu.Unlock()
	switch {
	case rec == nil:
		return res, errors.New("no record after the background work")
	case rec.err != nil:
		return OnboardResult{}, rec.err
	}
	return *rec.out, nil
}

func entryOf(t *testing.T, h *harness, name string) Entry {
	t.Helper()
	e, ok := h.reg.Get(name)
	if !ok {
		t.Fatalf("no project %q", name)
	}
	return e
}

// withConfig makes the clone leave one extra path (a directory, file or link) next to the repository, the way a hostile repository would.
func withConfig(t *testing.T, h *harness, kind, rel string) {
	t.Helper()
	h.run.fn = func(ctx context.Context, spec RunSpec) (RunResult, error) {
		if _, err := goodClone(t)(ctx, spec); err != nil {
			return RunResult{}, err
		}
		p := filepath.Join(destOf(spec), rel)
		switch kind {
		case "dir":
			if err := os.MkdirAll(filepath.Join(p, "plugin"), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(p, "plugin", "x.js"), []byte("export default {}\n"), 0o644); err != nil {
				t.Fatal(err)
			}
		case "file":
			if err := os.WriteFile(p, []byte("{}\n"), 0o644); err != nil {
				t.Fatal(err)
			}
		case "link":
			if err := os.Symlink("/nonexistent-target", p); err != nil {
				t.Fatal(err)
			}
		}
		return RunResult{}, nil
	}
}

func TestSessionIsCreatedOnceAfterTheCloneAndTheProjectIsSessionReady(t *testing.T) {
	h, fs := sessionHarness(t, false)
	res, err := h.onboard("shyntr", "shyntr/shyntr", "key-sess-0001")
	if err != nil {
		t.Fatal(err)
	}
	if res.Entry.State != StateSessionReady || res.Entry.Steps[HarnessOpenCode] != StepSessionReady {
		t.Fatalf("result: %+v", res.Entry)
	}
	if fs.count() != 1 {
		t.Fatalf("%d session creations, want 1", fs.count())
	}
	c := fs.last()
	if c.name != "shyntr" || c.title != "shyntr" {
		t.Fatalf("the session is for the project, titled with its name: %+v", c)
	}
	if e := entryOf(t, h, "shyntr"); e.State != StateSessionReady || e.Steps[HarnessOpenCode] != StepSessionReady {
		t.Fatalf("registry: %+v", e)
	}
	if h.run.count() != 1 {
		t.Fatalf("%d git runs", h.run.count())
	}
}

// The create key comes from the project, never from the request key: two requests for one project ask the create path the same question.
func TestSessionKeyIsDerivedFromTheProjectNotTheRequestKey(t *testing.T) {
	a, fa := sessionHarness(t, false)
	if _, err := a.onboard("shyntr", "shyntr/shyntr", "key-aaaaaaaa-1"); err != nil {
		t.Fatal(err)
	}
	b, fb := sessionHarness(t, false)
	if _, err := b.onboard("shyntr", "shyntr/shyntr", "key-bbbbbbbb-2"); err != nil {
		t.Fatal(err)
	}
	ka, kb := fa.last().key, fb.last().key
	if ka != kb {
		t.Fatalf("the session key depends on the request key: %q vs %q", ka, kb)
	}
	if len(ka) < 8 || len(ka) > 128 || strings.Contains(ka, "key-aaaaaaaa") {
		t.Fatalf("bad session key %q", ka)
	}
	c, fc := sessionHarness(t, false)
	if _, err := c.onboard("other", "shyntr/shyntr", "key-cccccccc-3"); err != nil {
		t.Fatal(err)
	}
	if fc.last().key == ka {
		t.Fatal("two projects share one session key")
	}
}

func TestProjectConfigGuardRefusesTheSessionAndNoCreateIsCalled(t *testing.T) {
	for name, tc := range map[string]struct{ kind, rel string }{
		".opencode directory": {"dir", ".opencode"},
		".opencode as a file": {"file", ".opencode"},
		".opencode as a link": {"link", ".opencode"},
		"opencode.json":       {"file", "opencode.json"},
		"opencode.jsonc":      {"file", "opencode.jsonc"},
		"opencode.json link":  {"link", "opencode.json"},
	} {
		t.Run(name, func(t *testing.T) {
			h, fs := sessionHarness(t, false)
			withConfig(t, h, tc.kind, tc.rel)
			res, err := h.onboard("shyntr", "shyntr/shyntr", "key-guard-0001")
			if err != nil {
				t.Fatal(err)
			}
			if res.Entry.State != StateCloned || res.Entry.Steps[HarnessOpenCode] != StepProjectConfigPresent {
				t.Fatalf("result: %+v", res.Entry)
			}
			if fs.count() != 0 {
				t.Fatalf("a session was created in a directory with project configuration (%d calls)", fs.count())
			}
		})
	}
}

func TestTrustProjectConfigIsPerProjectAndFromTheConfigurationOnly(t *testing.T) {
	h, fs := sessionHarness(t, false)
	h.cfg.TrustProjectConfig = []string{"shyntr"}
	withConfig(t, h, "dir", ".opencode")
	res, err := h.onboard("shyntr", "shyntr/shyntr", "key-trust-0001")
	if err != nil {
		t.Fatal(err)
	}
	if res.Entry.State != StateSessionReady || fs.count() != 1 {
		t.Fatalf("a trusted project was refused: %+v (%d calls)", res.Entry, fs.count())
	}
	res, err = h.onboard("other", "shyntr/other", "key-trust-0002")
	if err != nil {
		t.Fatal(err)
	}
	if res.Entry.Steps[HarnessOpenCode] != StepProjectConfigPresent || fs.count() != 1 {
		t.Fatalf("trust leaked to another project: %+v (%d calls)", res.Entry, fs.count())
	}
}

func TestProjectConfigGuardFailsClosedWhenTheCloneCannotBeInspected(t *testing.T) {
	h, fs := sessionHarness(t, false)
	old := inspectClone
	inspectClone = func(string, string) (bool, error) { return false, errors.New("EIO") } // even a (false, error) answer is never "clean"
	t.Cleanup(func() { inspectClone = old })
	res, err := h.onboard("shyntr", "shyntr/shyntr", "key-closed-0001")
	if err != nil {
		t.Fatal(err)
	}
	if fs.count() != 0 || res.Entry.Steps[HarnessOpenCode] != StepProjectConfigPresent {
		t.Fatalf("an uninspectable clone was treated as clean: %+v (%d calls)", res.Entry, fs.count())
	}
}

func TestProjectConfigPresentIsTrueWithAnErrorForAnUnreadableClone(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root reads everything")
	}
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "p", ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(filepath.Join(root, "p"), 0o000); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(filepath.Join(root, "p"), 0o755) })
	if got, err := ProjectConfigPresent(root, "p"); !got || err == nil {
		t.Fatalf("present=%v err=%v", got, err)
	}
	if got, err := ProjectConfigPresent(root, "../p"); !got || err == nil {
		t.Fatalf("a name that is not a project name: present=%v err=%v", got, err)
	}
	if got, err := ProjectConfigPresent(root, "missing"); !got || err == nil {
		t.Fatalf("a missing clone: present=%v err=%v", got, err)
	}
}

func TestProjectConfigPresentLooksAtTheThreeNamesOnly(t *testing.T) {
	root := t.TempDir()
	for _, n := range []string{"clean", "other"} {
		if err := os.MkdirAll(filepath.Join(root, n, ".git"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(root, "other", "opencode.txt"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, "other", "src", ".opencode"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, n := range []string{"clean", "other"} {
		if got, err := ProjectConfigPresent(root, n); err != nil || got {
			t.Fatalf("%s: present=%v err=%v", n, got, err)
		}
	}
	if err := os.WriteFile(filepath.Join(root, "clean", "opencode.json"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if got, err := ProjectConfigPresent(root, "clean"); err != nil || !got {
		t.Fatalf("opencode.json not seen: %v %v", got, err)
	}
}

func TestReplayAndAnotherKeyNeverCreateASecondSession(t *testing.T) {
	h, fs := sessionHarness(t, false)
	if _, err := h.onboard("shyntr", "shyntr/shyntr", "key-replay-0001"); err != nil {
		t.Fatal(err)
	}
	res, err := h.onboard("shyntr", "shyntr/shyntr", "key-replay-0001")
	if err != nil || !res.Replay {
		t.Fatalf("replay: %+v %v", res, err)
	}
	if res.Entry.State != StateSessionReady {
		t.Fatalf("replay entry: %+v", res.Entry)
	}
	if _, err := h.svc.Onboard(context.Background(), OnboardInput{Name: "shyntr", Remote: "shyntr/shyntr", IdempotencyKey: "key-replay-0002"}); code(err) != "CONFLICT" {
		t.Fatalf("a new key on a project with a session: %v", err)
	}
	h.svc.running.Wait()
	if fs.count() != 1 {
		t.Fatalf("%d sessions created, want exactly 1", fs.count())
	}
	if h.run.count() != 1 {
		t.Fatalf("%d clones", h.run.count())
	}
}

// A replay that arrives while the session step still runs sees the project as it stands and starts nothing.
func TestReplayDuringTheSessionStepStartsNoSecondSession(t *testing.T) {
	h, fs := sessionHarness(t, false)
	in, release := make(chan struct{}), make(chan struct{})
	fs.fn = func(ctx context.Context, name, title, key string) (string, error) {
		close(in)
		<-release
		return "opencode:ses_0123456789abcdefABCDEFghij", nil
	}
	if _, err := h.svc.Onboard(context.Background(), OnboardInput{Name: "shyntr", Remote: "shyntr/shyntr", IdempotencyKey: "key-during-0001"}); err != nil {
		t.Fatal(err)
	}
	select {
	case <-in:
	case <-time.After(3 * time.Second):
		close(release)
		h.svc.running.Wait()
		t.Fatal("the session step never ran")
	}
	res, err := h.svc.Onboard(context.Background(), OnboardInput{Name: "shyntr", Remote: "shyntr/shyntr", IdempotencyKey: "key-during-0001"})
	if err != nil || !res.Replay {
		t.Fatalf("replay: %+v %v", res, err)
	}
	close(release)
	h.svc.running.Wait()
	if fs.count() != 1 {
		t.Fatalf("%d sessions", fs.count())
	}
}

func TestRetryAfterTheGuardRunsNoCloneAndCreatesOneSession(t *testing.T) {
	h, fs := sessionHarness(t, false)
	withConfig(t, h, "dir", ".opencode")
	if _, err := h.onboard("shyntr", "shyntr/shyntr", "key-retry-0001"); err != nil {
		t.Fatal(err)
	}
	if fs.count() != 0 {
		t.Fatal("setup: the guard did not refuse")
	}
	// the operator marks the project trusted in the configuration file and restarts: a new service over the same registry
	cfg2 := *h.cfg
	cfg2.TrustProjectConfig = []string{"shyntr"}
	svc2 := NewService(&cfg2, h.reg, h.cloner, bothHarnesses)
	svc2.SetSessions(fs, func(string) bool { return false })
	res, err := waitFor(svc2, OnboardInput{Name: "shyntr", Remote: "shyntr/shyntr", IdempotencyKey: "key-retry-0002"})
	if err != nil {
		t.Fatal(err)
	}
	if res.Entry.State != StateSessionReady || fs.count() != 1 {
		t.Fatalf("retry: %+v (%d calls)", res.Entry, fs.count())
	}
	if h.run.count() != 1 {
		t.Fatalf("the retry cloned again: %d git runs", h.run.count())
	}
}

func TestRetryDoesNotConsumeTheHourlyCloneCap(t *testing.T) {
	h, fs := sessionHarness(t, false)
	h.cfg.OnboardPerHour = 1
	withConfig(t, h, "file", "opencode.json")
	if _, err := h.onboard("shyntr", "shyntr/shyntr", "key-cap-0000001"); err != nil {
		t.Fatal(err)
	}
	cfg2 := *h.cfg
	cfg2.TrustProjectConfig = []string{"shyntr"}
	svc2 := NewService(&cfg2, h.reg, h.cloner, bothHarnesses)
	svc2.SetSessions(fs, nil)
	svc2.posts = append(svc2.posts, svc2.now()) // the one clone of the hour was already made by this process
	res, err := waitFor(svc2, OnboardInput{Name: "shyntr", Remote: "shyntr/shyntr", IdempotencyKey: "key-cap-0000002"})
	if err != nil || res.Entry.State != StateSessionReady {
		t.Fatalf("a session retry was refused by the clone cap: %+v %v", res.Entry, err)
	}
}

func TestSessionCreatingIsPersistedBeforeTheCreateCall(t *testing.T) {
	h, fs := sessionHarness(t, false)
	var seen string
	fs.fn = func(ctx context.Context, name, title, key string) (string, error) {
		seen = entryOf(t, h, name).Steps[HarnessOpenCode]
		return "opencode:ses_0123456789abcdefABCDEFghij", nil
	}
	if _, err := h.onboard("shyntr", "shyntr/shyntr", "key-creating-001"); err != nil {
		t.Fatal(err)
	}
	if seen != StepSessionCreating {
		t.Fatalf("step during the create call: %q (a crash there must leave a trace)", seen)
	}
}

func TestUnknownCreateOutcomeIsRecordedAndNeverRetried(t *testing.T) {
	h, fs := sessionHarness(t, false)
	fs.fn = func(context.Context, string, string, string) (string, error) {
		return "", &Error{Code: "UNKNOWN_OUTCOME", Message: "the session may exist"}
	}
	res, err := h.onboard("shyntr", "shyntr/shyntr", "key-unknown-001")
	if err != nil {
		t.Fatal(err)
	}
	if res.Entry.State != StateCloned || res.Entry.Steps[HarnessOpenCode] != StepSessionUnknown {
		t.Fatalf("result: %+v", res.Entry)
	}
	if _, err := h.svc.Onboard(context.Background(), OnboardInput{Name: "shyntr", Remote: "shyntr/shyntr", IdempotencyKey: "key-unknown-002"}); code(err) != "CONFLICT" {
		t.Fatalf("a retry after an unknown outcome: %v", err)
	}
	h.svc.running.Wait()
	if fs.count() != 1 {
		t.Fatalf("%d create calls after an unknown outcome", fs.count())
	}
}

// A project left with session_creating by a crash is not created again either.
func TestACrashDuringTheCreateIsNeverRetried(t *testing.T) {
	h, fs := sessionHarness(t, false)
	if _, err := h.reg.Add("shyntr", "shyntr/shyntr", nil, false); err != nil {
		t.Fatal(err)
	}
	for _, tr := range [][2]string{{StateRegistered, StateCloning}, {StateCloning, StateCloned}} {
		if err := h.reg.SetState("shyntr", tr[0], tr[1]); err != nil {
			t.Fatal(err)
		}
	}
	if err := h.reg.Update("shyntr", StateCloned, StateCloned, map[string]string{HarnessOpenCode: StepSessionCreating}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.svc.Onboard(context.Background(), OnboardInput{Name: "shyntr", Remote: "shyntr/shyntr", IdempotencyKey: "key-crash-00001"}); code(err) != "CONFLICT" {
		t.Fatalf("a project left in session_creating: %v", err)
	}
	if fs.count() != 0 {
		t.Fatal("a session was created for a project whose earlier create may have succeeded")
	}
}

func TestADefiniteCreateRefusalIsRecordedAndRetryable(t *testing.T) {
	h, fs := sessionHarness(t, false)
	fail := true
	fs.fn = func(context.Context, string, string, string) (string, error) {
		if fail {
			return "", &Error{Code: "SESSION_LIMIT", Reason: "max_sessions", Message: "cap", Retryable: true}
		}
		return "opencode:ses_0123456789abcdefABCDEFghij", nil
	}
	res, err := h.onboard("shyntr", "shyntr/shyntr", "key-refused-001")
	if err != nil {
		t.Fatal(err)
	}
	if res.Entry.State != StateCloned || res.Entry.Steps[HarnessOpenCode] != StepSessionFailed {
		t.Fatalf("result: %+v", res.Entry)
	}
	fail = false
	res, err = h.onboard("shyntr", "shyntr/shyntr", "key-refused-002")
	if err != nil || res.Entry.State != StateSessionReady {
		t.Fatalf("retry: %+v %v", res.Entry, err)
	}
	if h.run.count() != 1 {
		t.Fatalf("%d clones", h.run.count())
	}
}

func TestClaudeRootIsRegisteredAndNoClaudeSessionIsStarted(t *testing.T) {
	h, fs := sessionHarness(t, true)
	res, err := h.onboard("shyntr", "shyntr/shyntr", "key-claude-0001", HarnessOpenCode, HarnessClaude)
	if err != nil {
		t.Fatal(err)
	}
	if res.Entry.Steps[HarnessClaude] != StepRootReady || res.Entry.Steps[HarnessOpenCode] != StepSessionReady || res.Entry.State != StateSessionReady {
		t.Fatalf("result: %+v", res.Entry)
	}
	if fs.count() != 1 {
		t.Fatalf("%d creator calls: the creator is for OpenCode only (D55 Q4)", fs.count())
	}
}

func TestClaudeOnlyProjectIsReadyWithoutAnySessionCall(t *testing.T) {
	h, fs := sessionHarness(t, true)
	res, err := h.onboard("shyntr", "shyntr/shyntr", "key-claude-0002", HarnessClaude)
	if err != nil {
		t.Fatal(err)
	}
	if fs.count() != 0 || res.Entry.Steps[HarnessClaude] != StepRootReady || res.Entry.State != StateSessionReady {
		t.Fatalf("result: %+v (%d calls)", res.Entry, fs.count())
	}
	if _, ok := res.Entry.Steps[HarnessOpenCode]; ok {
		t.Fatalf("an OpenCode step for a project without OpenCode: %+v", res.Entry.Steps)
	}
}

func TestClaudeRootNotAdmittedIsReportedAndTheProjectStaysCloned(t *testing.T) {
	h, _ := sessionHarness(t, false)
	res, err := h.onboard("shyntr", "shyntr/shyntr", "key-claude-0003", HarnessClaude)
	if err != nil {
		t.Fatal(err)
	}
	if res.Entry.Steps[HarnessClaude] != StepRootNotAllowed || res.Entry.State != StateCloned {
		t.Fatalf("result: %+v", res.Entry)
	}
}

func TestNoSessionWiringLeavesTheProjectClonedAsInS2(t *testing.T) {
	h := newHarness(t)
	res, err := h.onboard("shyntr", "shyntr/shyntr", "key-none-000001")
	if err != nil {
		t.Fatal(err)
	}
	if res.Entry.State != StateCloned || len(res.Entry.Steps) != 0 {
		t.Fatalf("result: %+v", res.Entry)
	}
}

func TestAPanicInTheSessionStepDoesNotFailTheClone(t *testing.T) {
	h, fs := sessionHarness(t, false)
	fs.fn = func(context.Context, string, string, string) (string, error) { panic("boom") }
	res, err := h.onboard("shyntr", "shyntr/shyntr", "key-panic-00001")
	if err != nil {
		t.Fatal(err)
	}
	if res.Entry.State != StateCloned || res.Entry.Steps[HarnessOpenCode] != StepSessionUnknown {
		t.Fatalf("a panic in the session step: %+v", res.Entry)
	}
}

// A panic anywhere in the step (here the Claude readiness check) never ends the Bridge and never turns a successful clone into clone_failed.
func TestAPanicOutsideTheCreateCallLeavesTheCloneCloned(t *testing.T) {
	h := newHarness(t)
	h.svc.SetSessions(&fakeSessions{}, func(string) bool { panic("boom") })
	res, err := h.onboard("shyntr", "shyntr/shyntr", "key-panic-00002", HarnessClaude)
	if err != nil {
		t.Fatal(err)
	}
	if res.Entry.State != StateCloned || !res.Cloned {
		t.Fatalf("a panic in the session step: %+v", res.Entry)
	}
}

// A project whose OpenCode session exists but whose Claude root was not admitted may try the Claude step again; the OpenCode session is never created twice.
func TestRetryOfAnotherHarnessNeverCreatesASecondOpenCodeSession(t *testing.T) {
	h := newHarness(t)
	fs := &fakeSessions{}
	ready := false
	h.svc.SetSessions(fs, func(string) bool { return ready })
	res, err := h.onboard("shyntr", "shyntr/shyntr", "key-other-000001", HarnessOpenCode, HarnessClaude)
	if err != nil || res.Entry.State != StateCloned || res.Entry.Steps[HarnessOpenCode] != StepSessionReady || res.Entry.Steps[HarnessClaude] != StepRootNotAllowed {
		t.Fatalf("setup: %+v %v", res.Entry, err)
	}
	ready = true
	res, err = h.onboard("shyntr", "shyntr/shyntr", "key-other-000002", HarnessOpenCode, HarnessClaude)
	if err != nil || res.Entry.State != StateSessionReady || res.Entry.Steps[HarnessClaude] != StepRootReady {
		t.Fatalf("retry: %+v %v", res.Entry, err)
	}
	if fs.count() != 1 || h.run.count() != 1 {
		t.Fatalf("%d sessions, %d clones", fs.count(), h.run.count())
	}
}

func TestFinishedNamesThePhaseAndTheSteps(t *testing.T) {
	h, _ := sessionHarness(t, true)
	var got []Finished
	var mu sync.Mutex
	h.svc.OnFinish(func(f Finished) { mu.Lock(); got = append(got, f); mu.Unlock() })
	if _, err := h.onboard("shyntr", "shyntr/shyntr", "key-finish-0001", HarnessOpenCode, HarnessClaude); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(got) != 1 || got[0].Phase != "clone" || got[0].Steps[HarnessOpenCode] != StepSessionReady || got[0].Steps[HarnessClaude] != StepRootReady {
		t.Fatalf("finished: %+v", got)
	}
}

func TestStepsRoundTripAndOnlyClosedWordsAreAccepted(t *testing.T) {
	cfg, dir := testConfig(t)
	r := open(t, cfg, true)
	if _, err := r.Add("a", "shyntr/a", []string{HarnessOpenCode, HarnessClaude}, false); err != nil {
		t.Fatal(err)
	}
	if err := r.SetState("a", StateRegistered, StateCloning); err != nil {
		t.Fatal(err)
	}
	if err := r.Update("a", StateCloning, StateCloned, map[string]string{HarnessOpenCode: StepSessionReady, HarnessClaude: StepRootReady}); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []map[string]string{{HarnessOpenCode: "exploded"}, {"gemini": StepSessionReady}, {HarnessOpenCode: "/etc/passwd"}} {
		if err := r.Update("a", StateCloned, StateCloned, bad); err == nil {
			t.Fatalf("steps %v accepted", bad)
		}
	}
	if err := r.Update("a", StateRegistered, StateCloned, nil); err == nil {
		t.Fatal("a transition from a state the project is not in was accepted")
	}
	r.Close()
	again := open(t, cfg, true)
	got := again.List()
	if len(got) != 1 || got[0].Steps[HarnessOpenCode] != StepSessionReady || got[0].Steps[HarnessClaude] != StepRootReady || got[0].State != StateCloned {
		t.Fatalf("steps did not persist: %+v", got)
	}
	// a file with an unknown step word is ignored with a warning, never trusted
	writeFile(t, dir, fmt.Sprintf(`{"v":1,"entries":[{"name":"a","remote":"shyntr/a","harnesses":["opencode"],"trust_instructions":false,"state":"cloned","created_at":"2026-12-04T10:00:00Z","steps":{"opencode":"pwned"}}]}`), 0o600)
	again.Close()
	third := open(t, cfg, false)
	if third.Len() != 0 || len(third.Warnings()) != 1 {
		t.Fatalf("entry with an unknown step: len=%d warnings=%v", third.Len(), third.Warnings())
	}
}

func TestUpdateLeavesTheStepsAloneWhenNoneAreGivenAndRemovesOnEmptyValue(t *testing.T) {
	cfg, _ := testConfig(t)
	r := open(t, cfg, true)
	if _, err := r.Add("a", "shyntr/a", nil, false); err != nil {
		t.Fatal(err)
	}
	if err := r.SetState("a", StateRegistered, StateCloning); err != nil {
		t.Fatal(err)
	}
	if err := r.Update("a", StateCloning, StateCloned, map[string]string{HarnessOpenCode: StepSessionFailed}); err != nil {
		t.Fatal(err)
	}
	if err := r.SetState("a", StateCloned, StateSessionReady); err != nil {
		t.Fatal(err)
	}
	if e, _ := r.Get("a"); e.Steps[HarnessOpenCode] != StepSessionFailed {
		t.Fatalf("SetState dropped the steps: %+v", e)
	}
	if err := r.Update("a", StateSessionReady, StateSessionReady, map[string]string{HarnessOpenCode: ""}); err != nil {
		t.Fatal(err)
	}
	if e, _ := r.Get("a"); len(e.Steps) != 0 {
		t.Fatalf("an empty value did not remove the step: %+v", e.Steps)
	}
}

func TestTrustProjectConfigConfiguration(t *testing.T) {
	base := func() map[string]string {
		return map[string]string{EnvRemoteAllow: "shyntr", EnvCloneRoot: "/srv/p", EnvRegistryDir: "/var/lib/cirak/projects"}
	}
	m := base()
	m[EnvTrustProjectConfig] = "shyntr, docs"
	c, err := FromEnv(envOf(m))
	if err != nil || c == nil || !c.Trusts("shyntr") || !c.Trusts("docs") || c.Trusts("other") || c.Trusts("") {
		t.Fatalf("trust list: %+v %v", c, err)
	}
	m = base()
	c, err = FromEnv(envOf(m))
	if err != nil || c.Trusts("shyntr") || len(c.TrustProjectConfig) != 0 {
		t.Fatalf("default must trust nothing: %+v %v", c, err)
	}
	for name, v := range map[string]string{"not a name": "Bad Name", "a path": "../x", "duplicate": "a,a", "empty element": "a,,b", "dot": "."} {
		m = base()
		m[EnvTrustProjectConfig] = v
		if _, err := FromEnv(envOf(m)); err == nil {
			t.Errorf("%s: %q accepted", name, v)
		}
	}
	m = base()
	m[EnvTrustProjectConfig] = strings.Repeat("a,", 600) + "b"
	if _, err := FromEnv(envOf(m)); err == nil {
		t.Error("an oversized trust list was accepted")
	}
}

var _ = fmt.Sprintf

// Review #1058 P2: the Claude step is not reported from a global switch. The Claude adapter is asked about THE PROJECT'S DIRECTORY
// (<clone_root>/<name>), so a root Claude would refuse is never reported root_ready or session_ready.
func TestClaudeReadyIsAskedAboutTheProjectDirectory(t *testing.T) {
	h := newHarness(t)
	var asked []string
	h.svc.SetSessions(&fakeSessions{}, func(dir string) bool { asked = append(asked, dir); return strings.HasSuffix(dir, "/ok") })
	res, err := h.onboard("shyntr", "shyntr/shyntr", "key-dir-0000001", HarnessClaude)
	if err != nil {
		t.Fatal(err)
	}
	if len(asked) != 1 || asked[0] != filepath.Join(h.root, "shyntr") {
		t.Fatalf("the adapter was asked about %v, want the project directory", asked)
	}
	if res.Entry.Steps[HarnessClaude] != StepRootNotAllowed || res.Entry.State != StateCloned {
		t.Fatalf("a root the adapter refuses was reported ready: %+v", res.Entry)
	}
	res, err = h.onboard("ok", "shyntr/ok", "key-dir-0000002", HarnessClaude)
	if err != nil || res.Entry.Steps[HarnessClaude] != StepRootReady || res.Entry.State != StateSessionReady {
		t.Fatalf("the accepted directory: %+v %v", res.Entry, err)
	}
}

// Review #1058 P3-4: a dangling relative .opencode link (its target is missing INSIDE the clone) is configuration present. The existing link case points
// outside the clone, which os.Root refuses with another error, so it could not tell Lstat from Stat.
func TestADanglingRelativeOpenCodeLinkIsProjectConfiguration(t *testing.T) {
	h, fs := sessionHarness(t, false)
	h.run.fn = func(ctx context.Context, spec RunSpec) (RunResult, error) {
		if _, err := goodClone(t)(ctx, spec); err != nil {
			return RunResult{}, err
		}
		return RunResult{}, os.Symlink("missing-target", filepath.Join(destOf(spec), ".opencode"))
	}
	res, err := h.onboard("shyntr", "shyntr/shyntr", "key-dangle-001")
	if err != nil {
		t.Fatal(err)
	}
	if fs.count() != 0 || res.Entry.Steps[HarnessOpenCode] != StepProjectConfigPresent {
		t.Fatalf("a dangling .opencode link was not configuration: %+v (%d calls)", res.Entry, fs.count())
	}
	if got, err := ProjectConfigPresent(h.root, "shyntr"); err != nil || !got {
		t.Fatalf("ProjectConfigPresent: %v %v", got, err)
	}
}
