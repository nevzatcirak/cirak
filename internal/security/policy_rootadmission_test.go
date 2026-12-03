package security

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

// ADR-029 A1 (D39), slice S1: with no explicit session list a session is admitted by its LIVE directory alone,
// decided per call. These are the negative tests of the security-critical slice: every row that must stay refused
// is asserted next to the one that is admitted.

func rootPolicy(t *testing.T) (*Policy, string, string) {
	t.Helper()
	root, outside := t.TempDir(), t.TempDir()
	p, err := NewRootAdmitting([]string{root})
	if err != nil {
		t.Fatal(err)
	}
	return p, root, outside
}

func TestRootAdmissionAdmitsOnlyADirectoryUnderTheRoot(t *testing.T) {
	p, root, outside := rootPolicy(t)
	sub := filepath.Join(root, "project")
	if err := os.Mkdir(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		name, id, dir string
		want          bool
	}{
		{"the root itself", "ses_a", root, true},
		{"a subdirectory", "ses_b", sub, true},
		{"outside the root", "ses_c", outside, false},
		{"a relative path", "ses_d", "project", false},
		{"a traversal that lands inside", "ses_e", root + "/project/../project", false},
		{"a traversal that lands outside", "ses_f", root + "/../" + filepath.Base(outside), false},
		{"an empty session id", "", root, false},
		{"a Claude Code id is never root-admitted", "claudecode:00000000-0000-4000-8000-000000000000", root, false},
	} {
		if got := p.Allows(c.id, c.dir); got != c.want {
			t.Errorf("%s: Allows = %v, want %v", c.name, got, c.want)
		}
		ok, err := p.AllowsContext(context.Background(), c.id, c.dir)
		if err != nil || ok != c.want {
			t.Errorf("%s: AllowsContext = %v, %v, want %v", c.name, ok, err, c.want)
		}
	}
}

func TestRootAdmissionRefusesASymlinkedAndAMovedDirectory(t *testing.T) {
	p, root, outside := rootPolicy(t)
	link := filepath.Join(root, "escape")
	if err := os.Symlink(outside, link); err != nil {
		t.Fatal(err)
	}
	if p.Allows("ses_a", link) {
		t.Fatal("a symlink to a directory outside the root was admitted")
	}
	// the live directory moves: admitted while it is a real directory, refused once it is a symlink out
	dir := filepath.Join(root, "moves")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if !p.Allows("ses_a", dir) {
		t.Fatal("a real directory under the root must be admitted")
	}
	if err := os.Remove(dir); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, dir); err != nil {
		t.Fatal(err)
	}
	if p.Allows("ses_a", dir) {
		t.Fatal("an admission was cached across calls: the directory became a symlink out and was still admitted")
	}
	if ok, err := p.AllowsContext(context.Background(), "ses_a", dir); err != nil || ok {
		t.Fatalf("AllowsContext: the moved directory was still admitted (%v, %v)", ok, err)
	}
}

// The request path (AllowsContext) must re-decide on every call: admitted, then moved out, then back.
func TestAllowsContextDecidesAgainOnEveryCall(t *testing.T) {
	p, root, outside := rootPolicy(t)
	dir := filepath.Join(root, "moves")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if ok, err := p.AllowsContext(ctx, "ses_a", dir); err != nil || !ok {
		t.Fatalf("first call: %v %v", ok, err)
	}
	if err := os.Remove(dir); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, dir); err != nil {
		t.Fatal(err)
	}
	if ok, err := p.AllowsContext(ctx, "ses_a", dir); err != nil || ok {
		t.Fatalf("the directory became a symlink out and the admission was remembered: %v %v", ok, err)
	}
}

func TestRootAdmissionRefusesAReplacedRoot(t *testing.T) {
	parent := t.TempDir()
	root := filepath.Join(parent, "ws")
	if err := os.Mkdir(root, 0o755); err != nil {
		t.Fatal(err)
	}
	p, err := NewRootAdmitting([]string{root})
	if err != nil {
		t.Fatal(err)
	}
	inner := filepath.Join(root, "p")
	if err := os.Mkdir(inner, 0o755); err != nil {
		t.Fatal(err)
	}
	if !p.Allows("ses_a", inner) {
		t.Fatal("not admitted before the replacement")
	}
	// the old directory is kept (renamed), so the new one at the same path cannot reuse its inode
	if err := os.Rename(root, root+"-old"); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(inner, 0o755); err != nil {
		t.Fatal(err)
	}
	if p.Allows("ses_a", inner) {
		t.Fatal("a replaced root (same path, another directory) was admitted: the root identity is checked per call")
	}
	if _, _, err := p.OpenStorage("ses_a", inner); err == nil {
		t.Fatal("OpenStorage opened storage below a replaced root")
	}
}

