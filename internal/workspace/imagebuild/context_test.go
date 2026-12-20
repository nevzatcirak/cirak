package imagebuild

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

// ADR-038 A1 3.2: the build context is a COPY of the repository with no Cirak secret in it. The rules are a denylist of names and an allowlist of what may be copied.

func lim() Limits { return DefaultLimits() }

func copyOf(t *testing.T, src string, protected ...string) (Manifest, string, error) {
	t.Helper()
	dst := filepath.Join(shortDir(t), "ctx")
	m, err := CopyContext(src, dst, protected, lim())
	return m, dst, err
}

func paths(m Manifest) map[string]bool {
	out := map[string]bool{}
	for _, f := range m.Files {
		out[f.Path] = true
	}
	return out
}

func TestCopyContextCopiesTheRepositoryFiles(t *testing.T) {
	src := shortDir(t)
	write(t, src, "Dockerfile", "FROM scratch\n", 0o644)
	write(t, src, "cmd/app/main.go", "package main\n", 0o644)
	write(t, src, "scripts/run.sh", "#!/bin/sh\n", 0o755)
	m, dst, err := copyOf(t, src)
	if err != nil {
		t.Fatal(err)
	}
	got := paths(m)
	for _, want := range []string{"Dockerfile", "cmd/app/main.go", "scripts/run.sh"} {
		if !got[want] {
			t.Errorf("%s was not copied: %v", want, m.Files)
		}
		if b, err := os.ReadFile(filepath.Join(dst, want)); err != nil || len(b) == 0 {
			t.Errorf("%s is not in the copy: %v", want, err)
		}
	}
	for _, f := range m.Files {
		if f.Path == "scripts/run.sh" && !f.Exec {
			t.Error("the executable bit was lost")
		}
		if f.Path == "Dockerfile" && f.Exec {
			t.Error("a plain file became executable")
		}
		if len(f.SHA256) != 64 {
			t.Errorf("%s has no digest", f.Path)
		}
	}
	if fi, err := os.Stat(dst); err != nil || fi.Mode().Perm() != 0o700 {
		t.Errorf("the copy directory is not 0700: %v %v", fi, err)
	}
	if m.Digest == "" || len(m.Digest) != 64 {
		t.Errorf("no context digest: %q", m.Digest)
	}
}

// Hostile names: the denylist is compared after the name is normalised (case, trailing dots and spaces), at any depth.
func TestCopyContextOmitsSecretNamesWhateverTheSpelling(t *testing.T) {
	denied := []string{
		".env", ".ENV", ".Env", ".env.local", ".env.production", "app/.env", "a/b/c/.env", ".env.", ".env ", ".env..", "ENV/.ENV",
		"id_rsa", "ID_RSA", "keys/id_ed25519", "id_ecdsa", "id_dsa", "server.pem", "SERVER.PEM", "tls.key", "TLS.KEY", "bundle.p12", "bundle.pfx", "store.jks", "vault.kdbx",
		".netrc", "_netrc", ".npmrc", ".pypirc", ".git-credentials", ".htpasswd", "credentials", "credentials.json", ".dockercfg",
		".ssh/config", ".ssh/known_hosts", ".aws/credentials", ".gnupg/pubring.kbx", ".docker/config.json", ".kube/config", ".config/gh/hosts.yml", "gh_dir/hosts.yml",
		"worker.password", "api.token", "opencode.password", "token", "secrets.json", "secret.txt",
		".git/config", ".git/HEAD", "sub/.git/config",
	}
	src := shortDir(t)
	write(t, src, "Dockerfile", "FROM scratch\n", 0o644)
	write(t, src, "README.md", "hello\n", 0o644)
	for _, d := range denied {
		write(t, src, d, "harmless text\n", 0o600)
	}
	m, dst, err := copyOf(t, src)
	if err != nil {
		t.Fatal(err)
	}
	got := paths(m)
	if !got["Dockerfile"] || !got["README.md"] {
		t.Fatalf("an innocent file was dropped: %v", m.Files)
	}
	for _, d := range denied {
		if got[d] {
			t.Errorf("%q is in the manifest", d)
		}
		if _, err := os.Lstat(filepath.Join(dst, filepath.FromSlash(d))); err == nil {
			t.Errorf("%q is in the copy", d)
		}
	}
	for _, d := range denied {
		found := false
		for _, o := range m.Omitted {
			found = found || o == d
		}
		if !found {
			t.Errorf("%q is not recorded as omitted: %v", d, m.Omitted)
		}
	}
}

