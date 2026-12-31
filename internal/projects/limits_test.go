package projects

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// LIMITS-1 (ADR-022 A2 section 5.1): a project's limits are in the registry, written only by SetLimits, kept through every other write, read back checked, and absent from a file that
// never had them (the old bytes).

func TestAProjectsLimitsAreWrittenReadBackAndKeptThroughOtherWrites(t *testing.T) {
	cfg, dir := testConfig(t)
	r := open(t, cfg, true)
	if _, err := r.Add("shyntr", "shyntr/shyntr", nil, false); err != nil {
		t.Fatal(err)
	}
	before, _ := os.ReadFile(filepath.Join(dir, FileName))
	if strings.Contains(string(before), "limits") {
		t.Fatalf("a project that never had limits carries them: %s", before)
	}
	want := Limits{MemoryMiB: 3072, CPUs: 2, PIDs: 512, DiskGiB: 10, MaxRuns: 3}
	if err := r.SetLimits("shyntr", want); err != nil {
		t.Fatal(err)
	}
	if e, _ := r.Get("shyntr"); e.Limits == nil || *e.Limits != want {
		t.Fatalf("limits: %+v", e.Limits)
	}
	if err := r.Update("shyntr", StateRegistered, StateRegistered, nil); err != nil {
		t.Fatal(err)
	}
	r2 := open(t, cfg, false)
	if e, _ := r2.Get("shyntr"); e.Limits == nil || *e.Limits != want {
		t.Fatalf("after reload and another write: %+v", e.Limits)
	}
	// the zero value clears them: the template's own values again
	if err := r.SetLimits("shyntr", Limits{}); err != nil {
		t.Fatal(err)
	}
	if e, _ := r.Get("shyntr"); e.Limits != nil {
		t.Fatalf("cleared limits: %+v", e.Limits)
	}
	if after, _ := os.ReadFile(filepath.Join(dir, FileName)); strings.Contains(string(after), "limits") {
		t.Fatalf("cleared limits are still in the file: %s", after)
	}
}

func TestSetLimitsRefusesWhatIsNotAProjectOrOutOfRangeAndWritesNothing(t *testing.T) {
	cfg, dir := testConfig(t)
	r := open(t, cfg, true)
	if _, err := r.Add("shyntr", "shyntr/shyntr", nil, false); err != nil {
		t.Fatal(err)
	}
	before, _ := os.ReadFile(filepath.Join(dir, FileName))
	for name, l := range map[string]Limits{
		"negative memory": {MemoryMiB: -1},
		"memory over":     {MemoryMiB: 32<<10 + 1},
		"cpus over":       {CPUs: 9},
		"pids over":       {PIDs: 4097},
		"disk over":       {DiskGiB: 201},
		"runs over":       {MaxRuns: 17},
		"negative runs":   {MaxRuns: -2},
	} {
		if err := r.SetLimits("shyntr", l); err == nil {
			t.Errorf("%s accepted", name)
		}
	}
	if err := r.SetLimits("nothere", Limits{CPUs: 1}); err == nil {
		t.Error("an unknown project accepted")
	}
	if err := r.SetLimits("../x", Limits{CPUs: 1}); err == nil {
		t.Error("a bad name accepted")
	}
	if after, _ := os.ReadFile(filepath.Join(dir, FileName)); string(after) != string(before) {
		t.Fatal("a refused call wrote the file")
	}
	if err := open(t, cfg, false).SetLimits("shyntr", Limits{CPUs: 1}); err == nil {
		t.Error("a read-only registry wrote")
	}
}

func TestAnEntryWithOutOfRangeLimitsIsIgnoredAtLoad(t *testing.T) {
	cfg, dir := testConfig(t)
	bad := strings.Replace(entry("shyntr", "shyntr/shyntr"), `"state"`, `"limits":{"memory_mib":999999,"cpus":1,"pids":1,"disk_gib":1,"max_runs":1,"max_workspaces":1},"state"`, 1)
	writeFile(t, dir, `{"v":1,"entries":[`+bad+`]}`, 0o600)
	r := open(t, cfg, false)
	if _, ok := r.Get("shyntr"); ok || len(r.Warnings()) == 0 {
		t.Fatalf("an entry with limits over the bound loaded: %v", r.Warnings())
	}
}

