package wslife

import (
	"context"
	"sort"
	"time"

	"github.com/nevzatcirak/cirak/internal/workspace"
)

// ADR-038 slice W6 (6.2, D67 Q2): delete of a provider-created workspace. It is **off** unless the operator gave the Manager a Deleter, and the timed delete is off again
// unless delete_after_days is set. This file removes nothing itself: it asks the provider, which re-verifies the export, after its own checks and between an intent line and an
// outcome line. A host workspace is never deleted.

// Deleter is the provider's delete.
type Deleter interface {
	Delete(ctx context.Context, id workspace.ID, r workspace.Receipt) error
}

// refusal maps the closed reason of a refused delete to the workspace error the caller gets.
var refusal = map[string]string{
	"no_receipt":            workspace.ReasonReceipt,
	"export_unverified":     workspace.ReasonExportUnverified,
	"stashes":               workspace.ReasonStashes,
	"sessions_not_archived": workspace.ReasonSessionsNotArchived,
	"sessions_unknown":      workspace.ReasonSessionsNotArchived,
	"busy":                  workspace.ReasonBusy,
	"not_dormant":           workspace.ReasonNotDormant,
}

// Delete is the operator's explicit delete of a dormant workspace. Every refusal is one `refused` audit line and a closed reason; nothing is sent to the provider then.
func (m *Manager) Delete(ctx context.Context, id workspace.ID) error {
	defer m.lock(id)()
	return m.deleteOne(ctx, id, "delete_manual", true)
}

// deleteOne is the delete of one workspace; explicit says whether a refusal is reported (the timed sweep says nothing about a workspace it does not delete).
func (m *Manager) deleteOne(ctx context.Context, id workspace.ID, reason string, explicit bool) error {
	refuse := func(why, code string) error {
		if explicit {
			_ = m.line(ctx, PhaseRefused, Line{Transition: "delete", Outcome: "refused", Reason: why, Workspace: id})
		}
		return &workspace.Error{Code: workspace.CodeForbidden, Reason: code}
	}
	if m.d.Deleter == nil {
		return refuse("delete_off", workspace.ReasonDeleteOff)
	}
	if m.d.Kind == "" || m.d.Kind == "host" {
		return refuse("host_workspace", workspace.ReasonHostWorkspace) // a host workspace is never deleted
	}
	r, err := m.d.Records.Get(ctx, id)
	if err != nil {
		return closed(err)
	}
	why := ""
	switch {
	case r.Status != workspace.StatusDormant:
		why = "not_dormant"
	default:
		if st, err := m.d.Controls.Status(ctx, id); err != nil || st != workspace.StatusStopped {
			why = "not_dormant"
		} else if b, _ := m.busy(ctx, id); b {
			why = "busy"
		} else {
			why = m.exportReason(ctx, r)
		}
	}
	if why != "" {
		return refuse(why, refusal[why])
	}
	ok, err := m.transition(ctx, id, "delete", reason, func() (string, int, int64) {
		rc := workspace.Receipt{ID: id, Kind: m.d.Kind, Exported: true, Ref: r.Receipt}
		if err := m.d.Deleter.Delete(ctx, id, rc); err != nil {
			return "delete_failed", 0, 0
		}
		return "", 0, 0
	})
	if ok {
		m.forgetDeleted(id) // the workspace is gone, whether or not its outcome line could be written (review #1190 P3-2)
	}
	if err != nil || !ok {
		return unavailable()
	}
	return nil
}

// sweepDeletes is the timed delete: only with a Deleter and delete_after_days set, only a dormant workspace older than that, only when every condition of an explicit delete holds.
func (m *Manager) sweepDeletes(ctx context.Context) {
	days := m.d.Config.DeleteAfterDays
	if days <= 0 || m.d.Deleter == nil || m.d.Kind == "" || m.d.Kind == "host" {
		return
	}
	recs, err := m.d.Records.List(ctx)
	if err != nil {
		return
	}
	sort.Slice(recs, func(i, j int) bool { return recs[i].ID < recs[j].ID })
	for _, r := range recs {
		if ctx.Err() != nil {
			return
		}
		if r.Status != workspace.StatusDormant || m.d.Now().Sub(r.UpdatedAt) < time.Duration(days)*24*time.Hour {
			continue
		}
		func() {
			defer m.lock(r.ID)()
			_ = m.deleteOne(ctx, r.ID, "delete_after_days", false)
		}()
	}
}
