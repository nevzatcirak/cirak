package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/nevzatcirak/cirak/internal/lifecycle"
	"github.com/nevzatcirak/cirak/internal/projects"
)

// ADR-033 S3 (D55): the session step's adapter. It creates the one OpenCode session of an onboarded project through the EXISTING create_session path: the
// same authorization, caps, idempotency registry and audit line as a chat request, with no first prompt. A fake native server only; nothing here is live.

// projectEnv is a create environment whose root B plays projects.clone_root (modes create, max_depth 2) with one cloned project directory.
func projectEnv(t *testing.T, mod func(*lifecycle.Config)) (*createEnv, projects.SessionCreator, string) {
	t.Helper()
	e := newCreateEnv(t, mod)
	dir := e.mkdirs(e.rootB, "shyntr")
	gitAt(t, dir)
	sc := e.s.ProjectSessions(e.rootB)
	if sc == nil {
		t.Fatal("no session creator although the server can create sessions")
	}
	return e, sc, dir
}

const sessKey = "onboard-0123456789abcdef0123456789abcdef"

func TestProjectSessionIsCreatedThroughCreateSessionWithNoPromptAndReplaysOnce(t *testing.T) {
	buf := captureLogs(t)
	e, sc, dir := projectEnv(t, nil)
	id, err := sc.CreateSession(context.Background(), "shyntr", "shyntr", sessKey)
	if err != nil || id != "opencode:ses_new1" {
		t.Fatalf("create: %q %v", id, err)
	}
	reqs := e.requests()
	posts := 0
	for _, r := range reqs {
		if r.path != "/session" {
			t.Fatalf("a native call other than the session list and create (no first prompt, no message): %+v", r)
		}
		if r.method == http.MethodPost {
			posts++
			if r.directory != dir {
				t.Fatalf("the session was created for %q, want %q", r.directory, dir)
			}
			var b map[string]any
			if err := json.Unmarshal([]byte(r.body), &b); err != nil {
				t.Fatal(err)
			}
			if b["title"] != "shyntr" {
				t.Fatalf("the title is the project name: %v", b)
			}
			for k := range b {
				if k != "title" && k != "metadata" {
					t.Fatalf("an unexpected field %q in the create body: %v", k, b)
				}
			}
		}
	}
	if posts != 1 {
		t.Fatalf("%d POSTs", posts)
	}
	// the same key again is the recorded outcome: no second POST, the same session
	id2, err := sc.CreateSession(context.Background(), "shyntr", "shyntr", sessKey)
	if err != nil || id2 != id || e.count(http.MethodPost) != 1 {
		t.Fatalf("replay: %q %v (%d POSTs)", id2, err, e.count(http.MethodPost))
	}
	// the ordinary session_create audit line is written for both, tagged opencode
	var lines []map[string]any
	for _, l := range strings.Split(strings.TrimSpace(buf.String()), "\n") {
		m := map[string]any{}
		if json.Unmarshal([]byte(l), &m) == nil && m["event"] == "session_create" {
			lines = append(lines, m)
		}
	}
	if len(lines) != 2 || lines[0]["outcome"] != "created" || lines[1]["outcome"] != "replay" || lines[0]["harness"] != "opencode" {
		t.Fatalf("audit lines: %v", lines)
	}
}

func TestProjectSessionMapsTheCreatePathsErrorsToClosedProjectErrors(t *testing.T) {
	code := func(err error) (string, bool) {
		var pe *projects.Error
		if errors.As(err, &pe) {
			return pe.Code, pe.Retryable
		}
		return "", false
	}
	t.Run("the root cap is a definite, retryable refusal", func(t *testing.T) {
		e, sc, _ := projectEnv(t, func(c *lifecycle.Config) { c.Roots[1].MaxSessions = 1 })
		e.autoAdd = true // the fake lists what it created
		if _, err := sc.CreateSession(context.Background(), "shyntr", "shyntr", sessKey); err != nil {
			t.Fatal(err)
		}
		dir2 := e.mkdirs(e.rootB, "other")
		gitAt(t, dir2)
		_, err := sc.CreateSession(context.Background(), "other", "other", "onboard-ffffffffffffffffffffffffffffffff")
		if c, retry := code(err); c != "SESSION_LIMIT" || !retry {
			t.Fatalf("cap: %v", err)
		}
	})
	t.Run("a root without the create mode is FORBIDDEN and nothing is called", func(t *testing.T) {
		e, sc, _ := projectEnv(t, func(c *lifecycle.Config) { c.Roots[1].Modes = []string{lifecycle.ModeArchive} })
		_, err := sc.CreateSession(context.Background(), "shyntr", "shyntr", sessKey)
		if c, _ := code(err); c != "FORBIDDEN" || len(e.requests()) != 0 {
			t.Fatalf("no create mode: %v (%d native calls)", err, len(e.requests()))
		}
	})
	t.Run("a lost native answer is UNKNOWN_OUTCOME and never retried by the same key", func(t *testing.T) {
		e, sc, _ := projectEnv(t, nil)
		e.setPostStatus(0)
		e.setPostHook(func(w http.ResponseWriter, r *http.Request, dir string) bool {
			hj, _ := w.(http.Hijacker)
			conn, _, _ := hj.Hijack()
			_ = conn.Close() // the answer is lost after the request arrived
			return true
		})
		_, err := sc.CreateSession(context.Background(), "shyntr", "shyntr", sessKey)
		if c, _ := code(err); c != "UNKNOWN_OUTCOME" {
			t.Fatalf("lost answer: %v", err)
		}
		before := e.count(http.MethodPost)
		_, err = sc.CreateSession(context.Background(), "shyntr", "shyntr", sessKey)
		if c, _ := code(err); c != "UNKNOWN_OUTCOME" || e.count(http.MethodPost) != before {
			t.Fatalf("the same key after an unknown outcome: %v (%d POSTs, was %d)", err, e.count(http.MethodPost), before)
		}
	})
	t.Run("a directory that is not under the root is refused", func(t *testing.T) {
		e, sc, _ := projectEnv(t, nil)
		_, err := sc.CreateSession(context.Background(), "../escape", "x", sessKey)
		if c, _ := code(err); c == "" || e.count(http.MethodPost) != 0 {
			t.Fatalf("escape: %v", err)
		}
	})
}

