package main

import (
	"context"
	"errors"
	"time"

	"github.com/nevzatcirak/cirak/internal/console"
	"github.com/nevzatcirak/cirak/internal/dashboard"
	"github.com/nevzatcirak/cirak/internal/profiles"
	"github.com/nevzatcirak/cirak/internal/workspace"
	"github.com/nevzatcirak/cirak/internal/workspace/docker"
	"github.com/nevzatcirak/cirak/internal/workspace/wslife"
)

// ADR-038 A6 TF1b: the console's read-only workspace pages. The source is the read model of TF1a (workspace.Viewer: the records, the daemon's word, the last use) turned into the
// dashboard's own plain rows. It exists only with the docker provider (a nil source is a 404 for both routes), and it has no write method: nothing here starts, stops, creates or
// deletes. The session counts are not given yet (the pages say "Sessions not known"), and the reason of a refused start is not recorded by the Bridge, so a failed workspace shows
// "Reason not recorded" until something records it (a DESIGN-QUESTION of the TF1b report).
type workspacePages struct {
	views workspace.Viewer
	now   func() time.Time
	// cache reads one workspace's download cache for its page (WS-CLEAN-2: the provider's CacheState); clearOn says the console's clear is on (the workspaces socket is configured
	// and the runtime has its manager), so that the page may offer the Clear downloads button.
	cache   func(context.Context, workspace.ID) (docker.CacheState, error)
	clearOn bool
	// stashes counts the stashes of a workspace (the provider's StashCount) and removal says what is running or was given back (the provider's RemovalNote); nil says nothing.
	stashes func(workspace.ID) (int, bool)
	removal func(workspace.ID) string
	// editor says whether the browser editor can open for a workspace of the named template (D212): the Bridge's relay is on and the template has apps.code_server. nil: it cannot.
	editor func(template string) bool
	// census is the provider's count of workspaces against max_workspaces (ROOM, D222), for "8 of 24" at the top of the list; nil or an error: no count.
	census func(context.Context) (docker.Census, error)
}

// censusOf is the provider's census, nil for a provider without one.
func censusOf(p workspace.Provider) func(context.Context) (docker.Census, error) {
	if c, ok := p.(interface {
		Census(context.Context) (docker.Census, error)
	}); ok {
		return c.Census
	}
	return nil
}

// editorOn is workspacePages.editor, nil-safe.
func (p *workspacePages) editorOn(template string) bool { return p.editor != nil && p.editor(template) }

// editorOfRuntime is the editor rule of D212: the relay is on (workspace.code_server_exec_relay) and the workspace's template has apps.code_server. A template that is gone cannot open one.
func editorOfRuntime(rt *workspaceRuntime) func(string) bool {
	return func(name string) bool {
		if !rt.codeRelay {
			return false
		}
		t, ok := rt.templates.Lookup(name)
		return ok && t.Apps.CodeServer
	}
}

// pageCacheWalk bounds the walk of one cache for a page (a cache of a million entries is not walked to its end while a person waits: the page then says "not measured").
const pageCacheWalk = 5 * time.Second

// WorkspaceCache implements dashboard.WorkspaceCacheReader. Nothing of a reader's error is carried to the page.
func (p *workspacePages) WorkspaceCache(ctx context.Context, id string) (dashboard.WorkspaceCache, error) {
	if p.cache == nil || !cliWorkspaceID.MatchString(id) {
		return dashboard.WorkspaceCache{}, errors.New("no cache to read")
	}
	ctx, cancel := context.WithTimeout(ctx, pageCacheWalk)
	defer cancel()
	st, err := p.cache(ctx, workspace.ID(id))
	if err != nil {
		return dashboard.WorkspaceCache{}, errors.New("cache unreadable")
	}
	return dashboard.WorkspaceCache{Mounted: st.Mounted, Bytes: st.Bytes, Limit: st.Limit, Full: st.Full, ClearOn: p.clearOn}, nil
}

// RemoveOn implements dashboard.WorkspaceRemoveSwitch (WS-DELETE-2): the console's removal is on when its clear is (the same two facts).
func (p *workspacePages) RemoveOn() bool { return p.clearOn }

// WorkspaceStashes implements dashboard.WorkspaceStashReader: the provider's count of the stashes of the workspace's repositories (FIX-2063, P3-4).
func (p *workspacePages) WorkspaceStashes(id string) (int, bool) {
	if p.stashes == nil || !cliWorkspaceID.MatchString(id) {
		return 0, false
	}
	return p.stashes(workspace.ID(id))
}

// RemovalNote implements dashboard.WorkspaceRemovalNote: a removal that is running, or one an earlier Bridge left and this one gave back.
func (p *workspacePages) RemovalNote(id string) string {
	if p.removal == nil || !cliWorkspaceID.MatchString(id) {
		return ""
	}
	return p.removal(workspace.ID(id))
}

// workspaceClearOn is whether the console can clear a workspace's downloads: its workspaces socket is configured and the runtime has a lifecycle manager to ask.
func workspaceClearOn(env func(string) string, rt *workspaceRuntime) bool {
	return env(console.EnvWorkspacesSocket) != "" && rt.Actions() != nil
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
	if env("CIRAK_WORKSPACE_PROVIDER") != "docker" || rt == nil || rt.registry == nil {
		return nil
	}
	notes := pageNotesOf(rt.provider)
	if notes == nil {
		return nil
	}
	d := wslife.ViewDeps{Records: rt.registry, Controls: notes}
	if rt.life != nil && rt.life.act != nil {
		d.Evidence = rt.life.act
	}
	if dir := profilesStoreDir(env); dir != "" {
		d.Profiles = profileVersions{store: &profiles.Store{Dir: dir}}
	}
	return &workspacePages{views: wslife.NewViews(d), now: time.Now, cache: notes.CacheState, clearOn: workspaceClearOn(env, rt), editor: editorOfRuntime(rt), census: censusOf(rt.provider), stashes: notes.StashCount, removal: notes.RemovalNote}
}

// Workspaces implements dashboard.WorkspacesSource.
func (p *workspacePages) Workspaces(ctx context.Context) (dashboard.WorkspacesModel, error) {
	vs, err := p.views.List(ctx)
	if err != nil {
		return dashboard.WorkspacesModel{}, errors.New("workspaces unreadable") // the closed error's text is never carried to the page
	}
	m := dashboard.WorkspacesModel{Now: p.now(), ActionsOn: p.clearOn} // the same switch as the Clear downloads button: the workspaces socket is configured and has its manager
	if p.census != nil {
		if c, err := p.census(ctx); err == nil {
			m.Limit = c.Max
		}
	}
	for _, v := range vs {
		if v.Record == workspace.StatusDeleted {
			continue // a deleted workspace is not a workspace of the list
		}
		m.Rows = append(m.Rows, dashboard.WorkspaceRow{
			ID: string(v.ID), Name: v.Name, WorkspaceName: v.Workspace, Template: v.Template, Project: v.Project,
			Preparing: v.Preparing, Editor: p.editorOn(v.Template), Record: string(v.Record), Daemon: string(v.Daemon), DaemonKnown: v.DaemonKnown, Drift: v.Drift,
			LastUse: v.LastUse, SessionsKnown: v.SessionsKnown, Sessions: v.Sessions, SessionsRunning: v.SessionsRunning,
			Profile: v.Profile, ProfileVersion: v.ProfileVersion, ProfileStale: v.ProfileStale, ProfileFiles: v.ProfileFiles,
		})
	}
	return m, nil
}
