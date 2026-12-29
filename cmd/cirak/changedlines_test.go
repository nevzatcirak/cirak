package main

import (
	"context"
	"testing"

	"github.com/nevzatcirak/cirak/internal/dashboard"
	"github.com/nevzatcirak/cirak/internal/projects"
	"github.com/nevzatcirak/cirak/internal/publish"
)

// CHANGED-LINES-1 (task #2551): the project pages' reader of one file's lines answers "no request" where publishing is off, for a project the registry does not have, and for a remote
// outside the allow-list; it never reaches GitHub then (the reader's own tests cover the reads).
func TestChangedLinesNeedsPublishingAndTheRegistrysOwnRemote(t *testing.T) {
	q := dashboard.ChangedLinesQuery{Project: "api", WorkspaceID: "ws-0123456789ab", Agent: "a1", Request: "0123456789abcdef0123456789abcdef", Path: "x.go"}
	if got := (&projectPages{}).ChangedLines(context.Background(), q); got.Word != publish.LinesNoRequest {
		t.Errorf("publishing off: %+v", got)
	}
	reader := publish.NewLinesReader(t.TempDir(), func(context.Context, projects.Remote) ([]byte, *publish.Error) {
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
