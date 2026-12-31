package mcp

import (
	"context"

	"github.com/nevzatcirak/cirak/internal/access"
	"github.com/nevzatcirak/cirak/internal/projects"
)

// ADR-033 S1 (D55): the read-only list_projects tool. It lists the registry (the Bridge-owned file of registered projects); it clones nothing, opens no
// network connection and reads no credential. A project's sessions are not listed here (S3 and the dashboard page of S6).

// ProjectLister is the READ-ONLY view of the registry the tool needs: nothing in this package can add, change or remove a project.
type ProjectLister interface {
	List() []projects.Entry
}

// ProjectsConfig enables list_projects. A Server whose Projects is nil does not register the tool, so the tool set of a deployment without projects
// configuration is unchanged (the new tool is additive).
type ProjectsConfig struct {
	// Registry is the read-only registry view. Required.
	Registry ProjectLister
	// Max is projects.max_projects, reported so a client sees the cap.
	Max int
	// Onboarder enables onboard_repository (ADR-033 S2). Nil leaves the tool unregistered: a deployment that only lists projects, and every read-only
	// ingress, is unchanged.
	Onboarder OnboardRunner
	// Publisher enables publish_branch (ADR-022 A3, PUB-1). Nil leaves the tool unregistered: the tool set of a deployment that does not turn publishing on is unchanged.
	Publisher PublishRunner
	// Cleanup enables request_cleanup and get_cleanup_request (CLEAN-UP-REQUEST, #2780). Nil leaves both unregistered. It has no way to decide a request.
	Cleanup CleanupRunner
	// CatchUp enables catch_up_branch (BRANCH-CATCH-UP, D220). Nil leaves the tool unregistered; it is set with the Publisher.
	CatchUp CatchUpRunner
	// AgentDiff enables get_agent_diff (AGENT-DIFF, D219 (4)): the read of what an agent changed, before it is published. Read-only. Nil leaves the tool unregistered.
	AgentDiff AgentDiffRunner
	// Instructions enables the ADR-033 S4 instructions words and the first-execution preamble. Nil leaves get_session, get_repository and send_prompt
	// unchanged.
	Instructions InstructionsRegistry
	// Room is the server's and each project's room for a workspace (ROOM, D222). Nil: the answers carry no room.
	Room RoomSource
}

// ProjectView is one listed project: the registry entry only. It carries no path, no URL and no credential reference.
type ProjectView struct {
	Name              string   `json:"name"`
	Remote            string   `json:"remote"`
	Harnesses         []string `json:"harnesses"`
	TrustInstructions bool     `json:"trust_instructions"`
	State             string   `json:"state"`
	CreatedAt         string   `json:"created_at"`
	// Steps is the state of each harness after the clone (ADR-033 S3), closed words only; absent before the first step.
	Steps map[string]string `json:"steps,omitempty"`
	// Room is the room of the project's next session (ROOM, D222): its own workspaces against its own number, and whether a session would get a workspace. Absent when not known.
	Room *ProjectRoom `json:"room,omitempty"`
	// CanPublish and PublishWhy (PUBLISH-WHY-EARLY, #2775): whether a publication of this project would not be refused for a reason of the person's or the credential's, and every word that stops it, with its
	// sentence and the console's page. Read without contacting GitHub: can_publish is absent when it would need the repository's visibility and that is not known, and when the Bridge cannot say.
	CanPublish *bool           `json:"can_publish,omitempty"`
	PublishWhy []PublishReason `json:"publish_why,omitempty"`
}

// ProjectsOutput is the list_projects result. Count and Limit are the projects (projects.max_projects); Workspaces is the server's workspaces against max_workspaces.
type ProjectsOutput struct {
	Projects   []ProjectView `json:"projects"`
	Count      int           `json:"count"`
	Limit      int           `json:"limit"`
	Workspaces *RoomCount    `json:"workspaces,omitempty"`
}

const listProjectsDescription = "List the projects registered with this Bridge (name, <org>/<repo>, harnesses, trust_instructions, state, created_at), sorted by name. " +
	"Each project says can_publish and publish_why (the words that stop publish_branch now, each with its sentence and the console page), told from what the Bridge already knows: can_publish is absent when it would need GitHub (the repository's visibility) and that is not known; create_session asks. " +
	"Read-only: it clones nothing, contacts no network and reads no credential, and it lists no session (a project's sessions are listed by list_sessions and the catalog). " +
	"The organisation allowlist, the clone root and the credential file are operator configuration and are never shown. " + roomListWords

func (s *Server) listProjects(ctx context.Context) ProjectsOutput {
	out := ProjectsOutput{Projects: []ProjectView{}}
	if s.Projects == nil || s.Projects.Registry == nil {
		return out
	}
	out.Limit = s.Projects.Max
	person := personOf(s.auditPrincipal())
	for _, e := range s.Projects.Registry.List() {
		if !access.Visible(person, e.Owner, access.RowSeeState) { // ADR-044: a list holds what the table lets the person see
			continue
		}
		v := ProjectView{Name: e.Name, Remote: e.Remote, Harnesses: append([]string{}, e.Harnesses...),
			TrustInstructions: e.TrustInstructions, State: e.State, CreatedAt: e.CreatedAt, Steps: closedSteps(e.Steps), Room: s.projectRoom(ctx, e.Name)}
		if why, unsure, ok := s.publishWhysOf(ctx, e.Name, true); ok {
			v.PublishWhy = why
			if len(why) > 0 {
				no := false
				v.CanPublish = &no
			} else if !unsure {
				yes := true
				v.CanPublish = &yes
			}
		}
		out.Projects = append(out.Projects, v)
	}
	out.Count = len(out.Projects)
	out.Workspaces = s.serverRoom(ctx)
	return out
}
