//go:build linux

package claudewire

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"github.com/nevzatcirak/cirak/internal/adapters/claudecode"
)

// D70: the production reader of a native transcript, on a REAL temporary tree: a link, a hard link, a directory, a FIFO and another owner are refused, a missing file is an
// ordinary error, and the good file is read.

func TestOSTailRefusesWhatIsNotOurRegularSingleLinkFile(t *testing.T) {
	dir := realTemp(t)
	p := filepath.Join(dir, "0b7d6c1e-4f5a-4b8c-9d2e-1a2b3c4d5e6f.jsonl")
	good := `{"type":"user","timestamp":"2026-12-12T09:00:00Z","message":{"role":"user","content":"hi"}}` + "\n"
	opts := claudecode.TailOptions{Now: time.Now()}
	uid := uint32(os.Geteuid())
	read := func() (claudecode.Tail, error) {
		return claudecode.ReadTail(context.Background(), OSTail{}, p, uid, opts)
	}

	if err := os.WriteFile(p, []byte(good), 0o600); err != nil {
		t.Fatal(err)
	}
	if tl, err := read(); err != nil || len(tl.Records) != 1 || tl.Records[0].Text != "hi" {
		t.Fatalf("the good file: %v %+v", err, tl)
	}
	if _, err := claudecode.ReadTail(context.Background(), OSTail{}, p, uid+1, opts); !errors.Is(err, claudecode.ErrTailRefused) {
		t.Errorf("another owner: %v", err)
	}
	_ = os.Remove(p)

	target := filepath.Join(dir, "target.jsonl")
	if err := os.WriteFile(target, []byte(good), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, p); err != nil {
		t.Fatal(err)
	}
	if _, err := read(); !errors.Is(err, claudecode.ErrTailRefused) {
		t.Errorf("a symbolic link: %v", err)
	}
	_ = os.Remove(p)
	if err := os.Link(target, p); err != nil {
		t.Fatal(err)
	}
	if _, err := read(); !errors.Is(err, claudecode.ErrTailRefused) {
		t.Errorf("a second link: %v", err)
	}
	_ = os.Remove(p)
	_ = os.Remove(target)

	if err := os.Mkdir(p, 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := read(); !errors.Is(err, claudecode.ErrTailRefused) {
		t.Errorf("a directory: %v", err)
	}
	_ = os.Remove(p)

	if err := syscall.Mkfifo(p, 0o600); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { _, err := read(); done <- err }()
	select {
	case err := <-done:
		if !errors.Is(err, claudecode.ErrTailRefused) {
			t.Errorf("a FIFO: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("a FIFO blocked the read")
	}
	_ = os.Remove(p)

	if _, err := read(); err == nil || errors.Is(err, claudecode.ErrTailRefused) {
		t.Errorf("a missing file: %v", err)
	}
}

// The harness method the MCP layer calls: it re-checks the admitted chain, then reads the one admitted transcript through the seam; a chain that changed since the admission
// is refused before anything is opened. The admission is the production discovery over a real temp HOME and root.
func TestHarnessNativeTailRechecksTheChainThenReadsOnlyTheAdmittedTranscript(t *testing.T) {
	base := realTemp(t)
	home := filepath.Join(base, "home")
	root := filepath.Join(base, "srv", "app")
	for _, d := range []string{filepath.Join(home, ".claude", "projects"), root} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	enc := []byte(root)
	for i, c := range enc {
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z') {
			enc[i] = '-'
		}
	}
	proj := filepath.Join(home, ".claude", "projects", string(enc))
	if err := os.MkdirAll(proj, 0o700); err != nil {
		t.Fatal(err)
	}
	uuid := "0b7d6c1e-4f5a-4b8c-9d2e-1a2b3c4d5e6f"
	tr := filepath.Join(proj, uuid+".jsonl")
	body := `{"type":"assistant","timestamp":"2026-12-12T09:30:00Z","message":{"role":"assistant","content":[{"type":"tool_use","id":"toolu_q","name":"AskUserQuestion","input":{"questions":[{"question":"Which?","options":[{"label":"A"}]}]}}]}}` + "\n"
	if err := os.WriteFile(tr, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	d := &claudecode.Discovery{FS: claudecode.OSTree{}, Home: home, Roots: []string{root}}
	adm, err := d.Resolve(context.Background(), uuid)
	if err != nil {
		t.Fatal(err)
	}
	rec := &countingTailFS{inner: OSTail{}}
	h := &Harness{uid: uint32(os.Geteuid()), tail: rec, tree: claudecode.OSTree{}}
	tl, err := h.NativeTail(context.Background(), adm, time.Now())
	if err != nil || tl.Waiting == nil || tl.Waiting.ToolUseID != "toolu_q" {
		t.Fatalf("%v %+v", err, tl)
	}
	if len(rec.opened) != 1 || rec.opened[0] != tr {
		t.Fatalf("opened %v, want exactly the admitted transcript once", rec.opened)
	}
	// the transcript is replaced by another file after the admission (a new inode): nothing is opened
	rec.opened = nil
	other := filepath.Join(proj, "other.jsonl") // created while the original is alive, so its inode is certainly another one
	if err := os.WriteFile(other, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(other, tr); err != nil {
		t.Fatal(err)
	}
	if _, err := h.NativeTail(context.Background(), adm, time.Now()); !errors.Is(err, claudecode.ErrChainChanged) || len(rec.opened) != 0 {
		t.Fatalf("a replaced transcript: %v, opened %v", err, rec.opened)
	}
	// an admission that names no transcript
	if _, err := h.NativeTail(context.Background(), claudecode.Admitted{}, time.Now()); err == nil || len(rec.opened) != 0 {
		t.Fatalf("an empty admission: %v", err)
	}
}

type countingTailFS struct {
	inner  claudecode.TailFS
	opened []string
}

func (c *countingTailFS) OpenTail(p string) (claudecode.TailFile, error) {
	c.opened = append(c.opened, p)
	return c.inner.OpenTail(p)
}
