package main

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/nevzatcirak/cirak/internal/overlay"
)

// ADR-038 A2 HP2: the workspaces the console shows under a profile.

func TestTheConsoleShowsTheWorkspacesOfAProfileWithTheirVersions(t *testing.T) {
	rig := newHPRig(t, "")
	rig.post("/profiles/default/secrets/tok", `{"action":"set","value":"`+hpCanary+`"}`)
	now := time.Now()
	mk := func(id, prof string, v int) overlay.WorkspaceRecord {
		return overlay.WorkspaceRecord{ID: id, Template: "dev", Root: "/srv/p", State: "running", CreatedAt: now, UpdatedAt: now, Profile: prof, ProfileVersion: v, ProfileFiles: []string{"tok"}}
	}
	rig.svc.workspaces = func() ([]overlay.WorkspaceRecord, error) {
		return []overlay.WorkspaceRecord{mk("ws_aaaaaaaaaaaaaaaaaaaaaaaaaa", "default", 1), mk("ws_bbbbbbbbbbbbbbbbbbbbbbbbbb", "other", 3), {ID: "ws_cccccccccccccccccccccccccc", Template: "dev", Root: "/srv/p", State: "stopped", CreatedAt: now, UpdatedAt: now}}, nil
	}
	m, err := rig.svc.Profiles(context.Background())
	if err != nil || len(m.Profiles) != 1 {
		t.Fatalf("%+v %v", m, err)
	}
	ws := m.Profiles[0].Workspaces
	if len(ws) != 1 || ws[0].ID != "ws_aaaaaaaaaaaaaaaaaaaaaaaaaa" || ws[0].Version != 1 {
		t.Errorf("workspaces %+v", ws)
	}
	if strings.Contains(fmtAll(m), "CANARY") {
		t.Error("the model holds a value")
	}
	// the workspaces cannot be read: the profiles still show, with none under them (the page never fails for it)
	rig.svc.workspaces = func() ([]overlay.WorkspaceRecord, error) { return nil, errors.New("boom") }
	m, err = rig.svc.Profiles(context.Background())
	if err != nil || len(m.Profiles) != 1 || len(m.Profiles[0].Workspaces) != 0 {
		t.Errorf("%+v %v", m, err)
	}
}

func fmtAll(v any) string { return strings.Join([]string{sprintv(v), sprintsv(v)}, " ") }
