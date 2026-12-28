package loginstate

import "testing"

// FIX-2280: the epoch of a turn-on is 32 hex characters or nothing; a state file with another shape is not read as a state.
func TestAnEpochOfAnotherShapeMakesTheRecordInvalid(t *testing.T) {
	ok := Record{Version: 1, State: Draft, Epoch: "0123456789abcdef0123456789abcdef"}
	if !ok.Valid() {
		t.Fatal("a good epoch was refused")
	}
	for _, e := range []string{"short", "0123456789ABCDEF0123456789ABCDEF", "0123456789abcdef0123456789abcdeg", "0123456789abcdef0123456789abcdef0"} {
		r := ok
		r.Epoch = e
		if r.Valid() {
			t.Errorf("epoch %q was taken", e)
		}
	}
	if (Record{Version: 1, State: Draft}).Valid() == false {
		t.Fatal("a record with no epoch is refused (a file from before this change)")
	}
}