func TestDecodeLimitsTakesExactlyTheSixWholeNumbers(t *testing.T) {
	good := `{"memory_mib":3072,"cpus":2,"pids":512,"disk_gib":10,"max_runs":3,"max_workspaces":2}`
	if l, why := DecodeLimits([]byte(good)); why != "" || l != (Limits{MemoryMiB: 3072, CPUs: 2, PIDs: 512, DiskGiB: 10, MaxRuns: 3, MaxWorkspaces: 2}) {
		t.Fatalf("%+v %q", l, why)
	}
	if string(EncodeLimits(Limits{MemoryMiB: 3072, CPUs: 2, PIDs: 512, DiskGiB: 10, MaxRuns: 3, MaxWorkspaces: 2})) != `{"memory_mib":3072,"cpus":2,"pids":512,"disk_gib":10,"max_runs":3,"max_workspaces":2,"max_steps":0,"max_hours":0}` {
		t.Error("the canonical body")
	}
	for name, c := range map[string]struct{ body, why string }{
		"a missing field":     {`{"memory_mib":1,"cpus":1,"pids":1,"disk_gib":1}`, "body"},
		"an unknown field":    {`{"memory_mib":1,"cpus":1,"pids":1,"disk_gib":1,"max_runs":1,"x":1}`, "body"},
		"a duplicate field":   {`{"memory_mib":1,"memory_mib":2,"cpus":1,"pids":1,"disk_gib":1}`, "body"},
		"data after":          {good + ` {}`, "body"},
		"a fraction":          {`{"memory_mib":1.5,"cpus":1,"pids":1,"disk_gib":1,"max_runs":1,"max_workspaces":1}`, "field"},
		"the five of before":  {`{"memory_mib":1,"cpus":1,"pids":1,"disk_gib":1,"max_runs":1}`, "body"}, // SPLIT-1: six fields, a page of before cannot reset the number
		"17 workspaces":       {`{"memory_mib":0,"cpus":0,"pids":0,"disk_gib":0,"max_runs":0,"max_workspaces":17}`, "range"},
		"an exponent":         {`{"memory_mib":1e3,"cpus":1,"pids":1,"disk_gib":1,"max_runs":1,"max_workspaces":1}`, "field"},
		"a string":            {`{"memory_mib":"1","cpus":1,"pids":1,"disk_gib":1,"max_runs":1,"max_workspaces":1}`, "field"},
		"a leading zero":      {`{"memory_mib":01,"cpus":1,"pids":1,"disk_gib":1,"max_runs":1,"max_workspaces":1}`, "body"},
		"null":                {`{"memory_mib":null,"cpus":1,"pids":1,"disk_gib":1,"max_runs":1,"max_workspaces":1}`, "field"},
		"over the code bound": {`{"memory_mib":1,"cpus":9,"pids":1,"disk_gib":1,"max_runs":1,"max_workspaces":1}`, "range"},
		"negative":            {`{"memory_mib":-1,"cpus":1,"pids":1,"disk_gib":1,"max_runs":1,"max_workspaces":1}`, "range"},
		"not an object":       {`[1,2,3,4,5]`, "body"},
	} {
		if _, why := DecodeLimits([]byte(c.body)); why != c.why {
			t.Errorf("%s: %q, want %q", name, why, c.why)
		}
	}
}

func limitsHarness(t *testing.T, check LimitsChecker) *consoleHarness {
	t.Helper()
	cfg, _ := testConfig(t)
	ch := &consoleHarness{t: t, reg: open(t, cfg, true), onb: &fakeOnboarder{}}
	ch.h = NewConsoleHandlerWithLimits(ch.reg, ch.onb, func(a ConsoleAudit) { ch.audit = append(ch.audit, a) }, check)
	if _, err := ch.reg.Add("shyntr", "shyntr/shyntr", nil, false); err != nil {
		t.Fatal(err)
	}
	return ch
}

const limitsBody = `{"memory_mib":3072,"cpus":2,"pids":512,"disk_gib":10,"max_runs":3,"max_workspaces":0}`

