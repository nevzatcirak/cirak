package workspace

import (
	"strings"
	"testing"
)

// LIMITS-1 (ADR-022 A2 section 5.1, D129): a project's limits are checked against the template's ceilings; a field left at zero is the template's own value.

func limitsTemplate(t *testing.T, limits string) Template {
	t.Helper()
	ts, err := ParseTemplates([]byte(f2("{" + f2Body0 + `"limits":` + limits + "}")))
	if err != nil {
		t.Fatal(err)
	}
	x, _ := ts.Lookup("dev")
	return x
}

const f2Body0 = `"version":3,"image":"x@` + dig + `","harnesses":["claudecode"],`

func TestAZeroFieldTakesTheTemplatesValueAndTheCeilingDefaultsToTheCodeBound(t *testing.T) {
	tpl := limitsTemplate(t, `{"cpus":2,"memory_mib":4096,"pids":1024,"disk_gib":20}`)
	got, err := tpl.Effective(Limits{})
	if err != nil || got != (Limits{MemoryMiB: 4096, CPUs: 2, PIDs: 1024, DiskGiB: 20}) {
		t.Fatalf("zero asks for the template's own: %+v %v", got, err)
	}
	got, err = tpl.Effective(Limits{MemoryMiB: 8192})
	if err != nil || got.MemoryMiB != 8192 || got.CPUs != 2 {
		t.Fatalf("one field set, the others the template's: %+v %v", got, err)
	}
	// no ceiling in the file: the bound in code (8 CPUs, 32 GiB, 4096 pids, 200 GiB) is the ceiling
	if _, err := tpl.Effective(Limits{MemoryMiB: 32<<10 + 1}); err == nil {
		t.Error("a value over the bound in code was accepted")
	}
	if _, err := tpl.Effective(Limits{MemoryMiB: 32 << 10, CPUs: 8, PIDs: 4096, DiskGiB: 200}); err != nil {
		t.Errorf("the bounds in code themselves are allowed: %v", err)
	}
}

func TestATemplateCeilingRefusesAValueOverItAndNamesTheField(t *testing.T) {
	tpl := limitsTemplate(t, `{"cpus":2,"memory_mib":4096,"pids":1024,"disk_gib":20,"max_memory_mib":6144,"max_cpus":4,"max_pids":2048,"max_disk_gib":40}`)
	for _, c := range []struct {
		name string
		in   Limits
		word string
	}{{"memory", Limits{MemoryMiB: 6145}, "memory"}, {"cpus", Limits{CPUs: 5}, "cpus"}, {"pids", Limits{PIDs: 2049}, "pids"}, {"disk", Limits{DiskGiB: 41}, "disk"}} {
		_, err := tpl.Effective(c.in)
		if err == nil || !strings.Contains(err.Error(), c.word) {
			t.Errorf("%s over its ceiling: %v", c.name, err)
		}
	}
	if got, err := tpl.Effective(Limits{MemoryMiB: 6144, CPUs: 4, PIDs: 2048, DiskGiB: 40}); err != nil || got.MemoryMiB != 6144 {
		t.Errorf("the ceiling itself is allowed: %+v %v", got, err)
	}
	for _, bad := range []Limits{{MemoryMiB: -1}, {CPUs: -1}, {PIDs: -5}, {DiskGiB: -2}} {
		if _, err := tpl.Effective(bad); err == nil {
			t.Errorf("a negative value %+v was accepted", bad)
		}
	}
}

func TestACeilingBelowTheTemplatesOwnValueOrOverTheCodeBoundIsRefusedAtLoad(t *testing.T) {
	for _, c := range []string{
		`{"cpus":2,"memory_mib":4096,"pids":1024,"disk_gib":20,"max_memory_mib":2048}`,
		`{"cpus":2,"memory_mib":4096,"pids":1024,"disk_gib":20,"max_cpus":1}`,
		`{"cpus":2,"memory_mib":4096,"pids":1024,"disk_gib":20,"max_pids":512}`,
		`{"cpus":2,"memory_mib":4096,"pids":1024,"disk_gib":20,"max_disk_gib":10}`,
		`{"cpus":2,"memory_mib":4096,"pids":1024,"disk_gib":20,"max_memory_mib":40000}`,
		`{"cpus":2,"memory_mib":4096,"pids":1024,"disk_gib":20,"max_cpus":9}`,
		`{"cpus":2,"memory_mib":4096,"pids":1024,"disk_gib":20,"max_cpus":0}`,
		`{"cpus":2,"memory_mib":4096,"pids":1024,"disk_gib":20,"max_cpus":"4"}`,
	} {
		if _, err := ParseTemplates([]byte(f2("{" + f2Body0 + `"limits":` + c + "}"))); err == nil {
			t.Errorf("accepted: %s", c)
		}
	}
	// format 1 has no ceilings: the key is unknown there
	if _, err := ParseTemplates([]byte(`{"formatVersion":1,"templates":{"dev":{"image":"x@` + dig + `","harnesses":["claudecode"],"cpus":1,"memory_mib":512,"pids":64,"disk_gib":1,"max_cpus":2}}}`)); err == nil {
		t.Error("format 1 accepted a ceiling")
	}
}

func TestTheCeilingsOfATemplateAreWhatTheLimitsReportAndCopyKeepsThem(t *testing.T) {
	tpl := limitsTemplate(t, `{"cpus":2,"memory_mib":4096,"pids":1024,"disk_gib":20,"max_memory_mib":6144}`)
	c := tpl.Ceilings()
	if c.MemoryMiB != 6144 || c.CPUs != 8 || c.PIDs != 4096 || c.DiskGiB != 200 {
		t.Errorf("ceilings: %+v", c)
	}
	if got := TemplateLimits(tpl); got != (Limits{MemoryMiB: 4096, CPUs: 2, PIDs: 1024, DiskGiB: 20}) {
		t.Errorf("template limits: %+v", got)
	}
}
