package mcp

import (
	"context"

	"github.com/nevzatcirak/cirak/internal/access"
	"github.com/nevzatcirak/cirak/internal/execution"
)

// ADR-044 slice P1: every list holds what the request's person may see, and a thing that is not theirs is answered exactly as one that does not exist. With no Owners (the Bridge of one
// person, nothing switched on) nothing here changes an answer.

// RecordOwners is the Owners of a Bridge whose records say who owns them: an execution is its record's, everything else (a session of a native harness has no Bridge record yet, a
// message neither) is the fixed owner's until the people store (P2). A record that is not held is the fixed owner's too, so a second person never sees it.
func RecordOwners(runs *execution.Manager, claude ExecutionReader) access.Owners {
	return func(kind access.Kind, id string) string {
		if kind != access.KindExecution {
			return ""
		}
		if runs != nil {
			if o, ok := runs.OwnerOf(id); ok && o != "" {
				return o
			}
		}
		if claude != nil { // FIX-2583 (R2583-A P2-1): the owner of a Claude Code run is read as well
			if x, err := claude.Get(id); err == nil {
				if o := x.OwnerStored(); o != "" {
					return o
				}
			}
		}
		return ""
	}
}

// ExecutionReader is the one thing of the Claude Code executor the owner needs: a snapshot of a run by its id (it carries the owner the run was recorded with).
type ExecutionReader interface {
	Get(id string) (execution.Execution, error)
}

// requestPerson is the person of a call: decided once, from the principal (ADR-044 section 2).
func (s *Server) requestPerson(ctx context.Context) string { return personOf(s.principalFor(ctx)) }

// withPerson puts that person into the context every layer below reads (the lists, the dashboard source).
func (s *Server) withPerson(ctx context.Context) context.Context {
	return access.WithPerson(ctx, s.requestPerson(ctx))
}

// sees says the context's person may see the session (qualified id) on the row; true when no Owners are set.
func (s *Server) seesSession(ctx context.Context, qualified string, row access.Row) bool {
	if s.Owners == nil {
		return true
	}
	person, ok := access.PersonFrom(ctx)
	return ok && s.Owners.Sees(person, access.KindSession, qualified, row)
}

// keepMine drops the sessions the person may not see from a discovered list.
func (s *Server) keepMine(ctx context.Context, all []discovered) []discovered {
	if s.Owners == nil {
		return all
	}
	out := make([]discovered, 0, len(all))
	for _, d := range all {
		if s.seesSession(ctx, d.view.SessionID, access.RowSeeState) {
			out = append(out, d)
		}
	}
	return out
}

// keepMineViews is keepMine for session views.
func (s *Server) keepMineViews(ctx context.Context, list []Session) []Session {
	if s.Owners == nil {
		return list
	}
	out := make([]Session, 0, len(list))
	for _, v := range list {
		if s.seesSession(ctx, v.SessionID, access.RowSeeState) {
			out = append(out, v)
		}
	}
	return out
}

// ownedCall refuses, before anything is read, a call that names a thing the person may not use: a session as one that is not authorized (what an id outside the ACL answers), an
// execution as one that is not held, with the same code and words. It asks the table through the tool's own row.
func (s *Server) ownedCall(ctx context.Context, name string, a args) error {
	if s.Owners == nil {
		return nil
	}
	row, ok := access.ToolRow(name)
	if !ok {
		return nil // ToolAllowed has refused an unknown tool already
	}
	person, have := access.PersonFrom(ctx)
	if !have {
		return execution.Fail("NOT_FOUND", "no such tool")
	}
	if _, known := toolThings[name]; !known { // a tool with no known thing stays closed (FIX-2583): the table test says every tool has one
		return execution.Fail("NOT_FOUND", "no such tool")
	}
	if a.SessionID != "" && !s.Owners.Sees(person, access.KindSession, a.SessionID, row) {
		return execution.Fail("FORBIDDEN", "session not authorized")
	}
	if a.ConfirmSessionID != "" && !s.Owners.Sees(person, access.KindSession, a.ConfirmSessionID, row) {
		return execution.Fail("FORBIDDEN", "session not authorized")
	}
	if a.ExecutionID != "" && !s.Owners.Sees(person, access.KindExecution, a.ExecutionID, row) {
		return execution.Fail("NOT_FOUND", "execution not found")
	}
	if thing, named := projectThing(name, a); named && !s.Owners.Sees(person, access.KindProject, thing, row) {
		return execution.Fail("FORBIDDEN", "project not authorized")
	}
	return nil
}

// What a tool names (FIX-2583, R2583-A P1-1). Every tool of the table is one of these; a test refuses a tool that is in none (it would be open to a second person by default).
//
//	list: names nothing, its answer is filtered by the owner (the lists);
//	session / execution: names one, checked by ownedCall before any read;
//	project: starts, onboards or publishes in a project, a workspace or a root, so it is checked against THAT thing's owner. The owner of a project is a record the table can ask
//	  (Owners with KindProject); a project, workspace or root whose owner is not known is the fixed owner's, so a second person is refused until its slice opens it.
type toolThing int

const (
	thingList toolThing = iota + 1
	thingSession
	thingExecution
	thingProject
)

var toolThings = map[string]toolThing{
	"list_repositories": thingList, "get_repository": thingList, "find_sessions": thingList, "list_sessions": thingList, "list_projects": thingList, "list_catalog": thingList,
	"get_harness_capabilities": thingList,
	"get_session":              thingSession, "read_session_history": thingSession, "send_prompt": thingSession, "send_message": thingSession, "resolve_message": thingSession,
	"reply_permission": thingExecution, "get_execution_status": thingExecution, "wait_execution": thingExecution, "get_execution_result": thingExecution, "interrupt_execution": thingExecution,
	"archive_session": thingSession, "unarchive_session": thingSession, "close_session": thingSession, "delete_session": thingSession,
	"create_session": thingProject, "onboard_repository": thingProject, "publish_branch": thingProject,
}

// projectThing is the thing a project tool names: the project (and its workspace), else the root; onboard names the project it makes. "" with named true is "nothing given": the fixed
// owner's, so a second person is refused.
func projectThing(name string, a args) (string, bool) {
	if toolThings[name] != thingProject {
		return "", false
	}
	switch {
	case a.Project != "" && a.Workspace != "":
		return a.Project + "/" + a.Workspace, true
	case a.Project != "":
		return a.Project, true
	case a.Root != "":
		return a.Root, true
	}
	return a.Name, true
}
