package overlay

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// HOME-WORDS (#2884, D237 (3), D245 item 8): a bound workspace's record keeps, per agent, the first request a person gave it (written once, by the Bridge) and the agent's short job.
// A record without them writes none (every earlier file keeps its bytes).
func TestAnAgentsFirstRequestIsKeptOnceInTheRecordAndNothingElseChanges(t *testing.T) {
	dir := newDir(t)
	s, err := Open(dir, clockAt(time.Now()))
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if err := s.PutWorkspace(ctx, boundRec(wsA)); err != nil {
		t.Fatal(err)
	}
	before, _ := os.ReadFile(filepath.Join(dir, WorkspacesFileName))
	for _, k := range []string{"first_requests", "short_jobs"} {
		if strings.Contains(string(before), k) {
			t.Fatalf("a record without one writes %s:\n%s", k, before)
		}
	}
	written, err := s.RecordFirstRequest(ctx, wsA, "popper", "Test the sign-in page")
	if err != nil || !written {
		t.Fatalf("first: %v %v", written, err)
	}
	if written, err = s.RecordFirstRequest(ctx, wsA, "popper", "Something else"); err != nil || written {
		t.Fatalf("second must not overwrite: %v %v", written, err)
	}
	if written, err = s.RecordFirstRequest(ctx, wsA, "kindi", "Fix the footer"); err != nil || !written {
		t.Fatalf("another agent: %v %v", written, err)
	}
	if err := s.SetShortJob(ctx, wsA, "popper", "Sign-in tests"); err != nil {
		t.Fatal(err)
	}
	s.Close()
	raw, _ := os.ReadFile(filepath.Join(dir, WorkspacesFileName))
	if !strings.Contains(string(raw), `"first_requests":{"kindi":"Fix the footer","popper":"Test the sign-in page"}`) || !strings.Contains(string(raw), `"short_jobs":{"popper":"Sign-in tests"}`) {
		t.Fatalf("the file:\n%s", raw)
	}
	s2, err := Open(dir, clockAt(time.Now()))
	if err != nil {
		t.Fatal(err)
	}
	defer s2.Close()
	recs, err := s2.WorkspaceRecords()
	if err != nil || len(recs) != 1 || recs[0].FirstRequests["popper"] != "Test the sign-in page" || recs[0].FirstRequests["kindi"] != "Fix the footer" || recs[0].ShortJobs["popper"] != "Sign-in tests" {
		t.Fatalf("read back %+v %v", recs, err)
	}
	// a plain Put (the callers of Put do not carry them) keeps both
	r := recs[0]
	r.FirstRequests, r.ShortJobs = nil, nil
	r.State = "stopped"
	if err := s2.PutWorkspace(ctx, r); err != nil {
		t.Fatal(err)
	}
	recs, _ = s2.WorkspaceRecords()
	if recs[0].State != "stopped" || len(recs[0].FirstRequests) != 2 || len(recs[0].ShortJobs) != 1 {
		t.Errorf("a Put lost them: %+v", recs[0])
	}
}

