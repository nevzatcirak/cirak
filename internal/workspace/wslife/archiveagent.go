package wslife

import (
	"context"
	"errors"
	"time"

	"github.com/nevzatcirak/cirak/internal/workspace"
)

// AGENT-ARCHIVE (ADR-022 A2 6, task #2264): the operator's archive of ONE agent of a workspace from the console. Its directory work/<agent> is removed only after the agent's export (A1's
// export, of that agent's repository alone: AgentArchiver.AgentSource) is made and verified, holds no stash, and the agent's sessions are archived, by the pinned removal of W6's delete.
// FIX-2270 (P1-1 of #2273): only a STOPPED workspace (every agent shares its container, uid and /work, so nothing but a stopped container keeps the others from writing in the agent's
// tree); its start is refused from the mark to the end, and right before the removal the provider exports the agent again and compares it with the export (workspace_agent_changed).
// The workspace's record is not changed and every other agent keeps its directory. Whatever refuses, refuses the archive, and the agent is as it was (an export already made stays where it is: it is never removed with the agent).

// AgentArchiver is the part of a provider the archive of one agent needs (the Docker provider).
type AgentArchiver interface {
	BeginAgentArchive(ctx context.Context, id workspace.ID, agent string) (end func(), err error)
	AgentSource(agent string, maxBytes int64) Source
	RemoveAgent(ctx context.Context, id workspace.ID, agent, stamp, sha string, maxBytes int64) error
}

// ArchiveEntry is what ArchiveAgent knows of an archive when it records it (ARCHIVE-DOWNLOAD, D213): the record itself, its closed shape and its file are internal/archives'.
type ArchiveEntry struct {
	Stamp, Receipt, Workspace, Name, Project, Agent string
	At                                              time.Time
	Bytes                                           int64
	Files                                           int
	LastJob, Branch, Published                      string
}

// ArchiveRecorder keeps the record of the archives of agents. Record returns the id of the entry; Forget takes one out again (the archive failed after it was written).
type ArchiveRecorder interface {
	Record(e ArchiveEntry) (id string, err error)
	Forget(ws workspace.ID, id string) error
}

// AgentFacts is the part of Sessions that says what the export does not hold: the agent's last job, its branch and the commit published for it. Optional: without it the entry says nothing of them.
type AgentFacts interface {
	AgentFacts(id workspace.ID, agent string) (lastJob, branch, published string)
}

// AgentSessions is the part of Sessions the archive of one agent needs: the sessions whose directory is the agent's (work/<agent> or below it).
type AgentSessions interface {
	ArchiveAgent(ctx context.Context, id workspace.ID, agent string) (archived int, err error)
	// UnarchiveAgent takes the label off the agent's sessions again: a removal that failed after they were archived leaves the agent as it was (FIX-2270, P3-1 of #2273).
	UnarchiveAgent(ctx context.Context, id workspace.ID, agent string) error
}

// AgentArchiveNotKept is what an agent's export does not keep (FIX-2270, P2-1 of #2273), told before the person types the agent's name: its files that git ignores (an .env, build
// outputs, caches), linked worktrees' files, its hooks, its reflog and its repository's own configuration. A nested repository and a stash are not lost this way: they refuse the archive.
var AgentArchiveNotKept = []string{"ignored_files", "caches_and_build_outputs", "linked_worktrees", "hooks", "reflog", "local_git_config"}

// verifyExport is Verify; a test replaces it to show that the archive's own check after the export is a check of its own.
var verifyExport = Verify

