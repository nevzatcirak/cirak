package main

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/nevzatcirak/cirak/internal/dashboard"
	"github.com/nevzatcirak/cirak/internal/workspace"
)

type fakeViewer struct {
	vs  []workspace.View
	err error
}

func (f fakeViewer) View(context.Context, workspace.ID) (workspace.View, error) {
	return workspace.View{}, errors.New("not used")
}
func (f fakeViewer) List(context.Context) ([]workspace.View, error) { return f.vs, f.err }

func TestWorkspacePagesAreNilWithoutTheDockerProviderOrARuntime(t *testing.T) {
	for name, env := range map[string]func(string) string{
		"unset": func(string) string { return "" },
		"host":  func(k string) string { return map[string]string{"CIRAK_WORKSPACE_PROVIDER": "host"}[k] },
	} {
		if s := workspacePagesSource(env, &workspaceRuntime{}); s != nil {
			t.Errorf("%s: a source without the docker provider: %T", name, s)
		}
	}
	docker := func(k string) string { return map[string]string{"CIRAK_WORKSPACE_PROVIDER": "docker"}[k] }
	if s := workspacePagesSource(docker, nil); s != nil {
		t.Errorf("a source without a runtime: %T", s)
	}
	if s := workspacePagesSource(docker, &workspaceRuntime{}); s != nil {
		t.Errorf("a source with a runtime that has no registry or provider: %T", s)
	}
}

func TestWorkspacePagesTurnTheReadModelIntoPlainRowsAndDropADeletedOne(t *testing.T) {
	now := time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC)
	p := &workspacePages{now: func() time.Time { return now }, views: fakeViewer{vs: []workspace.View{
		{ID: "ws_aaaaaaaaaaaaaaaaaaaaaaaaaa", Name: "acme", Template: "standard", Record: workspace.StatusRunning, Daemon: workspace.StatusRunning, DaemonKnown: true, LastUse: now.Add(-time.Hour),
			SessionsKnown: true, Sessions: 2, SessionsRunning: 1, Profile: "default", ProfileVersion: 3, ProfileStale: true, ProfileFiles: []string{"github_token"}},
		{ID: "ws_bbbbbbbbbbbbbbbbbbbbbbbbbb", Name: "gone", Record: workspace.StatusDeleted, Daemon: workspace.StatusUnknown},
	}}}
	m, err := p.Workspaces(context.Background())
	if err != nil || len(m.Rows) != 1 || !m.Now.Equal(now) {
		t.Fatalf("%+v %v", m, err)
	}
	r := m.Rows[0]
	want := dashboard.WorkspaceRow{ID: "ws_aaaaaaaaaaaaaaaaaaaaaaaaaa", Name: "acme", Template: "standard", Record: "running", Daemon: "running", DaemonKnown: true, LastUse: now.Add(-time.Hour),
		SessionsKnown: true, Sessions: 2, SessionsRunning: 1, Profile: "default", ProfileVersion: 3, ProfileStale: true, ProfileFiles: []string{"github_token"}}
	if r.ID != want.ID || r.Name != want.Name || r.Record != want.Record || r.Daemon != want.Daemon || !r.DaemonKnown || r.Sessions != 2 || r.SessionsRunning != 1 || !r.ProfileStale ||
		r.Profile != "default" || r.ProfileVersion != 3 || len(r.ProfileFiles) != 1 || !r.LastUse.Equal(want.LastUse) || r.Reason != "" {
		t.Errorf("row %+v", r)
	}
}

func TestWorkspacePagesNeverCarryTheReadersErrorText(t *testing.T) {
	p := &workspacePages{now: time.Now, views: fakeViewer{err: errors.New("open /var/lib/cirak/ws-state/workspaces.json: canary")}}
	_, err := p.Workspaces(context.Background())
	if err == nil || strings.Contains(err.Error(), "canary") || strings.Contains(err.Error(), "/var/lib") {
		t.Errorf("error %v", err)
	}
}

// The record of the slice says what it does (task #1795): read-only, no script, 404 without docker, the caps measured.
func TestTheA6RecordSaysWhatTF1bBuilt(t *testing.T) {
	b, err := os.ReadFile("../../docs/adr/ADR-038-A6-workspace-pages-in-the-console.md")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"## As built: TF1b", "no `POST` template for workspaces exists", "answer `404`", "TF1b-DQ-1", "32 402", "Reason not recorded.", "The browser check was not run"} {
		if !strings.Contains(string(b), want) {
			t.Errorf("the A6 record lacks %q", want)
		}
	}
}
