package mcp

import (
	"context"
	"encoding/json"
	"github.com/nevzatcirak/cirak/internal/steps"
	"strings"
	"testing"
)

// LIVE-1 item 7 (#3001, D245 item 8): create_session takes an optional short_job, one or two words, 18 characters at most, one line; longer is refused, never cut. It is kept with the agent (the
// workspace source gets it with the context), the answer gives it back, and the tool's text tells Chat to fill it in the person's language.

type jobWS struct {
	*agentWS
	jobs []string
}

func (h *jobWS) ProjectAgentWorkDir(ctx context.Context, root, agent, subdir string) (string, string, WorkspaceView, error) {
	h.jobs = append(h.jobs, ShortJobFrom(ctx))
	return h.agentWS.ProjectAgentWorkDir(ctx, root, agent, subdir)
}

func TestAShortJobReachesTheWorkspaceSourceAndTheAnswerGivesItBack(t *testing.T) {
	e, _, pw, _ := projEnv(t, "")
	h := &jobWS{agentWS: &agentWS{projWS: pw}}
	e.cc.SetWorkspaces(h)
	out, err := e.create(args{Project: "api", Agent: "docs", ShortJob: "Giriş sayfası", IdempotencyKey: "key-job-00001"})
	if err != nil || out.ShortJob != "Giriş sayfası" || len(h.jobs) != 1 || h.jobs[0] != "Giriş sayfası" {
		t.Fatalf("%+v %v jobs %v", out, err, h.jobs)
	}
	// none given: nothing is carried and the answer has none
	out, err = e.create(args{Project: "api", Agent: "docs", IdempotencyKey: "key-job-00002"})
	if err != nil || out.ShortJob != "" || h.jobs[1] != "" {
		t.Errorf("none: %+v %v %v", out, err, h.jobs)
	}
	raw, _ := json.Marshal(CreateOutput{SessionID: "x", ShortJob: "Tests"})
	if !strings.Contains(string(raw), `"short_job":"Tests"`) {
		t.Errorf("json %s", raw)
	}
}

func TestAShortJobThatIsTooLongOrNotOneLineIsRefusedAndNeverCut(t *testing.T) {
	for name, job := range map[string]string{
		"nineteen":  strings.Repeat("a", 19),
		"newline":   "two\nlines",
		"control":   "bell\x07",
		"tab":       "a\tb",
		"bidi":      "evil\u202Egnp",
		"blank":     "   ",
		"bad utf-8": "bad\xffjob",
		"escape":    "a\x1b[31m",
		// FIX-3035 P2-3: a job the live address would never show (it shows a job only when it is its own clean text) is refused here, so the caller learns instead of being told "kept"
		"slash":        "fix/login",
		"slash again":  "CI/CD",
		"backslash":    `fix\login`,
		"space around": " fix ",
		"dots":         "..",
	} {
		e, f, pw, _ := projEnv(t, "")
		h := &jobWS{agentWS: &agentWS{projWS: pw}}
		e.cc.SetWorkspaces(h)
		_, err := e.create(args{Project: "api", Agent: "docs", ShortJob: job, IdempotencyKey: "key-job-bad-01"})
		if err == nil || !strings.Contains(err.Error(), "INVALID_INPUT") || !strings.Contains(err.Error(), "short_job") {
			t.Errorf("%s: %v", name, err)
		}
		if f.n() != 0 || len(h.jobs) != 0 {
			t.Errorf("%s: a workspace was made for a refused call (%d creates, %v)", name, f.n(), h.jobs)
		}
	}
	// 18 characters (not bytes) are fine
	e, _, pw, _ := projEnv(t, "")
	e.cc.SetWorkspaces(&jobWS{agentWS: &agentWS{projWS: pw}})
	if out, err := e.create(args{Project: "api", Agent: "docs", ShortJob: strings.Repeat("ş", 18), IdempotencyKey: "key-job-18-ok1"}); err != nil || out.ShortJob != strings.Repeat("ş", 18) {
		t.Errorf("18 characters: %+v %v", out, err)
	}
}

func TestAShortJobNeedsAProjectAgentToKeepItWith(t *testing.T) {
	e, f, _, _ := projEnv(t, "")
	_, err := e.create(args{Root: boundRoot, ShortJob: "Tests", IdempotencyKey: "key-job-root-1"})
	if err == nil || !strings.Contains(err.Error(), "INVALID_INPUT") || !strings.Contains(err.Error(), "project") || f.n() != 0 {
		t.Errorf("%v (%d creates)", err, f.n())
	}
}

func TestTheShortJobIsPartOfTheRequestAndChatIsToldToFillItInThePersonsLanguage(t *testing.T) {
	e, _, pw, _ := projEnv(t, "")
	e.cc.SetWorkspaces(&jobWS{agentWS: &agentWS{projWS: pw}})
	if _, err := e.create(args{Project: "api", Agent: "docs", ShortJob: "Login", IdempotencyKey: "key-job-fp-001"}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.create(args{Project: "api", Agent: "docs", ShortJob: "Tests", IdempotencyKey: "key-job-fp-001"}); err == nil || !strings.Contains(err.Error(), "IDEMPOTENCY_CONFLICT") {
		t.Errorf("the same key with another short job: %v", err)
	}
	var surface []struct {
		Name        string `json:"name"`
		Description string `json:"description"`
		InputSchema struct {
			Properties map[string]struct {
				Description string `json:"description"`
				MaxLength   int    `json:"maxLength"`
			} `json:"properties"`
		} `json:"inputSchema"`
	}
	if err := json.Unmarshal(fullToolSurface(t), &surface); err != nil {
		t.Fatal(err)
	}
	var s struct {
		Desc, Field string
		Max         int
	}
	for _, tl := range surface {
		if tl.Name == "create_session" {
			s.Desc = tl.Description
			s.Field, s.Max = tl.InputSchema.Properties["short_job"].Description, tl.InputSchema.Properties["short_job"].MaxLength
		}
	}
	if s.Max != 18 {
		t.Errorf("the schema's maxLength is %d", s.Max)
	}
	if !strings.Contains(s.Field, "18") || !strings.Contains(s.Field, "language") {
		t.Errorf("the field says %q", s.Field)
	}
}

// FIX-3035 P2-3: what create_session keeps is what the live address shows: every job it accepts is its own clean text, and ordinary jobs in several languages are accepted.
func TestEveryAcceptedShortJobIsShownAsItIs(t *testing.T) {
	for _, j := range []string{"fix login", "tests & docs", "Giriş düzelt", "docs-v2", "UI", "ş", "a.b"} {
		if !ValidShortJob(j) || steps.SafeName(j) != j {
			t.Errorf("%q: valid %v, shown as %q", j, ValidShortJob(j), steps.SafeName(j))
		}
	}
	for _, j := range []string{"fix/login", " fix ", "x\\y", "..", "."} {
		if ValidShortJob(j) {
			t.Errorf("%q is accepted, and the live address would not show it", j)
		}
	}
}
