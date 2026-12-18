package dashboard

import "testing"

// Task #1237: `active` is a session state the console shows (a terminal-run Claude session that is working), filters by and labels, with a tone that is not the one
// reserved for states that await a human.

func TestActiveIsASessionStateWithItsOwnChip(t *testing.T) {
	if !sessionStates["active"] {
		t.Fatal("active is not a known session state")
	}
	c := stateChip("active")
	if c.Label != "Active" || c.Tone == "secondary" || c.Tone == "" {
		t.Fatalf("chip %+v", c)
	}
}

func TestActiveIsAStateFilterWord(t *testing.T) {
	if w, ok := CanonicalStateFilter("active"); !ok || w != "active" {
		t.Fatalf("filter word: %q %v", w, ok)
	}
	for _, bad := range []string{"Active", "activ", "active "} {
		if _, ok := CanonicalStateFilter(bad); ok {
			t.Errorf("%q was accepted", bad)
		}
	}
}