func TestAFirstRequestOfAnotherShapeIsRefusedAndNothingIsWritten(t *testing.T) {
	dir := newDir(t)
	s, err := Open(dir, clockAt(time.Now()))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := context.Background()
	if err := s.PutWorkspace(ctx, boundRec(wsA)); err != nil {
		t.Fatal(err)
	}
	before, _ := os.ReadFile(filepath.Join(dir, WorkspacesFileName))
	for name, bad := range map[string]func() error{
		"an agent that is a path":   func() error { _, e := s.RecordFirstRequest(ctx, wsA, "../x", "x"); return e },
		"no agent":                  func() error { _, e := s.RecordFirstRequest(ctx, wsA, "", "x"); return e },
		"an unknown record":         func() error { _, e := s.RecordFirstRequest(ctx, wsB, "popper", "x"); return e },
		"a bad workspace ID":        func() error { _, e := s.RecordFirstRequest(ctx, "nope", "popper", "x"); return e },
		"an empty text":             func() error { _, e := s.RecordFirstRequest(ctx, wsA, "popper", ""); return e },
		"a text with a line break":  func() error { _, e := s.RecordFirstRequest(ctx, wsA, "popper", "a\nb"); return e },
		"a text with a control":     func() error { _, e := s.RecordFirstRequest(ctx, wsA, "popper", "a\x01b"); return e },
		"a text over 200 runes":     func() error { _, e := s.RecordFirstRequest(ctx, wsA, "popper", strings.Repeat("é", 201)); return e },
		"invalid UTF-8":             func() error { _, e := s.RecordFirstRequest(ctx, wsA, "popper", "a\xffb"); return e },
		"a short job over 18 runes": func() error { return s.SetShortJob(ctx, wsA, "popper", strings.Repeat("a", 19)) },
		"a short job with a break":  func() error { return s.SetShortJob(ctx, wsA, "popper", "a\nb") },
		"a short job of nothing":    func() error { return s.SetShortJob(ctx, wsA, "popper", "") },
	} {
		if err := bad(); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	// 200 runes exactly is fine
	if _, err := s.RecordFirstRequest(ctx, wsA, "popper", strings.Repeat("é", 200)); err != nil {
		t.Errorf("200 runes: %v", err)
	}
	after, _ := os.ReadFile(filepath.Join(dir, WorkspacesFileName))
	if strings.Contains(string(before), "first_requests") || !strings.Contains(string(after), "first_requests") {
		t.Fatalf("before/after unexpected")
	}
}

// the number of agents with a first request is bounded, like the seed's agents
func TestTheFirstRequestsOfOneWorkspaceAreBounded(t *testing.T) {
	dir := newDir(t)
	s, err := Open(dir, clockAt(time.Now()))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := context.Background()
	if err := s.PutWorkspace(ctx, boundRec(wsA)); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < maxSeedAgents; i++ {
		if _, err := s.RecordFirstRequest(ctx, wsA, "a"+strings.Repeat("b", i%10)+string(rune('a'+i/10)), "x"); err != nil {
			t.Fatalf("%d: %v", i, err)
		}
	}
	if _, err := s.RecordFirstRequest(ctx, wsA, "overflow", "x"); err == nil {
		t.Error("the bound was not held")
	}
}

// a record file that holds first requests of a bad shape is refused when read, not shown
func TestAFileWithABadFirstRequestIsRefusedAtRead(t *testing.T) {
	for name, entry := range map[string]string{
		"a path agent":  `"first_requests":{"../x":"y"}`,
		"a line break":  `"first_requests":{"popper":"a\nb"}`,
		"a long job":    `"short_jobs":{"popper":"aaaaaaaaaaaaaaaaaaaaaaaaa"}`,
		"an empty text": `"first_requests":{"popper":""}`,
	} {
		dir := newDir(t)
		s, err := Open(dir, clockAt(time.Now()))
		if err != nil {
			t.Fatal(err)
		}
		if err := s.PutWorkspace(context.Background(), boundRec(wsA)); err != nil {
			t.Fatal(err)
		}
		s.Close()
		p := filepath.Join(dir, WorkspacesFileName)
		raw, _ := os.ReadFile(p)
		i := strings.Index(string(raw), `"receipt"`)
		if i < 0 {
			t.Fatalf("%s: no receipt in %s", name, raw)
		}
		bad := string(raw[:i]) + entry + "," + string(raw[i:])
		if err := os.WriteFile(p, []byte(bad), 0o600); err != nil {
			t.Fatal(err)
		}
		s2, err := Open(dir, clockAt(time.Now()))
		if err == nil {
			_, rerr := s2.WorkspaceRecords()
			s2.Close()
			if rerr == nil {
				t.Errorf("%s: read without a refusal", name)
			}
		}
	}
}

// the record of an agent goes when the agent is forgotten, and nothing else of the workspace or of another agent
func TestForgetAgentRemovesWhatTheRecordKeptOfThatAgentOnly(t *testing.T) {
	dir := newDir(t)
	s, err := Open(dir, clockAt(time.Now()))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := context.Background()
	if err := s.PutWorkspace(ctx, boundRec(wsA)); err != nil {
		t.Fatal(err)
	}
	for _, a := range []string{"popper", "kindi"} {
		if _, err := s.RecordFirstRequest(ctx, wsA, a, "job of "+a); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.SetShortJob(ctx, wsA, "popper", "short"); err != nil {
		t.Fatal(err)
	}
	if err := s.ForgetAgent(ctx, wsA, "popper"); err != nil {
		t.Fatal(err)
	}
	recs, _ := s.WorkspaceRecords()
	if len(recs[0].FirstRequests) != 1 || recs[0].FirstRequests["kindi"] != "job of kindi" || recs[0].ShortJobs != nil {
		t.Fatalf("after forgetting popper: %+v", recs[0])
	}
	if err := s.ForgetAgent(ctx, wsA, "kindi"); err != nil {
		t.Fatal(err)
	}
	raw, _ := os.ReadFile(filepath.Join(dir, WorkspacesFileName))
	if strings.Contains(string(raw), "first_requests") || strings.Contains(string(raw), "short_jobs") {
		t.Errorf("the keys stay when the last agent goes:\n%s", raw)
	}
	if err := s.ForgetAgent(ctx, wsB, "kindi"); err != nil { // not there: no error
		t.Errorf("unknown record: %v", err)
	}
	if err := s.ForgetAgent(ctx, wsA, "../x"); err == nil {
		t.Error("a bad agent name")
	}
}

// P2-1 of #3023: what a person typed does not outlive the workspace. The tombstone keeps neither text, and no late write puts one back.
func TestARemovedWorkspaceKeepsNoFirstRequestAndTakesNoLateOne(t *testing.T) {
	dir := newDir(t)
	s, err := Open(dir, clockAt(time.Now()))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := context.Background()
	rec := boundRec(wsA)
	if err := s.PutWorkspace(ctx, rec); err != nil {
		t.Fatal(err)
	}
	if _, err := s.RecordFirstRequest(ctx, wsA, "popper", "fix the footer"); err != nil {
		t.Fatal(err)
	}
	if err := s.SetShortJob(ctx, wsA, "popper", "footer"); err != nil {
		t.Fatal(err)
	}
	rec.State = "deleted"
	if err := s.PutWorkspace(ctx, rec); err != nil {
		t.Fatal(err)
	}
	if ok, err := s.RecordFirstRequest(ctx, wsA, "kindi", "a late prompt"); ok || err != nil {
		t.Errorf("a late write into a removed workspace: %v %v", ok, err)
	}
	if err := s.SetShortJob(ctx, wsA, "kindi", "late"); err != nil {
		t.Errorf("late short job: %v", err)
	}
	raw, _ := os.ReadFile(filepath.Join(dir, WorkspacesFileName))
	for _, bad := range []string{"fix the footer", "footer", "a late prompt", "first_requests", "short_jobs"} {
		if strings.Contains(string(raw), bad) {
			t.Errorf("the file still holds %q:\n%s", bad, raw)
		}
	}
}

// P3-1 of #3023: format characters (bidi controls, zero-width, BOM) are not text the store keeps
func TestFormatCharactersAreNotKeptAsAFirstRequest(t *testing.T) {
	dir := newDir(t)
	s, err := Open(dir, clockAt(time.Now()))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := context.Background()
	if err := s.PutWorkspace(ctx, boundRec(wsA)); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{"fix \u202eoof", "a\u200bb", "\ufeffhello"} {
		if ok, err := s.RecordFirstRequest(ctx, wsA, "popper", bad); ok || err == nil {
			t.Errorf("%q kept: %v %v", bad, ok, err)
		}
	}
}

// MODEL-PER-AGENT-2: the record keeps the model an agent was asked to use and the model its last run really used; the Bridge's writes only, replaced each time, bounded and closed in shape,
// kept by a Put, gone with ForgetAgent and with a removed workspace, and absent keys leave every earlier file as it was.
func TestTheRecordKeepsTheAskedAndTheRanModelOfAnAgent(t *testing.T) {
	dir := newDir(t)
	s, err := Open(dir, clockAt(time.Now()))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := context.Background()
	rec := boundRec(wsA)
	if err := s.PutWorkspace(ctx, rec); err != nil {
		t.Fatal(err)
	}
	raw0, _ := os.ReadFile(filepath.Join(dir, WorkspacesFileName))
	if strings.Contains(string(raw0), "agent_models") || strings.Contains(string(raw0), "ran_models") {
		t.Fatalf("keys without a model:\n%s", raw0)
	}
	if err := s.SetAgentModel(ctx, wsA, "popper", "opus"); err != nil {
		t.Fatal(err)
	}
	if err := s.SetAgentModel(ctx, wsA, "popper", "sonnet"); err != nil { // replaced
		t.Fatal(err)
	}
	if err := s.SetRanModel(ctx, wsA, "popper", "claude-sonnet-4-5"); err != nil {
		t.Fatal(err)
	}
	if err := s.SetAgentModel(ctx, wsA, "kindi", "haiku"); err != nil {
		t.Fatal(err)
	}
	if err := s.PutWorkspace(ctx, rec); err != nil { // a Put that carries none keeps them
		t.Fatal(err)
	}
	recs, _ := s.WorkspaceRecords()
	if got := recs[0]; got.AgentModels["popper"] != "sonnet" || got.RanModels["popper"] != "claude-sonnet-4-5" || got.AgentModels["kindi"] != "haiku" || got.RanModels["kindi"] != "" {
		t.Fatalf("record: %+v %+v", got.AgentModels, got.RanModels)
	}
	for _, bad := range []string{"", "has space", "a\nb", "../x", "x\u202ey", strings.Repeat("m", 81)} {
		if err := s.SetAgentModel(ctx, wsA, "popper", bad); err == nil {
			t.Errorf("%q kept as a model", bad)
		}
	}
	if err := s.SetRanModel(ctx, wsA, "../x", "opus"); err == nil {
		t.Error("a bad agent name")
	}
	if err := s.ForgetAgent(ctx, wsA, "popper"); err != nil {
		t.Fatal(err)
	}
	recs, _ = s.WorkspaceRecords()
	if recs[0].AgentModels["popper"] != "" || recs[0].RanModels["popper"] != "" || recs[0].AgentModels["kindi"] != "haiku" {
		t.Fatalf("after forgetting popper: %+v %+v", recs[0].AgentModels, recs[0].RanModels)
	}
	rec.State = "deleted"
	if err := s.PutWorkspace(ctx, rec); err != nil {
		t.Fatal(err)
	}
	if err := s.SetRanModel(ctx, wsA, "kindi", "opus"); err != nil {
		t.Fatal(err)
	}
	raw, _ := os.ReadFile(filepath.Join(dir, WorkspacesFileName))
	if strings.Contains(string(raw), "haiku") || strings.Contains(string(raw), "agent_models") || strings.Contains(string(raw), "ran_models") {
		t.Errorf("a removed workspace keeps or takes a model:\n%s", raw)
	}
}
