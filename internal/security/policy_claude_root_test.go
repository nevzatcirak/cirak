package security

import (
	"os"
	"path/filepath"
	"testing"
)

// ADR-021 A1 slice S3: Policy.Admits gains a third rule for claudecode: IDs (single-user root admission). Off by default;
// the explicit list still wins and overrides; OpenCode admission is unchanged.

const (
	claudeID1 = "claudecode:11111111-1111-4111-8111-111111111111"
	claudeID2 = "claudecode:22222222-2222-4222-8222-222222222222"
)

func claudeRootPolicy(t *testing.T) (*Policy, string) {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	p, err := NewRootAdmitting([]string{root})
	if err != nil {
		t.Fatal(err)
	}
	return p, root
}

func TestClaudeRootAdmissionIsOffByDefault(t *testing.T) {
	p, _ := claudeRootPolicy(t)
	if p.Admits(claudeID1) || p.Admission(claudeID1) != "" || p.ClaudeRootAdmission() {
		t.Fatal("a claudecode: session was admitted without the single-user root rule")
	}
	if !p.Admits("opencode-style-ignored") && p.Admission("ses_abc") != AdmittedByRoot {
		t.Fatal("OpenCode root admission regressed")
	}
}

func TestClaudeRootAdmissionIsTheThirdRule(t *testing.T) {
	p, _ := claudeRootPolicy(t)
	p.EnableClaudeRootAdmission()
	if !p.ClaudeRootAdmission() || p.Admission(claudeID1) != AdmittedByRoot || !p.Admits(claudeID1) {
		t.Fatalf("claude root rule: %q", p.Admission(claudeID1))
	}
	// only a canonical claudecode:<lower-case uuid> ID
	for _, bad := range []string{"claudecode:", "claudecode:not-a-uuid", "claudecode:11111111-1111-4111-8111-11111111111Z", "claudecode:11111111-1111-4111-8111-111111111111 ",
		"claudecode:11111111-1111-4111-8111-1111111111111", "claudecode:11111111-1111-4111-8111-11111111111", "claudecode:11111111-1111-4111-8111-111111111111\n"} {
		if p.Admits(bad) {
			t.Errorf("a malformed ID was admitted: %q", bad)
		}
	}
	// the OpenCode rule is unchanged
	if p.Admission("ses_abc") != AdmittedByRoot {
		t.Fatalf("OpenCode root admission regressed: %q", p.Admission("ses_abc"))
	}
}

func TestClaudeRootAdmissionKeepsTheExplicitListAsAnOverride(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	p, err := New([]string{root}, []string{"ses_listed", claudeID1})
	if err != nil {
		t.Fatal(err)
	}
	p.EnableClaudeRootAdmission()
	if p.Admission(claudeID1) != AdmittedByACL {
		t.Fatalf("a listed Claude session must be admitted by the list: %q", p.Admission(claudeID1))
	}
	if p.Admission(claudeID2) != AdmittedByRoot {
		t.Fatalf("an unlisted Claude session by root: %q", p.Admission(claudeID2))
	}
	// the explicit list of OpenCode sessions is unchanged: an unlisted OpenCode ID is not admitted by the Claude rule
	if p.Admission("ses_other") != "" || p.Admission("ses_listed") != AdmittedByACL {
		t.Fatalf("OpenCode explicit-list admission changed: %q %q", p.Admission("ses_other"), p.Admission("ses_listed"))
	}
}

func TestClaudeRootAdmissionStillNeedsTheLiveDirectoryUnderTheRoot(t *testing.T) {
	p, root := claudeRootPolicy(t)
	p.EnableClaudeRootAdmission()
	sub := filepath.Join(root, "sub")
	if err := os.Mkdir(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	ok, err := p.AllowsContext(t.Context(), claudeID1, sub)
	if err != nil || !ok {
		t.Fatalf("a directory under the root: %v %v", ok, err)
	}
	outside, _ := filepath.EvalSymlinks(t.TempDir())
	if ok, _ := p.AllowsContext(t.Context(), claudeID1, outside); ok {
		t.Fatal("a directory outside every root was allowed")
	}
	link := filepath.Join(root, "link")
	if err := os.Symlink(outside, link); err != nil {
		t.Fatal(err)
	}
	if ok, _ := p.AllowsContext(t.Context(), claudeID1, link); ok {
		t.Fatal("a symlinked directory was allowed")
	}
	// without the rule the same call is refused before any directory check
	q, _ := claudeRootPolicy(t)
	if ok, _ := q.AllowsContext(t.Context(), claudeID1, sub); ok {
		t.Fatal("the third rule is off by default")
	}
}
