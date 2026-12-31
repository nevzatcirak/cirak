package lifecycle

import "testing"

// ADR-038 section 6.6 (W1): the lifecycle file's workspace keys and a root's `template`. They are parsed and bounded here; the slices that
// consume them (W5 and W6) add the behaviour. Absent keys keep every existing configuration as it was. (A JSON null reads as absent, as for every
// older key of this file.)

func TestWorkspaceKeysDefaultToTheADRValues(t *testing.T) {
	cfg, err := realValidator().parse(rootsJSON(t, root(canonicalTemp(t), ModeArchive)))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.IdleStopMinutes != 60 || cfg.DormantAfterDays != 0 || cfg.DeleteAfterDays != 0 || cfg.MaxWorkspaces != 24 || cfg.WorkspaceCreatePerHour != 5 || cfg.WorkspaceStartPerHour != 20 || cfg.ArtifactMaxBytes != 2<<30 {
		t.Fatalf("defaults %+v", cfg)
	}
	if cfg.Roots[0].Template != "" {
		t.Fatalf("a root has a template by default: %q", cfg.Roots[0].Template)
	}
}

func TestWorkspaceKeysRanges(t *testing.T) {
	dir := canonicalTemp(t)
	parse := func(key string, v any) (*Config, error) {
		return realValidator().parse(mustJSON(t, map[string]any{"roots": []map[string]any{root(dir, ModeArchive)}, key: v}))
	}
	for _, c := range []struct {
		key      string
		min, max int64
		get      func(*Config) int64
	}{
		{"idle_stop_minutes", 10, 1440, func(c *Config) int64 { return int64(c.IdleStopMinutes) }},
		{"dormant_after_days", 1, 365, func(c *Config) int64 { return int64(c.DormantAfterDays) }},
		{"delete_after_days", 7, 365, func(c *Config) int64 { return int64(c.DeleteAfterDays) }},
		{"max_workspaces", 1, 64, func(c *Config) int64 { return int64(c.MaxWorkspaces) }},
		{"workspace_create_per_hour", 1, 100, func(c *Config) int64 { return int64(c.WorkspaceCreatePerHour) }},
		{"workspace_start_per_hour", 1, 100, func(c *Config) int64 { return int64(c.WorkspaceStartPerHour) }},
		{"artifact_max_bytes", 1 << 20, 50 << 30, func(c *Config) int64 { return c.ArtifactMaxBytes }},
	} {
		for _, ok := range []int64{c.min, c.max} {
			cfg, err := parse(c.key, ok)
			if err != nil || c.get(cfg) != ok {
				t.Errorf("%s = %d: %v", c.key, ok, err)
			}
		}
		for _, bad := range []any{c.min - 1, c.max + 1, 0, -1, 1.5, "10", true} {
			if _, err := parse(c.key, bad); err == nil {
				t.Errorf("%s = %v accepted", c.key, bad)
			}
		}
	}
}

func TestARootsTemplateIsAName(t *testing.T) {
	dir := canonicalTemp(t)
	parse := func(v any) (*Config, error) {
		r := root(dir, ModeArchive)
		r["template"] = v
		return realValidator().parse(mustJSON(t, map[string]any{"roots": []map[string]any{r}}))
	}
	cfg, err := parse("go-worker")
	if err != nil || cfg.Roots[0].Template != "go-worker" {
		t.Fatalf("go-worker: %+v %v", cfg, err)
	}
	for _, bad := range []any{"", "Go", "1go", "go worker", "go/worker", "../go", "go\n", 7, true, []string{"go"}} {
		if _, err := parse(bad); err == nil {
			t.Errorf("template %v accepted", bad)
		}
	}
	// the key is strict like every other: exact case, no duplicate
	if _, err := realValidator().parse([]byte(`{"roots":[{"path":"` + dir + `","modes":["archive"],"Template":"go-worker"}]}`)); err == nil {
		t.Error("a miscased key was accepted")
	}
	if _, err := realValidator().parse([]byte(`{"roots":[{"path":"` + dir + `","modes":["archive"],"template":"a","template":"b"}]}`)); err == nil {
		t.Error("a duplicate key was accepted")
	}
}
