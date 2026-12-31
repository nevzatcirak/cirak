package mcp

import (
	"context"
	"strings"
	"testing"
)

// RESOURCES-BY-JOB (task #2781, D227): create_session{project, resources:{memory_mib, cpus, agents, disk_gib}}. The choice goes to the workspace source with the request, is part of the key's
// fingerprint, and is checked for shape before anything; the answer says what the workspace got, or that a workspace that exists kept its own.

type resWS struct {
	*namedWS
	seen []Resources
	view WorkspaceView
}

func (r *resWS) ProjectNamedWorkDir(ctx context.Context, root, name, agent, subdir string) (string, string, WorkspaceView, error) {
	c, _ := ResourcesOf(ctx)
	r.seen = append(r.seen, c)
	d, id, v, err := r.namedWS.ProjectNamedWorkDir(ctx, root, name, agent, subdir)
	v.Resources, v.ResourcesFrom, v.ResourcesKept = r.view.Resources, r.view.ResourcesFrom, r.view.ResourcesKept
	return d, id, v, err
}

func TestTheResourcesChosenGoToTheSourceAndTheAnswerSaysWhatTheWorkspaceGot(t *testing.T) {
	e, _, pw, _ := projEnv(t, "")
	rw := &resWS{namedWS: &namedWS{agentWS: &agentWS{projWS: pw}}, view: WorkspaceView{Resources: Resources{MemoryMiB: 4096, CPUs: 2, Agents: 2, DiskGiB: 20}, ResourcesFrom: "chosen"}}
	e.cc.SetWorkspaces(rw)
	out, err := e.create(args{Project: "api", Workspace: "build", Resources: &Resources{MemoryMiB: 4096, CPUs: 2, Agents: 2}, IdempotencyKey: "key-res-00001"})
	if err != nil {
		t.Fatal(err)
	}
	if len(rw.seen) != 1 || rw.seen[0] != (Resources{MemoryMiB: 4096, CPUs: 2, Agents: 2}) {
		t.Fatalf("the source saw %+v", rw.seen)
	}
	if r := out.Workspace.Resources; r == nil || *r != (ResourcesInfo{MemoryMiB: 4096, CPUs: 2, Agents: 2, DiskGiB: 20, From: "chosen"}) {
		t.Fatalf("the answer: %+v", r)
	}
	if _, err := e.create(args{Project: "api", Workspace: "build", Resources: &Resources{MemoryMiB: 8192}, IdempotencyKey: "key-res-00001"}); codeOf(err) != "IDEMPOTENCY_CONFLICT" {
		t.Errorf("the same key with another choice: %v", err)
	}
	if _, err := e.create(args{Project: "api", Workspace: "build", IdempotencyKey: "key-res-00001"}); codeOf(err) != "IDEMPOTENCY_CONFLICT" {
		t.Errorf("the same key without the choice: %v", err)
	}
	if _, err := e.create(args{Project: "api", IdempotencyKey: "key-res-00002"}); err != nil || rw.seen[len(rw.seen)-1] != (Resources{}) {
		t.Errorf("no choice is none at the source: %v %+v", err, rw.seen)
	}
}

func TestAWorkspaceThatExistsKeepsItsResourcesAndTheAnswerSaysSo(t *testing.T) {
	e, _, pw, _ := projEnv(t, "")
	rw := &resWS{namedWS: &namedWS{agentWS: &agentWS{projWS: pw}}, view: WorkspaceView{Resources: Resources{MemoryMiB: 2048, CPUs: 1, Agents: 4, DiskGiB: 10}, ResourcesFrom: "project", ResourcesKept: true}}
	e.cc.SetWorkspaces(rw)
	out, err := e.create(args{Project: "api", Resources: &Resources{CPUs: 4}, IdempotencyKey: "key-res-00003"})
	if err != nil {
		t.Fatal(err)
	}
	if out.Workspace.ResourcesNote == "" || !strings.Contains(out.Workspace.ResourcesNote, "already exists") || out.Workspace.Resources.From != "project" {
		t.Errorf("%+v %+v", out.Workspace.ResourcesNote, out.Workspace.Resources)
	}
}

func TestBadResourcesAreRefusedBeforeAnything(t *testing.T) {
	e, f, pw, _ := projEnv(t, "")
	rw := &resWS{namedWS: &namedWS{agentWS: &agentWS{projWS: pw}}}
	e.cc.SetWorkspaces(rw)
	for i, bad := range []Resources{{}, {MemoryMiB: 511}, {MemoryMiB: 32<<10 + 1}, {CPUs: 9}, {CPUs: -1}, {Agents: 17}, {DiskGiB: 201}, {DiskGiB: -1}} {
		if _, err := e.create(args{Project: "api", Resources: &bad, IdempotencyKey: "key-res-bad" + string(rune('a'+i)) + "x"}); codeOf(err) != "INVALID_INPUT" {
			t.Errorf("%+v: %v", bad, err)
		}
	}
	if _, err := e.create(args{Root: e.rootA, Resources: &Resources{CPUs: 1}, IdempotencyKey: "key-res-root1"}); codeOf(err) != "INVALID_INPUT" {
		t.Errorf("resources with a root: %v", err)
	}
	if len(rw.seen) != 0 || f.n() != 0 {
		t.Errorf("a refused choice reached the source (%v) or the bootstrap (%d)", rw.seen, f.n())
	}
}

