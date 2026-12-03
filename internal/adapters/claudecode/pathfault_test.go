package claudecode

import (
	"errors"
	"io/fs"
	"strings"
	"testing"
)

// R3-LIVE (#809 P2): the validators the START runs name the offending path and the exact fix, so `doctor` and `init` can say the
// same thing the service refused with. The service exited 1 because ~/.local and ~/.local/state were 0775 (history dir ancestor)
// and ~/.local/share was 0775 (command directory) while `doctor` said ok.

type pfFS map[string]FileInfo

func (c pfFS) Lstat(p string) (FileInfo, error) {
	if i, ok := c[p]; ok {
		return i, nil
	}
	return FileInfo{}, &fs.PathError{Op: "lstat", Path: p, Err: fs.ErrNotExist}
}

const pfUID = 1004

func pfDir(mode fs.FileMode) FileInfo { return FileInfo{Mode: fs.ModeDir | mode, UID: pfUID, Nlink: 2} }

func homeTree() pfFS {
	return pfFS{
		"/": {Mode: fs.ModeDir | 0o755, UID: 0, Nlink: 2}, "/opt": {Mode: fs.ModeDir | 0o755, UID: 0, Nlink: 2},
		"/opt/cirak": pfDir(0o755), "/opt/cirak/.local": pfDir(0o755), "/opt/cirak/.local/share": pfDir(0o755),
		"/opt/cirak/.local/state": pfDir(0o755), "/opt/cirak/.local/share/claude": pfDir(0o755),
		"/opt/cirak/.local/share/claude/claude": {Mode: 0o755, UID: pfUID, Nlink: 1},
	}
}

func fault(t *testing.T, err error) *PathFault {
	t.Helper()
	var pf *PathFault
	if !errors.As(err, &pf) {
		t.Fatalf("not a PathFault: %v", err)
	}
	return pf
}

func TestACommandDirectoryFaultNamesThePathAndTheFix(t *testing.T) {
	f := homeTree()
	if err := ValidateSingleUserCommand(f, "/opt/cirak/.local/share/claude/claude", pfUID); err != nil {
		t.Fatalf("a clean chain: %v", err)
	}
	f["/opt/cirak/.local/share"] = pfDir(0o775)
	err := ValidateSingleUserCommand(f, "/opt/cirak/.local/share/claude/claude", pfUID)
	if err == nil {
		t.Fatal("a 0775 ancestor was accepted")
	}
	pf := fault(t, err)
	if pf.Path != "/opt/cirak/.local/share" || pf.Fix() != "chmod go-w /opt/cirak/.local/share" || !strings.Contains(err.Error(), "/opt/cirak/.local/share") {
		t.Fatalf("fault = %+v (%v), fix %q", pf, err, pf.Fix())
	}
	// the file itself
	f = homeTree()
	f["/opt/cirak/.local/share/claude/claude"] = FileInfo{Mode: 0o775, UID: pfUID, Nlink: 1}
	pf = fault(t, ValidateSingleUserCommand(f, "/opt/cirak/.local/share/claude/claude", pfUID))
	if pf.Path != "/opt/cirak/.local/share/claude/claude" || pf.Fix() != "chmod go-w /opt/cirak/.local/share/claude/claude" {
		t.Fatalf("file fault = %+v fix %q", pf, pf.Fix())
	}
	// a foreign owner has no chmod fix
	f = homeTree()
	f["/opt/cirak/.local"] = FileInfo{Mode: fs.ModeDir | 0o755, UID: 4242, Nlink: 2}
	pf = fault(t, ValidateSingleUserCommand(f, "/opt/cirak/.local/share/claude/claude", pfUID))
	if pf.Path != "/opt/cirak/.local" || pf.Fix() != "" {
		t.Fatalf("owner fault = %+v fix %q", pf, pf.Fix())
	}
}

func TestAHistoryDirFaultNamesThePathAndTheFixForTheDirAndItsAncestors(t *testing.T) {
	f := homeTree()
	h := "/opt/cirak/.local/state/cirak/claude-history"
	f["/opt/cirak/.local/state/cirak"] = pfDir(0o700)
	f[h] = pfDir(0o700)
	if err := ValidateHistoryDir(f, h, pfUID); err != nil {
		t.Fatalf("a clean chain: %v", err)
	}
	f["/opt/cirak/.local/state"] = pfDir(0o775)
	pf := fault(t, ValidateHistoryDir(f, h, pfUID))
	if pf.Path != "/opt/cirak/.local/state" || pf.Fix() != "chmod go-w /opt/cirak/.local/state" {
		t.Fatalf("ancestor fault = %+v fix %q", pf, pf.Fix())
	}
	f["/opt/cirak/.local/state"] = pfDir(0o755)
	f[h] = pfDir(0o755)
	pf = fault(t, ValidateHistoryDir(f, h, pfUID))
	if pf.Path != h || pf.Fix() != "chmod 700 "+h {
		t.Fatalf("mode fault = %+v fix %q", pf, pf.Fix())
	}
}

// A history directory that does not exist yet (the default one, created at the first start) is checked through the ancestors that
// DO exist, with the same rules: a writable ~/.local/state stops the start whether the directory exists or not.
func TestTheHistoryChainOfADirectoryNotCreatedYetIsCheckedLikeTheStart(t *testing.T) {
	f := homeTree()
	h := "/opt/cirak/.local/state/cirak/claude-history"
	if err := ValidateHistoryChain(f, h, pfUID); err != nil {
		t.Fatalf("a clean chain of a missing dir: %v", err)
	}
	for _, d := range []string{"/opt/cirak/.local", "/opt/cirak/.local/state"} {
		g := homeTree()
		g[d] = pfDir(0o775)
		pf := fault(t, ValidateHistoryChain(g, h, pfUID))
		if pf.Path != d || pf.Fix() != "chmod go-w "+d {
			t.Errorf("%s: fault %+v fix %q", d, pf, pf.Fix())
		}
	}
	// a sticky root-owned ancestor (like /tmp) stays accepted for the history chain, as ValidateHistoryDir accepts it
	g := homeTree()
	g["/opt"] = FileInfo{Mode: fs.ModeDir | fs.ModeSticky | 0o777, UID: 0, Nlink: 2}
	if err := ValidateHistoryChain(g, h, pfUID); err != nil {
		t.Fatalf("a sticky root-owned ancestor: %v", err)
	}
}