// Names that merely look like a secret name but are ordinary files stay (the denylist is not a substring match).
func TestCopyContextKeepsNamesThatOnlyResemble(t *testing.T) {
	keep := []string{"environment.go", "env.go", "src/env/config.go", "keys.go", "monkey.go", "token_test.go", "docs/tokens.md", "passwords.md", "id_rsa.md", "secretary.txt", "gitconfig.example"}
	src := shortDir(t)
	for _, k := range keep {
		write(t, src, k, "package x\n", 0o644)
	}
	m, _, err := copyOf(t, src)
	if err != nil {
		t.Fatal(err)
	}
	got := paths(m)
	for _, k := range keep {
		if !got[k] {
			t.Errorf("%q was dropped: omitted %v", k, m.Omitted)
		}
	}
}

// The allowlist: only regular files and directories are copied; a link, a pipe, a socket and a device are not.
func TestCopyContextCopiesOnlyRegularFiles(t *testing.T) {
	src := shortDir(t)
	outside := shortDir(t)
	write(t, outside, "host-secret", "SECRET\n", 0o600)
	write(t, src, "Dockerfile", "FROM scratch\n", 0o644)
	write(t, src, "real.txt", "x\n", 0o644)
	if err := os.Symlink(filepath.Join(outside, "host-secret"), filepath.Join(src, "link-out")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("real.txt", filepath.Join(src, "link-in")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(src, "dirlink")); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Mkfifo(filepath.Join(src, "pipe"), 0o644); err != nil {
		t.Fatal(err)
	}
	m, dst, err := copyOf(t, src)
	if err != nil {
		t.Fatal(err)
	}
	got := paths(m)
	for _, n := range []string{"link-out", "link-in", "dirlink", "dirlink/host-secret", "pipe"} {
		if got[n] {
			t.Errorf("%s was copied", n)
		}
		if _, err := os.Lstat(filepath.Join(dst, n)); err == nil {
			t.Errorf("%s exists in the copy", n)
		}
	}
	if !got["Dockerfile"] || !got["real.txt"] {
		t.Errorf("regular files missing: %v", m.Files)
	}
	for _, n := range []string{"link-out", "link-in", "dirlink", "pipe"} {
		found := false
		for _, o := range m.Omitted {
			found = found || o == n
		}
		if !found {
			t.Errorf("%s is not recorded as omitted: %v", n, m.Omitted)
		}
	}
}

// A file whose content is a secret under an ordinary name refuses the whole copy, naming the path and never the content.
func TestCopyContextRefusesSecretContentUnderAnOrdinaryName(t *testing.T) {
	cases := map[string]string{
		"private key":     "x\n-----BEGIN OPENSSH PRIVATE KEY-----\nAAAA\n-----END OPENSSH PRIVATE KEY-----\n",
		"rsa key":         "-----BEGIN RSA PRIVATE KEY-----\n",
		"ec key":          "-----BEGIN EC PRIVATE KEY-----\n",
		"pkcs8 key":       "-----BEGIN PRIVATE KEY-----\n",
		"github token":    "export T=ghp_" + strings.Repeat("a", 36) + "\n",
		"github pat":      "github_pat_" + strings.Repeat("A1", 30) + "\n",
		"github oauth":    "gho_" + strings.Repeat("b", 36),
		"github app":      "ghs_" + strings.Repeat("c", 36),
		"anthropic key":   "key=sk-ant-" + strings.Repeat("x", 40) + "\n",
		"aws key":         "AKIA" + strings.Repeat("A", 16) + "\n",
		"token in a long": strings.Repeat("filler line\n", 5000) + "ghp_" + strings.Repeat("z", 36) + "\n",
	}
	for name, content := range cases {
		src := shortDir(t)
		write(t, src, "Dockerfile", "FROM scratch\n", 0o644)
		write(t, src, "docs/notes.txt", content, 0o644)
		_, dst, err := copyOf(t, src)
		if !errors.Is(err, ErrSecretInContext) {
			t.Errorf("%s: %v", name, err)
			continue
		}
		if !strings.Contains(err.Error(), "docs/notes.txt") {
			t.Errorf("%s: the error does not name the path: %v", name, err)
		}
		for _, leak := range []string{"AAAA", "ghp_", "github_pat_", "sk-ant-", "AKIA", "BEGIN"} {
			if strings.Contains(err.Error(), leak) {
				t.Errorf("%s: the error carries content %q: %v", name, leak, err)
			}
		}
		if _, e := os.Stat(dst); e == nil {
			if es, _ := os.ReadDir(dst); len(es) != 0 {
				t.Errorf("%s: a refused copy left files in %s", name, dst)
			}
		}
	}
	// text that only mentions the words is fine
	src := shortDir(t)
	write(t, src, "docs/ok.md", "A GitHub token starts with ghp_ and a key is BEGIN PRIVATE KEY text.\n", 0o644)
	if _, _, err := copyOf(t, src); err != nil {
		t.Errorf("prose was refused: %v", err)
	}
}

// A path the Bridge protects (a token file, a gh_dir) is never copied: a hard link to it is omitted, and a source that holds it is refused.
func TestCopyContextRefusesProtectedPaths(t *testing.T) {
	prot := shortDir(t)
	write(t, prot, "cirak-token", "TOKEN-VALUE\n", 0o600)
	src := shortDir(t)
	write(t, src, "Dockerfile", "FROM scratch\n", 0o644)
	if err := os.Link(filepath.Join(prot, "cirak-token"), filepath.Join(src, "innocent.txt")); err != nil {
		t.Skipf("hard links are not available here: %v", err)
	}
	m, dst, err := copyOf(t, src, filepath.Join(prot, "cirak-token"))
	if err != nil {
		t.Fatal(err)
	}
	if paths(m)["innocent.txt"] {
		t.Error("a hard link to a protected file was copied")
	}
	if _, err := os.Lstat(filepath.Join(dst, "innocent.txt")); err == nil {
		t.Error("the hard link is in the copy")
	}
	// a source that is, or lies inside, a protected directory
	if _, _, err := copyOf(t, src, src); !errors.Is(err, ErrContext) {
		t.Errorf("a source that is protected: %v", err)
	}
	if _, _, err := copyOf(t, src, filepath.Dir(src)); !errors.Is(err, ErrContext) {
		t.Errorf("a source inside a protected directory: %v", err)
	}
	// a protected path inside the source (the token lives in the repository tree)
	inner := shortDir(t)
	write(t, inner, "Dockerfile", "FROM scratch\n", 0o644)
	write(t, inner, "cfg/tok", "T\n", 0o600)
	m, _, err = copyOf(t, inner, filepath.Join(inner, "cfg", "tok"))
	if err != nil {
		t.Fatal(err)
	}
	if paths(m)["cfg/tok"] {
		t.Error("a protected file inside the source was copied")
	}
}

func TestCopyContextEnforcesItsLimits(t *testing.T) {
	mk := func(files int, size int) string {
		src := shortDir(t)
		for i := 0; i < files; i++ {
			write(t, src, filepath.Join("d", string(rune('a'+i%26)), strings.Repeat("n", i%7+1)+string(rune('a'+i/26))+".txt"), strings.Repeat("x", size), 0o644)
		}
		return src
	}
	l := lim()
	l.MaxFiles = 5
	if _, err := CopyContext(mk(12, 10), filepath.Join(shortDir(t), "c"), nil, l); !errors.Is(err, ErrLimits) {
		t.Errorf("too many files: %v", err)
	}
	l = lim()
	l.MaxFileBytes = 100
	if _, err := CopyContext(mk(2, 101), filepath.Join(shortDir(t), "c"), nil, l); !errors.Is(err, ErrLimits) {
		t.Errorf("a file over its limit: %v", err)
	}
	l = lim()
	l.MaxContextBytes = 250
	if _, err := CopyContext(mk(5, 100), filepath.Join(shortDir(t), "c"), nil, l); !errors.Is(err, ErrLimits) {
		t.Errorf("a context over its limit: %v", err)
	}
	// exactly at the limit is accepted
	l = lim()
	l.MaxFiles, l.MaxFileBytes, l.MaxContextBytes = 3, 100, 300
	if _, err := CopyContext(mk(3, 100), filepath.Join(shortDir(t), "c"), nil, l); err != nil {
		t.Errorf("at the limits: %v", err)
	}
	// a refused copy removes what it wrote
	l = lim()
	l.MaxFiles = 2
	dst := filepath.Join(shortDir(t), "c")
	if _, err := CopyContext(mk(6, 10), dst, nil, l); !errors.Is(err, ErrLimits) {
		t.Fatalf("limit: %v", err)
	}
	if es, _ := os.ReadDir(dst); len(es) != 0 {
		t.Errorf("a refused copy left %d entries", len(es))
	}
}

func TestCopyContextRefusesAnUnsafeDestination(t *testing.T) {
	src := shortDir(t)
	write(t, src, "Dockerfile", "FROM scratch\n", 0o644)
	base := shortDir(t)
	// an existing non-empty directory
	d1 := filepath.Join(base, "full")
	if err := os.Mkdir(d1, 0o700); err != nil {
		t.Fatal(err)
	}
	write(t, d1, "x", "x", 0o600)
	if _, err := CopyContext(src, d1, nil, lim()); !errors.Is(err, ErrContext) {
		t.Errorf("a non-empty destination: %v", err)
	}
	// a destination that is a link
	d2 := filepath.Join(base, "lnk")
	if err := os.Symlink(shortDir(t), d2); err != nil {
		t.Fatal(err)
	}
	if _, err := CopyContext(src, d2, nil, lim()); !errors.Is(err, ErrContext) {
		t.Errorf("a link destination: %v", err)
	}
	// a destination inside the source (the copy would copy itself)
	if _, err := CopyContext(src, filepath.Join(src, "out"), nil, lim()); !errors.Is(err, ErrContext) {
		t.Errorf("a destination inside the source: %v", err)
	}
	// a relative path, a missing source
	if _, err := CopyContext(src, "rel/dst", nil, lim()); !errors.Is(err, ErrContext) {
		t.Errorf("a relative destination: %v", err)
	}
	if _, err := CopyContext(filepath.Join(base, "nope"), filepath.Join(base, "c"), nil, lim()); !errors.Is(err, ErrContext) {
		t.Errorf("a missing source: %v", err)
	}
	if _, err := CopyContext("relsrc", filepath.Join(base, "c2"), nil, lim()); !errors.Is(err, ErrContext) {
		t.Errorf("a relative source: %v", err)
	}
}

func TestContextDigestFollowsContentAndNamesNotTimes(t *testing.T) {
	mk := func(content string) Manifest {
		src := shortDir(t)
		write(t, src, "Dockerfile", "FROM scratch\nCOPY app /app\n", 0o644)
		write(t, src, "app", content, 0o644)
		m, _, err := copyOf(t, src)
		if err != nil {
			t.Fatal(err)
		}
		return m
	}
	a, b := mk("one"), mk("one")
	if a.Digest != b.Digest {
		t.Error("the same tree has two digests")
	}
	if mk("two").Digest == a.Digest {
		t.Error("a changed file keeps the digest (the cache would be stale: the DESIGN-QUESTION of the resolver)")
	}
	// a renamed file
	src := shortDir(t)
	write(t, src, "Dockerfile", "FROM scratch\nCOPY app /app\n", 0o644)
	write(t, src, "app2", "one", 0o644)
	if m, _, _ := copyOf(t, src); m.Digest == a.Digest {
		t.Error("a renamed file keeps the digest")
	}
	// an executable bit
	src = shortDir(t)
	write(t, src, "Dockerfile", "FROM scratch\nCOPY app /app\n", 0o644)
	write(t, src, "app", "one", 0o755)
	if m, _, _ := copyOf(t, src); m.Digest == a.Digest {
		t.Error("a changed mode keeps the digest")
	}
	// a changed modification time does not change it
	src = shortDir(t)
	write(t, src, "Dockerfile", "FROM scratch\nCOPY app /app\n", 0o644)
	write(t, src, "app", "one", 0o644)
	old := filepath.Join(src, "app")
	if err := os.Chtimes(old, fixedTime, fixedTime); err != nil {
		t.Fatal(err)
	}
	if m, _, _ := copyOf(t, src); m.Digest != a.Digest {
		t.Error("a modification time changed the digest")
	}
	// an omitted file does not change it either
	src = shortDir(t)
	write(t, src, "Dockerfile", "FROM scratch\nCOPY app /app\n", 0o644)
	write(t, src, "app", "one", 0o644)
	write(t, src, ".env", "A=1", 0o600)
	if m, _, _ := copyOf(t, src); m.Digest != a.Digest {
		t.Error("an omitted secret changed the digest")
	}
}

func TestWriteTarIsDeterministicAndPlain(t *testing.T) {
	src := shortDir(t)
	write(t, src, "Dockerfile", "FROM scratch\n", 0o644)
	write(t, src, "z/last.txt", "z", 0o644)
	write(t, src, "a/first.sh", "#!/bin/sh", 0o755)
	m, dst, err := copyOf(t, src)
	if err != nil {
		t.Fatal(err)
	}
	var b1, b2 bytes.Buffer
	if err := WriteTar(&b1, dst, m); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(filepath.Join(dst, "Dockerfile"), fixedTime, fixedTime); err != nil {
		t.Fatal(err)
	}
	if err := WriteTar(&b2, dst, m); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(b1.Bytes(), b2.Bytes()) {
		t.Error("the tar depends on file times")
	}
	got := untar(t, b1.Bytes())
	if got["Dockerfile"] != "FROM scratch\n" || got["z/last.txt"] != "z" || got["a/first.sh"] != "#!/bin/sh" || len(got) != 3 {
		t.Errorf("tar entries: %v", got)
	}
	// headers are normalised: uid, gid, names, no owner, zero time
	hs := tarHeaders(t, b1.Bytes())
	for _, h := range hs {
		if h.Uid != 0 || h.Gid != 0 || h.Uname != "" || h.Gname != "" || !h.ModTime.Equal(fixedTime) && !h.ModTime.IsZero() && h.ModTime.Unix() != 0 {
			t.Errorf("header of %s is not normalised: %+v", h.Name, h)
		}
		if h.Typeflag != '0' {
			t.Errorf("%s is not a regular file entry: %c", h.Name, h.Typeflag)
		}
		if h.Name == "a/first.sh" && h.Mode != 0o755 || h.Name == "Dockerfile" && h.Mode != 0o644 {
			t.Errorf("%s mode %o", h.Name, h.Mode)
		}
	}
	// a file added to the directory after the copy is not in the tar (the manifest decides, not the directory)
	write(t, dst, "late.txt", "late", 0o644)
	var b3 bytes.Buffer
	if err := WriteTar(&b3, dst, m); err != nil {
		t.Fatal(err)
	}
	if _, ok := untar(t, b3.Bytes())["late.txt"]; ok {
		t.Error("a file that is not in the manifest was written to the tar")
	}
	// a file changed after the copy is refused (the digest must still match)
	write(t, dst, "z/last.txt", "y", 0o644) // the same length: only the digest can tell
	if err := WriteTar(&bytes.Buffer{}, dst, m); !errors.Is(err, ErrContext) {
		t.Errorf("a changed file: %v", err)
	}
}
