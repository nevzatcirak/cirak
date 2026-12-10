package lifecycle

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
)

// ADR-036 S1 (D65): the delete mode and its three configuration keys.

func TestDeleteModeIsAcceptedAndSeparateFromArchive(t *testing.T) {
	dir := canonicalTemp(t)
	cfg, err := realValidator().parse(rootsJSON(t, root(dir, ModeArchive, ModeDelete)))
	if err != nil {
		t.Fatal(err)
	}
	if !cfg.Roots[0].Allows(ModeDelete) || !cfg.Roots[0].Allows(ModeArchive) {
		t.Fatalf("modes: %v", cfg.Roots[0].Modes)
	}
	cfg, err = realValidator().parse(rootsJSON(t, root(dir, ModeArchive)))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Roots[0].Allows(ModeDelete) {
		t.Fatal("archive must not imply delete")
	}
}

func TestDeleteDefaults(t *testing.T) {
	cfg, err := realValidator().parse(rootsJSON(t, root(canonicalTemp(t), ModeDelete)))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.DeletePerHour != 20 || cfg.DeleteMinArchivedHours != 24 || cfg.DeleteUnsafeNoArchiveWait {
		t.Fatalf("defaults: per_hour %d hours %d unsafe %v", cfg.DeletePerHour, cfg.DeleteMinArchivedHours, cfg.DeleteUnsafeNoArchiveWait)
	}
}

func TestDeleteKeysRanges(t *testing.T) {
	dir := canonicalTemp(t)
	parse := func(extra map[string]any) (*Config, error) {
		body := map[string]any{"roots": []map[string]any{root(dir, ModeDelete)}}
		for k, v := range extra {
			body[k] = v
		}
		return realValidator().parse(mustJSON(t, body))
	}
	for _, ok := range []map[string]any{
		{"delete_per_hour": 1}, {"delete_per_hour": 200}, {"delete_min_archived_hours": 1}, {"delete_min_archived_hours": 720},
		{"delete_min_archived_hours": 0, "delete_unsafe_no_archive_wait": true},
	} {
		if _, err := parse(ok); err != nil {
			t.Errorf("%v: %v", ok, err)
		}
	}
	for _, bad := range []map[string]any{
		{"delete_per_hour": 0}, {"delete_per_hour": 201}, {"delete_min_archived_hours": 721}, {"delete_min_archived_hours": -1},
		// 0 is not a value on its own, and the unsafe key alone is an error too (guard 5).
		{"delete_min_archived_hours": 0},
		{"delete_unsafe_no_archive_wait": true},
		{"delete_min_archived_hours": 24, "delete_unsafe_no_archive_wait": true},
	} {
		if _, err := parse(bad); err == nil {
			t.Errorf("%v accepted", bad)
		} else {
			wantReason(t, err, ReasonLimit)
		}
	}
	cfg, err := parse(map[string]any{"delete_min_archived_hours": 0, "delete_unsafe_no_archive_wait": true})
	if err != nil || cfg.DeleteMinArchivedHours != 0 || !cfg.DeleteUnsafeNoArchiveWait {
		t.Fatalf("unsafe pair: %+v %v", cfg, err)
	}
}

func TestDeleteKeysAreStrict(t *testing.T) {
	dir := canonicalTemp(t)
	if _, err := realValidator().parse([]byte(`{"roots":[{"path":"` + dir + `","modes":["delete"]}],"Delete_Per_Hour":3}`)); err == nil {
		t.Fatal("a case-mismatched key was accepted")
	}
}

func TestAuthorizeAcceptsTheDeleteModeOnlyWhereGranted(t *testing.T) {
	dir := canonicalTemp(t)
	repoAt(t, dir)
	cfg, err := realValidator().parse(rootsJSON(t, root(dir, ModeArchive, ModeDelete)))
	if err != nil {
		t.Fatal(err)
	}
	a, err := NewAuthorizer(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.Authorize(context.Background(), dir, ModeDelete); err != nil {
		t.Fatalf("delete on a delete root: %v", err)
	}
	other := canonicalTemp(t)
	repoAt(t, other)
	cfg2, err := realValidator().parse(rootsJSON(t, root(other, ModeArchive)))
	if err != nil {
		t.Fatal(err)
	}
	a2, err := NewAuthorizer(cfg2)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a2.Authorize(context.Background(), other, ModeDelete); err == nil {
		t.Fatal("delete authorized on an archive-only root")
	}
}

// The live shape of PR #1005 (comment 7556060585): a non-Git directory under the root is refused for
// delete exactly as for archive (ADR-036 guard 1 keeps ADR-022 3.2 rule 3).
func TestDeleteRefusesANonGitDirectoryLikeArchive(t *testing.T) {
	dir := canonicalTemp(t)
	cfg, err := realValidator().parse(rootsJSON(t, root(dir, ModeArchive, ModeDelete)))
	if err != nil {
		t.Fatal(err)
	}
	a, err := NewAuthorizer(cfg)
	if err != nil {
		t.Fatal(err)
	}
	_, err = a.Authorize(context.Background(), dir, ModeDelete)
	var ae *AuthError
	if err == nil || !errors.As(err, &ae) || ae.Reason != ReasonNonGit {
		t.Fatalf("non-git directory: %v", err)
	}
}

func mustJSON(t *testing.T, v any) []byte {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return b
}