func TestTheLimitsRouteStoresWhatTheBridgeAcceptsAndAuditsIt(t *testing.T) {
	var asked []Limits
	ch := limitsHarness(t, func(name string, l Limits) *LimitsRefusal { asked = append(asked, l); return nil })
	rec, body := ch.do(creq{target: "/projects/shyntr/limits", body: limitsBody})
	if rec.Code != 200 || body["project"] == nil {
		t.Fatalf("%d %v", rec.Code, body)
	}
	if e, _ := ch.reg.Get("shyntr"); e.Limits == nil || *e.Limits != (Limits{MemoryMiB: 3072, CPUs: 2, PIDs: 512, DiskGiB: 10, MaxRuns: 3}) || len(asked) != 1 {
		t.Fatalf("stored %+v, asked %v", e.Limits, asked)
	}
	if a := ch.audit[len(ch.audit)-1]; a.Event != "project_limits" || a.Outcome != "limits_set" || a.Project != "shyntr" || a.Route != "/projects/{name}/limits" {
		t.Fatalf("audit %+v", a)
	}
}

func TestTheLimitsRouteRefusesWithTheNumbersAndStoresNothing(t *testing.T) {
	ch := limitsHarness(t, func(string, Limits) *LimitsRefusal {
		return &LimitsRefusal{Reason: "over_ceiling", Field: "memory_mib", Limit: 6144}
	})
	rec, body := ch.do(creq{target: "/projects/shyntr/limits", body: limitsBody})
	if rec.Code != 400 || body["reason"] != "over_ceiling" || body["field"] != "memory_mib" || body["limit"] != float64(6144) {
		t.Fatalf("%d %v", rec.Code, body)
	}
	if e, _ := ch.reg.Get("shyntr"); e.Limits != nil {
		t.Fatalf("stored %+v", e.Limits)
	}
	hf := limitsHarness(t, func(string, Limits) *LimitsRefusal {
		return &LimitsRefusal{Reason: "host_full", Limit: 12288, Need: 14336}
	})
	if _, body := hf.do(creq{target: "/projects/shyntr/limits", body: limitsBody}); body["reason"] != "host_full" || body["limit"] != float64(12288) || body["need"] != float64(14336) {
		t.Fatalf("%v", body)
	}
	// a checker that names something outside the closed sets is not carried
	odd := limitsHarness(t, func(string, Limits) *LimitsRefusal {
		return &LimitsRefusal{Reason: "Not A Word!", Field: "/etc/passwd", Limit: -5}
	})
	if _, body := odd.do(creq{target: "/projects/shyntr/limits", body: limitsBody}); body["reason"] != "bad_value" || body["field"] != nil || body["limit"] != nil {
		t.Fatalf("%v", body)
	}
}

func TestTheLimitsRouteIsClosedLikeTheOthers(t *testing.T) {
	none := limitsHarness(t, nil)
	if rec, body := none.do(creq{target: "/projects/shyntr/limits", body: limitsBody}); rec.Code != 403 || body["reason"] != "limits_disabled" {
		t.Fatalf("no checker: %d %v", rec.Code, body)
	}
	ch := limitsHarness(t, func(string, Limits) *LimitsRefusal { return nil })
	for name, c := range map[string]struct {
		r    creq
		code int
	}{
		"get":            {creq{method: "GET", target: "/projects/shyntr/limits"}, 405},
		"a query":        {creq{target: "/projects/shyntr/limits?x=1", body: limitsBody}, 400},
		"no operator":    {creq{target: "/projects/shyntr/limits", body: limitsBody, noOperator: true}, 403},
		"another type":   {creq{target: "/projects/shyntr/limits", body: limitsBody, ctype: "text/plain"}, 415},
		"a bad body":     {creq{target: "/projects/shyntr/limits", body: `{"cpus":1}`}, 400},
		"unknown":        {creq{target: "/projects/other/limits", body: limitsBody}, 404},
		"a bad name":     {creq{target: "/projects/..%2fx/limits", body: limitsBody}, 404},
		"a trailing dir": {creq{target: "/projects/shyntr/limits/x", body: limitsBody}, 404},
	} {
		if rec, _ := ch.do(c.r); rec.Code != c.code {
			t.Errorf("%s: %d, want %d", name, rec.Code, c.code)
		}
	}
	if e, _ := ch.reg.Get("shyntr"); e.Limits != nil {
		t.Fatalf("a refused request stored %+v", e.Limits)
	}
}

