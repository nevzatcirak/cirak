package mcp

import (
	"context"
	"strings"
	"sync"
	"testing"

	"github.com/nevzatcirak/cirak/internal/adapters/claudecode"
	"github.com/nevzatcirak/cirak/internal/execution"
	"github.com/nevzatcirak/cirak/internal/lifecycle"
)

// ADR-035 slice S1 (D61) at the MCP layer: create_session {harness:"claudecode"}. The adapter is a fake creator; the runner
// tests (internal/adapters/claudecode/runner/create_test.go) pin the bootstrap child itself.

const createdUUID = "c0ffee00-0000-4000-8000-000000000001"

type fakeCreator struct {
	*fakeRootClaude
	mu    sync.Mutex
	can   bool
	calls []claudecode.CreateParams
	res   claudecode.CreateResult
	err   error
	// hook runs inside CreateSession after the call is recorded, outside the lock (R998-FIX-1: a panic, a replaced directory).
	hook func(claudecode.CreateParams)
	// listHook runs inside ListByRoot, which create_session calls between the authorization and the re-check.
	listHook func()
}

func (f *fakeCreator) ListByRoot(ctx context.Context) ([]claudecode.Session, error) {
	if f.listHook != nil {
		f.listHook()
	}
	return f.fakeRootClaude.ListByRoot(ctx)
}

func (f *fakeCreator) CanCreate() bool { return f.can }

func (f *fakeCreator) CreateSession(_ context.Context, p claudecode.CreateParams) (claudecode.CreateResult, error) {
	f.mu.Lock()
	f.calls = append(f.calls, p)
	res, err, hook := f.res, f.err, f.hook
	f.mu.Unlock()
	if hook != nil {
		hook(p)
	}
	return res, err
}

func (f *fakeCreator) n() int { f.mu.Lock(); defer f.mu.Unlock(); return len(f.calls) }

func okCreate() claudecode.CreateResult {
	return claudecode.CreateResult{SessionID: "claudecode:" + createdUUID, Started: true, Outcome: "completed", Admitted: true}
}

func newClaudeCreateEnv(t *testing.T, mod func(*lifecycle.Config)) (*createEnv, *fakeCreator) {
	t.Helper()
	e := newCreateEnv(t, mod)
	f := &fakeCreator{fakeRootClaude: &fakeRootClaude{fakeClaude: newFakeClaude()}, can: true, res: okCreate()}
	e.s.Claude = f
	return e, f
}

// ADR-035 S2: the output and the audit carry the profile the adapter selected from the directory; any other value is read_only.
func TestClaudeCreateReportsTheWorkerProfile(t *testing.T) {
	for adapter, want := range map[string]string{"worker": "worker", "read_only": "read_only", "": "read_only", "bypass": "read_only"} {
		e, f := newClaudeCreateEnv(t, nil)
		f.res.Profile = adapter
		sub := e.mkdirs(e.rootB, "w1")
		gitAt(t, sub)
		out := e.mustCreate(args{Harness: "claudecode", Root: e.rootB, Subdirectory: "w1", IdempotencyKey: "key-cc-wk0001"})
		if out.Profile != want {
			t.Errorf("adapter profile %q: output %q, want %q", adapter, out.Profile, want)
		}
	}
}

func TestClaudeCreateTwoUserIsForbiddenWithNoExec(t *testing.T) {
	e, f := newClaudeCreateEnv(t, nil)
	f.can = false
	_, err := e.create(args{Harness: "claudecode", Root: e.rootA, IdempotencyKey: "key-cc-000001"})
	if codeOf(err) != "FORBIDDEN" || !strings.Contains(err.Error(), "claude_two_user") || f.n() != 0 {
		t.Fatalf("two_user: %v, %d creates", err, f.n())
	}
	// no adapter at all is a FORBIDDEN too, and never an OpenCode POST
	e2 := newCreateEnv(t, nil)
	if _, err := e2.create(args{Harness: "claudecode", Root: e2.rootA, IdempotencyKey: "key-cc-000002"}); codeOf(err) != "FORBIDDEN" || e2.count("POST") != 0 {
		t.Fatalf("claude off: %v, %d POSTs", err, e2.count("POST"))
	}
	// a refused key is free again (a definite refusal)
	f.can = true
	if _, err := e.create(args{Harness: "claudecode", Root: e.rootA, IdempotencyKey: "key-cc-000001"}); err != nil {
		t.Fatalf("after the refusal: %v", err)
	}
}

