package main

import (
	"context"
	"errors"
	"time"

	"github.com/nevzatcirak/cirak/internal/dashboard"
	"github.com/nevzatcirak/cirak/internal/profiles"
	"github.com/nevzatcirak/cirak/internal/workspace"
	"github.com/nevzatcirak/cirak/internal/workspace/wslife"
)

// ADR-038 A6 TF1b: the console's read-only workspace pages. The source is the read model of TF1a (workspace.Viewer: the records, the daemon's word, the last use) turned into the
// dashboard's own plain rows. It exists only with the docker provider (a nil source is a 404 for both routes), and it has no write method: nothing here starts, stops, creates or
// deletes. The session counts are not given yet (the pages say "Sessions not known"), and the reason of a refused start is not recorded by the Bridge, so a failed workspace shows
// "Reason not recorded" until something records it (a DESIGN-QUESTION of the TF1b report).
type workspacePages struct {
	views workspace.Viewer
	now   func() time.Time
}

// profileVersions is wslife.ProfileVersions over the profile store: the current version of a named profile.
type profileVersions struct{ store *profiles.Store }

func (p profileVersions) Version(_ context.Context, name string) (int, error) {
	ps, err := p.store.ListIfExists()
	if err != nil {
		return 0, err
	}
	for _, x := range ps {
		if x.Name == name {
			return x.Version, nil
		}
	}
	return 0, errors.New("profile not found")
}

// workspacePagesSource is nil, never a typed nil, without the docker provider and without a runtime.
func workspacePagesSource(env func(string) string, rt *workspaceRuntime) dashboard.WorkspacesSource {
	if env("CIRAK_WORKSPACE_PROVIDER") != "docker" || rt == nil || rt.registry == nil || rt.provider == nil {
		return nil
	}
	d := wslife.ViewDeps{Records: rt.registry, Controls: rt.provider}
	if rt.life != nil && rt.life.act != nil {
		d.Evidence = rt.life.act
	}
	if dir := profilesStoreDir(env); dir != "" {
		d.Profiles = profileVersions{store: &profiles.Store{Dir: dir}}
	}
	return &workspacePages{views: wslife.NewViews(d), now: time.Now}
}

// Workspaces implements dashboard.WorkspacesSource.
func (p *workspacePages) Workspaces(ctx context.Context) (dashboard.WorkspacesModel, error) {
	vs, err := p.views.List(ctx)
	if err != nil {
		return dashboard.WorkspacesModel{}, errors.New("workspaces unreadable") // the closed error's text is never carried to the page
	}
	m := dashboard.WorkspacesModel{Now: p.now()}
	for _, v := range vs {
		if v.Record == workspace.StatusDeleted {
			continue // a deleted workspace is not a workspace of the list
		}
		m.Rows = append(m.Rows, dashboard.WorkspaceRow{
			ID: string(v.ID), Name: v.Name, Template: v.Template,
			Record: string(v.Record), Daemon: string(v.Daemon), DaemonKnown: v.DaemonKnown, Drift: v.Drift,
			LastUse: v.LastUse, SessionsKnown: v.SessionsKnown, Sessions: v.Sessions, SessionsRunning: v.SessionsRunning,
			Profile: v.Profile, ProfileVersion: v.ProfileVersion, ProfileStale: v.ProfileStale, ProfileFiles: v.ProfileFiles,
		})
	}
	return m, nil
}
