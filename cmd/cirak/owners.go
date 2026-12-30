package main

import (
	"context"

	"github.com/nevzatcirak/cirak/internal/mcp"
	"github.com/nevzatcirak/cirak/internal/owner"
	"github.com/nevzatcirak/cirak/internal/workspace"
)

// ADR-044 P2: the owner of a project and of a workspace is read from its record. wireOwners adds them to the Owners of the one server; a deployment with no projects registry or no
// workspaces (a nil source) asks nobody for them.
func wireOwners(s *mcp.Server, pw *projectsWiring, wsrt *workspaceRuntime) {
	var projs mcp.ProjectOwners
	if pw != nil && pw.reg != nil {
		projs = pw.reg // never a typed nil in the interface
	}
	var wss mcp.WorkspaceOwners
	if wsrt != nil && wsrt.Registry() != nil {
		wss = registryOwners{wsrt.Registry()}
	}
	s.Owners = mcp.OwnersWith(s.Owners, projs, wss)
}

// registryOwners reads a workspace's owner from the workspace registry.
type registryOwners struct{ r *workspace.Registry }

func (o registryOwners) WorkspaceOwner(id string) (string, bool) {
	recs, err := o.r.List(context.Background())
	if err != nil {
		return "", false
	}
	for _, r := range recs {
		if string(r.ID) == id {
			return owner.Stored(owner.Read(r.Owner)), true
		}
	}
	return "", false
}
