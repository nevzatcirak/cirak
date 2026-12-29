package wslife

import (
	"context"
	"path/filepath"
	"regexp"
	"sort"

	"github.com/nevzatcirak/cirak/internal/workspace"
)

// SessionCounts is how many sessions a workspace has and how many of them run (ADR-022's view of the workspace).
type SessionCounts interface {
	Counts(ctx context.Context, id workspace.ID) (total, running int, err error)
}

// ProfileVersions is the current version of a profile.
type ProfileVersions interface {
	Version(ctx context.Context, name string) (int, error)
}

// ViewDeps is what the read model reads. Counts and Profiles may be nil: that part is then "not known".
type ViewDeps struct {
	Records  Records
	Controls Controls
	Evidence Evidence
	Counts   SessionCounts
	Profiles ProfileVersions
}

type views struct{ d ViewDeps }

// NewViews makes the read model of the workspace pages.
func NewViews(d ViewDeps) workspace.Viewer { return &views{d: d} }

var nameOK = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)

// displayName is the basename of the root when it is in a closed set, and the ID otherwise: a path, markup or a control character is never shown.
func displayName(r workspace.Record) string {
	if b := filepath.Base(r.Root); nameOK.MatchString(b) {
		return b
	}
	return string(r.ID)
}

func (v *views) build(ctx context.Context, r workspace.Record) workspace.View {
	out := workspace.View{ID: r.ID, Name: displayName(r), Template: r.Template, Record: r.Status, Daemon: workspace.StatusUnknown, CreatedAt: r.CreatedAt, LastUse: r.UpdatedAt,
		Profile: r.Profile, ProfileVersion: r.ProfileVersion, Project: r.Binding.Project, Workspace: r.Binding.Name()}
	if v.d.Controls != nil {
		if st, err := v.d.Controls.Status(ctx, r.ID); err == nil && st != "" && st != workspace.StatusUnknown {
			out.Daemon, out.DaemonKnown = st, true
			out.Drift = st != r.Status && !(r.Status == workspace.StatusDormant && (st == workspace.StatusStopped || st == workspace.StatusDeleted))
		}
	}
	if pr, ok := v.d.Controls.(interface{ Preparing(workspace.ID) bool }); ok && pr.Preparing(r.ID) { // TOOLCHAIN-3: the provider knows when its installer runs
		out.Preparing = true
	}
	if v.d.Evidence != nil {
		if a, err := v.d.Evidence.Activity(ctx, r.ID); err == nil && a.LastActive.After(out.LastUse) {
			out.LastUse = a.LastActive
		}
	}
	if v.d.Counts != nil {
		if n, run, err := v.d.Counts.Counts(ctx, r.ID); err == nil {
			out.SessionsKnown, out.Sessions, out.SessionsRunning = true, n, run
		}
	}
	if v.d.Profiles != nil && r.Profile != "" {
		if cur, err := v.d.Profiles.Version(ctx, r.Profile); err == nil {
			out.ProfileStale = workspace.ProfileStale(r.ProfileVersion, cur)
		}
	}
	for _, f := range r.ProfileFiles {
		if nameOK.MatchString(f) {
			out.ProfileFiles = append(out.ProfileFiles, f)
		}
	}
	return out
}

func (v *views) View(ctx context.Context, id workspace.ID) (workspace.View, error) {
	r, err := v.d.Records.Get(ctx, id)
	if err != nil {
		return workspace.View{}, closed(err)
	}
	return v.build(ctx, r), nil
}

func (v *views) List(ctx context.Context) ([]workspace.View, error) {
	recs, err := v.d.Records.List(ctx)
	if err != nil {
		return nil, closed(err)
	}
	out := make([]workspace.View, 0, len(recs))
	for _, r := range recs {
		out = append(out, v.build(ctx, r))
	}
	sort.Slice(out, func(i, j int) bool {
		if !out[i].LastUse.Equal(out[j].LastUse) {
			return out[i].LastUse.After(out[j].LastUse)
		}
		return out[i].ID < out[j].ID
	})
	return out, nil
}
