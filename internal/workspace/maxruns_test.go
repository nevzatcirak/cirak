package workspace

import (
	"strings"
	"testing"
)

// SHARE-1 (ADR-022 A2 2.5, D139 DQ-3): `limits.max_runs` of a format 2 template, 1 to 16, default 4.

func tplWithLimits(limits string) string {
	return `{"formatVersion":2,"templates":{"t":{"version":1,"image":"x/y@sha256:` + strings.Repeat("a", 64) + `","harnesses":["claudecode"],"limits":{` + limits + `}}}}`
}

const baseLimits = `"cpus":2,"memory_mib":4096,"pids":1024,"disk_gib":20`

func TestMaxRunsIsReadFromTheLimitsAndDefaultsToFour(t *testing.T) {
	for limits, want := range map[string]int{baseLimits: 4, baseLimits + `,"max_runs":1`: 1, baseLimits + `,"max_runs":16`: 16, baseLimits + `,"max_runs":7`: 7} {
		ts, err := ParseTemplates([]byte(tplWithLimits(limits)))
		if err != nil {
			t.Fatalf("%s: %v", limits, err)
		}
		tpl, _ := ts.Lookup("t")
		if tpl.RunsLimit() != want {
			t.Errorf("%s: limit %d, want %d", limits, tpl.RunsLimit(), want)
		}
	}
	if DefaultMaxRuns != 4 || MaxMaxRuns != 16 {
		t.Errorf("default %d maximum %d, want 4 and 16 (the record's)", DefaultMaxRuns, MaxMaxRuns)
	}
	if (Template{}).RunsLimit() != 4 || (Template{MaxRuns: -3}).RunsLimit() != 4 {
		t.Error("a template that does not say, or says nonsense, has the default")
	}
}

func TestMaxRunsOutOfRangeOrNotANumberIsRefused(t *testing.T) {
	for _, v := range []string{`0`, `17`, `-1`, `"4"`, `4.5`, `null`, `true`, `1000000`} {
		if _, err := ParseTemplates([]byte(tplWithLimits(baseLimits + `,"max_runs":` + v))); err == nil {
			t.Errorf("max_runs %s accepted", v)
		}
	}
	if _, err := ParseTemplates([]byte(tplWithLimits(baseLimits + `,"max_runs":2,"max_runs":3`))); err == nil {
		t.Error("a duplicate max_runs accepted")
	}
	// a format 1 template has no such key: it is not accepted at the top level either
	f1 := `{"formatVersion":1,"templates":{"t":{"image":"x/y@sha256:` + strings.Repeat("a", 64) + `","harnesses":["claudecode"],"cpus":2,"memory_mib":4096,"pids":1024,"disk_gib":20,"max_runs":2}}}`
	if _, err := ParseTemplates([]byte(f1)); err == nil {
		t.Error("max_runs in a format 1 template accepted")
	}
}
