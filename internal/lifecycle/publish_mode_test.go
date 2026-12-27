package lifecycle

import (
	"context"
	"testing"
)

// PUB-1 (ADR-022 A3): a root may grant the mode "publish", the operator's word that the Bridge may publish an agent's branch of a project cloned under it. It never authorizes a session directory.

func TestPublishModeIsAKnownModeAndNothingNearIt(t *testing.T) {
	dir := mkdir(t, canonicalTemp(t), "clones")
	cfg, err := realValidator().parse(rootsJSON(t, map[string]any{"path": dir, "modes": []string{"onboard", "publish"}}))
	if err != nil || !cfg.Roots[0].Allows(ModePublish) || cfg.Roots[0].Allows(ModeCreate) {
		t.Fatalf("%v %+v", err, cfg)
	}
	if cfg, err := realValidator().parse(rootsJSON(t, map[string]any{"path": dir, "modes": []string{"onboard"}})); err != nil || cfg.Roots[0].Allows(ModePublish) {
		t.Fatalf("an onboard-only root must not allow publish: %v", err)
	}
	for name, modes := range map[string][]string{"upper case": {"Publish"}, "duplicate": {"publish", "publish"}, "near miss": {"publishing"}} {
		if _, err := realValidator().parse(rootsJSON(t, map[string]any{"path": dir, "modes": modes})); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	if ModePublish != "publish" {
		t.Fatalf("the mode word is %q", ModePublish)
	}
}

func TestAPublishOnlyRootNeverAuthorizesASessionDirectory(t *testing.T) {
	base := canonicalTemp(t)
	repo := mkdir(t, base, "p")
	repoAt(t, repo)
	a := newAuthorizer(t, cfgFor(base, ModePublish))
	for _, m := range []string{ModeCreate, ModeArchive, ModeOnboard, ModePublish, ModeDelete} {
		if _, err := a.Authorize(context.Background(), repo, m); err == nil {
			t.Errorf("mode %s was authorized under a root that grants only publish", m)
		}
	}
}