func TestAChoiceOverTheCeilingIsToldTheCeilingAndWhoRaisesIt(t *testing.T) {
	got := workspaceRefusal(&WorkspaceError{Reason: ReasonOverCeiling, Over: &Over{Field: "memory_mib", Want: 8192, Ceiling: 4096}}).Error()
	for _, w := range []string{"workspace_over_ceiling", "memory_mib 8192", "ceiling of 4096", "at most 4096", "Cirak console", "project's page"} {
		if !strings.Contains(got, w) {
			t.Errorf("%q lacks %q", got, w)
		}
	}
	for _, o := range []*Over{nil, {Field: "pids", Want: 2, Ceiling: 1}, {Field: "cpus", Want: 1, Ceiling: 2}, {Field: "cpus", Want: 2, Ceiling: 2}, {Field: "cpus", Want: 9, Ceiling: 2}, {Field: "cpus", Want: 1 << 20, Ceiling: 2}} { // not a closed field, or numbers that are no refusal
		if got := workspaceRefusal(&WorkspaceError{Reason: ReasonOverCeiling, Over: o}).Error(); strings.Contains(got, "console") {
			t.Errorf("%+v: %q", o, got)
		}
	}
}

func TestTheAnswersResourcesAreNumbersInTheirBoundsAndAClosedWord(t *testing.T) {
	if w := workspaceInfoOf("ws_x", WorkspaceView{State: "running", Resources: Resources{MemoryMiB: 4096, CPUs: 2, Agents: 2, DiskGiB: 20}, ResourcesFrom: "free text"}); w.Resources != nil {
		t.Errorf("an unknown source word: %+v", w.Resources)
	}
	if w := workspaceInfoOf("ws_x", WorkspaceView{State: "running", Resources: Resources{MemoryMiB: 64 << 10, CPUs: 2, Agents: 2, DiskGiB: 20}, ResourcesFrom: "template"}); w.Resources != nil {
		t.Errorf("a number out of its bound: %+v", w.Resources)
	}
	if w := workspaceInfoOf("ws_x", WorkspaceView{State: "running"}); w.Resources != nil || w.ResourcesNote != "" {
		t.Errorf("none: %+v", w)
	}
}

// Chat reads the ceiling of a project and what each workspace has (RESOURCES-BY-JOB item 5): numbers in their bounds and a closed word, else nothing.
func TestTheCatalogTellsTheCeilingAndEachWorkspacesResourcesInTheirBounds(t *testing.T) {
	p := CleanCatalogProject(CatalogProject{Name: "api", State: "bound", Ceiling: &CatalogCeiling{MemoryMiB: 8192, CPUs: 4, Agents: 4, DiskGiB: 40},
		Workspaces: []CatalogWorkspace{{Name: "main", State: "running", MemoryMiB: 4096, CPUs: 2, DiskGiB: 20, AgentsAtOnce: 2, ResourcesFrom: "chosen"},
			{Name: "b", State: "stopped", CPUs: 9, DiskGiB: 201, ResourcesFrom: "anything"}}})
	if p.Ceiling == nil || *p.Ceiling != (CatalogCeiling{MemoryMiB: 8192, CPUs: 4, Agents: 4, DiskGiB: 40}) {
		t.Errorf("the ceiling: %+v", p.Ceiling)
	}
	if w := p.Workspaces[0]; w.CPUs != 2 || w.DiskGiB != 20 || w.ResourcesFrom != "chosen" {
		t.Errorf("main: %+v", w)
	}
	if w := p.Workspaces[1]; w.CPUs != 0 || w.DiskGiB != 0 || w.ResourcesFrom != "" {
		t.Errorf("out of bounds: %+v", w)
	}
	for _, c := range []CatalogCeiling{{MemoryMiB: 64 << 10, CPUs: 1, Agents: 1, DiskGiB: 1}, {MemoryMiB: 1024, CPUs: 0, Agents: 1, DiskGiB: 1}, {MemoryMiB: 1024, CPUs: 1, Agents: 17, DiskGiB: 1}} {
		if p := CleanCatalogProject(CatalogProject{Name: "api", State: "bindable", Ceiling: &c}); p.Ceiling != nil {
			t.Errorf("%+v told", c)
		}
	}
}

// FIX-2865 (D's P2-2): agents over what the chosen memory lets work at once are told so, with the number and what raises it (more memory), never the console; a memory out of the
// code's bounds, or the field not agents, is no such sentence.
func TestAgentsOverWhatTheMemoryLetsWorkAreToldTheMemory(t *testing.T) {
	got := workspaceRefusal(&WorkspaceError{Reason: ReasonOverCeiling, Over: &Over{Field: "agents", Want: 4, Ceiling: 1, MemoryMiB: 1024}}).Error()
	for _, w := range []string{"workspace_over_ceiling", "agents 4", "memory_mib 1024", "at most 1", "one agent per 1024 MiB", "more memory_mib"} {
		if !strings.Contains(got, w) {
			t.Errorf("%q lacks %q", got, w)
		}
	}
	if strings.Contains(got, "console") || strings.Contains(got, "project's ceiling") {
		t.Errorf("the memory's bound is told as the person's ceiling: %q", got)
	}
	for _, o := range []*Over{{Field: "agents", Want: 4, Ceiling: 1, MemoryMiB: 64 << 10}, {Field: "cpus", Want: 4, Ceiling: 1, MemoryMiB: 1024}, {Field: "agents", Want: 1, Ceiling: 1, MemoryMiB: 1024}} {
		if got := workspaceRefusal(&WorkspaceError{Reason: ReasonOverCeiling, Over: o}).Error(); strings.Contains(got, "agent per") {
			t.Errorf("%+v: %q", o, got)
		}
	}
}