func TestRootAdmissionOpensStorageOnlyBelowTheRoot(t *testing.T) {
	p, root, outside := rootPolicy(t)
	h, rel, err := p.OpenStorage("ses_a", root)
	if err != nil || rel != "." {
		t.Fatalf("storage below the root: %v, %q", err, rel)
	}
	h.Close()
	if _, _, err := p.OpenStorage("ses_a", outside); err == nil {
		t.Fatal("storage outside the root was opened")
	}
	if _, _, err := p.OpenStorage("claudecode:00000000-0000-4000-8000-000000000000", root); err == nil {
		t.Fatal("a Claude Code id opened OpenCode storage by root admission")
	}
	if _, _, err := p.OpenStorage("", root); err == nil {
		t.Fatal("an empty session id opened storage")
	}
}

func TestAdmissionNamesTheRuleThatAdmitted(t *testing.T) {
	root := t.TempDir()
	rp, err := NewRootAdmitting([]string{root})
	if err != nil {
		t.Fatal(err)
	}
	if !rp.RootAdmission() || rp.Admission("ses_a") != "root" || rp.Admission("") != "" || rp.Admission("claudecode:00000000-0000-4000-8000-000000000000") != "" {
		t.Errorf("root mode: %v %q %q", rp.RootAdmission(), rp.Admission("ses_a"), rp.Admission(""))
	}
	ep, err := New([]string{root}, []string{"ses_listed"})
	if err != nil {
		t.Fatal(err)
	}
	if ep.RootAdmission() || ep.Admission("ses_listed") != "acl" || ep.Admission("ses_other") != "" {
		t.Errorf("explicit mode: %v %q %q", ep.RootAdmission(), ep.Admission("ses_listed"), ep.Admission("ses_other"))
	}
	var nilPolicy *Policy
	if nilPolicy.RootAdmission() || nilPolicy.Admission("ses_a") != "" {
		t.Error("a nil policy admits nothing")
	}
}

// With a list the rule is exactly today's conjunction: the H6 host keeps behaving as before.
func TestExplicitListStaysTheConjunction(t *testing.T) {
	root, outside := t.TempDir(), t.TempDir()
	p, err := New([]string{root}, []string{"ses_listed", "ses_outside"})
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		name, id, dir string
		want          bool
	}{
		{"listed and under the root", "ses_listed", root, true},
		{"unlisted but under the root", "ses_unlisted", root, false},
		{"listed but outside the root", "ses_outside", outside, false},
	} {
		if got := p.Allows(c.id, c.dir); got != c.want {
			t.Errorf("%s: %v, want %v", c.name, got, c.want)
		}
	}
	if _, _, err := p.OpenStorage("ses_unlisted", root); err == nil {
		t.Error("an unlisted session opened storage in explicit mode")
	}
}

func TestPolicyConstructorsRefuseWhatMustNeverWiden(t *testing.T) {
	root := t.TempDir()
	if _, err := New([]string{root}, nil); err == nil {
		t.Error("New with no sessions must still refuse: root admission is a different constructor, never a fall-through")
	}
	if _, err := New([]string{root}, []string{""}); err == nil {
		t.Error("an empty id list must not widen into root admission")
	}
	if _, err := NewRootAdmitting(nil); err == nil {
		t.Error("root admission needs at least one root")
	}
	if _, err := NewRootAdmitting([]string{"relative"}); err == nil {
		t.Error("a relative root was accepted")
	}
	if _, err := NewRootAdmitting([]string{filepath.Join(root, "missing")}); err == nil {
		t.Error("a missing root was accepted")
	}
}

// The dashboard source copies the policy and replaces its session set; the copy must stay in the same mode.
func TestACopiedPolicyKeepsItsAdmissionMode(t *testing.T) {
	p, root, outside := rootPolicy(t)
	cp := *p
	cp.Sessions = map[string]bool{}
	if !cp.RootAdmission() || !cp.Allows("ses_a", root) || cp.Allows("ses_a", outside) {
		t.Error("a copied root-admission policy changed mode")
	}
}

// R4-DISC review #866 P3-2/#867 P3-1: the directory-only check used before a discovery bootstrap refuses a path
// whose real path is outside the roots (and a symlink that resolves elsewhere).
func TestDirectoryAllowedChecksTheRealPathUnderARoot(t *testing.T) {
	base := t.TempDir()
	root := filepath.Join(base, "root")
	sub := filepath.Join(root, "sub")
	outside := filepath.Join(base, "outside")
	for _, d := range []string{sub, outside} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	p, err := NewRootAdmitting([]string{root})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if ok, err := p.DirectoryAllowed(ctx, sub); err != nil || !ok {
		t.Fatalf("a directory under the root: ok=%v err=%v", ok, err)
	}
	if ok, err := p.DirectoryAllowed(ctx, outside); err != nil || ok {
		t.Fatalf("a directory outside the root: ok=%v err=%v", ok, err)
	}
	link := filepath.Join(root, "link")
	if err := os.Symlink(outside, link); err != nil {
		t.Fatal(err)
	}
	if ok, err := p.DirectoryAllowed(ctx, link); err != nil || ok {
		t.Fatalf("a symlink resolving outside the root: ok=%v err=%v", ok, err)
	}
}
