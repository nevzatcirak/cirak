package publish

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/nevzatcirak/cirak/internal/workspace"
	"github.com/nevzatcirak/cirak/internal/workspace/docker"
)

// FIX-W25 (D158): the places where the parts did not fit each have their own word, and the sentence says what is true and what to do next.

func TestARunningWorkspaceHasItsOwnWordAndALayoutOneWorkspaceToo(t *testing.T) {
	for _, c := range []struct {
		name string
		set  func(b *fakeBundler)
		want string
		in   []string // what the sentence must say
	}{
		{"a running workspace", func(b *fakeBundler) {
			b.err = &workspace.Error{Code: workspace.CodeForbidden, Reason: workspace.ReasonBusy}
		}, WordWorkspaceRunning, []string{"running", "stop it"}},
		{"a layout 1 workspace", func(b *fakeBundler) {
			b.fn = func(*testing.T, string) (string, docker.BundleOutcome) { return "", docker.BundleLayoutOne }
		}, WordLayoutOld, []string{"layout 1", "new workspace"}},
	} {
		t.Run(strings.ReplaceAll(c.name, " ", "_"), func(t *testing.T) {
			r := newRig(t)
			commit(t, r.agent, "f1.txt", "1\n")
			c.set(r.b)
			_, err := r.pub.Publish(context.Background(), r.req())
			if word(err) != c.want {
				t.Fatalf("answer %q, want %q", word(err), c.want)
			}
			for _, w := range c.in {
				if !strings.Contains(err.Sentence(), w) {
					t.Errorf("the sentence %q lacks %q", err.Sentence(), w)
				}
			}
			if word(err) == WordBusy || word(err) == WordNotFound {
				t.Errorf("the old words are back: %q", word(err))
			}
		})
	}
}

func TestACodeownersFileHasItsOwnSentenceAndWorkflowsKeepTheirs(t *testing.T) {
	for _, c := range []struct{ path, want string }{
		{"CODEOWNERS", WordCodeowners}, {"docs/CODEOWNERS", WordCodeowners}, {".github/CODEOWNERS", WordCodeowners},
		{".github/workflows/ci.yml", WordWorkflowChange}, {".github/dependabot.yml", WordWorkflowChange},
	} {
		r := newRig(t)
		if dir := filepath.Dir(filepath.Join(r.agent, c.path)); dir != r.agent {
			_ = os.MkdirAll(dir, 0o755)
		}
		commit(t, r.agent, c.path, "x\n")
		_, err := r.pub.Publish(context.Background(), r.req())
		if word(err) != c.want {
			t.Errorf("%s: %q, want %q", c.path, word(err), c.want)
		}
	}
	if s := (&Error{Word: WordCodeowners}).Sentence(); !strings.Contains(s, "CODEOWNERS") || strings.Contains(s, "workflow") {
		t.Errorf("the sentence: %q", s)
	}
}

// A git call to GitHub that fails says nothing of why; one call with the token does: a token GitHub does not accept, or cannot see this repository with, is told as that, never as "could not be reached".
func TestAFailedGitCallIsToldAsTheTokenWhenTheTokenIsTheCause(t *testing.T) {
	for _, c := range []struct{ vis, want string }{
		{"401", WordCredentialRefused}, {"404", WordTokenScope}, {"403", WordTokenScope},
		{"ratelimit", WordUnreachable}, {"500", WordUnreachable}, {"private", WordUnreachable}, {"badjson", WordUnreachable},
	} {
		t.Run("vis_"+c.vis, func(t *testing.T) {
			r, f := prRig(t)
			commit(t, r.agent, "f1.txt", "1\n")
			f.vis = c.vis
			if err := os.RemoveAll(r.remote); err != nil { // GitHub does not answer the git call
				t.Fatal(err)
			}
			_, err := r.pub.Publish(context.Background(), r.req())
			if word(err) != c.want {
				t.Errorf("answer %q, want %q", word(err), c.want)
			}
			f.only(t)
		})
	}
	for _, w := range []string{WordCredentialRefused, WordTokenScope} {
		if s := (&Error{Word: w}).Sentence(); !strings.Contains(s, "Publishing card") {
			t.Errorf("%s: the sentence does not say where to enter a new token: %q", w, s)
		}
	}
}

func TestWithNoTokenAFailedGitCallKeepsItsWordAndAsksGitHubNothing(t *testing.T) {
	r, f := prRig(t)
	commit(t, r.agent, "f1.txt", "1\n")
	if err := os.RemoveAll(r.remote); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(r.cfg.CredentialFile); err != nil {
		t.Fatal(err)
	}
	_, err := r.pub.Publish(context.Background(), r.req())
	if word(err) != WordNoCredential {
		t.Errorf("answer %q", word(err))
	}
	if n := f.count("GET /repos/org/repo?"); n != 0 {
		t.Errorf("GitHub was asked %d times with no token", n)
	}
}

// an empty token file (the operator's placeholder) is "not set up yet" for a publication and for readiness, not a token that GitHub then refuses
func TestAnEmptyTokenFileIsNotSetUpForAPublicationAndForReadiness(t *testing.T) {
	r := newRig(t)
	commit(t, r.agent, "f1.txt", "1\n")
	if err := os.WriteFile(r.cfg.CredentialFile, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := r.pub.Publish(context.Background(), r.req()); word(err) != WordNoCredential {
		t.Errorf("Publish: %q", word(err))
	}
	if e := r.pub.Ready(context.Background(), r.req()); e == nil || e.Word != WordNoCredential {
		t.Errorf("Ready: %v", e)
	}
	if s := (&Error{Word: WordNoCredential}).Sentence(); !strings.Contains(s, "not set up yet") || !strings.Contains(s, "Publishing card") {
		t.Errorf("the sentence: %q", s)
	}
}

// FIX-2203 (P2-1 of #2204): every state of a file that is there but unsafe is "not usable" for a publication and for readiness, never a token read through a link or a file others can read.
func TestAPresentButUnsafeTokenFileIsNotUsable(t *testing.T) {
	for name, make := range map[string]func(p string) error{
		"empty 0644":   func(p string) error { return os.WriteFile(p, nil, 0o644) },
		"a token 0666": func(p string) error { _ = os.WriteFile(p, []byte("x\n"), 0o600); return os.Chmod(p, 0o666) },
		"a symlink":    func(p string) error { return os.Symlink(os.Args[0], p) },
		"dangling":     func(p string) error { return os.Symlink(p+".nowhere", p) },
		"a directory":  func(p string) error { return os.Mkdir(p, 0o700) },
		"a FIFO":       func(p string) error { return syscall.Mkfifo(p, 0o600) },
		"two links":    func(p string) error { _ = os.WriteFile(p, []byte("x\n"), 0o600); return os.Link(p, p+".2") },
	} {
		t.Run(strings.ReplaceAll(name, " ", "_"), func(t *testing.T) {
			r := newRig(t)
			commit(t, r.agent, "f1.txt", "1\n")
			_ = os.Remove(r.cfg.CredentialFile)
			if err := make(r.cfg.CredentialFile); err != nil {
				t.Fatal(err)
			}
			if _, err := r.pub.Publish(context.Background(), r.req()); word(err) != WordNoCredential {
				t.Errorf("Publish: %q", word(err))
			}
			if e := r.pub.Ready(context.Background(), r.req()); e == nil || e.Word != WordNoCredential {
				t.Errorf("Ready: %v", e)
			}
		})
	}
}
