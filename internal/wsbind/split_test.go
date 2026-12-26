package wsbind

import (
	"context"
	"errors"
	"testing"

	"github.com/nevzatcirak/cirak/internal/workspace"
)

// SPLIT-1 (task #2047, ADR-022 A2 slice 2): a project with several workspaces on one root. LookupAll is every live one; Lookup answers with `main` whichever order the records are in,
// else with the first other name, and the admission is the project's.

func TestLookupAllIsEveryLiveNameAndLookupPrefersMain(t *testing.T) {
	b1 := boundRec()
	b1.ID, b1.Binding.Workspace = "ws_bbbbbbbbbbbbbbbbbbbbbbbbbb", "b"
	dead := boundRec()
	dead.ID, dead.Binding.Workspace, dead.Status = "ws_cccccccccccccccccccccccccc", "c", workspace.StatusDeleted
	recs := &fakeRecs{list: []workspace.Record{b1, dead, boundRec()}}
	b := newB(fakeReg{"api": api()}, recs, idOf(7, 99, nil))
	all, err := b.LookupAll(context.Background(), cloneRoot+"/api")
	if err != nil || len(all) != 2 || all[0].Binding.Workspace != "b" || all[1].Binding.Workspace != "" {
		t.Fatalf("%+v %v", all, err)
	}
	got, err := b.Lookup(context.Background(), cloneRoot+"/api")
	if err != nil || got.Binding.Workspace != "" || got.ID != boundRec().ID {
		t.Fatalf("Lookup with main and b: %+v %v", got, err)
	}
	// without main: the other name, admitted as the project
	recs.list = []workspace.Record{dead, b1}
	if got, err = b.Lookup(context.Background(), cloneRoot+"/api"); err != nil || got.Binding.Workspace != "b" {
		t.Fatalf("Lookup with b only: %+v %v", got, err)
	}
	inert := newB(fakeReg{"api": api()}, recs, idOf(7, 5, nil))
	_, err = inert.Lookup(context.Background(), cloneRoot+"/api")
	reasonIs(t, "an inert project with a further name", err, ReasonRootChanged)
	recs.list = []workspace.Record{dead}
	if _, err := b.LookupAll(context.Background(), cloneRoot+"/api"); !errors.Is(err, ErrNotBound) {
		t.Errorf("only a tombstone: %v", err)
	}
	// a further name has its own root entry for counting, like main
	recs.list = []workspace.Record{b1, boundRec()}
	roots, err := b.BoundRoots(context.Background())
	if err != nil || roots[b1.ID] != cloneRoot+"/api" || roots[boundRec().ID] != cloneRoot+"/api" {
		t.Errorf("BoundRoots %v %v", roots, err)
	}
}

// P3-4 of review #2055: without main, Lookup answers with the first other name in the order of the records' listing (the admission is the same for every name).
func TestLookupWithoutMainTakesTheFirstNameInTheListingsOrder(t *testing.T) {
	b1, c1 := boundRec(), boundRec()
	b1.ID, b1.Binding.Workspace = "ws_bbbbbbbbbbbbbbbbbbbbbbbbbb", "b"
	c1.ID, c1.Binding.Workspace = "ws_cccccccccccccccccccccccccc", "c"
	for _, order := range [][]workspace.Record{{c1, b1}, {b1, c1}} {
		b := newB(fakeReg{"api": api()}, &fakeRecs{list: order}, idOf(7, 99, nil))
		got, err := b.Lookup(context.Background(), cloneRoot+"/api")
		if err != nil || got.ID != order[0].ID {
			t.Errorf("order %s,%s: got %s %v", order[0].Binding.Workspace, order[1].Binding.Workspace, got.ID, err)
		}
	}
}
