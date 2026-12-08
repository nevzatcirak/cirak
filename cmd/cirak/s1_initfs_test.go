//go:build unix

package main

import (
	"bufio"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// ADR-032 S1: init's target directory check uses the same chain: a group-writable ancestor is named, not only the leaf.
func TestS1InitTargetDirChecksTheChain(t *testing.T) {
	base := privDir(t)
	shared := filepath.Join(base, "shared")
	dir := filepath.Join(shared, "cfg")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	chmodT(t, dir, 0o755)
	chmodT(t, shared, 0o775)
	err := checkTargetDir(dir)
	if err == nil || !strings.Contains(err.Error(), shared+" is group- or other-writable") {
		t.Fatalf("checkTargetDir: %v", err)
	}
	chmodT(t, shared, 0o755)
	if err := checkTargetDir(dir); err != nil {
		t.Fatalf("a clean chain: %v", err)
	}
}

// ADR-032 S1: init offers the same per-component fix at the first private-path failure: y applies go-w to a component the caller
// owns, an empty answer keeps it, --yes applies without a prompt, and the list is printed either way.
func TestS1InitOffersThePerComponentFix(t *testing.T) {
	for _, tc := range []struct {
		name, answers string
		yes           bool
		want          fs.FileMode
		fixed         bool
	}{{"y", "y\n", false, 0o755, true}, {"default no", "\n", false, 0o775, false}, {"--yes", "", true, 0o755, true}} {
		base := privDir(t)
		shared := filepath.Join(base, "shared")
		leaf := filepath.Join(shared, "locks")
		if err := os.MkdirAll(leaf, 0o700); err != nil {
			t.Fatal(err)
		}
		chmodT(t, shared, 0o775)
		_, err := privateDir(leaf, os.Geteuid())
		if err == nil {
			t.Fatalf("%s: no chain error", tc.name)
		}
		var out strings.Builder
		w := &wizard{d: initDeps{uid: os.Geteuid(), stdout: &out, stderr: &out}, o: &initOptions{yes: tc.yes}, in: bufio.NewReader(strings.NewReader(tc.answers))}
		if got := w.offerChainFix(err); got != tc.fixed || permOf(t, shared) != tc.want {
			t.Fatalf("%s: fixed %v mode %o:\n%s", tc.name, got, permOf(t, shared), out.String())
		}
		if !strings.Contains(out.String(), shared+" is group- or other-writable") {
			t.Errorf("%s: the component list is not printed:\n%s", tc.name, out.String())
		}
	}
}

func TestS1InitClaudePrintsTheAcknowledgement(t *testing.T) {
	c := newClaudeIH(t, goodSpec())
	_ = os.MkdirAll(filepath.Join(c.base, "home", ".ssh"), 0o700)
	c.env["CIRAK_DOCTOR_ACKNOWLEDGE"] = "shared_account"
	if code := c.init(c.yesArgs("--claude")...); code != 0 {
		t.Fatalf("exit %d:\n%s", code, c.all())
	}
	if !strings.Contains(c.out.String(), "acknowledged: shared_account (this account holds ~/.ssh") || strings.Contains(c.out.String(), "warning: this account holds") {
		t.Fatalf("init --claude does not print the acknowledgement with what is held:\n%s", c.out.String())
	}
}

// R950-FIX-3 (A #966 finding 1, replacing the #957 N3 clean-form check): an unclean path is refused, so config check and doctor never report on a
// string the start would not open. A clean path is still checked as a chain.
func TestS1PrivateDirRefusesAnUncleanPath(t *testing.T) {
	base := privDir(t)
	shared := filepath.Join(base, "shared")
	leaf := filepath.Join(shared, "locks")
	if err := os.MkdirAll(leaf, 0o700); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{shared + "//locks", shared + "/./locks", leaf + "/", shared + "/x/../locks"} {
		if _, err := privateDir(p, os.Geteuid()); err == nil || !strings.Contains(err.Error(), "absolute, clean path") {
			t.Errorf("privateDir(%q): %v", p, err)
		}
	}
	chmodT(t, shared, 0o775)
	if _, err := privateDir(leaf, os.Geteuid()); err == nil || !strings.Contains(err.Error(), shared+" is group- or other-writable") {
		t.Errorf("a clean path is no longer checked as a chain: %v", err)
	}
}