func TestClaudeCreateHappyPathReturnsTheProfileAndMakesNoOpenCodeWrite(t *testing.T) {
	e, f := newClaudeCreateEnv(t, nil)
	sub := e.mkdirs(e.rootB, "w1")
	gitAt(t, sub)
	out := e.mustCreate(args{Harness: "claudecode", Root: e.rootB, Subdirectory: "w1", Title: "ignored", IdempotencyKey: "key-cc-000003"})
	want := CreateOutput{SessionID: "claudecode:" + createdUUID, Root: e.rootB, Directory: sub, Created: true, Profile: "read_only", Tools: "Read,Glob,Grep",
		TitleNote: "the title is not kept: a Claude Code session has no title of its own here"} // RUN-ANSWERS (#3019): a title that was given is not silently dropped
	if out != want {
		t.Fatalf("output %+v, want %+v", out, want)
	}
	if f.n() != 1 || f.calls[0].Dir != sub || f.calls[0].KeyHash != keyHash16("key-cc-000003") || e.count("POST") != 0 {
		t.Fatalf("calls %+v, %d POSTs", f.calls, e.count("POST"))
	}
	// opencode keeps its output: no profile
	if oc := e.mustCreate(args{Root: e.rootA, IdempotencyKey: "key-cc-000004"}); oc.Profile != "" {
		t.Fatalf("opencode output carries a profile: %+v", oc)
	}
}

func TestClaudeCreateUnknownOutcomes(t *testing.T) {
	for name, tc := range map[string]struct {
		res      claudecode.CreateResult
		mismatch bool
	}{
		"identity mismatch":         {claudecode.CreateResult{SessionID: "claudecode:" + createdUUID, Started: true, Outcome: "unknown", IdentityMismatch: true}, true},
		"exit 0 without transcript": {claudecode.CreateResult{SessionID: "claudecode:" + createdUUID, Started: true, Outcome: "completed"}, false},
		"timeout":                   {claudecode.CreateResult{SessionID: "claudecode:" + createdUUID, Started: true, Outcome: "unknown"}, false},
		"failed result":             {claudecode.CreateResult{SessionID: "claudecode:" + createdUUID, Started: true, Outcome: "failed"}, false},
	} {
		t.Run(name, func(t *testing.T) {
			e, f := newClaudeCreateEnv(t, nil)
			f.res = tc.res
			_, err := e.create(args{Harness: "claudecode", Root: e.rootA, IdempotencyKey: "key-cc-000005"})
			var ce *createError
			if codeOf(err) != "UNKNOWN_OUTCOME" || !strings.Contains(err.Error(), createdUUID) {
				t.Fatalf("%v", err)
			}
			if asCreateError(err, &ce); (ce != nil && ce.IdentityMismatch) != tc.mismatch {
				t.Fatalf("identity_mismatch flag: %+v", ce)
			}
			// never retried: the same key returns the recorded outcome with no second bootstrap
			if _, err := e.create(args{Harness: "claudecode", Root: e.rootA, IdempotencyKey: "key-cc-000005"}); codeOf(err) != "UNKNOWN_OUTCOME" || f.n() != 1 {
				t.Fatalf("replay of an unknown outcome: %v, %d creates", err, f.n())
			}
		})
	}
}

func asCreateError(err error, out **createError) {
	for err != nil {
		if ce, ok := err.(*createError); ok {
			*out = ce
			return
		}
		u, ok := err.(interface{ Unwrap() error })
		if !ok {
			return
		}
		err = u.Unwrap()
	}
}

func TestClaudeCreateRefusalBeforeAnyChildFreesTheKey(t *testing.T) {
	e, f := newClaudeCreateEnv(t, nil)
	f.res, f.err = claudecode.CreateResult{Redraw: true}, execution.Fail("UPSTREAM_FAILURE", "uuid_collision: the drawn session ids already exist")
	if _, err := e.create(args{Harness: "claudecode", Root: e.rootA, IdempotencyKey: "key-cc-000006"}); codeOf(err) != "UPSTREAM_FAILURE" || !strings.Contains(err.Error(), "uuid_collision") {
		t.Fatalf("collision: %v", err)
	}
	f.res, f.err = okCreate(), nil
	if _, err := e.create(args{Harness: "claudecode", Root: e.rootA, IdempotencyKey: "key-cc-000006"}); err != nil || f.n() != 2 {
		t.Fatalf("a collision is a definite refusal and the key is free: %v, %d", err, f.n())
	}
}

