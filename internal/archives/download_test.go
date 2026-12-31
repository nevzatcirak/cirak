package archives

import (
	"archive/tar"
	"bytes"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nevzatcirak/cirak/internal/workspace/wslife"
)

// ARCHIVE-DOWNLOAD (task #2723, D213): one verified tar of one archived agent's export, one download at a time.

func archived(t *testing.T) (dir string, a Archive, res wslife.ExportResult) {
	t.Helper()
	dir = tmp(t)
	res = exportFor(t, dir, wsA, t0, "work.bundle", "BUNDLE-BYTES", "working-tree.diff", "DIFF", "untracked.tar", strings.Repeat("U", 700))
	a, err := AppendArchive(dir, entryOf(res, wsA, "hopper"))
	if err != nil {
		t.Fatal(err)
	}
	return dir, a, res
}

func TestTheTarHasTheManifestAndEveryFileAtTheirRightSizeAndTheLengthIsExact(t *testing.T) {
	dir, a, _ := archived(t)
	d, err := PrepareDownload(dir, a, 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	var b bytes.Buffer
	if err := d.Send(&b); err != nil {
		t.Fatal(err)
	}
	if int64(b.Len()) != d.Size {
		t.Errorf("the tar is %d bytes, the promised length is %d", b.Len(), d.Size)
	}
	if d.Name != "cirak-portfolio-hopper-"+a.Stamp+".tar" {
		t.Errorf("name %q", d.Name)
	}
	tr := tar.NewReader(&b)
	got := map[string]string{}
	var order []string
	for {
		h, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		if h.Typeflag != tar.TypeReg || h.Mode != 0o600 || h.Uid != 0 || h.Gid != 0 || !h.ModTime.Equal(t0.Truncate(time.Second).Add(0)) && h.ModTime.Format("20060102T150405Z") != a.Stamp || strings.Contains(h.Name, "/") {
			t.Errorf("header %+v", h)
		}
		c, _ := io.ReadAll(tr)
		got[h.Name] = string(c)
		order = append(order, h.Name)
	}
	if len(order) != 4 || order[0] != "manifest.json" || got["work.bundle"] != "BUNDLE-BYTES" || got["working-tree.diff"] != "DIFF" || got["untracked.tar"] != strings.Repeat("U", 700) {
		t.Errorf("content %v", order)
	}
	if sum(got["manifest.json"]) != a.Receipt {
		t.Error("the manifest in the tar is not the one the receipt names")
	}
}

func TestOneDownloadRunsAtATimeAndTheSlotIsGivenBack(t *testing.T) {
	dir, a, _ := archived(t)
	d1, err := PrepareDownload(dir, a, 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := PrepareDownload(dir, a, 1<<20); !errors.Is(err, ErrDownloadBusy) {
		t.Errorf("a second download: %v", err)
	}
	d1.Close()
	d1.Close() // twice is safe and does not free a slot it does not hold
	d2, err := PrepareDownload(dir, a, 1<<20)
	if err != nil {
		t.Fatalf("after the first ended: %v", err)
	}
	if _, err := PrepareDownload(dir, a, 1<<20); !errors.Is(err, ErrDownloadBusy) {
		t.Errorf("the double Close freed the slot: %v", err)
	}
	d2.Close()
}

func TestAnArchiveThatDoesNotVerifyIsNeverSentAndTheSlotIsFree(t *testing.T) {
	for name, hurt := range map[string]func(dir string, a Archive){
		"a changed file": func(d string, a Archive) {
			_ = os.WriteFile(filepath.Join(a.Dir(d), "work.bundle"), []byte("BUNDLE-BYTEZ"), 0o600)
		},
		"an extra file":  func(d string, a Archive) { _ = os.WriteFile(filepath.Join(a.Dir(d), "extra"), []byte("x"), 0o600) },
		"a missing file": func(d string, a Archive) { _ = os.Remove(filepath.Join(a.Dir(d), "working-tree.diff")) },
		"a link for a file": func(d string, a Archive) {
			p := filepath.Join(a.Dir(d), "working-tree.diff")
			_ = os.Remove(p)
			_ = os.Symlink("/etc/hostname", p)
		},
		"a wider mode": func(d string, a Archive) { _ = os.Chmod(filepath.Join(a.Dir(d), "work.bundle"), 0o644) },
		"a changed manifest": func(d string, a Archive) {
			p := filepath.Join(a.Dir(d), "manifest.json")
			b, _ := os.ReadFile(p)
			_ = os.WriteFile(p, bytes.Replace(b, []byte("work.bundle"), []byte("work.bundlf"), 1), 0o600)
		},
		"the whole export gone": func(d string, a Archive) { _ = os.RemoveAll(a.Dir(d)) },
	} {
		dir, a, _ := archived(t)
		hurt(dir, a)
		if _, err := PrepareDownload(dir, a, 1<<20); !errors.Is(err, ErrDownloadUnverified) {
			t.Errorf("%s: %v", name, err)
		}
		dir2, a2, _ := archived(t) // the slot is free again: another archive can be sent
		d, err := PrepareDownload(dir2, a2, 1<<20)
		if err != nil {
			t.Errorf("%s: the slot was kept by the refused download: %v", name, err)
			continue
		}
		d.Close()
	}
}

func TestTheReceiptComesFromTheRecordAndAnEntryWithAnotherShapeTouchesNothing(t *testing.T) {
	dir, a, _ := archived(t)
	wrong := a
	wrong.Receipt = strings.Repeat("0", 64)
	if _, err := PrepareDownload(dir, wrong, 1<<20); !errors.Is(err, ErrDownloadUnverified) {
		t.Errorf("a wrong receipt: %v", err)
	}
	for name, e := range map[string]Archive{"a stamp that is a path": func() Archive { x := a; x.Stamp = "../ws_x"; return x }(), "an empty entry": {}, "a workspace that is a path": func() Archive { x := a; x.Workspace = "../.."; return x }()} {
		if _, err := PrepareDownload(dir, e, 1<<20); !errors.Is(err, ErrDownloadUnverified) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestAnArchiveOverTheBoundIsRefusedBeforeAByteIsSent(t *testing.T) {
	dir, a, res := archived(t)
	if _, err := PrepareDownload(dir, a, res.Bytes-1); !errors.Is(err, ErrDownloadTooBig) {
		t.Errorf("one byte under the export's bytes: %v", err)
	}
	d, err := PrepareDownload(dir, a, 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	d.Close()
}

func TestAFileThatChangesBetweenTheCheckAndTheSendBreaksTheStreamAndNeverEndsTheTar(t *testing.T) {
	dir, a, _ := archived(t)
	d, err := PrepareDownload(dir, a, 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	_ = os.WriteFile(filepath.Join(a.Dir(dir), "work.bundle"), []byte("BUNDLE-BYTEZ"), 0o600) // the same size, other bytes
	var b bytes.Buffer
	if err := d.Send(&b); !errors.Is(err, ErrDownloadBroken) {
		t.Fatalf("send: %v", err)
	}
	if int64(b.Len()) >= d.Size {
		t.Errorf("a broken stream was written whole (%d of %d): the client would take it for a good tar", b.Len(), d.Size)
	}
	_ = os.Remove(filepath.Join(a.Dir(dir), "working-tree.diff"))
	_ = os.Symlink("/etc/hostname", filepath.Join(a.Dir(dir), "working-tree.diff"))
	d2, _ := PrepareDownload(dir, a, 1<<20)
	if d2 != nil {
		d2.Close()
		t.Error("an export with a link verified")
	}
}
