package claudecode

import (
	"errors"
	"io/fs"
	"os"
	"strings"
	"testing"
)

// Task #1248 (live S4 blocker): Ubuntu's socat 1.8 ships /usr/bin/socat as a symbolic link to socat1, so the strict "regular file only" sandbox check refused a stock install.
// A root-owned chain is accepted, with every link, every directory the walk enters and the final target checked; anything else is refused naming the exact element.

type linkFS struct {
	nodes map[string]FileInfo
	links map[string]string
}

func (f linkFS) Lstat(p string) (FileInfo, error) {
	if i, ok := f.nodes[p]; ok {
		return i, nil
	}
	return FileInfo{}, &fs.PathError{Op: "lstat", Path: p, Err: fs.ErrNotExist}
}

func (f linkFS) Readlink(p string) (string, error) {
	if t, ok := f.links[p]; ok {
		return t, nil
	}
	return "", &fs.PathError{Op: "readlink", Path: p, Err: fs.ErrInvalid}
}

var (
	rexe  = FileInfo{Mode: 0o755, UID: 0, Nlink: 1}
	rlink = FileInfo{Mode: fs.ModeSymlink | 0o777, UID: 0}
	rdir  = FileInfo{Mode: fs.ModeDir | 0o755, UID: 0, Nlink: 2}
)

// ubuntu is the stock layout: / and /usr and /usr/bin root directories, bwrap a file, socat a link to the file socat1 next to it.
func ubuntu() linkFS {
	return linkFS{
		nodes: map[string]FileInfo{"/": rdir, "/usr": rdir, "/usr/bin": rdir, "/usr/bin/bwrap": rexe, "/usr/bin/socat": rlink, "/usr/bin/socat1": rexe},
		links: map[string]string{"/usr/bin/socat": "socat1"},
	}
}

func (f linkFS) with(p string, i FileInfo) linkFS {
	n := map[string]FileInfo{}
	for k, v := range f.nodes {
		n[k] = v
	}
	n[p] = i
	return linkFS{nodes: n, links: f.links}
}

func (f linkFS) link(p, target string, i FileInfo) linkFS {
	g := f.with(p, i)
	l := map[string]string{}
	for k, v := range f.links {
		l[k] = v
	}
	l[p] = target
	return linkFS{nodes: g.nodes, links: l}
}

func TestARootOwnedSymlinkChainIsAccepted(t *testing.T) {
	if err := CheckSandboxTools(ubuntu(), ""); err != nil {
		t.Fatalf("the stock Ubuntu layout: %v", err)
	}
	// an absolute target
	abs := ubuntu().link("/usr/bin/socat", "/usr/bin/socat1", rlink)
	if err := CheckSandboxTools(abs, ""); err != nil {
		t.Errorf("an absolute target: %v", err)
	}
	// a link to a link (update-alternatives style): /usr/bin/socat -> /etc/alternatives/socat -> /usr/bin/socat1
	alt := ubuntu().link("/usr/bin/socat", "/etc/alternatives/socat", rlink).with("/etc", rdir).with("/etc/alternatives", rdir).
		link("/etc/alternatives/socat", "/usr/bin/socat1", rlink)
	if err := CheckSandboxTools(alt, ""); err != nil {
		t.Errorf("a chain of two links: %v", err)
	}
	// merged /usr: PATH=/bin where /bin is a link to usr/bin (a directory link), the tool a plain file or a link behind it
	merged := ubuntu().link("/bin", "usr/bin", rlink).with("/bin/bwrap", rexe).with("/bin/socat", rlink)
	merged.links["/bin/socat"] = "socat1" // the real Lstat reaches /bin/socat through the directory link; the fake lists that spelling too
	if err := CheckSandboxTools(merged, "/bin"); err != nil {
		t.Errorf("a directory link in the PATH (merged /usr): %v", err)
	}
	// a link the service user owns is as acceptable as a root one (the final target too)
	old := sandboxServiceUID
	sandboxServiceUID = 4242
	defer func() { sandboxServiceUID = old }()
	own := ubuntu().with("/usr/bin/socat", FileInfo{Mode: fs.ModeSymlink | 0o777, UID: 4242}).with("/usr/bin/socat1", FileInfo{Mode: 0o755, UID: 4242})
	if err := CheckSandboxTools(own, ""); err != nil {
		t.Errorf("service-user-owned link and target: %v", err)
	}
	// ".." in a relative target
	dotdot := ubuntu().link("/usr/bin/socat", "../lib/socat/socat1", rlink).with("/usr/lib", rdir).with("/usr/lib/socat", rdir).with("/usr/lib/socat/socat1", rexe)
	if err := CheckSandboxTools(dotdot, ""); err != nil {
		t.Errorf("a .. target: %v", err)
	}
}

