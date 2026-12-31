package runner

import (
	"strings"
	"testing"

	"github.com/nevzatcirak/cirak/internal/adapters/claudecode"
)

// ADR-021 A1 S2 x ADR-030 S3 (R755-FIX-2): the single-user branch of work() passes the effective per-run model, not the
// configured single one, and the allowlist still refuses an unlisted value before any spawn. With neither a list nor a
// model the argv carries no --model at all (D44 Q3).

func singleUserWithModels(c *Config, sc *claudecode.StoreConfig) {
	singleUser(c, sc)
	c.AllowedModels = []string{"sonnet", "opus"}
}

func hasModelFlag(argv []string) bool {
	for _, a := range argv {
		if a == "--model" {
			return true
		}
	}
	return false
}

func finishOK(h *harness) {
	c := h.next(1)
	c.emit(h.initLine(1))
	c.emit(h.resultLine(1, nil))
	c.finish(Exit{Code: 0})
}

func TestSingleUserPerPromptModelReachesTheArgv(t *testing.T) {
	h := newHarness(t, singleUserWithModels)
	x, _, err := h.sendModel(1, "p", "key-su-model-01", "opus")
	if err != nil {
		t.Fatal(err)
	}
	finishOK(h)
	x = h.wait(x.ID)
	if x.State != "completed" || x.Model != "opus" {
		t.Fatalf("view = %+v", x)
	}
	h.sp.mu.Lock()
	argv := h.sp.specs[0].Argv
	h.sp.mu.Unlock()
	if got := argvModel(t, argv); got != "opus" {
		t.Fatalf("single-user argv --model = %q, want the per-prompt model", got)
	}
	if err := claudecode.CheckArgvSingleUser(argv, suHome, suRuntime().Deny); err != nil {
		t.Fatalf("the single-user argv with a model fails its check: %v", err)
	}
	for _, a := range argv {
		if a == "--safe-mode" || a == "--fallback-model" || strings.HasPrefix(a, "--fallback-model=") {
			t.Errorf("unexpected argument %q", a)
		}
	}
}

func TestSingleUserOmittedModelUsesTheFirstListEntry(t *testing.T) {
	h := newHarness(t, singleUserWithModels)
	x, _, err := h.sendModel(1, "p", "key-su-model-02", "")
	if err != nil {
		t.Fatal(err)
	}
	finishOK(h)
	h.wait(x.ID)
	h.sp.mu.Lock()
	argv := h.sp.specs[0].Argv
	h.sp.mu.Unlock()
	if got := argvModel(t, argv); got != "sonnet" {
		t.Fatalf("omitted model: --model = %q, want the first list entry", got)
	}
}

func TestSingleUserUnlistedModelIsRefusedBeforeSpawn(t *testing.T) {
	h := newHarness(t, singleUserWithModels)
	if _, _, err := h.sendModel(1, "p", "key-su-model-03", "haiku"); errCode(err) != "MODEL_NOT_ALLOWED" {
		t.Fatalf("unlisted model = %v", err)
	}
	if h.sp.count() != 0 {
		t.Fatalf("an unlisted model started %d children", h.sp.count())
	}
	if held, _ := h.ex.SessionGuard(h.sessions[0].ID); held {
		t.Fatal("a refused model must release the guard")
	}
}

func TestSingleUserWithNeitherListNorModelRendersNoModel(t *testing.T) {
	h := newHarness(t, singleUser) // c.Model == "" and no list
	x, _, err := h.sendModel(1, "p", "key-su-model-04", "")
	if err != nil {
		t.Fatal(err)
	}
	finishOK(h)
	h.wait(x.ID)
	h.sp.mu.Lock()
	argv := h.sp.specs[0].Argv
	h.sp.mu.Unlock()
	if hasModelFlag(argv) {
		t.Fatalf("D44 Q3: no --model without a configured model or list: %q", argv)
	}
	if err := claudecode.CheckArgvSingleUser(argv, suHome, suRuntime().Deny); err != nil {
		t.Fatal(err)
	}
	// and an explicit model is not a free-form pass either
	h2 := newHarness(t, singleUser)
	if _, _, err := h2.sendModel(1, "p", "key-su-model-05", "claude-opus-4-1"); errCode(err) != "MODEL_NOT_ALLOWED" {
		t.Fatalf("explicit model that is no alias, without list or configured model = %v", err)
	}
	if h2.sp.count() != 0 {
		t.Fatalf("started %d children", h2.sp.count())
	}
}
