package projects

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// CLONE-KEY (D210): a failed clone says why, in closed words, from a capped stderr that is never kept.

func TestGitStderrIsReadAsAClosedKind(t *testing.T) {
	for want, texts := range map[string][]string{
		GitKindLogin: {"fatal: could not read Username for 'https://github.com': terminal prompts disabled", "remote: Invalid username or password.\nfatal: Authentication failed for 'x'",
			"remote: Bad credentials", "fatal: unable to access 'x': The requested URL returned error: 401"},
		GitKindNotFound: {"remote: Repository not found.\nfatal: repository 'x' not found", "fatal: unable to access 'x': The requested URL returned error: 404", "fatal: unable to access 'x': The requested URL returned error: 403", "remote: Permission to a/b.git denied to c."},
		GitKindNetwork:  {"fatal: unable to access 'x': Could not resolve host: github.com", "fatal: unable to access 'x': Failed to connect to github.com port 443", "fatal: unable to access 'x': Connection timed out", "fatal: unable to access 'x': SSL certificate problem: unable to get local issuer certificate"},
		"":              {"", "fatal: something nobody has seen", "fatal: early EOF", "error: RPC failed; curl 92 HTTP/2 stream 0 was not closed cleanly"},
	} {
		for _, tx := range texts {
			if got := ClassifyGitStderr([]byte(tx)); got != want {
				t.Errorf("%q read as %q, want %q", tx, got, want)
			}
		}
	}
}

func TestTheStderrOfGitIsCappedAndNeverLeavesTheRunner(t *testing.T) {
	canary := "CANARY-TOKEN-ghp_0123456789"
	git := fakeGit(t, "i=0; while [ $i -lt 3000 ]; do echo 'noise noise noise noise noise noise noise noise ' >&2; i=$((i+1)); done\necho \"remote: Repository not found. "+canary+"\" >&2\nexit 128\n")
	res, err := (&ExecRunner{Path: git}).Run(context.Background(), RunSpec{Argv: []string{"git", "clone"}, Env: []string{"PATH=/usr/bin:/bin"}, Dir: t.TempDir()})
	if err != nil || res.ExitCode != 128 || res.Kind != GitKindNotFound {
		t.Fatalf("%+v %v (the last part of a long stderr still decides)", res, err)
	}
	if strings.Contains(strings.Join([]string{res.Kind}, ""), canary) {
		t.Error("stderr text in the result")
	}
	w := &tailWriter{max: 10}
	if n, _ := w.Write([]byte("0123456789abcdef")); n != 16 || string(w.bytes()) != "6789abcdef" {
		t.Errorf("the tail writer keeps %q", w.bytes())
	}
}

func cloneFailure(t *testing.T, helper string, kind string, mid func(dest string)) (*Error, string) {
	t.Helper()
	h := newHarness(t)
	h.cfg.CredentialHelper = helper
	h.run.fn = func(_ context.Context, spec RunSpec) (RunResult, error) {
		if mid != nil {
			mid(destOf(spec))
		}
		return RunResult{ExitCode: 128, Kind: kind}, nil
	}
	_, err := h.onboard("x", "shyntr/x", "key-ck-0001")
	var pe *Error
	_ = errors.As(err, &pe)
	return pe, filepath.Join(h.root, "x")
}

func TestAFailedCloneSaysWhatIsMissingAndWhereItIsSet(t *testing.T) {
	for _, c := range []struct{ helper, kind, reason, words string }{
		{"", GitKindLogin, "no_read_key", "It is private, or the name is wrong; there is no key for reading private projects: add it under Settings, GitHub"},
		{"", GitKindNotFound, "no_read_key", "there is no key for reading private projects"},
		{"/h", GitKindLogin, "key_refused", "did not accept the key"},
		{"/h", GitKindNotFound, "not_found", "the name is wrong, or the key cannot read it"},
		{"", GitKindNetwork, "github_unreachable", "could not be reached"},
		{"/h", GitKindNetwork, "github_unreachable", "could not be reached"},
		{"", "", "clone_failed", "git clone failed"},
		{"/h", "", "clone_failed", "git clone failed"},
	} {
		e, dest := cloneFailure(t, c.helper, c.kind, nil)
		if e == nil || e.Code != "UPSTREAM_FAILURE" || e.Reason != c.reason || !strings.Contains(e.Message, c.words) {
			t.Errorf("helper %q kind %q: %+v", c.helper, c.kind, e)
			continue
		}
		if strings.Contains(e.Message, "partial clone") || strings.Contains(e.Message, dest) {
			t.Errorf("%s: advice about a partial directory, there is none: %q", c.reason, e.Message)
		}
		if e.Retryable != (c.kind == GitKindNetwork) || strings.Contains(e.Message, "github.com") || strings.Contains(e.Message, "https:") {
			t.Errorf("%s: retryable %v, message %q", c.reason, e.Retryable, e.Message)
		}
	}
}

func TestThePartialDirectoryAdviceOnlyWhenThereIsOneAndAnEmptyOneIsRemoved(t *testing.T) {
	// not empty: kept, said
	e, dest := cloneFailure(t, "", GitKindLogin, func(d string) {
		_ = os.MkdirAll(d, 0o755)
		_ = os.WriteFile(filepath.Join(d, "f"), []byte("x"), 0o644)
	})
	if !strings.Contains(e.Message, dest) || !strings.Contains(e.Message, "may hold a partial clone") {
		t.Errorf("not empty: %q", e.Message)
	}
	if _, err := os.Stat(filepath.Join(dest, "f")); err != nil {
		t.Errorf("a partial clone was deleted: %v", err)
	}
	// empty and made by this call: removed, no advice
	e, dest = cloneFailure(t, "", GitKindLogin, func(d string) { _ = os.MkdirAll(d, 0o755) })
	if _, err := os.Lstat(dest); !os.IsNotExist(err) || strings.Contains(e.Message, "partial") {
		t.Errorf("an empty leftover of this call: %v %q", err, e.Message)
	}
	// a directory with only an empty subdirectory is not empty
	_, dest = cloneFailure(t, "", "", func(d string) { _ = os.MkdirAll(filepath.Join(d, "sub"), 0o755) })
	if _, err := os.Stat(filepath.Join(dest, "sub")); err != nil {
		t.Errorf("a tree was removed: %v", err)
	}
	// a link at the destination is never removed
	e, dest = cloneFailure(t, "", "", func(d string) { _ = os.Symlink(t.TempDir(), d) })
	if fi, err := os.Lstat(dest); err != nil || fi.Mode()&os.ModeSymlink == 0 || !strings.Contains(e.Message, "partial clone") {
		t.Errorf("a link at the destination: %v %q", err, e.Message)
	}
}

func TestADirectoryThatWasThereBeforeTheCallIsNeverRemoved(t *testing.T) {
	h := newHarness(t)
	h.run.fn = func(context.Context, RunSpec) (RunResult, error) {
		return RunResult{ExitCode: 128, Kind: GitKindLogin}, nil
	}
	c := NewCloner(h.cfg, h.reg, h.run)
	dest := c.Dest("pre")
	if err := os.Mkdir(dest, 0o755); err != nil { // appears between the preflight and the run
		t.Fatal(err)
	}
	e := c.Run(context.Background(), "pre", Remote{Org: "shyntr", Repo: "pre"})
	if e == nil || e.Reason != "key_refused" || !strings.Contains(e.Message, "partial clone") {
		t.Errorf("%+v", e)
	}
	if _, err := os.Stat(dest); err != nil {
		t.Errorf("a directory this call did not make was removed: %v", err)
	}
}
