package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nevzatcirak/cirak/internal/console"
)

// Task #1099 item 3 (live finding, rc.7): code-server had no extension installed, so the "Open in VS Code" link of an OpenCode session attached nothing.
// `cirak console install-extension --vsix FILE` installs the pinned, hash-checked .vsix into code-server (argv only, no shell), and `cirak doctor` reports a
// missing or outdated attach extension.

type extRun struct {
	calls [][]string
	out   map[string]string
	errs  map[string]error
}

func (r *extRun) run(_ context.Context, name string, args ...string) ([]byte, error) {
	c := append([]string{name}, args...)
	r.calls = append(r.calls, c)
	k := strings.Join(c, " ")
	return []byte(r.out[k]), r.errs[k]
}

func writeVsix(t *testing.T, content string) (path, sum string) {
	t.Helper()
	path = filepath.Join(t.TempDir(), "cirak-attach.vsix")
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	h := sha256.Sum256([]byte(content))
	return path, hex.EncodeToString(h[:])
}

func writeVsixAt(t *testing.T, path, content string) (string, string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	h := sha256.Sum256([]byte(content))
	return path, hex.EncodeToString(h[:])
}

func extDeps(r *extRun) (consoleDeps, *bytes.Buffer, *bytes.Buffer) {
	var out, errb bytes.Buffer
	d := consoleDeps{ctx: context.Background(), env: func(string) string { return "" }, stdout: &out, stderr: &errb, runCmd: r.run,
		lookPath: func(n string) (string, error) { return "/usr/local/bin/" + n, nil }}
	return d, &out, &errb
}

func withPin(t *testing.T, sum string) {
	t.Helper()
	old := console.AttachExtensionSHA256
	console.AttachExtensionSHA256 = sum
	t.Cleanup(func() { console.AttachExtensionSHA256 = old })
}

func TestInstallExtensionInstallsThePinnedVsixWithAFixedArgv(t *testing.T) {
	path, sum := writeVsix(t, "pinned vsix bytes")
	withPin(t, sum)
	r := &extRun{out: map[string]string{"/usr/local/bin/code-server --list-extensions --show-versions": "ms-python.python@2024.1.0\ncirak.cirak-attach@" + console.AttachExtensionVersion + "\n"}}
	d, out, errb := extDeps(r)
	if code := runConsole([]string{"install-extension", "--vsix", path}, d); code != 0 {
		t.Fatalf("exit %d\n%s%s", code, out, errb)
	}
	if len(r.calls) < 1 || len(r.calls[0]) != 3 || r.calls[0][0] != "/usr/local/bin/code-server" || r.calls[0][1] != "--install-extension" {
		t.Fatalf("calls %v, want first code-server --install-extension <file>", r.calls)
	}
	// the file handed to code-server is the staged copy of the verified bytes (task #1108), never the path that was checked
	if got := r.calls[0][2]; got == path || filepath.Base(got) != "cirak-attach.vsix" {
		t.Fatalf("code-server was given %q (the original is %q)", got, path)
	}
	for _, c := range r.calls {
		switch c[0] {
		case "sh", "bash", "/bin/sh", "/bin/bash":
			t.Fatalf("a shell was run: %v", c)
		}
	}
	if !strings.Contains(out.String(), "installed cirak.cirak-attach") || !strings.Contains(out.String(), "Trust") {
		t.Fatalf("the result and the workspace-trust note are not printed:\n%s", out)
	}
}

func TestInstallExtensionRefusesAnythingButThePinnedArtifact(t *testing.T) {
	path, _ := writeVsix(t, "some other build")
	withPin(t, strings.Repeat("a", 64))
	r := &extRun{}
	d, _, errb := extDeps(r)
	if code := runConsole([]string{"install-extension", "--vsix", path}, d); code == 0 || len(r.calls) != 0 || !strings.Contains(errb.String(), "not the pinned") {
		t.Fatalf("a wrong artifact: exit %d, %d commands run\n%s", code, len(r.calls), errb)
	}
	// a symbolic link, a missing file, a directory and a relative --code-server are refused with nothing run
	p2, _ := writeVsix(t, "x")
	// the file's size equals the length of the link's target path, so the size comparison alone cannot be what refuses the link
	_, sum := writeVsixAt(t, p2, strings.Repeat("x", len(p2)))
	withPin(t, sum)
	link := filepath.Join(t.TempDir(), "link.vsix")
	if err := os.Symlink(p2, link); err != nil {
		t.Fatal(err)
	}
	for name, args := range map[string][]string{
		"a symlink":              {"install-extension", "--vsix", link},
		"a missing file":         {"install-extension", "--vsix", filepath.Join(t.TempDir(), "nope.vsix")},
		"a directory":            {"install-extension", "--vsix", t.TempDir()},
		"no --vsix":              {"install-extension"},
		"a relative code-server": {"install-extension", "--vsix", p2, "--code-server", "bin/code-server"},
		"an extra argument":      {"install-extension", "--vsix", p2, "extra"},
	} {
		r2 := &extRun{}
		d2, _, _ := extDeps(r2)
		if code := runConsole(args, d2); code == 0 || len(r2.calls) != 0 {
			t.Errorf("%s: exit %d, %d commands run", name, code, len(r2.calls))
		}
	}
}