func TestASymlinkChainIsRefusedNamingTheElement(t *testing.T) {
	other := FileInfo{Mode: fs.ModeSymlink | 0o777, UID: 1234}
	cases := []struct {
		name string
		fsys linkFS
		want string // the element the refusal must name
	}{
		{"a link owned by another user", ubuntu().with("/usr/bin/socat", other), "/usr/bin/socat"},
		{"a target owned by another user", ubuntu().with("/usr/bin/socat1", FileInfo{Mode: 0o755, UID: 1234}), "/usr/bin/socat1"},
		{"a group writable target", ubuntu().with("/usr/bin/socat1", FileInfo{Mode: 0o775, UID: 0}), "/usr/bin/socat1"},
		{"an other writable target", ubuntu().with("/usr/bin/socat1", FileInfo{Mode: 0o757, UID: 0}), "/usr/bin/socat1"},
		{"a target that is not executable", ubuntu().with("/usr/bin/socat1", FileInfo{Mode: 0o644, UID: 0}), "/usr/bin/socat1"},
		{"a target that is a directory", ubuntu().with("/usr/bin/socat1", rdir), "/usr/bin/socat1"},
		{"a target that is a device", ubuntu().with("/usr/bin/socat1", FileInfo{Mode: fs.ModeDevice | 0o755, UID: 0}), "/usr/bin/socat1"},
		{"a writable directory on the way", ubuntu().with("/usr/bin", FileInfo{Mode: fs.ModeDir | 0o775, UID: 0}), "/usr/bin"},
		{"an other writable directory on the way", ubuntu().with("/usr", FileInfo{Mode: fs.ModeDir | 0o757, UID: 0}), "/usr"},
		{"a directory owned by another user", ubuntu().with("/usr", FileInfo{Mode: fs.ModeDir | 0o755, UID: 1234}), "/usr"},
		{"a writable root directory", ubuntu().with("/", FileInfo{Mode: fs.ModeDir | 0o777, UID: 0}), "/"},
		{"a dangling link", func() linkFS { f := ubuntu(); delete(f.nodes, "/usr/bin/socat1"); return f }(), "/usr/bin/socat"},
		{"a loop", ubuntu().link("/usr/bin/socat", "socat", rlink), "/usr/bin/socat"},
		{"a long chain", func() linkFS {
			f := ubuntu().link("/usr/bin/socat", "/l0", rlink).with("/l0", rlink)
			f = f.link("/l0", "/l1", rlink)
			for i := 1; i < 12; i++ {
				cur, nxt := "/l"+itoa(i), "/l"+itoa(i+1)
				f = f.link(cur, nxt, rlink)
			}
			return f.link("/l12", "/usr/bin/socat1", rlink) // a good file at the end: only the number of links can refuse it
		}(), "limit"},
		{"a link whose target cannot be read", func() linkFS { f := ubuntu(); delete(f.links, "/usr/bin/socat"); return f }(), "/usr/bin/socat"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			err := CheckSandboxTools(c.fsys, "")
			if err == nil {
				t.Fatal("accepted")
			}
			var pf *PathFault
			if !errors.As(err, &pf) || !strings.Contains(pf.Path, c.want) && !strings.Contains(err.Error(), c.want) {
				t.Errorf("the refusal does not name %q: %v", c.want, err)
			}
			if !strings.Contains(err.Error(), "socat") {
				t.Errorf("the refusal does not name the tool: %v", err)
			}
		})
	}
}

// An FS without Readlink cannot follow a link: refused, as before (the strict reading); a plain file is untouched by the new rules.
// A chain of exactly the limit (8 links) to a good file is accepted; one more is refused.
func TestTheHopLimitIsEight(t *testing.T) {
	chain := func(n int) linkFS {
		f := ubuntu().link("/usr/bin/socat", "/h1", rlink)
		for i := 1; i < n; i++ {
			f = f.link("/h"+itoa(i), "/h"+itoa(i+1), rlink)
		}
		return f.link("/h"+itoa(n), "/usr/bin/socat1", rlink)
	}
	if err := CheckSandboxTools(chain(7), ""); err != nil { // the PATH link + 7 = 8 links
		t.Errorf("8 links: %v", err)
	}
	if CheckSandboxTools(chain(8), "") == nil { // 9
		t.Error("9 links accepted")
	}
}

func TestAnFSThatCannotReadLinksStillRefusesALink(t *testing.T) {
	exe := FileInfo{Mode: 0o755, UID: 0, Nlink: 1}
	f := fakeFS{"/usr/bin/bwrap": exe, "/usr/bin/socat": {Mode: fs.ModeSymlink | 0o777, UID: 0}}
	if CheckSandboxTools(f, "") == nil {
		t.Error("a link was accepted by a seam that cannot follow it")
	}
	// a plain file keeps its old rules whatever the directories are: the directory rules are for chains only
	plain := fakeFS{"/usr/bin/bwrap": exe, "/usr/bin/socat": exe}
	if err := CheckSandboxTools(plain, ""); err != nil {
		t.Errorf("a plain file: %v", err)
	}
}

// A link that is refused in one PATH directory does not hide a good tool in a later one.
func TestALaterPathDirectoryCanStillProvideTheTool(t *testing.T) {
	f := ubuntu().with("/usr/bin/socat", FileInfo{Mode: fs.ModeSymlink | 0o777, UID: 1234}).with("/usr/local", rdir).with("/usr/local/bin", rdir).with("/usr/local/bin/socat", rexe)
	if err := CheckSandboxTools(f, "/usr/bin:/usr/local/bin"); err != nil {
		t.Errorf("a good copy in a later directory: %v", err)
	}
	if CheckSandboxTools(f, "/usr/bin") == nil {
		t.Error("the refused link was accepted alone")
	}
}

// The production link reader: a real link's target, a plain file refused, a missing path refused (no panic, no empty answer).
func TestOSFSReadlink(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(dir+"/target", []byte("x"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("target", dir+"/link"); err != nil {
		t.Fatal(err)
	}
	osfs := OSFS{}
	got, err := osfs.Readlink(dir + "/link")
	if err != nil || got != "target" {
		t.Fatalf("link: %q %v", got, err)
	}
	for _, p := range []string{dir + "/target", dir + "/missing"} {
		if got, err := osfs.Readlink(p); err == nil || got != "" {
			t.Errorf("%s: %q %v", p, got, err)
		}
	}
	var _ Readlinker = OSFS{}
}
