package docker

import (
	"context"
	"testing"

	"github.com/nevzatcirak/cirak/internal/workspace"
)

// ADR-022 A1 WP1 (task #1810): the binding of a workspace to a cloned project is stored with its record and is part of what an idempotent create compares.

func TestTheBindingOfASpecIsStoredAndTheSameSpecIsIdempotent(t *testing.T) {
	r := newRig(t, nil)
	ctx := context.Background()
	b := spec
	b.Binding = workspace.Binding{Project: "proj", Remote: "acme/proj", Dev: 7, Ino: 99}
	first, err := r.p.Create(ctx, b)
	if err != nil {
		t.Fatal(err)
	}
	if first.Binding != b.Binding || r.st.recs[wsA].Binding != b.Binding {
		t.Fatalf("workspace %+v record %+v", first.Binding, r.st.recs[wsA].Binding)
	}
	n := len(r.d.Requests())
	again, err := r.p.Create(ctx, b)
	if err != nil || again != first || len(r.d.Requests()) != n {
		t.Fatalf("a second create: %+v %v", again, err)
	}
}

func TestASpecWithAnotherBindingOrNoneIsASpecConflictAndNothingChanges(t *testing.T) {
	ctx := context.Background()
	b := spec
	b.Binding = workspace.Binding{Project: "proj", Remote: "acme/proj", Dev: 7, Ino: 99}
	for name, mod := range map[string]func(*workspace.Spec){
		"another inode":   func(s *workspace.Spec) { s.Binding.Ino = 100 },
		"another device":  func(s *workspace.Spec) { s.Binding.Dev = 8 },
		"another remote":  func(s *workspace.Spec) { s.Binding.Remote = "acme/other" },
		"another project": func(s *workspace.Spec) { s.Binding.Project = "other" },
		"no binding":      func(s *workspace.Spec) { s.Binding = workspace.Binding{} },
	} {
		r := newRig(t, nil)
		if _, err := r.p.Create(ctx, b); err != nil {
			t.Fatal(err)
		}
		o := b
		mod(&o)
		_, err := r.p.Create(ctx, o)
		if err == nil {
			t.Errorf("%s: accepted", name)
			continue
		}
		wantErr(t, err, workspace.CodeForbidden, workspace.ReasonSpecConflict)
		if r.st.recs[wsA].Binding != b.Binding || r.st.recs[wsA].Template != b.Template {
			t.Errorf("%s: the record changed: %+v", name, r.st.recs[wsA])
		}
	}
}