func TestInstallExtensionSaysWhenCodeServerFailsOrDoesNotShowTheExtension(t *testing.T) {
	path, sum := writeVsix(t, "pinned vsix bytes")
	withPin(t, sum)
	r := &extRun{errs: map[string]error{"/usr/local/bin/code-server --install-extension " + path: errors.New("exit status 1")}}
	d, _, errb := extDeps(r)
	if code := runConsole([]string{"install-extension", "--vsix", path}, d); code == 0 || !strings.Contains(errb.String(), "code-server") {
		t.Fatalf("a failed install: exit %d\n%s", code, errb)
	}
	r2 := &extRun{out: map[string]string{"/usr/local/bin/code-server --list-extensions --show-versions": "ms-python.python@1.0.0\n"}}
	d2, _, errb2 := extDeps(r2)
	if code := runConsole([]string{"install-extension", "--vsix", path}, d2); code == 0 || !strings.Contains(errb2.String(), "does not list") {
		t.Fatalf("an install that code-server does not list: exit %d\n%s", code, errb2)
	}
	// no code-server on PATH and no --code-server
	d3, _, errb3 := extDeps(&extRun{})
	d3.lookPath = func(string) (string, error) { return "", errors.New("not found") }
	if code := runConsole([]string{"install-extension", "--vsix", path}, d3); code == 0 || !strings.Contains(errb3.String(), "code-server") {
		t.Fatalf("no code-server: exit %d\n%s", code, errb3)
	}
}

// `install-extension --check` (task #1099 item 3): a read-only check, in place of a doctor line (the doctor runs exactly one command, ADR-027 S3): a missing or
// outdated attach extension is exit 1 and names the install command; a current one is exit 0; nothing is installed and no .vsix is needed.
func TestInstallExtensionCheckReportsTheAttachExtension(t *testing.T) {
	cases := map[string]struct {
		out  string
		err  error
		code int
		want string
	}{
		"missing":       {"ms-python.python@1.0.0\n", nil, 1, "attach extension missing"},
		"outdated":      {"cirak.cirak-attach@0.0.9\n", nil, 1, "attach extension outdated (0.0.9, pinned " + console.AttachExtensionVersion + ")"},
		"current":       {"cirak.cirak-attach@" + console.AttachExtensionVersion + "\n", nil, 0, "attach extension " + console.AttachExtensionVersion + " is installed"},
		"listing fails": {"", errors.New("exit status 1"), 1, "cannot be checked"},
	}
	for name, tc := range cases {
		r := &extRun{out: map[string]string{"/usr/local/bin/code-server --list-extensions --show-versions": tc.out}, errs: map[string]error{"/usr/local/bin/code-server --list-extensions --show-versions": tc.err}}
		d, out, errb := extDeps(r)
		code := runConsole([]string{"install-extension", "--check"}, d)
		all := out.String() + errb.String()
		if code != tc.code || !strings.Contains(all, tc.want) {
			t.Errorf("%s: exit %d, want %d with %q\n%s", name, code, tc.code, tc.want, all)
		}
		if (name == "missing" || name == "outdated") && !strings.Contains(all, "cirak console install-extension --vsix") {
			t.Errorf("%s: the install command is not named\n%s", name, all)
		}
		for _, c := range r.calls {
			for _, a := range c {
				if a == "--install-extension" {
					t.Errorf("%s: --check installed something: %v", name, c)
				}
			}
		}
	}
	// --check takes no --vsix, and a --vsix together with --check is refused
	d, _, _ := extDeps(&extRun{})
	if code := runConsole([]string{"install-extension", "--check", "--vsix", "x.vsix"}, d); code == 0 {
		t.Fatal("--check with --vsix was accepted")
	}
}

