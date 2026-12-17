package main

import (
	"bytes"
	"io/fs"
	"os"
	"strings"
	"syscall"
	"testing"
	"time"
)

// Task #1248: `cirak doctor` and the worker start run the one CheckSandboxTools. With a link reader wired in (production: os.Readlink) a root-owned link chain such as Ubuntu's
// /usr/bin/socat -> socat1 is accepted and a bad one is refused naming the element; without one a link is still refused (the strict reading).

type vnode struct {
	name string
	mode fs.FileMode
	uid  uint32
}

func (v vnode) Name() string       { return v.name }
func (v vnode) Size() int64        { return 1 }
func (v vnode) Mode() fs.FileMode  { return v.mode }
func (v vnode) ModTime() time.Time { return time.Time{} }
func (v vnode) IsDir() bool        { return v.mode.IsDir() }
func (v vnode) Sys() any           { return &syscall.Stat_t{Uid: v.uid} }

func ubuntuNodes() (map[string]vnode, map[string]string) {
	d := vnode{mode: fs.ModeDir | 0o755}
	x := vnode{mode: 0o755}
	return map[string]vnode{"/": d, "/usr": d, "/usr/bin": d, "/usr/bin/bwrap": x, "/usr/bin/socat": {mode: fs.ModeSymlink | 0o777}, "/usr/bin/socat1": x},
		map[string]string{"/usr/bin/socat": "socat1"}
}

func virtualPrereq(nodes map[string]vnode, links map[string]string, base func(string) (os.FileInfo, error)) workerPrereq {
	return workerPrereq{
		lstat: func(p string) (os.FileInfo, error) {
			if n, ok := nodes[p]; ok {
				n.name = p
				return n, nil
			}
			if strings.HasPrefix(p, "/usr") || p == "/" {
				return nil, &fs.PathError{Op: "lstat", Path: p, Err: fs.ErrNotExist}
			}
			return base(p)
		},
		readlink: func(p string) (string, error) {
			if t, ok := links[p]; ok {
				return t, nil
			}
			return "", &fs.PathError{Op: "readlink", Path: p, Err: fs.ErrInvalid}
		},
	}
}

func (p *prereqFix) runWith(deps workerPrereq, childPath string) (*report, string) {
	var buf bytes.Buffer
	rep := &report{out: &buf}
	deps.readDir = prodReadDir
	deps.gitGet = func(file, key string) string { return p.git[file+"|"+key] }
	checkWorkerPrerequisites(rep, p.wc, childPath, p.uid, deps, true)
	return rep, buf.String()
}

func TestDoctorAcceptsARootOwnedSocatSymlinkAndNamesABadElement(t *testing.T) {
	p := newPrereqFix(t)
	nodes, links := ubuntuNodes()
	rep, out := p.runWith(virtualPrereq(nodes, links, os.Lstat), "/usr/bin")
	if strings.Contains(out, "worker sandbox:") && rep.refused != 0 && strings.Contains(out, "socat") {
		t.Fatalf("the stock Ubuntu layout was refused:\n%s", out)
	}
	if !strings.Contains(out, "bwrap and socat") {
		t.Fatalf("no sandbox line:\n%s", out)
	}
	// a link target the service user does not own and root does not own
	nodes["/usr/bin/socat1"] = vnode{mode: 0o755, uid: 4711}
	rep, out = p.runWith(virtualPrereq(nodes, links, os.Lstat), "/usr/bin")
	if rep.refused == 0 || !strings.Contains(out, "/usr/bin/socat1") || !strings.Contains(out, "uid 4711") {
		t.Fatalf("a foreign target was not refused by name:\n%s", out)
	}
	// no link reader: a link stays refused
	deps := virtualPrereq(ubuntuNodesOnly(), links, os.Lstat)
	deps.readlink = nil
	if rep, out = p.runWith(deps, "/usr/bin"); rep.refused == 0 || !strings.Contains(out, "/usr/bin/socat") {
		t.Fatalf("a link was followed with no reader:\n%s", out)
	}
}

func ubuntuNodesOnly() map[string]vnode { n, _ := ubuntuNodes(); return n }

// The doctor's production dependencies carry the real link reader (a textual guard, as the other wiring is pinned): without it `cirak doctor` would refuse the Ubuntu layout
// while the start accepts it.
func TestDoctorsProductionPrerequisitesCarryTheLinkReader(t *testing.T) {
	b, err := os.ReadFile("claudeworker_prereq.go")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), "workerPrereq{lstat: os.Lstat, readlink: os.Readlink,") {
		t.Fatal("the production workerPrereq has no readlink: os.Readlink")
	}
}
