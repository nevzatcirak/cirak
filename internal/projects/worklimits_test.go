package projects

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// LIMITS-IN-CONSOLE (D228, D233): how long agents work. The common value is in the registry file beside the projects, a project's own two fields are in its limits record, a record or file
// of before them reads as before, and a run takes the project's own value, else the common one, else nothing (the built-in default).

func TestTheCommonValueIsWrittenReadBackAndKeptThroughOtherWritesAndAFileWithoutItIsAsBefore(t *testing.T) {
	cfg, dir := testConfig(t)
	r := open(t, cfg, true)
	if _, err := r.Add("shyntr", "shyntr/shyntr", nil, false); err != nil {
		t.Fatal(err)
	}
	if before, _ := os.ReadFile(filepath.Join(dir, FileName)); strings.Contains(string(before), "common") {
		t.Fatalf("a registry that never had a common value carries one: %s", before)
	}
	if !r.Common().IsZero() {
		t.Fatalf("a new registry has %+v", r.Common())
	}
	if err := r.SetCommon(WorkLimits{Steps: 600, Hours: 12}); err != nil {
		t.Fatal(err)
	}
	if err := r.SetLimits("shyntr", Limits{MemoryMiB: 2048}); err != nil { // another write must keep it
		t.Fatal(err)
	}
	if err := r.Update("shyntr", StateRegistered, StateRegistered, nil); err != nil {
		t.Fatal(err)
	}
	r2 := open(t, cfg, false)
	if got := r2.Common(); got != (WorkLimits{Steps: 600, Hours: 12}) {
		t.Fatalf("after a reload and two other writes: %+v", got)
	}
	if err := r.SetCommon(WorkLimits{}); err != nil {
		t.Fatal(err)
	}
	if after, _ := os.ReadFile(filepath.Join(dir, FileName)); strings.Contains(string(after), "common") {
		t.Fatalf("a cleared common value is still in the file: %s", after)
	}
}

func TestTheCommonValueRefusesWhatIsOutOfBoundAndWritesNothing(t *testing.T) {
	cfg, dir := testConfig(t)
	r := open(t, cfg, true)
	before, _ := os.ReadFile(filepath.Join(dir, FileName))
	for name, w := range map[string]WorkLimits{
		"steps over 1000": {Steps: 1001}, "hours over 24": {Hours: 25}, "negative steps": {Steps: -1}, "negative hours": {Hours: -1},
	} {
		if err := r.SetCommon(w); err == nil {
			t.Errorf("%s was stored", name)
		}
	}
	if err := r.SetCommon(WorkLimits{Steps: MaxLimitSteps, Hours: MaxLimitHours}); err != nil { // D233: 1000 steps and a day are allowed
		t.Fatalf("the bounds themselves: %v", err)
	}
	if err := open(t, cfg, false).SetCommon(WorkLimits{Steps: 5}); err == nil {
		t.Error("a process that does not write the registry set the common value")
	}
	_ = before
}

