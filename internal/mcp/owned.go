package mcp

import (
	"context"
	"strings"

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

// ProjectOwners is the project registry as the owner lookup needs it: the owner a project's record states ("" is the fixed owner), and false for a name that is not held.
type ProjectOwners interface {
	OwnerOf(name string) (string, bool)
}

// WorkspaceOwners is the workspace store as the owner lookup needs it, by the workspace's ID.
type WorkspaceOwners interface {
	WorkspaceOwner(id string) (string, bool)
}

// OwnersWith adds the records of ADR-044 P2 to an Owners: a project (and a workspace "project/name", which is its project's) answers with the owner its record states, a workspace by ID
// likewise; anything that is not held, a root, and every other kind fall to base. A nil source asks nobody.
func OwnersWith(base access.Owners, projs ProjectOwners, wss WorkspaceOwners) access.Owners {
	return func(kind access.Kind, id string) string {
		switch {
		case kind == access.KindProject && projs != nil:
			name, _, _ := strings.Cut(id, "/")
			if o, ok := projs.OwnerOf(name); ok {
				return o
			}
		case kind == access.KindWorkspace && wss != nil:
			if o, ok := wss.WorkspaceOwner(id); ok {
				return o
			}
		}
		if base == nil {
			return ""
		}
		return base(kind, id)
	}
}

// projectHeld says a project of that name is in the registry (whoever owns it). With no registry nothing is known to be new.
func (s *Server) projectHeld(name string) bool {
	if s.Projects == nil || s.Projects.Registry == nil {
		return true
	}
	for _, e := range s.Projects.Registry.List() {
		if e.Name == name {
			return true
		}
	}
	return false
}

// requestPerson is the person of a call: decided once, from the principal (ADR-044 section 2).
func (s *Server) requestPerson(ctx context.Context) string { return personOf(s.principalFor(ctx)) }

// withPerson puts that person into the context every layer below reads (the lists, the dashboard source).
func (s *Server) withPerson(ctx context.Context) context.Context {
	return access.WithPerson(ctx, s.requestPerson(ctx))
}

// sessionPlace is what is known of where a session lives. "Not known" is not "in no project": a lookup that failed, a discovery that was short or a session it did not list says nothing
// of the session, and a session of bob's project must not fall to the fixed owner because the lookup came back empty (R2638-D P2-1).
type sessionPlace int

const (
	placeUnknown     sessionPlace = iota // the lookup failed, the discovery was short, or the session is not listed: refuse everybody but the owner of record
	placeInNoProject                     // the session's own view says it is in no project: the fixed owner's
	placeInProject                       // the view names the project
)

// seesSessionID says person may use the session (its qualified id) on row. A session has the owner it was recorded with (none today: the native harnesses keep no Bridge record), and with
// DeriveSessionOwners the owner of the project it lives in (ADR-044 P2 part 2, DQ-P2-1); a session whose view says it is in no project is the fixed owner's; **a session whose place is not
// known is nobody's** (it fails closed, the fixed owner too). True when no Owners are set.
func (s *Server) seesSessionID(ctx context.Context, person, qualified string, row access.Row) bool {
	if s.Owners == nil {
		return true
	}
	own := s.Owners(access.KindSession, qualified)
	if own == "" && s.DeriveSessionOwners {
		project, st := s.sessionPlaceOf(ctx, qualified)
		switch st {
		case placeInProject:
			own = s.Owners(access.KindProject, project)
		case placeInNoProject: // the fixed owner's: own stays ""
		default:
			return false
		}
	}
	return access.Visible(person, own, row)
}

// sessionPlaceOf is where a session lives, by its qualified id: the test's seam, else what discovery says.
func (s *Server) sessionPlaceOf(ctx context.Context, qualified string) (string, sessionPlace) {
	if s.projectOfSession != nil {
		return s.projectOfSession(ctx, qualified)
	}
	views, unavailable, err := s.discoverParts(ctx)
	return placeIn(views, unavailable, err, qualified)
}

// placeIn reads the place of the one session of that id from a discovery. A session whose view names a project is in it, short discovery or not (the view says it). A session that is not
// listed, or any answer of a discovery that failed or left a part out, is not known; only a listed session with no project, in a discovery that was whole, is in no project.
func placeIn(views []Session, unavailable []Unavailable, err error, qualified string) (string, sessionPlace) {
	if err != nil {
		return "", placeUnknown
	}
	for _, v := range views {
		if v.SessionID != qualified {
			continue
		}
		if v.Project != nil && v.Project.Name != "" {
			return v.Project.Name, placeInProject
		}
		if len(unavailable) > 0 {
			return "", placeUnknown
		}
		return "", placeInNoProject
	}
	return "", placeUnknown
}

// seesView is seesSessionID for a session whose view is at hand: the project's place is read off the view, so a list asks nothing more than before.
func (s *Server) seesView(ctx context.Context, v Session, row access.Row) bool {
	if s.Owners == nil {
		return true
	}
	person, ok := access.PersonFrom(ctx)
	if !ok {
		return false // closed by default
	}
	own := s.Owners(access.KindSession, v.SessionID)
	if own == "" && s.DeriveSessionOwners && v.Project != nil && v.Project.Name != "" {
		own = s.Owners(access.KindProject, v.Project.Name)
	}
	return access.Visible(person, own, row)
}

// keepMine drops the sessions the person may not see from a discovered list.
func (s *Server) keepMine(ctx context.Context, all []discovered) []discovered {
	if s.Owners == nil {
		return all
	}
	out := make([]discovered, 0, len(all))
	for _, d := range all {
		if s.seesView(ctx, d.view, access.RowSeeState) {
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
		if s.seesView(ctx, v, access.RowSeeState) {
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
	if a.SessionID != "" && !s.seesSessionID(ctx, person, a.SessionID, row) {
		return execution.Fail("FORBIDDEN", "session not authorized")
	}
	if a.ConfirmSessionID != "" && !s.seesSessionID(ctx, person, a.ConfirmSessionID, row) {
		return execution.Fail("FORBIDDEN", "session not authorized")
	}
	if a.ExecutionID != "" && !s.Owners.Sees(person, access.KindExecution, a.ExecutionID, row) {
		return execution.Fail("NOT_FOUND", "execution not found")
	}
	if thing, named := projectThing(name, a); named && !(name == "onboard_repository" && !s.projectHeld(a.Name)) && !s.Owners.Sees(person, access.KindProject, thing, row) { // a project that does not exist yet is made for the person (ADR-044 P2)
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
	"create_session": thingProject, "onboard_repository": thingProject, "publish_branch": thingProject, "catch_up_branch": thingProject, "get_agent_diff": thingProject,
	"set_workspace_resources": thingProject,                                // RESOURCES-BY-JOB part 2: the project's workspace
	"request_cleanup":         thingList, "get_cleanup_request": thingList, // the fixed owner's; a second person is refused by the tool row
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