func TestProjectSessionsIsNilWithoutALifecycleConfigurationAndNeverPanics(t *testing.T) {
	if (&Server{}).ProjectSessions("/srv/p") != nil {
		t.Fatal("a server without create_session returned a creator")
	}
	var s *Server
	if s.ProjectSessions("/srv/p") != nil {
		t.Fatal("a nil server returned a creator")
	}
}

func TestProjectSessionIsForbiddenOnAReadOnlyServer(t *testing.T) {
	e, sc, _ := projectEnv(t, nil)
	e.s.ReadOnly = true
	_, err := sc.CreateSession(context.Background(), "shyntr", "shyntr", sessKey)
	var pe *projects.Error
	if !errors.As(err, &pe) || pe.Code != "FORBIDDEN" || len(e.requests()) != 0 {
		t.Fatalf("read-only: %v (%d native calls)", err, len(e.requests()))
	}
}

// ---- the tools' outputs and the audit line ------------------------------------------------

func TestOnboardOutputAndListProjectsCarryTheClosedSteps(t *testing.T) {
	steps := map[string]string{"opencode": projects.StepProjectConfigPresent, "claudecode": projects.StepRootReady}
	fake := &fakeOnboarder{fn: func(in projects.OnboardInput) (projects.OnboardResult, error) {
		return projects.OnboardResult{Entry: projects.Entry{Name: in.Name, Remote: "shyntr/shyntr", Harnesses: []string{"opencode", "claudecode"}, State: projects.StateCloned,
			CreatedAt: "2026-12-04T10:00:00Z", Steps: map[string]string{"opencode": projects.StepProjectConfigPresent, "claudecode": projects.StepRootReady, "gemini": "x", "bad": "/etc/passwd"}}, Cloned: true}, nil
	}}
	c, _, ctx := onboardServer(t, false, fake)
	res, err := c.CallTool(ctx, &sdk.CallToolParams{Name: "onboard_repository", Arguments: okArgs()})
	if err != nil || res.IsError {
		t.Fatalf("call: %v %+v", err, res)
	}
	var out OnboardOutput
	b, _ := json.Marshal(res.StructuredContent)
	if err := json.Unmarshal(b, &out); err != nil {
		t.Fatal(err)
	}
	if len(out.Steps) != len(steps) || out.Steps["opencode"] != steps["opencode"] || out.Steps["claudecode"] != steps["claudecode"] {
		t.Fatalf("steps (a free key or value must be dropped): %v", out.Steps)
	}
	s := &Server{Projects: &ProjectsConfig{Registry: fakeLister{entries: []projects.Entry{{Name: "a", Remote: "shyntr/a", Harnesses: []string{"opencode"}, State: projects.StateCloned,
		CreatedAt: "2026-12-04T10:00:00Z", Steps: map[string]string{"opencode": projects.StepSessionReady, "x": "y"}}}}, Max: 5}}
	list := s.listProjects()
	if len(list.Projects) != 1 || len(list.Projects[0].Steps) != 1 || list.Projects[0].Steps["opencode"] != projects.StepSessionReady {
		t.Fatalf("list_projects: %+v", list.Projects)
	}
}

func TestOnboardResultAuditLineNamesThePhaseAndTheStepWordsOnly(t *testing.T) {
	buf := captureLogs(t)
	s := &Server{}
	s.AuditOnboardResult(projects.Finished{Name: "shyntr", Remote: "shyntr/shyntr", State: "session_ready", KeyHash: strings.Repeat("a", 64), Phase: "clone",
		Steps: map[string]string{"opencode": projects.StepSessionReady, "claudecode": projects.StepRootReady}})
	s.AuditOnboardResult(projects.Finished{Name: "shyntr", Remote: "shyntr/shyntr", State: "cloned", KeyHash: strings.Repeat("a", 64), Phase: "sessions",
		Steps: map[string]string{"opencode": "https://evil.example/ses?token=SECRET"}})
	var lines []map[string]any
	for _, l := range strings.Split(strings.TrimSpace(buf.String()), "\n") {
		m := map[string]any{}
		if json.Unmarshal([]byte(l), &m) == nil && m["event"] == "project_onboard_result" {
			lines = append(lines, m)
		}
	}
	if len(lines) != 2 {
		t.Fatalf("%d lines:\n%s", len(lines), buf.String())
	}
	if lines[0]["phase"] != "clone" || lines[0]["opencode_step"] != "session_ready" || lines[0]["claudecode_step"] != "root_ready" {
		t.Fatalf("line 0: %v", lines[0])
	}
	if lines[1]["phase"] != "sessions" {
		t.Fatalf("line 1: %v", lines[1])
	}
	if strings.Contains(buf.String(), "evil.example") || strings.Contains(buf.String(), "SECRET") {
		t.Fatalf("a free text reached the log:\n%s", buf.String())
	}
	if _, ok := lines[1]["opencode_step"]; ok {
		t.Fatalf("a non-closed step value was logged: %v", lines[1])
	}
}
