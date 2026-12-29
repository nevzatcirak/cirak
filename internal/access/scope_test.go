package access

import (
	"context"
	"testing"
)

// Own is the strict question: the person is the owner of the record, and nobody else is, the administrator included; "" on the record is the fixed owner; no person owns nothing.
func TestOwnIsTheStrictQuestionAndAPersonOfNoNameOwnsNothing(t *testing.T) {
	for _, c := range []struct {
		person, rec string
		want        bool
	}{{"bob", "bob", true}, {"bob", "carol", false}, {"default", "", true}, {"bob", "", false}, {"", "", false}, {"", "bob", false}, {"default", "bob", false}} {
		if got := Own(c.person, c.rec); got != c.want {
			t.Errorf("Own(%q, %q) = %v", c.person, c.rec, got)
		}
	}
	if p, ok := PersonFrom(WithPerson(context.Background(), "")); ok || p != "" {
		t.Error("an empty person is a person")
	}
}
