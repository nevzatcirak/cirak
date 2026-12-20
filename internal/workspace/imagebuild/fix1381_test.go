package imagebuild

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// F1381-FIX-D (review #1388): a hard link to a file INSIDE a protected directory, the denylist at any depth and its missing names, and the directory walk that does not
// follow a link swapped in after the listing.

// P2-1: the probe of review #1388: ghdir/hosts.yml hard-linked as repo/notes.txt.
func TestCopyContextOmitsAHardLinkToAFileInsideAProtectedDirectory(t *testing.T) {
	ghdir := shortDir(t)
	write(t, ghdir, "hosts.yml", "hunter2\n", 0o600)
	write(t, ghdir, "deep/er/more.yml", "also-private\n", 0o600)
	src := shortDir(t)
	write(t, src, "Dockerfile", "FROM scratch\n", 0o644)
	write(t, src, "keep.txt", "fine\n", 0o644)
	if err := os.Link(filepath.Join(ghdir, "hosts.yml"), filepath.Join(src, "notes.txt")); err != nil {
		t.Skipf("hard links are not available here: %v", err)
	}
	if err := os.Link(filepath.Join(ghdir, "deep", "er", "more.yml"), filepath.Join(src, "sub-other.txt")); err != nil {
		t.Fatal(err)
	}
	m, dst, err := copyOf(t, src, ghdir)
	if err != nil {
		t.Fatal(err)
	}
	p := paths(m)
	if p["notes.txt"] || p["sub-other.txt"] {
		t.Errorf("a hard link to a file inside a protected directory was copied: %v", p)
	}
	for _, n := range []string{"notes.txt", "sub-other.txt"} {
		if _, err := os.Lstat(filepath.Join(dst, n)); err == nil {
			t.Errorf("%s is in the copy", n)
		}
	}
	if !p["keep.txt"] || !p["Dockerfile"] {
		t.Errorf("an ordinary file was left out: %v", p)
	}
	om := strings.Join(m.Omitted, ",")
	if !strings.Contains(om, "notes.txt") || !strings.Contains(om, "sub-other.txt") {
		t.Errorf("the omitted list does not name them: %v", m.Omitted)
	}
}

// The walk of a protected directory is bounded: past the bound the copy is refused, never silently incomplete.
func TestCopyContextRefusesAProtectedDirectoryTooLargeToWalk(t *testing.T) {
	old := maxProtectedWalk
	maxProtectedWalk = 3
	defer func() { maxProtectedWalk = old }()
	ghdir := shortDir(t)
	for _, n := range []string{"a", "b", "c", "d", "e"} {
		write(t, ghdir, n, "x\n", 0o600)
	}
	src := shortDir(t)
	write(t, src, "Dockerfile", "FROM scratch\n", 0o644)
	if _, _, err := copyOf(t, src, ghdir); err == nil || !strings.Contains(err.Error(), "protected directory") {
		t.Errorf("an oversized protected directory was not refused: %v", err)
	}
}

// P3-2: the secret directories at any depth, and the names the review listed.
func TestCopyContextDenylistCoversTheReviewedNamesAndDepths(t *testing.T) {
	src := shortDir(t)
	write(t, src, "Dockerfile", "FROM scratch\n", 0o644)
	secret := []string{
		"sub/.config/gh/hosts.yml", "a/b/.config/gh/x", ".config/cirak/c.json", "x/.config/opencode/o.json", ".local/share/opencode/auth.json", "n/.local/share/opencode/auth.json",
		".envrc", "sub/.envrc", ".vault-token", "kubeconfig", "sub/KubeConfig", ".terraformrc", ".s3cfg", ".boto", ".claude/settings.json", "p/.claude/x", ".claude.json",
	}
	for _, s := range secret {
		write(t, src, s, "private\n", 0o644)
	}
	write(t, src, "sub/.config/other/ok.txt", "fine\n", 0o644)
	write(t, src, "docs/envrc.md", "fine\n", 0o644)
	m, _, err := copyOf(t, src)
	if err != nil {
		t.Fatal(err)
	}
	p := paths(m)
	for _, s := range secret {
		if p[s] {
			t.Errorf("%s was copied", s)
		}
	}
	for _, ok := range []string{"sub/.config/other/ok.txt", "docs/envrc.md", "Dockerfile"} {
		if !p[ok] {
			t.Errorf("%s was left out", ok)
		}
	}
}

