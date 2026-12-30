package main

import (
	"context"
	"errors"
	"reflect"
	"testing"

	"github.com/nevzatcirak/cirak/internal/workspace"
)

func TestTheWorkspacesOfAProjectAreThoseBoundToItAndAnUnreadableListIsAnError(t *testing.T) {
	mk := func(id, project string) workspace.Record {
		r := workspace.Record{ID: workspace.ID(id)}
		r.Binding.Project = project
		return r
	}
	list := func(context.Context) ([]workspace.Record, error) {
		return []workspace.Record{mk("w1", "shyntr"), mk("w2", "other"), mk("w3", "shyntr"), mk("w4", "")}, nil
	}
	got, err := workspacesOfProject(list)(context.Background(), "shyntr")
	if err != nil || !reflect.DeepEqual(got, []string{"w1", "w3"}) {
		t.Fatalf("%v %v", got, err)
	}
	if got, err := workspacesOfProject(list)(context.Background(), "nobody"); err != nil || len(got) != 0 {
		t.Errorf("a project with none: %v %v", got, err)
	}
	bad := func(context.Context) ([]workspace.Record, error) { return nil, errors.New("boom") }
	if got, err := workspacesOfProject(bad)(context.Background(), "shyntr"); err == nil || got != nil {
		t.Errorf("an unreadable list: %v %v", got, err)
	}
}

func TestOnlyAProcessThatWritesTheRegistryCanRemoveAProject(t *testing.T) {
	if projectRemover(fn(map[string]string{}), nil, nil) != nil {
		t.Error("a remover without projects")
	}
	f := newOnboardFixture(t, false)
	w, err := openProjects(fn(f.env), false, false)
	if err != nil || w == nil {
		t.Fatalf("open: %v", err)
	}
	defer w.Close()
	if projectRemover(fn(f.env), w, nil) == nil {
		t.Error("a writer has no remover")
	}
	ro, err := openProjects(fn(f.env), false, true)
	if err == nil && ro != nil {
		defer ro.Close()
		if projectRemover(fn(f.env), ro, nil) != nil {
			t.Error("a reader has a remover")
		}
	}
}

func TestTheRemovalLinkIsOfferedOnlyWhereItsPostCanWork(t *testing.T) {
	f := newOnboardFixture(t, false)
	w, err := openProjects(fn(f.env), false, false)
	if err != nil || w == nil {
		t.Fatalf("open: %v", err)
	}
	defer w.Close()
	if !removeOnFor(true, w) || removeOnFor(false, w) || removeOnFor(true, nil) {
		t.Error("the writer with a socket, a writer without one, or no wiring")
	}
	ro, err := openProjects(fn(f.env), false, true)
	if err == nil && ro != nil {
		defer ro.Close()
		if removeOnFor(true, ro) {
			t.Error("a reader offers the link")
		}
	}
}
