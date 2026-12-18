package claudewire

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/nevzatcirak/cirak/internal/adapters/claudecode"
)

// Review #1229 P2-1: the real /proc reader must not cut a long command line silently. A claude run with a long prompt before --resume <uuid> is still the
// holder, and a command line over the reader's bound makes the scan unknown, never none.

const fixUUID = "4e59c1bd-6a3f-4b2e-9c1d-0a1b2c3d4e5f"

func procTree(t *testing.T, pid string, args ...string) string {
	t.Helper()
	root := t.TempDir()
	dir := filepath.Join(root, pid)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "cmdline"), []byte(strings.Join(args, "\x00")+"\x00"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("/home/u/.local/share/claude/versions/2.1.339", filepath.Join(dir, "exe")); err != nil {
		t.Fatal(err)
	}
	return root
}

func fixScan(root string) claudecode.SessionScan {
	return claudecode.SessionScan{FS: OSProcFS{Root: root}, UID: uint32(os.Getuid()), Families: []string{"/home/u/.local/share/claude/versions"}}
}

func TestOSProcFSReadsALongCommandLineToItsEnd(t *testing.T) {
	prompt := strings.Repeat("p", 70<<10) // 70 KiB, past the old 64 KiB cut, before the uuid
	root := procTree(t, "4242", "claude", "-p", prompt, "--resume", fixUUID)
	args, err := OSProcFS{Root: root}.Cmdline(4242)
	if err != nil || len(args) != 5 || args[4] != fixUUID {
		t.Fatalf("cmdline: %d args, err %v", len(args), err)
	}
	pids, err := fixScan(root).Holders(context.Background(), fixUUID, nil)
	if err != nil || !reflect.DeepEqual(pids, []int{4242}) {
		t.Fatalf("a long prompt before --resume: pids %v err %v, want [4242]", pids, err)
	}
}

func TestOSProcFSRefusesACommandLineOverItsBound(t *testing.T) {
	huge := strings.Repeat("x", maxCmdline) // with the other elements, past the bound
	root := procTree(t, "4343", "claude", "-p", huge, "--resume", fixUUID)
	if _, err := (OSProcFS{Root: root}).Cmdline(4343); !errors.Is(err, errCmdlineTooLong) {
		t.Fatalf("over the bound: %v, want errCmdlineTooLong", err)
	}
	if _, err := fixScan(root).Holders(context.Background(), fixUUID, nil); !errors.Is(err, claudecode.ErrScanIncomplete) {
		t.Fatalf("the scan over a cut command line: %v, want ErrScanIncomplete (unknown)", err)
	}
}