// ArchiveAgent archives the agent of the workspace id. It returns nil when the agent's directory is removed.
func (m *Manager) ArchiveAgent(ctx context.Context, id workspace.ID, agent string) error {
	defer m.lock(id)()
	line := func(phase, outcome, why string, files int, bytes int64) error {
		return m.line(ctx, phase, Line{Transition: "archive_agent", Outcome: outcome, Reason: why, Workspace: id, Files: files, Bytes: bytes})
	}
	refuse := func(why string, err error) error {
		_ = line(PhaseRefused, "refused", why, 0, 0)
		return err
	}
	forbidden := func(code string) error { return &workspace.Error{Code: workspace.CodeForbidden, Reason: code} }
	a, isArchiver := m.d.Deleter.(AgentArchiver)
	s, hasSessions := m.d.Sessions.(AgentSessions)
	switch {
	case m.d.Deleter == nil || !deleteConfigured(m.d.Deleter) || !isArchiver:
		return refuse("delete_off", forbidden(workspace.ReasonDeleteOff))
	case m.d.Kind == "" || m.d.Kind == "host":
		return refuse("host_workspace", forbidden(workspace.ReasonHostWorkspace))
	case m.d.Sessions == nil || !hasSessions || m.d.ArtifactDir == "":
		return refuse("export_off", forbidden(workspace.ReasonExportOff))
	}
	end, err := a.BeginAgentArchive(ctx, id, agent)
	if err != nil {
		return refuse("busy", closed(err))
	}
	defer end()
	r, err := m.d.Records.Get(ctx, id)
	if err != nil {
		return closed(err)
	}
	switch r.Status {
	case workspace.StatusStopped:
	case workspace.StatusRunning:
		return refuse("not_stopped", forbidden(workspace.ReasonNotStopped)) // FIX-2270: only in a stopped workspace (the provider asks the daemon too)
	case workspace.StatusDormant:
		return refuse("dormant", forbidden(ReasonDormant)) // its work tree is in its export already; a dormant workspace is woken before one of its agents is archived
	default:
		return refuse("not_ready", forbidden(workspace.ReasonBusy))
	}
	if err := line(PhaseAttempt, "", "operator_archive_agent", 0, 0); err != nil {
		return unavailable() // fail closed: nothing is exported or removed without its intent line
	}
	fail := func(why string, err error) error {
		_ = line(PhaseResult, "failed", why, 0, 0)
		return err
	}
	res, err := Export(ctx, m.d.ArtifactDir, id, a.AgentSource(agent, m.d.Config.ArtifactMaxBytes), m.d.Config.ArtifactMaxBytes, m.d.Now())
	switch {
	case errors.Is(err, ErrOverBound):
		return fail("export_over_bound", forbidden(workspace.ReasonExportOverBound))
	case err != nil:
		var we *workspace.Error
		if errors.As(err, &we) && we.Code == workspace.CodeForbidden {
			return fail("export_refused", we) // the agent is unknown, the work tree is of layout 1, its git cannot be closed: a closed word
		}
		return fail("export_failed", unavailable())
	}
	if _, err := verifyExport(res.Dir, res.Manifest); err != nil {
		return fail("export_unverified", forbidden(workspace.ReasonExportUnverified))
	}
	if res.NotKept.Stashes > 0 {
		return fail("stashes", forbidden(workspace.ReasonStashes)) // a stash is never removed with its agent: the export keeps its copy, the agent stays
	}
	// ARCHIVE-DOWNLOAD (D213): the record that says WHICH agent this export is of, written after the export verified and before anything is removed; one that cannot be written refuses the archive
	// (the export stays, the agent is as it was), and an archive that fails later takes its entry out again. Without a recorder (not wired) nothing is recorded, as before.
	recID := ""
	if m.d.Archives != nil {
		entry := ArchiveEntry{Stamp: res.Stamp, Receipt: res.Manifest, Workspace: string(id), Name: r.Binding.Name(), Project: r.Binding.Project, Agent: agent, At: m.d.Now(), Bytes: res.Bytes, Files: res.Files}
		if f, ok := m.d.Sessions.(AgentFacts); ok {
			entry.LastJob, entry.Branch, entry.Published = f.AgentFacts(id, agent)
		}
		var rerr error
		if recID, rerr = m.d.Archives.Record(entry); rerr != nil {
			return fail("archive_record_failed", unavailable())
		}
	}
	undo := func() {
		if m.d.Archives != nil && recID != "" {
			_ = m.d.Archives.Forget(id, recID)
		}
	}
	if _, err := s.ArchiveAgent(ctx, id, agent); err != nil {
		undo()
		return fail("archive_failed", unavailable())
	}
	if err := a.RemoveAgent(ctx, id, agent, res.Stamp, res.Manifest, m.d.Config.ArtifactMaxBytes); err != nil {
		undo()
		if uerr := s.UnarchiveAgent(ctx, id, agent); uerr != nil {
			return fail("unarchive_failed", closed(err)) // the refusal is still the person's answer; the line says the sessions stay archived
		}
		return fail("remove_failed", closed(err))
	}
	_ = line(PhaseResult, "done", "operator_archive_agent", res.Files, res.Bytes)
	return nil
}
