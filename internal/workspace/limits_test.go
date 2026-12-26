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

// LIMITS-1 (ADR-022 A2 section 5.4): workspace.host_memory_mib is a whole number of MiB of the docker provider; unset, the bound is three quarters of the host's memory.
func TestHostMemoryMiBIsAWholeNumberOfTheDockerProviderAndDefaultsToThreeQuartersOfTheHost(t *testing.T) {
	env := dockerEnv()
	if s, err := SettingsFromEnv(envOf(env)); err != nil || s.HostMemoryMiB != 0 {
		t.Fatalf("unset: %+v %v", s, err)
	}
	env[EnvHostMemoryMiB] = "12288"
	if s, err := SettingsFromEnv(envOf(env)); err != nil || s.HostMemoryMiB != 12288 {
		t.Fatalf("set: %+v %v", s, err)
	}
	for _, bad := range []string{"0", "255", "-1", "12.5", "12GiB", " 1024", "16777217"} {
		env[EnvHostMemoryMiB] = bad
		if _, err := SettingsFromEnv(envOf(env)); err == nil || !strings.Contains(err.Error(), "workspace.host_memory_mib") {
			t.Errorf("%q: %v", bad, err)
		}
	}
	if _, err := SettingsFromEnv(envOf(map[string]string{EnvHostMemoryMiB: "4096"})); err == nil {
		t.Error("the host provider accepted the key")
	}
	if got := HostMemoryDefault(16384); got != 12288 {
		t.Errorf("default for 16 GiB: %d", got)
	}
	if got := HostMemoryDefault(100); got != MinHostMemoryMiB {
		t.Errorf("default for a tiny host: %d", got)
	}
}

// FIX-2022 (review #2024 P3-5): every edge of the bounds of a recorded limit, each alone (the 32 GiB memory bound had no test).
func TestTheBoundsOfARecordedLimitAreEachExactlyTheCodes(t *testing.T) {
	ok := Limits{MemoryMiB: 4096, CPUs: 2, PIDs: 1024, DiskGiB: 20}
	if !validLimits(ok) || !validLimits(Limits{}) {
		t.Fatal("a usual value or none is refused")
	}
	for _, c := range []struct {
		name         string
		at, over, lo func(Limits) Limits
	}{
		{"memory", func(l Limits) Limits { l.MemoryMiB = 32 << 10; return l }, func(l Limits) Limits { l.MemoryMiB = 32<<10 + 1; return l }, func(l Limits) Limits { l.MemoryMiB = 0; return l }},
		{"cpus", func(l Limits) Limits { l.CPUs = 8; return l }, func(l Limits) Limits { l.CPUs = 9; return l }, func(l Limits) Limits { l.CPUs = 0; return l }},
		{"pids", func(l Limits) Limits { l.PIDs = 4096; return l }, func(l Limits) Limits { l.PIDs = 4097; return l }, func(l Limits) Limits { l.PIDs = 0; return l }},
		{"disk", func(l Limits) Limits { l.DiskGiB = 200; return l }, func(l Limits) Limits { l.DiskGiB = 201; return l }, func(l Limits) Limits { l.DiskGiB = 0; return l }},
	} {
		if !validLimits(c.at(ok)) {
			t.Errorf("%s at its bound is refused", c.name)
		}
		if validLimits(c.over(ok)) {
			t.Errorf("%s one over its bound is accepted", c.name)
		}
		if validLimits(c.lo(ok)) {
			t.Errorf("%s of 0 beside the others is accepted (a partly set record)", c.name)
		}
	}
}
