package console

import "testing"

// CONSOLE-MACHINES: the gate forwards /machines and /machines/{id} (the page of one machine) and nothing of another shape.
func TestTheGateForwardsTheMachinePagesInTheirClosedShape(t *testing.T) {
	for p, want := range map[string]bool{
		"/machines": true, "/machines/old-laptop": true, "/machines/a": true, "/machines/0abc": true,
		"/machines/": false, "/machines/Old": false, "/machines/-x": false, "/machines/a/b": false, "/machines/a..b": false,
		"/machines/aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa": false, // 33 characters
		"/machines/a%2fb": false, "/machines/old_laptop": false,
	} {
		got := false
		if p == "/machines" {
			got = exactSet[p]
		} else if rest, ok := cutPrefixIn(p, machinesPrefix); ok {
			_, _, _, got = matchMachinePath(rest)
		}
		if got != want {
			t.Errorf("%s: forwarded=%v, want %v", p, got, want)
		}
	}
}

func cutPrefixIn(p, prefix string) (string, bool) {
	if len(p) >= len(prefix) && p[:len(prefix)] == prefix {
		return p[len(prefix):], true
	}
	return "", false
}
