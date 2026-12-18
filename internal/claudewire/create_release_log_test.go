package claudewire

import (
	"bytes"
	"errors"
	"log/slog"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/nevzatcirak/cirak/internal/adapters/claudecode/runner"
	"github.com/nevzatcirak/cirak/internal/execution"
)

// Task #1284: the AUDIT-01 line of the automatic release of a create refused at init verification.
func captureLog(t *testing.T) *bytes.Buffer {
	t.Helper()
	var b bytes.Buffer
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&b, nil)))
	t.Cleanup(func() { slog.SetDefault(old) })
	return &b
}

func TestTheCreateReleaseLineNamesOnlyValidatedFacts(t *testing.T) {
	b := captureLog(t)
	now := time.Now()
	logCreateRelease("claudecode:dddddddd-dddd-4ddd-8ddd-dddddddddddd", "0f1e2d3c4b5a69788796a5b4c3d2e1f0",
		runner.ReleaseEvidence{Harness: "claudecode", Row: "0", ExitClass: "exit_0", ChildExited: true, GroupEmpty: true, Rechecked: true, SettleMS: 5000, GuardReleasedAt: &now}, nil)
	out := b.String()
	for _, want := range []string{"event=guard_release", "tool=create", "harness=claudecode", "outcome=released", "accepted=true", "guard_released_by=create_init_refusal",
		"session_id=claudecode:dddddddd-dddd-4ddd-8ddd-dddddddddddd", "execution_id=0f1e2d3c4b5a69788796a5b4c3d2e1f0", "child_exited=true", "group_empty=true", "rechecked=true", "row=0", "settle_ms=5000"} {
		if !strings.Contains(out, want) {
			t.Errorf("the line lacks %q:\n%s", want, out)
		}
	}
}

func TestAFailedCreateReleaseIsAuditedAsRefusedWithoutTheMarker(t *testing.T) {
	b := captureLog(t)
	logCreateRelease("claudecode:dddddddd-dddd-4ddd-8ddd-dddddddddddd", "0f1e2d3c4b5a69788796a5b4c3d2e1f0", runner.ReleaseEvidence{Harness: "claudecode", ChildExited: true}, execution.Fail("SESSION_BUSY", "the child's process group is not empty; guard kept"))
	out := b.String()
	for _, want := range []string{"outcome=refused", "accepted=false", "error_code=SESSION_BUSY"} {
		if !strings.Contains(out, want) {
			t.Errorf("the line lacks %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "guard_released_by") || strings.Contains(out, "outcome=released") || strings.Contains(out, "guard is not empty") {
		t.Errorf("the refused line claims a release or carries free text:\n%s", out)
	}
	b.Reset()
	logCreateRelease("claudecode:dddddddd-dddd-4ddd-8ddd-dddddddddddd", "e", runner.ReleaseEvidence{}, errors.New("boom"))
	if !strings.Contains(b.String(), "error_code=INTERNAL") || strings.Contains(b.String(), "boom") {
		t.Errorf("an untyped error:\n%s", b.String())
	}
}

// both constructors hand the logger to the executor unless the caller set its own hook
func TestTheHarnessConstructorsWireTheCreateReleaseLog(t *testing.T) {
	for _, f := range []string{"harness.go", "singleuser.go"} {
		src := readSrc(t, f)
		if !strings.Contains(src, "rc.OnCreateRelease = logCreateRelease") {
			t.Errorf("%s does not wire logCreateRelease", f)
		}
	}
}

func readSrc(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile(name)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}
