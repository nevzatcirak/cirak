package wslife

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"syscall"
	"time"

	"github.com/nevzatcirak/cirak/internal/workspace"
)

// ADR-038 section 6.3: an export is the directory `<artifact_dir>/<id>/<UTC timestamp>/`, owned by the Bridge, 0700, with every file 0600 and a `manifest.json` that lists each
// file's size and SHA-256 and a `not_kept` list. The receipt is the manifest's SHA-256. It is made in `<timestamp>.partial` and renamed when it is complete; a failed one is removed
// (it is our own half-made directory, not an export). A finished export is never touched again by this package.

const (
	maxItems        = 1000
	maxManifestSize = 1 << 20
	stampLayout     = "20060102T150405Z"
)

// bridgeUID is the uid that must own the artifact directory, its workspace directory and every export (the Bridge's own); tests replace it.
var bridgeUID = func() uint32 { return uint32(os.Geteuid()) }

var (
	itemName    = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$`)
	receiptHex  = regexp.MustCompile(`^[0-9a-f]{64}$`)
	errExport   = errors.New("wslife: the export failed")
	errItem     = errors.New("wslife: an export item is not acceptable")
	notKeptList = []string{"ignored_files", "stashes", "reflog", "local_git_config_and_hooks", "caches_and_build_outputs"}
)

// ExportResult is a finished export.
type ExportResult struct {
	Dir      string // <artifact_dir>/<id>/<UTC timestamp>
	Stamp    string
	Manifest string // the manifest's SHA-256: the receipt
	Files    int
	Bytes    int64 // the bytes of the items (the manifest is counted against the bound too)
	NotKept  NotKept
}

type fileEntry struct {
	Name   string `json:"name"`
	Size   int64  `json:"size"`
	Sha256 string `json:"sha256"`
}

type notKeptEntry struct {
	What  string `json:"what"`
	Count *int   `json:"count,omitempty"`
}

type manifest struct {
	FormatVersion int            `json:"formatVersion"`
	Workspace     string         `json:"workspace"`
	CreatedAt     string         `json:"createdAt"`
	Files         []fileEntry    `json:"files"`
	NotKept       []notKeptEntry `json:"not_kept"`
	// Layout is the one word of a work tree that held no repository ("no_repository"); absent otherwise (FIX-NO-REPO-REMOVE, #2812).
	Layout string `json:"layout,omitempty"`
}

// owner reports whether the file's owner is uid (a file system that does not say is not trusted).
func owner(i os.FileInfo, uid uint32) bool {
	st, ok := i.Sys().(*syscall.Stat_t)
	return ok && st.Uid == uid
}

func privateDir(p string, make bool) error { return privateDirAs(p, make, bridgeUID()) }

func privateDirAs(p string, make bool, uid uint32) error {
	i, err := os.Lstat(p)
	if err != nil {
		if !make || !os.IsNotExist(err) {
			return errExport
		}
		if err := os.Mkdir(p, 0o700); err != nil {
			return errExport
		}
		return os.Chmod(p, 0o700)
	}
	if i.Mode()&os.ModeSymlink != 0 || !i.IsDir() || i.Mode().Perm() != 0o700 || !owner(i, uid) {
		return errExport
	}
	return nil
}

// checkArtifactDir is the owner rule of 6.3 ("owned by the Bridge user"), as W2's CheckSocket applies it to the daemon's socket (review #1179 F4): the artifact directory is a real
// directory of the Bridge's uid that neither the group nor others can write, and **every ancestor up to /** is a real directory of root or of the Bridge that others cannot
// replace entries in (not writable by the group or others, or sticky: a directory like /tmp keeps entries of another user from being renamed or removed).
func checkArtifactDir(dir string) error { return checkArtifactDirAs(dir, bridgeUID()) }

func checkArtifactDirAs(dir string, uid uint32) error {
	if err := checkDirItselfAs(dir, uid); err != nil {
		return err
	}
	return checkAncestorsAs(dir, uid)
}

// checkDirItselfAs is the directory half of checkArtifactDir.
func checkDirItselfAs(dir string, uid uint32) error {
	i, err := os.Lstat(dir)
	if err != nil || i.Mode()&os.ModeSymlink != 0 || !i.IsDir() || i.Mode().Perm()&0o022 != 0 || !owner(i, uid) {
		return errExport
	}
	return nil
}

// checkAncestorsAs is the ancestors half of checkArtifactDir.
func checkAncestorsAs(dir string, uid uint32) error {
	for p := filepath.Dir(dir); ; p = filepath.Dir(p) {
		a, err := os.Lstat(p)
		if err != nil || a.Mode()&os.ModeSymlink != 0 || !a.IsDir() || !(owner(a, 0) || owner(a, uid)) || a.Mode().Perm()&0o022 != 0 && a.Mode()&os.ModeSticky == 0 {
			return errExport
		}
		if p == "/" || p == "." {
			return nil
		}
	}
}

// Export writes an export of the workspace under dir/<id>/<UTC timestamp>/. dir must be a real directory that neither the group nor others can write. maxBytes bounds the items and
// the manifest together; an item is cut off while it streams, not after it was read whole. Any failure leaves nothing behind.
func Export(ctx context.Context, dir string, id workspace.ID, src Source, maxBytes int64, now time.Time) (ExportResult, error) {
	if !workspace.ValidID(string(id)) || src == nil || maxBytes <= 0 || !filepath.IsAbs(dir) || filepath.Clean(dir) != dir {
		return ExportResult{}, errExport
	}
	if err := ctx.Err(); err != nil {
		return ExportResult{}, err
	}
	if err := checkArtifactDir(dir); err != nil {
		return ExportResult{}, errExport
	}
	idDir := filepath.Join(dir, string(id))
	if err := privateDir(idDir, true); err != nil {
		return ExportResult{}, errExport
	}
	stamp := now.UTC().Format(stampLayout)
	final := filepath.Join(idDir, stamp)
	part := final + ".partial"
	for _, p := range []string{final, part} {
		if _, err := os.Lstat(p); err == nil {
			return ExportResult{}, errExport
		}
	}
	if err := os.Mkdir(part, 0o700); err != nil || os.Chmod(part, 0o700) != nil {
		return ExportResult{}, errExport
	}
	ok := false
	defer func() {
		if !ok {
			_ = os.RemoveAll(part) // our own half-made directory, made above under a 0700 directory of ours
		}
	}()
	var files []fileEntry
	seen := map[string]bool{}
	var total int64
	emit := func(it Item) error {
		if !itemName.MatchString(it.Name) || it.Name == "manifest.json" || seen[it.Name] || len(files) >= maxItems || it.Data == nil {
			return errItem
		}
		seen[it.Name] = true
		f, err := os.OpenFile(filepath.Join(part, it.Name), os.O_WRONLY|os.O_CREATE|os.O_EXCL|syscall.O_NOFOLLOW, 0o600)
		if err != nil {
			return errExport
		}
		if err := f.Chmod(0o600); err != nil {
			_ = f.Close()
			return errExport
		}
		h := sha256.New()
		room := maxBytes - total
		n, err := io.Copy(io.MultiWriter(f, h), io.LimitReader(it.Data, room+1))
		if err == nil && n > room {
			err = ErrOverBound
		}
		if err == nil {
			err = f.Sync()
		}
		if cerr := f.Close(); err == nil {
			err = cerr
		}
		if err != nil {
			if errors.Is(err, ErrOverBound) {
				return ErrOverBound
			}
			return errExport
		}
		total += n
		files = append(files, fileEntry{Name: it.Name, Size: n, Sha256: hex.EncodeToString(h.Sum(nil))})
		return ctx.Err()
	}
	nk, err := src.Export(ctx, id, emit)
	if err != nil {
		switch {
		case errors.Is(err, ErrOverBound):
			return ExportResult{}, ErrOverBound
		case ctx.Err() != nil:
			return ExportResult{}, ctx.Err()
		}
		var we *workspace.Error
		if errors.As(err, &we) && we.Code == workspace.CodeUpstream && ExportFailedReason(we.Reason) {
			return ExportResult{}, &workspace.Error{Code: we.Code, Reason: we.Reason} // FIX-NO-REPO-REMOVE: the part that failed, a closed word
		}
		if errors.As(err, &we) && we.Code == workspace.CodeForbidden && we.Reason != "" {
			return ExportResult{}, &workspace.Error{Code: we.Code, Reason: we.Reason} // AGENT-ARCHIVE: a closed refusal (a code and a word, nothing else) is passed on as itself
		}
		return ExportResult{}, errExport // the source's text can carry a path or git's output: it never leaves
	}
	if err := ctx.Err(); err != nil {
		return ExportResult{}, err
	}
	sort.Slice(files, func(i, j int) bool { return files[i].Name < files[j].Name })
	if nk.Stashes < 0 {
		nk.Stashes = 0
	}
	if nk.Layout != "" && nk.Layout != LayoutNoRepository {
		nk.Layout = ""
	}
	m := manifest{FormatVersion: 1, Workspace: string(id), CreatedAt: now.UTC().Format(time.RFC3339), Files: files, Layout: nk.Layout}
	if m.Files == nil {
		m.Files = []fileEntry{}
	}
	for _, w := range notKeptList {
		e := notKeptEntry{What: w}
		if w == "stashes" {
			c := nk.Stashes
			e.Count = &c
		}
		m.NotKept = append(m.NotKept, e)
	}
	raw, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return ExportResult{}, errExport
	}
	raw = append(raw, '\n')
	if total+int64(len(raw)) > maxBytes || int64(len(raw)) > maxManifestSize {
		return ExportResult{}, ErrOverBound
	}
	mf, err := os.OpenFile(filepath.Join(part, "manifest.json"), os.O_WRONLY|os.O_CREATE|os.O_EXCL|syscall.O_NOFOLLOW, 0o600)
	if err != nil {
		return ExportResult{}, errExport
	}
	if _, err = mf.Write(raw); err == nil {
		err = mf.Chmod(0o600)
	}
	if err == nil {
		err = mf.Sync()
	}
	if cerr := mf.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return ExportResult{}, errExport
	}
	if err := os.Rename(part, final); err != nil {
		return ExportResult{}, errExport
	}
	ok = true
	h := sha256.Sum256(raw)
	return ExportResult{Dir: final, Stamp: stamp, Manifest: hex.EncodeToString(h[:]), Files: len(files), Bytes: total, NotKept: nk}, nil
}

// Verify re-reads an export: the manifest's hash must be the receipt, every listed file must be a regular file of the listed size and SHA-256, and the directory must hold the manifest
// and those files and nothing else. It returns what the manifest says is not kept.
func Verify(dir string, receipt string) (NotKept, error) {
	u := bridgeUID()
	return verifyAs(dir, receipt, u, u, u)
}

// verifyAs is Verify with the owner of the export directory and the owner of its files given apart (so each check can be tested alone).
func verifyAs(dir string, receipt string, dirUID, manifestUID, uid uint32) (NotKept, error) {
	bad := errors.New("wslife: the export does not verify")
	if !receiptHex.MatchString(receipt) {
		return NotKept{}, bad
	}
	if i, err := os.Lstat(dir); err != nil || i.Mode()&os.ModeSymlink != 0 || !i.IsDir() || i.Mode().Perm() != 0o700 || !owner(i, dirUID) {
		return NotKept{}, bad // the export directory is the Bridge's and 0700, as it was made
	}
	mp := filepath.Join(dir, "manifest.json")
	if i, err := os.Lstat(mp); err != nil || !i.Mode().IsRegular() || i.Mode().Perm() != 0o600 || !owner(i, manifestUID) || i.Size() > maxManifestSize || i.Size() == 0 {
		return NotKept{}, bad
	}
	raw, err := os.ReadFile(mp)
	if err != nil {
		return NotKept{}, bad
	}
	if h := sha256.Sum256(raw); hex.EncodeToString(h[:]) != receipt {
		return NotKept{}, bad
	}
	var m manifest
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&m); err != nil || m.FormatVersion != 1 || !workspace.ValidID(m.Workspace) {
		return NotKept{}, bad
	}
	want := map[string]bool{"manifest.json": true}
	for _, f := range m.Files {
		if !itemName.MatchString(f.Name) || f.Name == "manifest.json" || want[f.Name] || !receiptHex.MatchString(f.Sha256) || f.Size < 0 {
			return NotKept{}, bad
		}
		want[f.Name] = true
		p := filepath.Join(dir, f.Name)
		i, err := os.Lstat(p)
		if err != nil || !i.Mode().IsRegular() || i.Mode().Perm() != 0o600 || !owner(i, uid) || i.Size() != f.Size {
			return NotKept{}, bad
		}
		fh, err := os.OpenFile(p, os.O_RDONLY|syscall.O_NOFOLLOW, 0)
		if err != nil {
			return NotKept{}, bad
		}
		h := sha256.New()
		_, cerr := io.Copy(h, fh)
		_ = fh.Close()
		if cerr != nil || hex.EncodeToString(h.Sum(nil)) != f.Sha256 {
			return NotKept{}, bad
		}
	}
	if m.Layout == LayoutNoRepository && !want["work-files.tar"] {
		return NotKept{}, bad // a work tree with no repository always has its files tar, empty or not (FIX-2815, A's P3-5 of #2826)
	}
	es, err := os.ReadDir(dir)
	if err != nil || len(es) != len(want) {
		return NotKept{}, bad
	}
	for _, e := range es {
		if !want[e.Name()] {
			return NotKept{}, bad
		}
	}
	var nk NotKept
	if m.Layout != "" && m.Layout != LayoutNoRepository {
		return NotKept{}, bad
	}
	nk.Layout = m.Layout
	seen := map[string]bool{}
	for _, e := range m.NotKept {
		seen[e.What] = true
		if e.What == "stashes" {
			if e.Count == nil || *e.Count < 0 {
				return NotKept{}, bad
			}
			nk.Stashes = *e.Count
		}
	}
	for _, w := range notKeptList {
		if !seen[w] {
			return NotKept{}, bad
		}
	}
	return nk, nil
}
