package main

import (
	"strings"
	"testing"

	"github.com/nevzatcirak/cirak/internal/adapters/claudecode"
)

// #818 P3-4: faultText never prints a copy-paste "chmod" for a path a shell would read as syntax, and never lets a control byte
// reach the terminal.
func TestFaultTextQuotesAnUnusualPathAndPrintsNoFixForIt(t *testing.T) {
	plain := &claudecode.PathFault{Path: "/opt/claude/bin", Reason: "group-writable", Mode: "go-w"}
	if got := faultText(plain); !strings.Contains(got, "fix: chmod go-w /opt/claude/bin") {
		t.Fatalf("the plain path lost its fix: %q", got)
	}
	for _, p := range []string{"/opt/my dir/bin", "/opt/a;rm -rf x/bin", "/opt/esc\x1b[31m/bin", "/opt/$(id)/bin", "/opt/new\nline"} {
		got := faultText(&claudecode.PathFault{Path: p, Reason: "group-writable", Mode: "go-w"})
		if strings.Contains(got, "fix: chmod") {
			t.Errorf("a fix command was printed for %q: %q", p, got)
		}
		for _, c := range got {
			if c < 0x20 || c == 0x7f {
				t.Errorf("a control character reached the text for %q: %q", p, got)
				break
			}
		}
		if !strings.Contains(got, "by hand") {
			t.Errorf("no by-hand instruction for %q: %q", p, got)
		}
	}
}