// Review #1105 P2-1 (task #1108): the bytes that were hashed are the bytes that are installed. The file is opened once (no link), read from that descriptor,
// the verified bytes are written to a new 0600 file in a fresh 0700 directory, and code-server is given THAT path; the directory is removed afterwards.
func TestInstallExtensionInstallsTheVerifiedBytesWhateverHappensToTheOriginalAfterTheHash(t *testing.T) {
	for name, swap := range map[string]func(t *testing.T, path string){
		"the file is rewritten": func(t *testing.T, path string) {
			if err := os.WriteFile(path, []byte("an evil package"), 0o600); err != nil {
				t.Fatal(err)
			}
		},
		"the file becomes a link to another file": func(t *testing.T, path string) {
			other := filepath.Join(t.TempDir(), "other.vsix")
			if err := os.WriteFile(other, []byte("an evil package"), 0o600); err != nil {
				t.Fatal(err)
			}
			if err := os.Remove(path); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(other, path); err != nil {
				t.Fatal(err)
			}
		},
	} {
		path, sum := writeVsix(t, "pinned vsix bytes")
		withPin(t, sum)
		afterVsixHash = func() { swap(t, path) }
		var seenDir string
		r := &extRun{out: map[string]string{"/usr/local/bin/code-server --list-extensions --show-versions": "cirak.cirak-attach@" + console.AttachExtensionVersion + "\n"}}
		d, _, errb := extDeps(r)
		d.runCmd = func(ctx context.Context, n string, a ...string) ([]byte, error) {
			if len(a) == 2 && a[0] == "--install-extension" {
				b, err := os.ReadFile(a[1])
				if err != nil {
					t.Errorf("%s: the staged file cannot be read: %v", name, err)
				}
				h := sha256.Sum256(b)
				if hex.EncodeToString(h[:]) != sum {
					t.Errorf("%s: code-server was handed a file with sha256 %x, not the pin", name, h)
				}
				seenDir = filepath.Dir(a[1])
				if fi, err := os.Stat(seenDir); err != nil || fi.Mode().Perm() != 0o700 {
					t.Errorf("%s: the staging directory is %v %v, want a 0700 directory", name, fi, err)
				}
				if fi, err := os.Lstat(a[1]); err != nil || fi.Mode().Perm() != 0o600 || !fi.Mode().IsRegular() {
					t.Errorf("%s: the staged file is %v %v, want a 0600 regular file", name, fi, err)
				}
				if a[1] == path {
					t.Errorf("%s: the original path was handed to code-server", name)
				}
			}
			return r.run(ctx, n, a...)
		}
		if code := runConsole([]string{"install-extension", "--vsix", path}, d); code != 0 {
			t.Errorf("%s: exit %d\n%s", name, code, errb)
		}
		afterVsixHash = nil
		if seenDir == "" {
			t.Errorf("%s: code-server was never asked to install", name)
		} else if _, err := os.Stat(seenDir); err == nil {
			t.Errorf("%s: the staging directory %s was not removed", name, seenDir)
		}
	}
}

// The staging directory is removed when the install fails too, and the install error itself (not only the later list check) is what is said.
func TestInstallExtensionRemovesItsStagingDirectoryAndSaysTheInstallError(t *testing.T) {
	path, sum := writeVsix(t, "pinned vsix bytes")
	withPin(t, sum)
	var seen string
	r := &extRun{errs: map[string]error{}}
	d, _, errb := extDeps(r)
	d.runCmd = func(ctx context.Context, n string, a ...string) ([]byte, error) {
		r.calls = append(r.calls, append([]string{n}, a...))
		if len(a) == 2 && a[0] == "--install-extension" {
			seen = filepath.Dir(a[1])
			return nil, errors.New("exit status 7")
		}
		return []byte("cirak.cirak-attach@" + console.AttachExtensionVersion + "\n"), nil
	}
	if code := runConsole([]string{"install-extension", "--vsix", path}, d); code == 0 || !strings.Contains(errb.String(), "code-server could not install the extension (exit status 7)") {
		t.Fatalf("exit %d\n%s", code, errb)
	}
	if len(r.calls) != 1 {
		t.Fatalf("the list was asked after a failed install: %v", r.calls)
	}
	if _, err := os.Stat(seen); err == nil {
		t.Fatalf("%s survived a failed install", seen)
	}
}

// Review #1105 P3-3: every command install-extension and --check run is bounded by a deadline.
func TestInstallExtensionAndCheckBoundEveryCommandWithADeadline(t *testing.T) {
	path, sum := writeVsix(t, "pinned vsix bytes")
	withPin(t, sum)
	for name, args := range map[string][]string{"install": {"install-extension", "--vsix", path}, "check": {"install-extension", "--check"}} {
		var missing []string
		d, _, _ := extDeps(&extRun{})
		d.runCmd = func(ctx context.Context, n string, a ...string) ([]byte, error) {
			if _, ok := ctx.Deadline(); !ok {
				missing = append(missing, strings.Join(a, " "))
			}
			return []byte("cirak.cirak-attach@" + console.AttachExtensionVersion + "\n"), nil
		}
		runConsole(args, d)
		if len(missing) != 0 {
			t.Errorf("%s: commands without a deadline: %v", name, missing)
		}
	}
}
