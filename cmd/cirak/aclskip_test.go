package main

import (
	"os"
	"runtime"
	"testing"
)

// skipper is the part of testing.TB that aclSkip uses (a recorder stands in for it in its own test).
type skipper interface {
	Helper()
	Skipf(format string, args ...any)
	Fatalf(format string, args ...any)
}

// aclSkip skips a real-access-list test where the file system holds no lists, with the reason. On CI (CI=true) a missing list is a failure instead (#1681 P3-4, #1682 P3-5, task
// #1694): a runner whose temporary file system lost the acl option must not pass these tests silently.
func aclSkip(t skipper, format string, args ...any) {
	t.Helper()
	aclSkipOn(t, runtime.GOOS, format, args...)
}

// aclSkipOn is aclSkip for a named system: off Linux there are no lists to require (docker.OSFS sets none), so the test skips even on CI (#1710 P3-3).
func aclSkipOn(t skipper, goos, format string, args ...any) {
	t.Helper()
	if goos == "linux" && os.Getenv("CI") == "true" {
		t.Fatalf("on CI a real access list is required, not skipped: "+format, args...)
		return
	}
	t.Skipf(format, args...)
}

type skipRecorder struct{ skipped, failed bool }

func (r *skipRecorder) Helper()               {}
func (r *skipRecorder) Skipf(string, ...any)  { r.skipped = true }
func (r *skipRecorder) Fatalf(string, ...any) { r.failed = true }

func TestAMissingAccessListFailsOnCIAndIsSkippedElsewhere(t *testing.T) {
	t.Setenv("CI", "true")
	r := &skipRecorder{}
	aclSkipOn(r, "linux", "no lists")
	if !r.failed || r.skipped {
		t.Errorf("on CI: %+v, want a failure", r)
	}
	t.Setenv("CI", "")
	r = &skipRecorder{}
	aclSkipOn(r, "linux", "no lists")
	if r.failed || !r.skipped {
		t.Errorf("off CI: %+v, want a skip", r)
	}
}

// #1710 P3-3: POSIX access lists are a Linux thing (docker.OSFS sets none elsewhere), so off Linux the real-list tests skip even on CI: a macOS runner is not a broken Linux one.
func TestOffLinuxAMissingAccessListIsSkippedEvenOnCI(t *testing.T) {
	t.Setenv("CI", "true")
	for _, goos := range []string{"darwin", "windows", "freebsd"} {
		r := &skipRecorder{}
		aclSkipOn(r, goos, "no lists")
		if r.failed || !r.skipped {
			t.Errorf("%s on CI: %+v, want a skip", goos, r)
		}
	}
}
