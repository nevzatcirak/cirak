package workspace

import (
	"strings"
	"testing"
)

// WS-WRITE (task #1858, D119): the template's `rights`, one closed key: "read" (the default) or "work". Anything else is refused; format 1 has no such key.

func rightsFile(extra string) []byte {
	return []byte(`{"formatVersion":2,"templates":{"t":{"version":1,"image":"registry.example/x@sha256:` + strings.Repeat("a", 64) + `","harnesses":["claudecode"],` +
		`"limits":{"cpus":1,"memory_mib":512,"pids":64,"disk_gib":1}` + extra + `}}}`)
}

func TestTheRightsKeyIsClosedAndReadByDefault(t *testing.T) {
	for extra, want := range map[string]string{"": RightsRead, `,"rights":"read"`: RightsRead, `,"rights":"work"`: RightsWork} {
		ts, err := ParseTemplates(rightsFile(extra))
		if err != nil {
			t.Fatalf("%q: %v", extra, err)
		}
		x, _ := ts.Lookup("t")
		if x.EffectiveRights() != want || (want == RightsWork) != x.Writes() {
			t.Errorf("%q: rights %q writes %v, want %q", extra, x.Rights, x.Writes(), want)
		}
	}
	for _, extra := range []string{`,"rights":"write"`, `,"rights":"Work"`, `,"rights":""`, `,"rights":null`, `,"rights":true`, `,"rights":["work"]`, `,"Rights":"work"`,
		`,"rights":"work","rights":"read"`, `,"rights":" work"`, `,"rights":"work "`} {
		if _, err := ParseTemplates(rightsFile(extra)); err == nil {
			t.Errorf("%q was accepted", extra)
		}
	}
	// format 1 does not know the key
	v1 := `{"formatVersion":1,"templates":{"t":{"image":"registry.example/x@sha256:` + strings.Repeat("a", 64) + `","harnesses":["claudecode"],"limits":{"cpus":1,"memory_mib":512,"pids":64,"disk_gib":1},"rights":"work"}}}`
	if _, err := ParseTemplates([]byte(v1)); err == nil {
		t.Error("format 1 accepted rights")
	}
}

// D121 (on #117): a template that may write and run commands never carries the opencode harness, at load; the same template with rights read, or work with claudecode alone, loads.
func TestRightsWorkIsRefusedWithTheOpenCodeHarnessAtLoad(t *testing.T) {
	file := func(harnesses, rights string) []byte {
		return []byte(`{"formatVersion":2,"templates":{"t":{"version":1,"image":"registry.example/x@sha256:` + strings.Repeat("a", 64) + `","harnesses":` + harnesses + `,` +
			`"limits":{"cpus":1,"memory_mib":512,"pids":64,"disk_gib":1}` + rights + `}}}`)
	}
	for _, c := range []struct {
		h, r string
		ok   bool
	}{
		{`["claudecode"]`, `,"rights":"work"`, true},
		{`["opencode"]`, `,"rights":"work"`, false},
		{`["claudecode","opencode"]`, `,"rights":"work"`, false},
		{`["opencode","claudecode"]`, `,"rights":"work"`, false},
		{`["opencode"]`, `,"rights":"read"`, true},
		{`["claudecode","opencode"]`, ``, true},
	} {
		_, err := ParseTemplates(file(c.h, c.r))
		if (err == nil) != c.ok {
			t.Errorf("%s %s: %v", c.h, c.r, err)
		} else if err != nil && !strings.Contains(err.Error(), "D121") {
			t.Errorf("%s %s: the refusal does not name D121: %v", c.h, c.r, err)
		}
	}
}