// P3-1: a directory the walk lists is opened again by name; if a link was swapped in between, the walk refuses instead of following it.
func TestWalkRefusesADirectorySwappedForALinkAfterItWasListed(t *testing.T) {
	src := shortDir(t)
	write(t, src, "Dockerfile", "FROM scratch\n", 0o644)
	write(t, src, "d/inner.txt", "inner\n", 0o644)
	outside := shortDir(t)
	write(t, outside, "stolen.txt", "outside the tree\n", 0o644)
	fi, err := os.Lstat(filepath.Join(src, "d"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(filepath.Join(src, "d")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(src, "d")); err != nil {
		t.Skipf("symlinks are not available here: %v", err)
	}
	root, err := os.OpenRoot(src)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	c := &copier{src: src, dst: shortDir(t), protIDs: map[fileID]bool{}, root: root}
	if _, err := c.readDir("d", fi); err == nil {
		t.Error("a directory swapped for a link was read")
	}
	// an unchanged directory is read
	write(t, src, "e/ok.txt", "ok\n", 0o644)
	fe, _ := os.Lstat(filepath.Join(src, "e"))
	if es, err := c.readDir("e", fe); err != nil || len(es) != 1 {
		t.Errorf("an unchanged directory: %v %v", es, err)
	}
}

// P2-1 and P2-2 of review #1388: the ADR says what the code does and does not enforce.
func TestADR038A1TellsTheTruthAboutHardLinksAndTheRunNetwork(t *testing.T) {
	b, err := os.ReadFile("../../../docs/adr/ADR-038-A1-deployment-and-toolchain.md")
	if err != nil {
		t.Fatal(err)
	}
	s := string(b)
	i := strings.Index(s, "## As built: T2, the build step against the fake daemon (task #1376")
	if i < 0 {
		t.Fatal("no T2 block")
	}
	blk := s[i:]
	for _, want := range []string{
		"**a hard link to a file inside a protected directory**", "walked, bounded", "`.config/gh`, `.config/cirak`, `.config/opencode` and `.local/share/opencode` at any depth", "`.envrc`", "`.vault-token`", "`os.OpenRoot`",
		"This slice does not enforce a `RUN` step's network.", "the proxy variables are advisory", "network isolation of 7.4 (UNVERIFIED)", "**proxy mode is UNVERIFIED and not for production**",
	} {
		if !strings.Contains(blk, want) {
			t.Errorf("the T2 block lacks %q", want)
		}
	}
	if strings.Contains(blk, "is enforced only by the proxy") {
		t.Error("the T2 block still says a RUN step's network is enforced by the proxy")
	}
}

// A protected directory with an entry that cannot be read is refused: a half-checked walk must not pass.
func TestCopyContextRefusesAProtectedDirectoryItCannotReadWhole(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root reads everything")
	}
	ghdir := shortDir(t)
	write(t, ghdir, "locked/x", "x\n", 0o600)
	if err := os.Chmod(filepath.Join(ghdir, "locked"), 0); err != nil {
		t.Fatal(err)
	}
	defer os.Chmod(filepath.Join(ghdir, "locked"), 0o700)
	src := shortDir(t)
	write(t, src, "Dockerfile", "FROM scratch\n", 0o644)
	if _, _, err := copyOf(t, src, ghdir); err == nil || !strings.Contains(err.Error(), "protected directory") {
		t.Errorf("an unreadable protected directory was not refused: %v", err)
	}
}

// A directory swapped for a link to ANOTHER directory of the tree (which the root handle follows) is still refused: the walk compares the identity it saw.
func TestWalkRefusesADirectorySwappedForALinkInsideTheTree(t *testing.T) {
	src := shortDir(t)
	write(t, src, "d/a.txt", "a\n", 0o644)
	write(t, src, "e/b.txt", "b\n", 0o644)
	fi, err := os.Lstat(filepath.Join(src, "d"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(filepath.Join(src, "d")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("e", filepath.Join(src, "d")); err != nil {
		t.Skipf("symlinks are not available here: %v", err)
	}
	root, err := os.OpenRoot(src)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	c := &copier{src: src, dst: shortDir(t), protIDs: map[fileID]bool{}, root: root}
	if _, err := c.readDir("d", fi); err == nil {
		t.Error("a directory swapped for a link inside the tree was read")
	}
}

// End to end: a directory swapped for a link between its listing and its visit refuses the copy, for an ordinary directory and for a denied one.
func TestCopyContextRefusesADirectorySwappedDuringTheWalk(t *testing.T) {
	for _, victim := range []string{"d", ".ssh"} {
		src := shortDir(t)
		write(t, src, "Dockerfile", "FROM scratch\n", 0o644)
		write(t, src, victim+"/a.txt", "a\n", 0o644)
		write(t, src, "e/b.txt", "b\n", 0o644)
		afterList = func(rel string) {
			if rel == "" {
				_ = os.RemoveAll(filepath.Join(src, victim))
				_ = os.Symlink("e", filepath.Join(src, victim))
			}
		}
		_, _, err := copyOf(t, src)
		afterList = nil
		if err == nil {
			t.Errorf("%s: a directory swapped during the walk was visited", victim)
		}
	}
}
