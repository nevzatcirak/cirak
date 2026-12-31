package main

import (
	"context"
	"testing"

	"github.com/nevzatcirak/cirak/internal/dashboard"
	"github.com/nevzatcirak/cirak/internal/projects"
	"github.com/nevzatcirak/cirak/internal/publish"
	"github.com/nevzatcirak/cirak/internal/workspace"
	"github.com/nevzatcirak/cirak/internal/workspace/docker"
)

// CHANGED-LINES-1 (task #2551): the project pages' reader of one file's lines answers "no request" where publishing is off, for a project the registry does not have, and for a remote
// outside the allow-list; it never reaches GitHub then (the reader's own tests cover the reads).
func TestChangedLinesNeedsPublishingAndTheRegistrysOwnRemote(t *testing.T) {
	q := dashboard.ChangedLinesQuery{Project: "api", WorkspaceID: "ws-0123456789ab", Agent: "a1", Request: "0123456789abcdef0123456789abcdef", Path: "x.go"}
	if got := (&projectPages{}).ChangedLines(context.Background(), q); got.Word != publish.LinesNoRequest {
		t.Errorf("publishing off: %+v", got)
	}
	reader := publish.NewLinesReader(t.TempDir(), func(context.Context, string, projects.Remote) ([]byte, *publish.Error) {
		t.Error("the token was asked for")
		return nil, nil
	}, nil)
	p := &projectPages{reg: listRegStub{{Name: "other", Remote: "acme/other"}, {Name: "api", Remote: "evil/api"}}, lines: reader, allow: []string{"acme"}}
	if got := p.ChangedLines(context.Background(), q); got.Word != publish.LinesNoRequest {
		t.Errorf("a remote outside the allow-list: %+v", got)
	}
	q.Project = "missing"
	if got := p.ChangedLines(context.Background(), q); got.Word != publish.LinesNoRequest {
		t.Errorf("a project not in the registry: %+v", got)
	}
}

// CHANGED-LINES-2 (task #2573): the agent's own copy is read only for a workspace of the asking project, with an id of its shape; the answer is the provider's, the commit its base.
func TestAgentLinesReadOnlyAWorkspaceOfTheProject(t *testing.T) {
	const ws = "ws_aaaaaaaaaaaaaaaaaaaaaaaaaa"
	var asked []string
	p := &projectPages{
		own: func(_ context.Context, id workspace.ID, dir, path string) docker.LinesOut {
			asked = append(asked, string(id)+" "+dir+" "+path)
			return docker.LinesOut{Base: "0123456789abcdef0123456789abcdef01234567", Patch: []byte("@@\n+x\n"), Cut: true}
		},
		owner: func(_ context.Context, id workspace.ID) (string, bool) { return "api", id == ws },
	}
	q := dashboard.AgentLinesQuery{Project: "api", WorkspaceID: ws, Agent: "a1", Directory: "/work/a1", Path: "x.go"}
	if got := p.AgentLines(context.Background(), q); got.Word != "" || got.Head != "0123456789abcdef0123456789abcdef01234567" || got.Patch != "@@\n+x\n" || !got.Cut {
		t.Errorf("%+v", got)
	}
	for name, bad := range map[string]dashboard.AgentLinesQuery{
		"another project's workspace": {Project: "other", WorkspaceID: ws, Directory: "/work/a1", Path: "x.go"},
		"an unknown workspace":        {Project: "api", WorkspaceID: "ws_bbbbbbbbbbbbbbbbbbbbbbbbbb", Directory: "/work/a1", Path: "x.go"},
		"an id not of its shape":      {Project: "api", WorkspaceID: "../ws", Directory: "/work/a1", Path: "x.go"},
	} {
		if got := p.AgentLines(context.Background(), bad); got.Word != docker.LinesFailed {
			t.Errorf("%s: %+v", name, got)
		}
	}
	if len(asked) != 1 || asked[0] != ws+" /work/a1 x.go" {
		t.Errorf("the provider was asked %q", asked)
	}
	if got := (&projectPages{}).AgentLines(context.Background(), q); got.Word != docker.LinesFailed {
		t.Errorf("without the provider: %+v", got)
	}
}
