package claudewire

import (
	"reflect"
	"strings"
	"testing"
)

// D93 (task #1497): the worker holder scan takes HolderFamilies, and CommandDirs (a superset) only when they are unset; both constructors wire
// the concurrent_writer log line unless the caller set its own hook.
func TestTheWorkerHolderScanTakesTheNarrowedFamilies(t *testing.T) {
	wc := &WorkerConfig{CommandDirs: []string{"/h/.local/bin", "/h/.local/share/claude/versions"}, HolderFamilies: []string{"/h/.local/share/claude/versions", "/h/.local/bin/claude"}}
	if got := holderFamilies(wc); !reflect.DeepEqual(got, wc.HolderFamilies) {
		t.Errorf("%v", got)
	}
	wc.HolderFamilies = nil
	if got := holderFamilies(wc); !reflect.DeepEqual(got, wc.CommandDirs) {
		t.Errorf("unset: %v", got)
	}
	if src := readSrc(t, "singleuser.go"); !strings.Contains(src, "Families: holderFamilies(wc)") {
		t.Error("singleuser.go does not build the worker scan from holderFamilies")
	}
	for _, f := range []string{"harness.go", "singleuser.go"} {
		if !strings.Contains(readSrc(t, f), "rc.OnConcurrentWriter = logConcurrentWriter") {
			t.Errorf("%s does not wire logConcurrentWriter", f)
		}
	}
}
