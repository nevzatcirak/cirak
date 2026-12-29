package execution

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
)

// ADR-044 P1: an execution is recorded with its owner. The fixed owner stores nothing (a record of today is as before) and the owner is in no JSON of a tool (the contract is unchanged);
// a person's owner is what OwnerOf answers, an id that is not held answers false, and a person that sets no owner is the fixed owner.
func TestAnExecutionIsRecordedWithItsOwnerAndTheJSONOfATool(t *testing.T) {
	f := &fake{status: "idle"}
	m := setup(t, f)
	fixed, e := m.Send(context.Background(), "ses_test", "test", "key-fixed-0001")
	if e != nil {
		t.Fatal(e)
	}
	if o, ok := m.OwnerOf(fixed.ID); !ok || o != "default" || fixed.OwnerStored() != "" {
		t.Errorf("the fixed owner's execution: owner %q (%v), stored %q", o, ok, fixed.OwnerStored())
	}
	complete(f, fixed.MessageID, "stop", "")
	waitState(t, m, fixed.ID, "completed")
	mine, e := m.Send(WithOwner(context.Background(), "elif"), "ses_test", "again", "key-elif-0001")
	if e != nil {
		t.Fatal(e)
	}
	if o, ok := m.OwnerOf(mine.ID); !ok || o != "elif" || mine.OwnerStored() != "elif" {
		t.Errorf("a person's execution: owner %q (%v), stored %q", o, ok, mine.OwnerStored())
	}
	if _, ok := m.OwnerOf("exec_nowhere"); ok {
		t.Error("an id that is not held has an owner")
	}
	if b, _ := json.Marshal(mine); strings.Contains(string(b), "elif") || strings.Contains(strings.ToLower(string(b)), "owner") {
		t.Errorf("the owner is in the JSON of a tool: %s", b)
	}
}
