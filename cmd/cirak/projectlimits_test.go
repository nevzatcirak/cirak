package main

import (
	"context"
	"os"
	"strconv"
	"strings"
	"testing"

	"github.com/nevzatcirak/cirak/internal/dashboard"
	"github.com/nevzatcirak/cirak/internal/projects"
	"github.com/nevzatcirak/cirak/internal/workspace"
)

// LIMITS-1 (ADR-022 A2 sections 5.1 and 5.4, D139 DQ-9 and DQ-10): the console's limits are checked as a whole against the template's ceilings and the host's memory before any is stored,
// and the refusal carries the numbers.

func policyOf(t *testing.T, ceilingMem int, host int, recs ...workspace.Record) limitsPolicy {
	t.Helper()
	body := `{"formatVersion":2,"templates":{"go-worker":{"version":1,"image":"x@sha256:` + "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef" + `","harnesses":["claudecode"],"toolchain":{"source":"image"},` +
		`"limits":{"cpus":2,"memory_mib":4096,"pids":1024,"disk_gib":20,"max_memory_mib":` + strconv.Itoa(ceilingMem) + `,"max_cpus":4}}}}`
	ts, err := workspace.ParseTemplates([]byte(body))
	if err != nil {
		t.Fatal(err)
	}
	return limitsPolicy{templates: ts, template: "go-worker", hostMiB: host, records: func(context.Context) ([]workspace.Record, error) { return recs, nil }}
}

func TestTheLimitsPolicyAcceptsWithinTheCeilingsAndRefusesOverWithTheNumber(t *testing.T) {
	p := policyOf(t, 6144, 100000)
	if r := p.check("shyntr", projects.Limits{MemoryMiB: 6144, CPUs: 4, MaxRuns: 2}); r != nil {
		t.Fatalf("the ceilings themselves: %+v", r)
	}
	if r := p.check("shyntr", projects.Limits{}); r != nil {
		t.Fatalf("nothing set: %+v", r)
	}
	if r := p.check("shyntr", projects.Limits{MemoryMiB: 6145}); r == nil || r.Reason != "over_ceiling" || r.Field != "memory_mib" || r.Limit != 6144 {
		t.Fatalf("memory: %+v", r)
	}
	if r := p.check("shyntr", projects.Limits{CPUs: 5}); r == nil || r.Reason != "over_ceiling" || r.Field != "cpus" || r.Limit != 4 {
		t.Fatalf("cpus: %+v", r)
	}
	if r := p.check("shyntr", projects.Limits{PIDs: 4097}); r == nil || r.Field != "pids" || r.Limit != 4096 {
		t.Fatalf("pids over the code's bound: %+v", r)
	}
}

func TestTheLimitsPolicyCountsTheRunningWorkspacesAndTheProjectsAtItsNewValue(t *testing.T) {
	run := func(id workspace.ID, project string, mem int) workspace.Record {
		return workspace.Record{ID: id, Template: "go-worker", Status: workspace.StatusRunning, Binding: workspace.Binding{Project: project, Remote: "o/" + project}, Limits: workspace.Limits{MemoryMiB: mem, CPUs: 2, PIDs: 1024, DiskGiB: 20}}
	}
	stopped := run("ws_cccccccccccccccccccccccccc", "other", 4096)
	stopped.Status = workspace.StatusStopped
	// 4096 (another project, running) + the project's two running workspaces now 2048 each
	recs := []workspace.Record{run("ws_aaaaaaaaaaaaaaaaaaaaaaaaaa", "other", 4096), run("ws_bbbbbbbbbbbbbbbbbbbbbbbbbb", "shyntr", 2048), run("ws_dddddddddddddddddddddddddd", "shyntr", 2048), stopped}
	p := policyOf(t, 8192, 12000, recs...)
	if r := p.check("shyntr", projects.Limits{MemoryMiB: 3904}); r != nil { // 4096 + 2*3904 = 11904 <= 12000
		t.Fatalf("under the bound: %+v", r)
	}
	r := p.check("shyntr", projects.Limits{MemoryMiB: 4000}) // 4096 + 8000 = 12096
	if r == nil || r.Reason != "host_full" || r.Limit != 12000 || r.Need != 12096 {
		t.Fatalf("over the bound: %+v", r)
	}
	// a project with no running workspace is checked as one workspace that would start
	if r := p.check("empty", projects.Limits{MemoryMiB: 8000}); r == nil || r.Need != 4096+2048+2048+8000 {
		t.Fatalf("a project of nothing running: %+v", r)
	}
	// lowering is never a host_full: a smaller value than before cannot be refused for the sum it already had
	if r := policyOf(t, 8192, 5000, recs...).check("shyntr", projects.Limits{MemoryMiB: 1024}); r != nil {
		t.Fatalf("lowering refused for the sum: %+v", r)
	}
	if r := policyOf(t, 8192, 5000, recs...).check("shyntr", projects.Limits{MemoryMiB: 2048}); r != nil {
		t.Fatalf("no change refused for the sum: %+v", r)
	}
}

