package wslife

import (
	"context"

	"github.com/nevzatcirak/cirak/internal/workspace"
)

// WS-DELETE (task #1973, ADR-038 A14): the operator's removal of a workspace. It is no new rule: it is the transitions of 6.2 in one order, on request, each with its own audit lines
// (reason operator_remove): a running workspace is stopped under the evidence of a stop (an execution, a guard, an attached human or unreadable evidence refuses it), a stopped one gets
// the export of 6.3 and its sessions archived and is recorded dormant, and the provider's Delete (which re-verifies the export, refuses stashes and removes the compute, the networks and
// the state directory) ends it. Whatever refuses, refuses the removal, and the workspace is as it was. Removal exists only when the whole chain is wired: a Deleter, a Source, Sessions and
// an artifact directory; without one of them it is refused with a closed word and one refused line, and a host workspace is never removed.

// Removal is the part of a removal that cannot exist when the Manager is made: the sessions of the archive (they need the Claude harness and the overlay, which open later in the
// process), the export's source, the provider's delete and the artifact directory. A field that is left nil keeps its default: removal refused with a closed word.
type Removal struct {
	Sessions    Sessions
	Source      Source
	Deleter     Deleter
	ArtifactDir string
	Archives    ArchiveRecorder // ARCHIVE-DOWNLOAD (D213): the record of the archives of agents; nil records nothing
}

// SetRemoval installs the parts of a removal, once, before the first Tick. A nil field keeps what the Manager already has.
func (m *Manager) SetRemoval(r Removal) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if r.Sessions != nil {
		m.d.Sessions = r.Sessions
	}
	if r.Source != nil {
		m.d.Source = r.Source
	}
	if r.Deleter != nil {
		m.d.Deleter = r.Deleter
	}
	if r.ArtifactDir != "" {
		m.d.ArtifactDir = r.ArtifactDir
	}
	if r.Archives != nil {
		m.d.Archives = r.Archives
	}
}

// Remove removes the workspace id. It returns nil when the workspace is deleted.
func (m *Manager) Remove(ctx context.Context, id workspace.ID) error {
	defer m.lock(id)()
	refuse := func(why, code string) error {
		_ = m.line(ctx, PhaseRefused, Line{Transition: "remove", Outcome: "refused", Reason: why, Workspace: id})
		return &workspace.Error{Code: workspace.CodeForbidden, Reason: code}
	}
	switch {
	case m.d.Deleter == nil:
		return refuse("delete_off", workspace.ReasonDeleteOff)
	case !deleteConfigured(m.d.Deleter):
		return refuse("delete_off", workspace.ReasonDeleteOff) // the provider's own delete is not configured (an artifact directory it refused): found out before any step runs
	case m.d.Kind == "" || m.d.Kind == "host":
		return refuse("host_workspace", workspace.ReasonHostWorkspace)
	case m.d.Source == nil || m.d.Sessions == nil || m.d.ArtifactDir == "":
		return refuse("export_off", workspace.ReasonExportOff)
	}
	// FIX-2063: from here until the removal ends the workspace is marked as being removed where its start is made (the provider's own Start and Create, which the ensurer calls without
	// this manager), so that no start slips in between the export and the delete; a provider that cannot mark is not one the removal is asked of.
	if b, ok := m.d.Deleter.(interface {
		BeginRemoval(context.Context, workspace.ID) (func(), error)
	}); ok {
		end, err := b.BeginRemoval(ctx, id)
		if err != nil {
			_ = m.line(ctx, PhaseRefused, Line{Transition: "remove", Outcome: "refused", Reason: "busy", Workspace: id})
			return closed(err)
		}
		defer end()
	}
	r, err := m.d.Records.Get(ctx, id)
	if err != nil {
		return closed(err)
	}
	switch r.Status {
	case workspace.StatusDeleted:
		return refuse("gone", workspace.ReasonUnknown) // a tombstone is no workspace
	case workspace.StatusCreating:
		return refuse("not_ready", workspace.ReasonBusy)
	case workspace.StatusRunning:
		if err := m.stopLocked(ctx, id, "operator_remove"); err != nil {
			return err
		}
	}
	if r.Status != workspace.StatusDormant {
		if st, err := m.d.Controls.Status(ctx, id); err != nil {
			return unavailable()
		} else if st != workspace.StatusStopped {
			return refuse("not_stopped", workspace.ReasonBusy) // the daemon says it still runs (a failed workspace whose compute is up): nothing is exported from under a running container
		}
		r, err = m.d.Records.Get(ctx, id)
		if err != nil {
			return closed(err)
		}
		if b, _ := m.busy(ctx, id); b {
			return refuse("busy", workspace.ReasonBusy)
		}
		why := ""
		act := m.dormantAct(ctx, id, r, true)
		ok, err := m.transition(ctx, id, "dormant", "operator_remove", func() (string, int, int64) {
			var f, n, b = act()
			why = f
			return f, n, b
		})
		if err != nil && !ok && why == "" {
			return unavailable() // the intent line could not be written: nothing ran
		}
		if !ok {
			return removeFailure(why)
		}
	}
	return m.deleteOne(ctx, id, "operator_remove", true)
}

// removeFailure maps the closed reason a dormant step failed with to the workspace error the person gets.
func removeFailure(why string) error {
	switch why {
	case "stashes":
		return &workspace.Error{Code: workspace.CodeForbidden, Reason: workspace.ReasonStashes}
	case "export_unverified":
		return &workspace.Error{Code: workspace.CodeForbidden, Reason: workspace.ReasonExportUnverified}
	case "export_over_bound":
		return &workspace.Error{Code: workspace.CodeForbidden, Reason: workspace.ReasonExportOverBound}
	}
	// FIX-OLD-REMOVE: the step that failed is told as itself, in a closed word, and that nothing was deleted; any other word is the old unavailable
	switch why {
	case "export_failed":
		return &workspace.Error{Code: workspace.CodeUpstream, Reason: workspace.ReasonExportFailed}
	case workspace.ReasonExportRepository, workspace.ReasonExportFiles, workspace.ReasonExportTranscripts, workspace.ReasonExportWriting:
		return &workspace.Error{Code: workspace.CodeUpstream, Reason: why}
	case "archive_failed":
		return &workspace.Error{Code: workspace.CodeUpstream, Reason: workspace.ReasonArchiveFailed}
	case "record_failed":
		return &workspace.Error{Code: workspace.CodeUpstream, Reason: workspace.ReasonRecordFailed}
	}
	return unavailable()
}

// deleteConfigured asks the deleter whether its delete is on, when it can say (the Docker provider's DeleteEnabled); one that cannot say is taken as on and answers for itself at the end.
func deleteConfigured(d Deleter) bool {
	if e, ok := d.(interface{ DeleteEnabled() bool }); ok {
		return e.DeleteEnabled()
	}
	return true
}
