package lifecycle

import (
	"context"
	"testing"
)

// ADR-022 amendment (ADR-033 section 6, slice S2): a root may grant the mode "onboard" next to create and archive. It lets the projects service run ONE
// git clone directly under the root and nothing else: it never authorizes a session directory.

func TestOnboardModeIsAKnownMode(t *testing.T) {
	dir := mkdir(t, canonicalTemp(t), "clones")
	for name, modes := range map[string][]string{"alone": {"onboard"}, "with create": {"create", "onboard"}, "with both": {"archive", "onboard", "create"}} {
		cfg, err := realValidator().parse(rootsJSON(t, map[string]any{"path": dir, "modes": modes}))
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if !cfg.Roots[0].Allows(ModeOnboard) {
			t.Errorf("%s: the root does not allow onboard", name)
		}
	}
	cfg, err := realValidator().parse(rootsJSON(t, map[string]any{"path": dir, "modes": []string{"create"}}))
	if err != nil || cfg.Roots[0].Allows(ModeOnboard) {
		t.Fatalf("a create-only root must not allow onboard: %v", err)
	}
	for name, modes := range map[string][]string{"upper case": {"Onboard"}, "duplicate": {"onboard", "onboard"}, "near miss": {"onboarding"}} {
		if _, err := realValidator().parse(rootsJSON(t, map[string]any{"path": dir, "modes": modes})); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	if ModeOnboard != "onboard" {
		t.Fatalf("the mode word is %q", ModeOnboard)
	}
}

func TestOnboardOnlyRootNeverAuthorizesASessionDirectory(t *testing.T) {
	base := canonicalTemp(t)
	repo := mkdir(t, base, "p")
	repoAt(t, repo)
	a := newAuthorizer(t, cfgFor(base, ModeOnboard))
	if _, err := a.Authorize(context.Background(), repo, ModeCreate); err == nil {
		t.Fatal("create was authorized under a root that grants only onboard")
	}
	if _, err := a.Authorize(context.Background(), repo, ModeOnboard); err == nil {
		t.Fatal("the authorizer must never authorize the onboard mode: a clone is not a session directory")
	}
	if _, err := a.Authorize(context.Background(), repo, ModeArchive); err == nil {
		t.Fatal("archive was authorized under a root that grants only onboard")
	}
}