// FIX-2022-2 (review #2025 P3-3): max_runs is bounded at 16, the template's own bound (SHARE-1): 16 is the last accepted value.
func TestMaxRunsIsBoundedAtSixteenLikeTheTemplates(t *testing.T) {
	if err := (Limits{MaxRuns: 16}).Check(); err != nil {
		t.Errorf("16: %v", err)
	}
	if err := (Limits{MaxRuns: 17}).Check(); err == nil {
		t.Error("17 accepted")
	}
	if MaxLimitRuns != 16 {
		t.Errorf("the bound is %d", MaxLimitRuns)
	}
}

// LIMITS-2: after a setting is stored the Bridge brings the project's existing workspaces to it and the answer says how it went; a refusal applies nothing.
func TestTheLimitsRouteAppliesWhatItStoredToTheExistingWorkspacesAndSaysHowItWent(t *testing.T) {
	cfg, _ := testConfig(t)
	ch := &consoleHarness{t: t, reg: open(t, cfg, true), onb: &fakeOnboarder{}}
	var applied []string
	ch.h = NewConsoleHandlerWithLimitsApplied(ch.reg, ch.onb, func(a ConsoleAudit) { ch.audit = append(ch.audit, a) },
		func(string, Limits) *LimitsRefusal { return nil },
		func(ctx context.Context, p string) LimitsEffect {
			if _, ok := ctx.Deadline(); !ok {
				t.Error("the application has no deadline")
			}
			applied = append(applied, p)
			return LimitsEffect{Now: 2, Waiting: 1, Failed: 3}
		})
	if _, err := ch.reg.Add("shyntr", "shyntr/shyntr", nil, false); err != nil {
		t.Fatal(err)
	}
	rec, body := ch.do(creq{target: "/projects/shyntr/limits", body: limitsBody})
	if rec.Code != 200 || len(applied) != 1 || applied[0] != "shyntr" {
		t.Fatalf("%d %v %v", rec.Code, body, applied)
	}
	if a, _ := body["applied"].(map[string]any); a["now"] != float64(2) || a["waiting"] != float64(1) || a["failed"] != float64(3) {
		t.Errorf("applied: %v", body["applied"])
	}
	// the value was stored before anything was applied, and a refusal applies nothing
	cfg2, _ := testConfig(t)
	ch2 := &consoleHarness{t: t, reg: open(t, cfg2, true), onb: &fakeOnboarder{}}
	if _, err := ch2.reg.Add("shyntr", "shyntr/shyntr", nil, false); err != nil {
		t.Fatal(err)
	}
	n := 0
	ch2.h = NewConsoleHandlerWithLimitsApplied(ch2.reg, ch2.onb, func(a ConsoleAudit) { ch2.audit = append(ch2.audit, a) },
		func(string, Limits) *LimitsRefusal { return &LimitsRefusal{Reason: "host_full", Limit: 1, Need: 2} },
		func(context.Context, string) LimitsEffect { n++; return LimitsEffect{} })
	ch2.do(creq{target: "/projects/shyntr/limits", body: limitsBody})
	if n != 0 {
		t.Errorf("a refused setting was applied %d times", n)
	}
}

func TestAnApplierThatAnswersNonsenseGivesZerosAndNoApplierGivesNoField(t *testing.T) {
	cfg, _ := testConfig(t)
	ch := &consoleHarness{t: t, reg: open(t, cfg, true), onb: &fakeOnboarder{}}
	ch.h = NewConsoleHandlerWithLimitsApplied(ch.reg, ch.onb, nil, func(string, Limits) *LimitsRefusal { return nil },
		func(context.Context, string) LimitsEffect { return LimitsEffect{Now: -1, Waiting: 1 << 40} })
	if _, err := ch.reg.Add("shyntr", "shyntr/shyntr", nil, false); err != nil {
		t.Fatal(err)
	}
	_, body := ch.do(creq{target: "/projects/shyntr/limits", body: limitsBody})
	if a, _ := body["applied"].(map[string]any); a["now"] != float64(0) || a["waiting"] != float64(0) {
		t.Errorf("%v", body["applied"])
	}
	ch2 := limitsHarness(t, func(string, Limits) *LimitsRefusal { return nil })
	_, body = ch2.do(creq{target: "/projects/shyntr/limits", body: limitsBody})
	if _, has := body["applied"]; has {
		t.Errorf("an answer without an applier carries %v", body["applied"])
	}
}
