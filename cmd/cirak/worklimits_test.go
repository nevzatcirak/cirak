package main

import (
	"context"
	"testing"
	"time"

	"github.com/nevzatcirak/cirak/internal/dashboard"
	"github.com/nevzatcirak/cirak/internal/projects"
	"github.com/nevzatcirak/cirak/internal/workspace"
)

type fakeWorkOf map[string]projects.WorkLimits

func (f fakeWorkOf) WorkOf(p string) projects.WorkLimits { return f[p] }

func TestTheConsolesValueOfAProjectIsStepsAndHoursAndNothingWithoutARegistry(t *testing.T) {
	if workLimitsFor(nil) != nil {
		t.Fatal("no registry, no value")
	}
	f := workLimitsFor(fakeWorkOf{"api": {Steps: 640, Hours: 12}, "half": {Hours: 2}})
	if s, d := f("api"); s != 640 || d != 12*time.Hour {
		t.Errorf("api: %d %s", s, d)
	}
	if s, d := f("half"); s != 0 || d != 2*time.Hour {
		t.Errorf("half: %d %s", s, d)
	}
	if s, d := f("none"); s != 0 || d != 0 {
		t.Errorf("a project with nothing set: %d %s", s, d)
	}
}

// A real registry: the project's own value, else the common one, read again at every call (so the next run counts a change).
func TestTheRegistryIsReadAgainAtEveryCallSoAChangeCountsFromTheNextRun(t *testing.T) {
	pw := writableWiring(t)
	reg := pw.reg
	if _, err := reg.Add("shyntr", "shyntr/shyntr", nil, false); err != nil {
		t.Fatal(err)
	}
	f := workLimitsFor(reg)
	if s, d := f("shyntr"); s != 0 || d != 0 {
		t.Fatalf("nothing set: %d %s", s, d)
	}
	if err := reg.SetCommon(projects.WorkLimits{Steps: 500, Hours: 5}); err != nil {
		t.Fatal(err)
	}
	if s, d := f("shyntr"); s != 500 || d != 5*time.Hour {
		t.Fatalf("the common value: %d %s", s, d)
	}
	if err := reg.SetLimits("shyntr", projects.Limits{MaxSteps: 900}); err != nil {
		t.Fatal(err)
	}
	if s, d := f("shyntr"); s != 900 || d != 5*time.Hour {
		t.Fatalf("an own value for steps: %d %s", s, d)
	}
}

// D233: a run that works may last a day; the configured limit takes it, and a minute more is still refused.
func TestTheConfiguredRunMaxOfAWorkRunMayBeADayButNotMore(t *testing.T) {
	env := func(v string) func(string) string {
		return func(k string) string {
			if k == "CIRAK_CLAUDE_WORKER_RUN_MAX" {
				return v
			}
			return ""
		}
	}
	if _, run, _, _, err := claudeWorkerLimits(env("24h")); err != nil || run != 24*time.Hour {
		t.Errorf("24h: %v %s", err, run)
	}
	if _, _, _, _, err := claudeWorkerLimits(env("24h1m")); err == nil {
		t.Error("24h1m was taken")
	}
	if _, _, _, _, err := claudeWorkerLimits(env("59s")); err == nil {
		t.Error("under a minute was taken")
	}
}

type commonStub projects.WorkLimits

func (c commonStub) Common() projects.WorkLimits { return projects.WorkLimits(c) }

// LIMITS-IN-CONSOLE: the model of the pages carries the common value, the built-in one (the configured limits, else the worker's 300 steps and 3 hours) and each project's own.
func TestTheProjectPagesCarryTheCommonValueTheBuiltInOneAndEachProjectsOwn(t *testing.T) {
	p := policyOf(t, 6144, 12288)
	env := func(k string) string {
		switch k {
		case "CIRAK_CLAUDE_WORKER_MAX_TURNS":
			return "450"
		case "CIRAK_CLAUDE_WORKER_RUN_MAX":
			return "150m" // two and a half hours: the page says three, never fewer than the run has
		}
		return ""
	}
	pp := &projectPages{reg: listRegStub{
		{Name: "api", Remote: "acme/api", State: "cloned", Limits: &projects.Limits{MaxSteps: 900, MaxHours: 20}},
		{Name: "db", Remote: "acme/db", State: "cloned"},
	}, tpls: p.templates, template: "go-worker", work: workPageOf(env, commonStub{Steps: 600, Hours: 12})}
	m, err := pp.ProjectPages(context.Background())
	if err != nil || m.Work == nil {
		t.Fatalf("%v %+v", err, m.Work)
	}
	if *m.Work != (dashboard.WorkPage{Steps: 600, Hours: 12, BuiltSteps: 450, BuiltHours: 3}) {
		t.Errorf("the common and built-in values: %+v", *m.Work)
	}
	if m.Rows[0].Work != (dashboard.ProjectWork{Steps: 900, Hours: 20}) || m.Rows[1].Work != (dashboard.ProjectWork{}) {
		t.Errorf("a project's own: %+v %+v", m.Rows[0].Work, m.Rows[1].Work)
	}
	if (&projectPages{reg: listRegStub{}, tpls: p.templates}).work != nil || workPageOf(env, nil) != nil {
		t.Error("without a registry the Bridge says nothing of it")
	}
}

// LIMITS-IN-CONSOLE: how long agents work is no container's limit. A project with only steps or hours set wants nothing of its existing workspaces, as a project with no settings does; the
// template's own values are not applied to a container because someone changed a number of time.
func TestAProjectWithOnlyHowLongAgentsWorkSetChangesNoWorkspace(t *testing.T) {
	ts := policyOf(t, 6144, 0).templates
	want := wantedLimits(getStub{
		"time":  {Name: "time", Limits: &projects.Limits{MaxSteps: 900, MaxHours: 12}},
		"both":  {Name: "both", Limits: &projects.Limits{MaxSteps: 900, PIDs: 256}},
		"plain": {Name: "plain", Limits: &projects.Limits{PIDs: 256}},
	}, ts)
	rec := func(p string) workspace.Record {
		return workspace.Record{Template: "go-worker", Binding: workspace.Binding{Project: p}}
	}
	ctx := context.Background()
	if got, ok := want(ctx, rec("time")); ok || !got.IsZero() {
		t.Errorf("a project with only steps and hours: %+v %v", got, ok)
	}
	if got, ok := want(ctx, rec("both")); !ok || got.PIDs != 256 {
		t.Errorf("a project with steps and a container limit: %+v %v", got, ok)
	}
	if _, ok := want(ctx, rec("plain")); !ok {
		t.Error("a project with a container limit")
	}
}