func TestClaudeCreateCountsRootAdmittedSessionsAndAnIncompleteCountIsSessionLimit(t *testing.T) {
	e, f := newClaudeCreateEnv(t, func(c *lifecycle.Config) { c.Roots[0].MaxSessions = 2 })
	f.listErr = claudecode.ErrBudget
	if _, err := e.create(args{Harness: "claudecode", Root: e.rootA, IdempotencyKey: "key-cc-000007"}); codeOf(err) != "SESSION_LIMIT" || f.n() != 0 {
		t.Fatalf("incomplete count: %v, %d creates", err, f.n())
	}
	f.listErr = nil
	f.list = []claudecode.Session{{ID: "claudecode:a", Root: e.rootA}, {ID: "claudecode:b", Root: e.rootA + "/sub"}, {ID: "claudecode:c", Root: "/elsewhere"}}
	if _, err := e.create(args{Harness: "claudecode", Root: e.rootA, IdempotencyKey: "key-cc-000008"}); codeOf(err) != "SESSION_LIMIT" || f.n() != 0 {
		t.Fatalf("root cap: %v, %d creates", err, f.n())
	}
	// the OpenCode sessions under the root do not count against the Claude cap, and the reverse (caps per harness)
	e.listing[e.rootA] = nil
	f.list = f.list[:1]
	if _, err := e.create(args{Harness: "claudecode", Root: e.rootA, IdempotencyKey: "key-cc-000009"}); err != nil || f.n() != 1 {
		t.Fatalf("under the cap: %v", err)
	}
	// the hourly cap is shared by both harnesses
	e2, f2 := newClaudeCreateEnv(t, func(c *lifecycle.Config) { c.CreatePerHour = 1 })
	e2.mustCreate(args{Root: e2.rootA, IdempotencyKey: "key-cc-000010"})
	if _, err := e2.create(args{Harness: "claudecode", Root: e2.rootA, IdempotencyKey: "key-cc-000011"}); codeOf(err) != "SESSION_LIMIT" || f2.n() != 0 {
		t.Fatalf("shared hourly cap: %v", err)
	}
}

func TestClaudeCreateIdempotencyIncludesTheHarness(t *testing.T) {
	e, f := newClaudeCreateEnv(t, nil)
	first := e.mustCreate(args{Harness: "claudecode", Root: e.rootA, IdempotencyKey: "key-cc-000012"})
	again := e.mustCreate(args{Harness: "claudecode", Root: e.rootA, IdempotencyKey: "key-cc-000012"})
	if !again.Replay || unflagged(again) != first || f.n() != 1 {
		t.Fatalf("replay %+v vs %+v, %d creates", again, first, f.n())
	}
	for _, h := range []string{"", "opencode"} {
		if _, err := e.create(args{Harness: h, Root: e.rootA, IdempotencyKey: "key-cc-000012"}); codeOf(err) != "IDEMPOTENCY_CONFLICT" {
			t.Fatalf("harness %q with the claudecode key: %v", h, err)
		}
	}
	if e.count("POST") != 0 || f.n() != 1 {
		t.Fatal("a conflict wrote")
	}
	// the default and an explicit opencode are the same request
	oc := e.mustCreate(args{Root: e.rootA, IdempotencyKey: "key-cc-000013"})
	if r := e.mustCreate(args{Harness: "opencode", Root: e.rootA, IdempotencyKey: "key-cc-000013"}); !r.Replay || unflagged(r) != oc {
		t.Fatalf("explicit opencode is not the default request: %+v", r)
	}
	if _, err := e.create(args{Harness: "claudecode", Root: e.rootA, IdempotencyKey: "key-cc-000013"}); codeOf(err) != "IDEMPOTENCY_CONFLICT" {
		t.Fatalf("claudecode with the opencode key: %v", err)
	}
}

func TestClaudeCreateReadOnlyAndBadHarness(t *testing.T) {
	e, f := newClaudeCreateEnv(t, nil)
	if _, err := e.create(args{Harness: "cursor", Root: e.rootA, IdempotencyKey: "key-cc-000014"}); codeOf(err) != "INVALID_INPUT" {
		t.Fatalf("unknown harness: %v", err)
	}
	e.s.ReadOnly = true
	if _, err := e.create(args{Harness: "claudecode", Root: e.rootA, IdempotencyKey: "key-cc-000015"}); codeOf(err) != "FORBIDDEN" || f.n() != 0 {
		t.Fatalf("read-only: %v", err)
	}
}

