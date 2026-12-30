package docker

import (
	"context"
	"testing"

	"github.com/nevzatcirak/cirak/internal/workspace"
)

// ADR-044 P2: a workspace is made with its owner. The record carries the person of the spec, a create for the same workspace by another person is a conflict (it is not theirs), and the
// fixed owner's record names nobody (so its file is the one of before).
func TestAWorkspaceIsMadeWithItsOwnerAndAnotherPersonCannotMakeItAgain(t *testing.T) {
	ctx := context.Background()
	r := newRig(t, nil)
	mine := spec
	mine.Owner = "alice"
	if _, err := r.p.Create(ctx, mine); err != nil {
		t.Fatal(err)
	}
	if got := r.st.recs[spec.ID].Owner; got != "alice" {
		t.Errorf("the record's owner = %q", got)
	}
	if _, err := r.p.Create(ctx, mine); err != nil {
		t.Errorf("the same person makes it again: %v", err)
	}
	theirs := spec
	theirs.Owner = "bob"
	_, err := r.p.Create(ctx, theirs)
	wantErr(t, err, workspace.CodeForbidden, workspace.ReasonSpecConflict)
	_, err = r.p.Create(ctx, spec) // the fixed owner is another person than alice
	wantErr(t, err, workspace.CodeForbidden, workspace.ReasonSpecConflict)

	f := newRig(t, nil)
	if _, err := f.p.Create(ctx, spec); err != nil {
		t.Fatal(err)
	}
	if got := f.st.recs[spec.ID].Owner; got != "" {
		t.Errorf("the fixed owner's record names %q", got)
	}
}