func TestTheLimitsPolicyNeedsADefaultTemplateAndAKnownOne(t *testing.T) {
	p := policyOf(t, 6144, 0)
	p.template = ""
	if r := p.check("shyntr", projects.Limits{CPUs: 1}); r == nil || r.Reason != "no_template" {
		t.Fatalf("%+v", r)
	}
	p.template = "gone"
	if r := p.check("shyntr", projects.Limits{CPUs: 1}); r == nil || r.Reason != "no_template" {
		t.Fatalf("%+v", r)
	}
	p = limitsPolicy{}
	if r := p.check("shyntr", projects.Limits{}); r == nil {
		t.Fatal("a policy with nothing in it accepted")
	}
}

func TestTheEnsurerGivesTheProjectsLimitsToTheCreateOfItsWorkspaceAndNothingToATemplatedRoot(t *testing.T) {
	x := newBindFx(t, "untrusted", 4)
	var specs []workspace.Spec
	x.ws.createHook = func(s workspace.Spec) { specs = append(specs, s) }
	asked := map[string]int{}
	x.e.setProjectLimits(func(p string) workspace.Limits {
		asked[p]++
		return workspace.Limits{MemoryMiB: 3072, CPUs: 1, PIDs: 256, DiskGiB: 5}
	})
	if _, _, err := x.e.WorkDir(context.Background(), bindClone+"/api", "pkg"); err != nil {
		t.Fatal(err)
	}
	if len(specs) != 1 || specs[0].Limits != (workspace.Limits{MemoryMiB: 3072, CPUs: 1, PIDs: 256, DiskGiB: 5}) || asked["api"] != 1 || specs[0].Binding.Project != "api" {
		t.Fatalf("specs %+v asked %v", specs, asked)
	}
	// a second ensure finds the workspace: nothing is created and the limits are not asked again (a change reaches only a workspace made after it)
	if _, _, err := x.e.WorkDir(context.Background(), bindClone+"/api", "pkg2"); err != nil || len(specs) != 1 || asked["api"] != 1 {
		t.Fatalf("second ensure: %v specs %d asked %v", err, len(specs), asked)
	}
}

func TestRegistryLimitsReadsTheProjectsEntryAndIsZeroForAProjectWithoutOne(t *testing.T) {
	reg := limitsRegStub{"a": {Name: "a", Limits: &projects.Limits{MemoryMiB: 2048, CPUs: 2, PIDs: 100, DiskGiB: 7, MaxRuns: 4}}, "b": {Name: "b"}}
	f := registryLimits(reg)
	if got := f("a"); got != (workspace.Limits{MemoryMiB: 2048, CPUs: 2, PIDs: 100, DiskGiB: 7}) {
		t.Errorf("a: %+v", got)
	}
	if f("b") != (workspace.Limits{}) || f("zz") != (workspace.Limits{}) {
		t.Error("a project without limits, or an unknown one, is not zero")
	}
}

type limitsRegStub map[string]projects.Entry

func (m limitsRegStub) Get(n string) (projects.Entry, bool) { e, ok := m[n]; return e, ok }

func TestAPolicyWithNoHostBoundChecksTheCeilingsOnly(t *testing.T) {
	p := policyOf(t, 6144, 0)
	if r := p.check("shyntr", projects.Limits{MemoryMiB: 6144}); r != nil {
		t.Fatalf("no host bound: %+v", r)
	}
	if r := p.check("shyntr", projects.Limits{MemoryMiB: 6145}); r == nil || r.Reason != "over_ceiling" {
		t.Fatalf("the ceiling still holds: %+v", r)
	}
}

type listRegStub []projects.Entry

func (l listRegStub) List() []projects.Entry { return l }

func TestTheProjectPagesShowTheTemplatesValueOrTheProjectsAndTheCeilings(t *testing.T) {
	p := policyOf(t, 6144, 12288)
	pp := &projectPages{reg: listRegStub{
		{Name: "api", Remote: "acme/api", State: "cloned", Limits: &projects.Limits{MemoryMiB: 3072, CPUs: 1, MaxRuns: 3}},
		{Name: "db", Remote: "acme/db", State: "registered"},
	}, tpls: p.templates, template: "go-worker", hostMiB: 12288, formOn: true}
	m, err := pp.ProjectPages(context.Background())
	if err != nil || m.Template != "go-worker" || m.HostMemoryMiB != 12288 || !m.FormOn || len(m.Rows) != 2 {
		t.Fatalf("%+v %v", m, err)
	}
	api, db := m.Rows[0], m.Rows[1]
	if api.Limits[0] != (dashboard.ProjectLimit{Value: 3072, FromProject: true, Ceiling: 6144}) || api.Limits[1] != (dashboard.ProjectLimit{Value: 1, FromProject: true, Ceiling: 4}) ||
		api.Limits[2] != (dashboard.ProjectLimit{Value: 1024, Ceiling: 4096}) || api.Limits[4] != (dashboard.ProjectLimit{Value: 3, FromProject: true, Ceiling: projects.MaxLimitRuns}) {
		t.Errorf("api: %+v", api.Limits)
	}
	if db.Limits[0] != (dashboard.ProjectLimit{Value: 4096, Ceiling: 6144}) || db.Limits[3] != (dashboard.ProjectLimit{Value: 20, Ceiling: 200}) || db.Limits[4] != (dashboard.ProjectLimit{Value: workspace.DefaultMaxRuns, Ceiling: projects.MaxLimitRuns}) {
		t.Errorf("db: %+v", db.Limits)
	}
	// a template that is not there: no template name, the code's bounds, nothing of the template's values
	pp.template = "gone"
	m, _ = pp.ProjectPages(context.Background())
	if m.Template != "" || m.Rows[1].Limits[0].Value != 0 || m.Rows[1].Limits[0].Ceiling != 32<<10 {
		t.Errorf("no template: %+v", m.Rows[1].Limits[0])
	}
}

