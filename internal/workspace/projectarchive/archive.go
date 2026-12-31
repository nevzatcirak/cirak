// Package projectarchive writes the archive of a project's clone before the project is removed (PROJECT-REMOVE, D230 (3)).
package projectarchive

import (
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

	"github.com/nevzatcirak/cirak/internal/workspace/wslife"
)

// PROJECT-REMOVE (D230 (3)): the archive of a project's own clone, made before the project's entry goes. It has the layout and the hygiene of a workspace's export (ADR-038 6.3) one folder further
// in: `<artifact_dir>/projects/<name>/<UTC timestamp>/`, owned by the Bridge, 0700, every file 0600, a manifest with each file's size and SHA-256, made in `<timestamp>.partial` and renamed
// when complete; a failed one is removed. Before it returns, every file is read back and compared with the manifest, so a result is a verified one.

const (
	maxItems        = 1000
	maxManifestSize = 1 << 20
	stampLayout     = "20060102T150405Z"
)

var (
	itemName    = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$`)
	errExport   = errors.New("projectarchive: the archive failed")
	errItem     = errors.New("projectarchive: an item is not acceptable")
	notKeptList = []string{"ignored_files", "stashes_but_the_last", "reflog", "local_git_config_and_hooks", "caches_and_build_outputs"}
)

type fileEntry struct {
	Name   string `json:"name"`
	Size   int64  `json:"size"`
	Sha256 string `json:"sha256"`
}

type notKeptEntry struct {
	What  string `json:"what"`
	Count *int   `json:"count,omitempty"`
}

var projectNameShape = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,63}$`)

type projectManifest struct {
	FormatVersion int            `json:"formatVersion"`
	Project       string         `json:"project"`
	CreatedAt     string         `json:"createdAt"`
	Files         []fileEntry    `json:"files"`
	NotKept       []notKeptEntry `json:"not_kept"`
}

// ProjectExportResult is a finished archive of a project.
type Result struct {
	Dir      string // <artifact_dir>/projects/<name>/<UTC timestamp>
	Stamp    string
	Manifest string // the manifest's SHA-256
	Files    int
	Bytes    int64
}

// Export writes the archive of one project. produce emits the items (the bundle, the diff, the untracked files) and returns the count of stashes (named in the manifest as not kept). maxBytes
// bounds the items and the manifest together; an item is cut off while it streams. Any failure leaves nothing behind.
func Export(ctx context.Context, dir, name string, produce func(emit func(wslife.Item) error) (stashes int, err error), maxBytes int64, now time.Time) (Result, error) {
	if !projectNameShape.MatchString(name) || produce == nil || maxBytes <= 0 || !filepath.IsAbs(dir) || filepath.Clean(dir) != dir {
		return Result{}, errExport
	}
	if err := ctx.Err(); err != nil {
		return Result{}, err
	}
	if err := wslife.CheckArtifactDir(dir); err != nil {
		return Result{}, errExport
	}
	group := filepath.Join(dir, "projects")
	if err := wslife.EnsurePrivateDir(group); err != nil {
		return Result{}, errExport
	}
	nameDir := filepath.Join(group, name)
	if err := wslife.EnsurePrivateDir(nameDir); err != nil {
		return Result{}, errExport
	}
	stamp := now.UTC().Format(stampLayout)
	final := filepath.Join(nameDir, stamp)
	part := final + ".partial"
	for _, p := range []string{final, part} {
		if _, err := os.Lstat(p); err == nil {
			return Result{}, errExport
		}
	}
	if err := os.Mkdir(part, 0o700); err != nil || os.Chmod(part, 0o700) != nil {
		return Result{}, errExport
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
	emit := func(it wslife.Item) error {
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
			err = wslife.ErrOverBound
		}
		if err == nil {
			err = f.Sync()
		}
		if cerr := f.Close(); err == nil {
			err = cerr
		}
		if err != nil {
			if errors.Is(err, wslife.ErrOverBound) {
				return wslife.ErrOverBound
			}
			return errExport
		}
		total += n
		files = append(files, fileEntry{Name: it.Name, Size: n, Sha256: hex.EncodeToString(h.Sum(nil))})
		return ctx.Err()
	}
	stashes, err := produce(emit)
	if err != nil {
		switch {
		case errors.Is(err, wslife.ErrOverBound):
			return Result{}, wslife.ErrOverBound
		case ctx.Err() != nil:
			return Result{}, ctx.Err()
		}
		return Result{}, errExport // the source's text can carry a path or git's output: it never leaves
	}
	if err := ctx.Err(); err != nil {
		return Result{}, err
	}
	sort.Slice(files, func(i, j int) bool { return files[i].Name < files[j].Name })
	if stashes--; stashes < 0 { // the newest stash is a ref and so is in the bundle; the older ones are only in the stash's reflog, which is not kept
		stashes = 0
	}
	m := projectManifest{FormatVersion: 1, Project: name, CreatedAt: now.UTC().Format(time.RFC3339), Files: files}
	if m.Files == nil {
		m.Files = []fileEntry{}
	}
	for _, w := range notKeptList {
		e := notKeptEntry{What: w}
		if w == "stashes_but_the_last" {
			c := stashes
			e.Count = &c
		}
		m.NotKept = append(m.NotKept, e)
	}
	raw, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return Result{}, errExport
	}
	raw = append(raw, '\n')
	if total+int64(len(raw)) > maxBytes || int64(len(raw)) > maxManifestSize {
		return Result{}, wslife.ErrOverBound
	}
	mf, err := os.OpenFile(filepath.Join(part, "manifest.json"), os.O_WRONLY|os.O_CREATE|os.O_EXCL|syscall.O_NOFOLLOW, 0o600)
	if err != nil {
		return Result{}, errExport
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
		return Result{}, errExport
	}
	if err := readBack(part, files); err != nil { // every file again, from the disk, against what the manifest will say
		return Result{}, errExport
	}
	if err := os.Rename(part, final); err != nil {
		return Result{}, errExport
	}
	ok = true
	h := sha256.Sum256(raw)
	return Result{Dir: final, Stamp: stamp, Manifest: hex.EncodeToString(h[:]), Files: len(files), Bytes: total}, nil
}

// readBack re-reads the files of a finished archive: each must be a regular file of the listed size and SHA-256 and the folder must hold those and the manifest and nothing else.
func readBack(dir string, files []fileEntry) error {
	want := map[string]bool{"manifest.json": true}
	for _, f := range files {
		want[f.Name] = true
		p := filepath.Join(dir, f.Name)
		i, err := os.Lstat(p)
		if err != nil || !i.Mode().IsRegular() || i.Size() != f.Size {
			return errExport
		}
		fh, err := os.Open(p)
		if err != nil {
			return errExport
		}
		h := sha256.New()
		_, err = io.Copy(h, fh)
		_ = fh.Close()
		if err != nil || hex.EncodeToString(h.Sum(nil)) != f.Sha256 {
			return errExport
		}
	}
	es, err := os.ReadDir(dir)
	if err != nil || len(es) != len(want) {
		return errExport
	}
	for _, e := range es {
		if !want[e.Name()] {
			return errExport
		}
	}
	return nil
}
