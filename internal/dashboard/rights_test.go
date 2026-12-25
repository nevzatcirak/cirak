package dashboard

import "testing"

// WS-WRITE (task #1858, D119): the detail page says the rights of a workspace session; any other word says nothing.
func TestTheRightsLabelSaysWorkAndReadAndNothingElse(t *testing.T) {
	if got := rightsLabel("work"); got == "" || !contains(got, "write files and run commands") || !contains(got, "only boundary") {
		t.Errorf("work: %q", got)
	}
	if got := rightsLabel("read"); got == "" || !contains(got, "cannot run commands") {
		t.Errorf("read: %q", got)
	}
	for _, w := range []string{"", "WORK", "write", " work", "work\n"} {
		if got := rightsLabel(w); got != "" {
			t.Errorf("%q: %q", w, got)
		}
	}
	row := toRow(Session{Harness: "claudecode", ID: "claudecode:x", Root: "/r", Rights: "work"})
	if row.RightsLabel == "" {
		t.Error("the row of a work session has no label")
	}
}

func contains(s, sub string) bool {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return true
		}
	}
	return false
}