// ADR-022 S9 is not accepted: there is no first prompt, so a caller prompt can never reach the bootstrap (DESIGN-QUESTION in
// ADR-035 section 7). The create args carry none, and the adapter is never handed one.
func TestClaudeCreateNeverCarriesACallerPrompt(t *testing.T) {
	e, f := newClaudeCreateEnv(t, nil)
	if err := validateArgs("create_session", args{Harness: "claudecode", Root: e.rootA, IdempotencyKey: "key-cc-000016", Prompt: "rm -rf /"}); codeOf(err) != "INVALID_INPUT" {
		t.Fatalf("a prompt passed validation: %v", err)
	}
	if f.n() != 0 {
		t.Fatal("the adapter was called")
	}
}

func TestClaudeCreateCapabilityOnlyWhenConfigured(t *testing.T) {
	e, f := newClaudeCreateEnv(t, nil)
	if ok, why := e.s.claudeCreationCapability(); !ok || why != "" {
		t.Fatalf("configured: %v %q", ok, why)
	}
	f.can = false
	if ok, why := e.s.claudeCreationCapability(); ok || !strings.Contains(why, "single_user") {
		t.Fatalf("two_user: %v %q", ok, why)
	}
	f.can = true
	e.s.ReadOnly = true
	if ok, _ := e.s.claudeCreationCapability(); ok {
		t.Fatal("read-only")
	}
	e.s.ReadOnly, e.s.Create = false, nil
	if ok, _ := e.s.claudeCreationCapability(); ok {
		t.Fatal("no lifecycle configuration")
	}
}

func TestClaudeCreateAuditFields(t *testing.T) {
	buf := captureLog(t)
	e, f := newClaudeCreateEnv(t, nil)
	seen := 0
	f.res.Redraw = true
	e.mustCreate(args{Harness: "claudecode", Root: e.rootA, Title: "secret title", IdempotencyKey: "key-cc-000017"})
	l := oneLine(t, buf, &seen)
	wantKV(t, l, map[string]any{"harness": "claudecode", "profile": "read_only", "session_id": "claudecode:" + createdUUID, "bootstrap_outcome": "completed",
		"identity_mismatch": false, "uuid_redraw": true, "outcome": "created"})
	f.res = claudecode.CreateResult{SessionID: "claudecode:" + createdUUID, Started: true, Outcome: "unknown", IdentityMismatch: true}
	_, _ = e.create(args{Harness: "claudecode", Root: e.rootA, IdempotencyKey: "key-cc-000018"})
	l = oneLine(t, buf, &seen)
	wantKV(t, l, map[string]any{"harness": "claudecode", "identity_mismatch": true, "bootstrap_outcome": "unknown", "error_code": "UNKNOWN_OUTCOME"})
	// ADR-035 S2: a create under a worker root is audited with profile=worker
	f.res = okCreate()
	f.res.Profile = "worker"
	e.mustCreate(args{Harness: "claudecode", Root: e.rootA, IdempotencyKey: "key-cc-wk0019"})
	l = oneLine(t, buf, &seen)
	wantKV(t, l, map[string]any{"harness": "claudecode", "profile": "worker", "outcome": "created"})
	if strings.Contains(buf.String(), "secret title") || strings.Contains(buf.String(), claudecode.CirakBootstrapPrompt) {
		t.Fatal("the audit logged the title or the bootstrap text")
	}
	// a refusal before any child: no session id
	f.res, f.err = claudecode.CreateResult{SessionID: "claudecode:" + createdUUID}, execution.Fail("FORBIDDEN", "x")
	_, _ = e.create(args{Harness: "claudecode", Root: e.rootA, IdempotencyKey: "key-cc-000019"})
	l = oneLine(t, buf, &seen)
	absentKeys(t, l, "session_id", "bootstrap_outcome")
}

// #1281: a worker bootstrap refused for unapproved extensions is its own message (not identity_mismatch=true), still UNKNOWN_OUTCOME and never retried.
func TestClaudeCreateExtensionsUnapprovedIsItsOwnMessage(t *testing.T) {
	e, f := newClaudeCreateEnv(t, nil)
	f.res = claudecode.CreateResult{SessionID: "claudecode:" + createdUUID, Started: true, Outcome: "unknown", Profile: "worker",
		ExtensionsUnapproved: true, ExtensionNames: []string{"cc-plugin-synced", "Slack"}, Worker: "cws4"}
	_, err := e.create(args{Harness: "claudecode", Root: e.rootA, IdempotencyKey: "key-cc-000031"})
	var ce *createError
	asCreateError(err, &ce)
	if codeOf(err) != "UNKNOWN_OUTCOME" || ce == nil || ce.IdentityMismatch {
		t.Fatalf("%v %+v", err, ce)
	}
	for _, want := range []string{"EXTENSIONS_UNAPPROVED (cc-plugin-synced, Slack)", "cirak claude extensions approve cws4", createdUUID, "not retried"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("message %q lacks %q", err.Error(), want)
		}
	}
	if strings.Contains(err.Error(), "identity_mismatch") {
		t.Errorf("message still says identity_mismatch: %q", err.Error())
	}
	if _, err := e.create(args{Harness: "claudecode", Root: e.rootA, IdempotencyKey: "key-cc-000031"}); codeOf(err) != "UNKNOWN_OUTCOME" || f.n() != 1 {
		t.Fatalf("replay: %v, %d creates", err, f.n())
	}
}