func TestTheProjectPagesSourceExistsOnlyWithARegistryAndATemplateSet(t *testing.T) {
	env := func(string) string { return "" }
	if projectPagesSource(env, nil, nil) != nil {
		t.Error("a source without a registry")
	}
	if projectPagesSource(env, &projectsWiring{}, &workspaceRuntime{}) != nil {
		t.Error("a source without templates")
	}
}

func TestTheLimitsFormIsOfferedOnlyWhereItsPostCanWork(t *testing.T) {
	for _, c := range []struct {
		socket          string
		writer, checker bool
		want            bool
	}{{"/run/p.sock", true, true, true}, {"", true, true, false}, {"/run/p.sock", false, true, false}, {"/run/p.sock", true, false, false}} {
		if got := limitsFormOn(c.socket, c.writer, c.checker); got != c.want {
			t.Errorf("%+v: %v", c, got)
		}
	}
}

// FIX-2022-2 (review #2025 P3-2): a value that is set must be enough for a workspace to work: 512 MiB of memory and 64 processes; 0 is still "the template's own".
func TestTheLimitsPolicyRefusesAValueUnderTheFloorWithTheFloor(t *testing.T) {
	p := policyOf(t, 6144, 100000)
	for _, c := range []struct {
		l     projects.Limits
		field string
		floor int
	}{{projects.Limits{MemoryMiB: 511}, "memory_mib", 512}, {projects.Limits{MemoryMiB: 1}, "memory_mib", 512}, {projects.Limits{PIDs: 63}, "pids", 64}, {projects.Limits{PIDs: 1, MemoryMiB: 2048}, "pids", 64}} {
		if r := p.check("shyntr", c.l); r == nil || r.Reason != "below_floor" || r.Field != c.field || r.Limit != c.floor {
			t.Errorf("%+v: %+v", c.l, r)
		}
	}
	for _, ok := range []projects.Limits{{MemoryMiB: 512}, {PIDs: 64}, {}, {CPUs: 1, DiskGiB: 1}, {MemoryMiB: 512, PIDs: 64, CPUs: 1, DiskGiB: 1}} {
		if r := p.check("shyntr", ok); r != nil {
			t.Errorf("%+v refused: %+v", ok, r)
		}
	}
}

// task #2044: agents at once is enforced now. A project without its own value is shown with the template's (its max_runs, or the default 4), not as "not set".
func TestAProjectWithoutMaxRunsIsShownWithTheTemplatesValue(t *testing.T) {
	p := policyOf(t, 6144, 12288)
	pp := &projectPages{reg: listRegStub{{Name: "db", Remote: "acme/db", State: "registered"}}, tpls: p.templates, template: "go-worker", hostMiB: 12288, formOn: true}
	m, err := pp.ProjectPages(context.Background())
	if err != nil || m.Rows[0].Limits[4] != (dashboard.ProjectLimit{Value: workspace.DefaultMaxRuns, Ceiling: projects.MaxLimitRuns}) {
		t.Fatalf("%+v %v", m.Rows, err)
	}
}

func TestRegistryRunsReadsTheProjectsMaxRunsAndIsZeroWhenItIsNotSet(t *testing.T) {
	reg := limitsRegStub{"a": {Name: "a", Limits: &projects.Limits{MemoryMiB: 2048, MaxRuns: 7}}, "b": {Name: "b", Limits: &projects.Limits{MemoryMiB: 2048}}, "c": {Name: "c"}}
	f := registryRuns(reg)
	if f("a") != 7 || f("b") != 0 || f("c") != 0 || f("zz") != 0 {
		t.Errorf("a %d b %d c %d zz %d", f("a"), f("b"), f("c"), f("zz"))
	}
}

// task #2044 (source pin, as the catalog's): the Bridge's wiring gives the provider the source of a project's max_runs, or a console value would be stored and never counted.
func TestTheWiringGivesTheProviderTheProjectsMaxRuns(t *testing.T) {
	b, err := os.ReadFile("workspacebind.go")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), "rt.Provider().SetProjectRuns(registryRuns(pw.reg))") {
		t.Error("workspacebind.go does not give the provider the registry's max_runs")
	}
}
