package main

import (
	"context"
	"testing"

	"github.com/nevzatcirak/cirak/internal/adapters/claudecode/runner"
	"github.com/nevzatcirak/cirak/internal/projects"
	"github.com/nevzatcirak/cirak/internal/workspace"
	"github.com/nevzatcirak/cirak/internal/workspace/docker"
)

// plainProvider has the workspace.Provider interface and nothing more: the kubernetes provider's shape (K8S-4, task #2603, D195 (4)).
type plainProvider struct{ spawns int }

func (*plainProvider) Kind() string { return "kubernetes" }
func (*plainProvider) Create(context.Context, workspace.Spec) (workspace.Workspace, error) {
	return workspace.Workspace{}, nil
}
func (*plainProvider) Start(context.Context, workspace.ID) error { return nil }
func (*plainProvider) Stop(context.Context, workspace.ID) error  { return nil }
func (*plainProvider) Archive(context.Context, workspace.ID, workspace.ArtifactSink) (workspace.Receipt, error) {
	return workspace.Receipt{}, nil
}
func (*plainProvider) Delete(context.Context, workspace.ID, workspace.Receipt) error { return nil }
func (*plainProvider) Status(context.Context, workspace.ID) (workspace.Status, error) {
	return workspace.StatusRunning, nil
}
func (*plainProvider) List(context.Context) ([]workspace.Workspace, error) { return nil, nil }
func (*plainProvider) OpenCode(context.Context, workspace.ID) (workspace.Endpoint, error) {
	return workspace.Endpoint{}, nil
}
func (p *plainProvider) ClaudeSpawner(workspace.ID) (runner.Spawner, error) {
	p.spawns++
	return nil, nil
}

var _ workspace.Provider = (*plainProvider)(nil)

// K8S-4 (task #2603): the runtime holds a workspace.Provider. The Docker provider's own parts (limits applied to a running container, the seed's probe, the page's cache and
// stash notes, the removal's export and give-back, the use sample, the agents' slots, the publish bundle) are asked of the provider by interface; a provider without one has
// that part off, as a runtime without a provider has, and nothing else changes. The Docker provider has every part.
func TestTheRuntimeTakesAnyProviderAndTheDockerOnlyPartsAreOffWithoutThem(t *testing.T) {
	plain := &plainProvider{}
	rt := &workspaceRuntime{provider: plain, registry: &workspace.Registry{}, state: "/var/lib/cirak/ws", configured: "/var/lib/cirak/ws"}
	if rt.Provider() != workspace.Provider(plain) {
		t.Fatal("the runtime does not give back its provider")
	}
	if limitsApplier(rt) != nil {
		t.Error("limits are applied through a provider that cannot apply them")
	}
	if projectSeeder(rt, &projects.Config{RegistryDir: t.TempDir()}, "/usr/bin/git", 1000) != nil {
		t.Error("a seeder without the provider's probe of a never-started workspace")
	}
	if s := workspacePagesSource(func(k string) string { return map[string]string{"CIRAK_WORKSPACE_PROVIDER": "docker"}[k] }, rt); s != nil {
		t.Error("the workspace pages without the provider's notes")
	}
	if err := checkPublish(func(k string) string { return map[string]string{"CIRAK_PUBLISH_ENABLED": "1"}[k] }, 1000, &projectsWiring{cfg: &projects.Config{}, reg: &projects.Registry{}}, rt); err == nil || err.Error() != publishNoRuntimeSentence {
		t.Errorf("publish without a provider that bundles: %v", err)
	}
	if removalSourceOf(rt.provider) != nil || recovererOf(rt.provider) != nil || useReaderOf(rt.provider) != nil || agentRunningOf(rt.provider) != nil || agentLinesOf(rt.provider) != nil || tunerOf(rt.provider) != nil {
		t.Error("a Docker-only part from a provider that has none")
	}
	// the Docker provider has each part, so a host with Docker keeps every one
	d := workspace.Provider(&docker.Provider{})
	if removalSourceOf(d) == nil || recovererOf(d) == nil || useReaderOf(d) == nil || agentRunningOf(d) == nil || agentLinesOf(d) == nil || tunerOf(d) == nil || wantedOf(d) == nil || seedProbeOf(d) == nil ||
		pageNotesOf(d) == nil || bundlerOf(d) == nil {
		t.Error("the Docker provider lacks a part")
	}
}

// task #2618 (main's CHANGED-LINES-2 merged into K8S-4): the project pages read an agent's own copy through the provider only when it has AgentLines; the Docker provider has it, a
// plain provider leaves the reader off (the page then says the copy is unavailable), and the agents' slots go the same way.
func TestTheProjectPagesReadTheAgentsCopyOnlyThroughAProviderThatHasIt(t *testing.T) {
	ts, err := workspace.ParseTemplates([]byte(`{"formatVersion":1,"templates":{"t":{"image":"img@sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa","harnesses":["opencode"],"cpus":1,"memory_mib":128,"pids":64,"disk_gib":1,"egress":[]}}}`))
	if err != nil {
		t.Fatal(err)
	}
	pw := &projectsWiring{cfg: &projects.Config{RegistryDir: t.TempDir()}, reg: &projects.Registry{}}
	env := func(string) string { return "" }
	pages := func(p workspace.Provider) *projectPages {
		t.Helper()
		rt := &workspaceRuntime{provider: p, registry: &workspace.Registry{}, templates: ts, ensurer: newWorkspaceEnsurer(newFakeWS(), "b1", "/var/lib/cirak/ws", nil)}
		s, ok := projectPagesSource(env, pw, rt).(*projectPages)
		if !ok {
			t.Fatal("no project pages")
		}
		return s
	}
	if d := pages(&docker.Provider{}); d.own == nil || d.owner == nil || d.workspaces == nil || d.use == nil {
		t.Errorf("the Docker provider's pages lack a part: own %v owner %v workspaces %v use %v", d.own != nil, d.owner != nil, d.workspaces != nil, d.use != nil)
	}
	if p := pages(&plainProvider{}); p.own != nil || p.owner != nil || p.workspaces != nil || p.use != nil {
		t.Error("a plain provider's pages read through parts it does not have")
	}
}