// WIRE-1b (task #1528): a templated root (ADR-038 section 6.6) is a workspace root. Until the create path makes its workspace and its session directory, create_session on it
// is refused before anything is reserved or started: it must never create a session in the host directory of a root that is meant to run in a container.
func TestCreateOnATemplatedRootIsRefusedBeforeAnythingStartsForBothHarnesses(t *testing.T) {
	e, f := newClaudeCreateEnv(t, func(c *lifecycle.Config) { c.Roots[0].Template = "go-worker" })
	for _, h := range []string{"claudecode", "opencode", ""} {
		want := "workspace_create_not_wired"
		if h != "claudecode" {
			want = "workspace_opencode_not_wired" // WIRE-1e, D95 item 3: OpenCode has its own closed reason
		}
		_, err := e.create(args{Harness: h, Root: e.rootA, IdempotencyKey: "key-tpl-" + h + "00001"})
		if codeOf(err) != "FORBIDDEN" || !strings.Contains(err.Error(), want) {
			t.Errorf("harness %q: %v (want %s)", h, err, want)
		}
	}
	if f.n() != 0 || e.count("POST") != 0 {
		t.Errorf("something started: %d Claude creates, %d POSTs", f.n(), e.count("POST"))
	}
	// the other root is a host root and still creates; the refused keys were never reserved
	if _, err := e.create(args{Harness: "claudecode", Root: e.rootB, IdempotencyKey: "key-tpl-claudecode00001"}); err != nil {
		t.Errorf("a host root: %v", err)
	}
}

// HOTFIX-RC23-INIT (task #2006): a create in a workspace's container refused for an extension has no worker: the message names the refused plugins and the failed check, says that
// nothing is approved for a container, names no approve command, and is not a session that works.
func TestClaudeCreateInAContainerRefusedForAnExtensionNamesNoApproveCommand(t *testing.T) {
	e, f := newClaudeCreateEnv(t, nil)
	f.res = claudecode.CreateResult{SessionID: "claudecode:" + createdUUID, Started: true, Outcome: "failed",
		ExtensionsUnapproved: true, ExtensionNames: []string{"cc-plugin-unknown"}, InitDetail: "extensions_unapproved=plugins1_mcp0"}
	_, err := e.create(args{Harness: "claudecode", Root: e.rootA, IdempotencyKey: "key-cc-000032"})
	if codeOf(err) != "UNKNOWN_OUTCOME" {
		t.Fatalf("%v", err)
	}
	for _, want := range []string{"EXTENSIONS_UNAPPROVED (cc-plugin-unknown)", "extensions_unapproved=plugins1_mcp0", "nothing is approved for a container", createdUUID, "not retried"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("message %q lacks %q", err.Error(), want)
		}
	}
	for _, bad := range []string{"cirak claude extensions approve", "identity_mismatch"} {
		if strings.Contains(err.Error(), bad) {
			t.Errorf("message %q has %q", err.Error(), bad)
		}
	}
}

// The identity-mismatch message names the failed check (the closed InitDetail), not only "another session or directory".
func TestClaudeCreateIdentityMismatchNamesTheFailedCheck(t *testing.T) {
	e, f := newClaudeCreateEnv(t, nil)
	f.res = claudecode.CreateResult{SessionID: "claudecode:" + createdUUID, Started: true, Outcome: "unknown", IdentityMismatch: true, InitDetail: "plugins=4"}
	_, err := e.create(args{Harness: "claudecode", Root: e.rootA, IdempotencyKey: "key-cc-000033"})
	if err == nil || !strings.Contains(err.Error(), "identity_mismatch=true") || !strings.Contains(err.Error(), "failed check: plugins=4") {
		t.Fatalf("message: %v", err)
	}
}