func TestAFileWithACommonValueOverTheBoundLoadsWithoutItAndSaysSo(t *testing.T) {
	cfg, dir := testConfig(t)
	if err := os.WriteFile(filepath.Join(dir, FileName), []byte(`{"v":1,"entries":[],"common":{"steps":5000,"hours":3}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	r := open(t, cfg, false)
	if !r.Common().IsZero() || len(r.Warnings()) == 0 {
		t.Fatalf("common %+v, warnings %v", r.Common(), r.Warnings())
	}
}

func TestAProjectsOwnStepsAndHoursReplaceTheCommonValueFieldByFieldAndZeroMeansCommon(t *testing.T) {
	cfg, _ := testConfig(t)
	r := open(t, cfg, true)
	for _, n := range []string{"alpha", "beta", "gamma"} {
		if _, err := r.Add(n, "shyntr/"+n, nil, false); err != nil {
			t.Fatal(err)
		}
	}
	if got := r.WorkOf("alpha"); !got.IsZero() {
		t.Fatalf("nothing set: %+v", got)
	}
	if err := r.SetCommon(WorkLimits{Steps: 400, Hours: 6}); err != nil {
		t.Fatal(err)
	}
	if err := r.SetLimits("alpha", Limits{MaxSteps: 900, MaxHours: 24}); err != nil {
		t.Fatal(err)
	}
	if err := r.SetLimits("beta", Limits{MaxHours: 2}); err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]WorkLimits{
		"alpha":   {Steps: 900, Hours: 24},
		"beta":    {Steps: 400, Hours: 2}, // an own value for one field leaves the other the common one
		"gamma":   {Steps: 400, Hours: 6},
		"unknown": {Steps: 400, Hours: 6},
	} {
		if got := r.WorkOf(name); got != want {
			t.Errorf("%s: %+v, want %+v", name, got, want)
		}
	}
	if err := r.SetCommon(WorkLimits{Steps: 100}); err != nil { // the next run reads it: no restart
		t.Fatal(err)
	}
	if got := r.WorkOf("gamma"); got != (WorkLimits{Steps: 100}) {
		t.Errorf("after the common value changed: %+v", got)
	}
}

func TestAProjectsRecordOfBeforeTheTwoFieldsReadsAsBeforeAndTheFieldsAreOmittedWhenZero(t *testing.T) {
	cfg, dir := testConfig(t)
	r := open(t, cfg, true)
	if _, err := r.Add("shyntr", "shyntr/shyntr", nil, false); err != nil {
		t.Fatal(err)
	}
	if err := r.SetLimits("shyntr", Limits{MemoryMiB: 3072, CPUs: 2}); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(filepath.Join(dir, FileName)); strings.Contains(string(b), "max_steps") || strings.Contains(string(b), "max_hours") {
		t.Fatalf("a record with no own steps or hours carries them: %s", b)
	}
	if err := r.SetLimits("shyntr", Limits{MaxSteps: 50, MaxHours: 1}); err != nil {
		t.Fatal(err)
	}
	if e, _ := open(t, cfg, false).Get("shyntr"); e.Limits == nil || e.Limits.MaxSteps != 50 || e.Limits.MaxHours != 1 {
		t.Fatalf("read back: %+v", e.Limits)
	}
	l := Limits{MaxSteps: 5, MaxHours: 1}
	if !l.ContainerZero() || l.IsZero() {
		t.Error("steps and hours are not a container's limits, but they are a set field")
	}
	if (Limits{MaxSteps: 5, MemoryMiB: 512}).ContainerZero() {
		t.Error("memory is a container's limit")
	}
}

func TestTheLimitsBodyTakesSixFieldsOrEightAndTheTwoAreBothOrNeitherAndHaveTheirBounds(t *testing.T) {
	six := `{"memory_mib":3072,"cpus":2,"pids":512,"disk_gib":10,"max_runs":3,"max_workspaces":2}`
	if l, why := DecodeLimits([]byte(six)); why != "" || l.MaxSteps != 0 || l.MaxHours != 0 {
		t.Fatalf("a body of before: %+v %q", l, why)
	}
	eight := `{"memory_mib":3072,"cpus":2,"pids":512,"disk_gib":10,"max_runs":3,"max_workspaces":2,"max_steps":1000,"max_hours":24}`
	l, why := DecodeLimits([]byte(eight))
	if why != "" || l.MaxSteps != 1000 || l.MaxHours != 24 {
		t.Fatalf("%+v %q", l, why)
	}
	if string(EncodeLimits(l)) != eight {
		t.Errorf("the canonical body: %s", EncodeLimits(l))
	}
	base := `"memory_mib":1,"cpus":1,"pids":1,"disk_gib":1,"max_runs":1,"max_workspaces":1`
	for name, c := range map[string]struct{ body, why string }{
		"only steps":        {`{` + base + `,"max_steps":5}`, "body"},
		"only hours":        {`{` + base + `,"max_hours":5}`, "body"},
		"seven fields":      {`{` + base + `,"max_steps":5,"x":1}`, "body"},
		"steps over 1000":   {`{` + base + `,"max_steps":1001,"max_hours":1}`, "range"},
		"hours over 24":     {`{` + base + `,"max_steps":1,"max_hours":25}`, "range"},
		"negative hours":    {`{` + base + `,"max_steps":1,"max_hours":-1}`, "range"},
		"a fraction":        {`{` + base + `,"max_steps":1.5,"max_hours":1}`, "field"},
		"a duplicate":       {`{` + base + `,"max_steps":1,"max_steps":2,"max_hours":1}`, "body"},
		"steps as a string": {`{` + base + `,"max_steps":"1","max_hours":1}`, "field"},
	} {
		if _, why := DecodeLimits([]byte(c.body)); why != c.why {
			t.Errorf("%s: %q, want %q", name, why, c.why)
		}
	}
}

func TestTheCommonValueBodyIsExactlyStepsAndHoursWithinTheBounds(t *testing.T) {
	if w, why := DecodeWorkLimits([]byte(`{"steps":1000,"hours":24}`)); why != "" || w != (WorkLimits{Steps: 1000, Hours: 24}) {
		t.Fatalf("%+v %q", w, why)
	}
	if string(EncodeWorkLimits(WorkLimits{Steps: 7, Hours: 2})) != `{"steps":7,"hours":2}` {
		t.Error("the canonical body")
	}
	for name, c := range map[string]struct{ body, why string }{
		"one field":  {`{"steps":5}`, "body"},
		"extra":      {`{"steps":5,"hours":1,"x":1}`, "body"},
		"duplicate":  {`{"steps":5,"steps":6}`, "body"},
		"over steps": {`{"steps":1001,"hours":1}`, "range"},
		"over hours": {`{"steps":1,"hours":25}`, "range"},
		"negative":   {`{"steps":-1,"hours":1}`, "range"},
		"exponent":   {`{"steps":1e2,"hours":1}`, "field"},
		"array":      {`[1,2]`, "body"},
	} {
		if _, why := DecodeWorkLimits([]byte(c.body)); why != c.why {
			t.Errorf("%s: %q, want %q", name, why, c.why)
		}
	}
}

func TestTheWorkLimitsRouteStoresTheCommonValueAuditsItAndRefusesWhatTheOtherRoutesRefuse(t *testing.T) {
	ch := limitsHarness(t, nil) // no limits checker: the common value is not a container's value, it needs none
	rec, body := ch.do(creq{target: "/work-limits", body: `{"steps":600,"hours":12}`})
	if rec.Code != 200 || body["common"] == nil {
		t.Fatalf("%d %v", rec.Code, body)
	}
	if got := ch.reg.Common(); got != (WorkLimits{Steps: 600, Hours: 12}) {
		t.Fatalf("stored %+v", got)
	}
	last := ch.audit[len(ch.audit)-1]
	if last.Event != "work_limits" || last.Outcome != "work_limits_set" || last.Route != "/work-limits" {
		t.Fatalf("audit %+v", last)
	}
	for name, c := range map[string]creq{
		"a bound":      {target: "/work-limits", body: `{"steps":5000,"hours":1}`},
		"no operator":  {target: "/work-limits", body: `{"steps":5,"hours":1}`, noOperator: true},
		"a query":      {target: "/work-limits?x=1", body: `{"steps":5,"hours":1}`},
		"a wrong type": {target: "/work-limits", body: `{"steps":5,"hours":1}`, ctype: "text/plain"},
		"a GET":        {target: "/work-limits", method: "GET"},
	} {
		if rec, _ := ch.do(c); rec.Code < 400 {
			t.Errorf("%s: %d", name, rec.Code)
		}
	}
	if got := ch.reg.Common(); got != (WorkLimits{Steps: 600, Hours: 12}) {
		t.Fatalf("a refused request changed it: %+v", got)
	}
}

func TestASixFieldLimitsBodyLeavesHowLongAgentsWorkAsItIsAndAnEightFieldBodySetsIt(t *testing.T) {
	ch := limitsHarness(t, func(string, Limits) *LimitsRefusal { return nil })
	eight := `{"memory_mib":3072,"cpus":2,"pids":512,"disk_gib":10,"max_runs":3,"max_workspaces":0,"max_steps":800,"max_hours":10}`
	if rec, body := ch.do(creq{target: "/projects/shyntr/limits", body: eight}); rec.Code != 200 {
		t.Fatalf("%d %v", rec.Code, body)
	}
	// the page of before (and the container form of today) posts the six: the container's limits change, the steps and hours stay
	six := `{"memory_mib":4096,"cpus":2,"pids":512,"disk_gib":10,"max_runs":3,"max_workspaces":0}`
	if rec, body := ch.do(creq{target: "/projects/shyntr/limits", body: six}); rec.Code != 200 {
		t.Fatalf("%d %v", rec.Code, body)
	}
	if e, _ := ch.reg.Get("shyntr"); e.Limits == nil || e.Limits.MemoryMiB != 4096 || e.Limits.MaxSteps != 800 || e.Limits.MaxHours != 10 {
		t.Fatalf("after the six: %+v", e.Limits)
	}
	// the eight with zeros give them back to the common value
	cleared := strings.Replace(strings.Replace(eight, `"max_steps":800`, `"max_steps":0`, 1), `"max_hours":10`, `"max_hours":0`, 1)
	if rec, _ := ch.do(creq{target: "/projects/shyntr/limits", body: cleared}); rec.Code != 200 {
		t.Fatal(rec.Code)
	}
	if e, _ := ch.reg.Get("shyntr"); e.Limits == nil || e.Limits.MaxSteps != 0 || e.Limits.MaxHours != 0 || e.Limits.MemoryMiB != 3072 {
		t.Fatalf("after the eight with zeros: %+v", e.Limits)
	}
	// the checker is given what will be stored
	var seen Limits
	ch2 := limitsHarness(t, func(_ string, l Limits) *LimitsRefusal { seen = l; return nil })
	ch2.do(creq{target: "/projects/shyntr/limits", body: eight})
	ch2.do(creq{target: "/projects/shyntr/limits", body: six})
	if seen.MaxSteps != 800 || seen.MaxHours != 10 {
		t.Errorf("the Bridge's check saw %+v for a body of six", seen)
	}
}

func TestTheContractsSayWhereHowLongAgentsWorkIsSetAndWhenItCounts(t *testing.T) {
	b, err := os.ReadFile("../../docs/CONTRACTS.md")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"LIMITS-IN-CONSOLE", "`POST /work-limits`", "`common`", "`max_steps` and `max_hours`", "at the start of each run that works", "without a restart", "steps 0 to 1000 and hours 0 to 24", "**24h** (it was 8h)", "`dashboard-worklimits.js`", "outside the D94 sum"} {
		if !strings.Contains(string(b), want) {
			t.Errorf("CONTRACTS.md does not say %q", want)
		}
	}
}
