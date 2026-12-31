package docker

import (
	"archive/tar"
	"bytes"
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/nevzatcirak/cirak/internal/workspace"
	"github.com/nevzatcirak/cirak/internal/workspace/wslife"
	"github.com/nevzatcirak/cirak/internal/workspace/wsrun"
)

// WS-DELETE-2 (task #2049, ADR-038 A14 slice 2): the export source. A stopped workspace's work tree is read by git INSIDE a short-lived helper container of the workspace's own image and
// uid (never by a Bridge-host git over the files of an agent: ADR-038 6.3, ADR-023 F1): no network, no environment, no capability, a read-only root file system and no-new-privileges,
// the parts volume read-only, the work tree mounted READ-ONLY at /work and one empty directory, writable, at /scratch. Its one command is `cirak-ws-run export <max-bytes>`
// (wsrun/export_linux.go), which writes the bundle, the diff, the untracked files and the stash count there. The Bridge then reads those files (no link followed, each bounded),
// adds the session transcripts from claude/ (read by the Bridge itself: they are JSON lines it never executes), and hands the items to wslife.Export, which hashes, bounds and
// writes the export of 6.3. Fake daemon plus real git (wsrun) here; the real daemon in the real-Docker case.

// ExporterName is the name of a workspace's export container.
func ExporterName(id workspace.ID) string { return "cirak-export-" + string(id) }

// exportScratchDir is the scratch directory's name under the workspace's own directory (FIX-2530: not inside cache/, which an agent writes: a daemon resolving a mount source inside a volume
// follows a link planted there); the Bridge makes it for each export and removes it after.
const exportScratchDir = "export-scratch"

// defaultExportTimeout bounds one export run (create, start, git, the wait); an export that has not ended by then is stopped and removed and the call is a storage failure.
const defaultExportTimeout = 30 * time.Minute

// ExportScratch is the host path of the scratch directory of a workspace's export.
func ExportScratch(stateDir string, id workspace.ID) string {
	return filepath.Join(stateDir, string(id), exportScratchDir)
}

// BuildExportBody is the export container's create body: the parts volume read-only, `<state_dir>/<id>/work` read-only at /work, scratch writable at /scratch.
func BuildExportBody(id workspace.ID, bridgeID, stateDir, image, user, appsDir string, maxBytes int64) ContainerBody {
	return ContainerBody{
		Image:      image,
		User:       user,
		Labels:     map[string]string{"cirak.workspace": string(id), "cirak.bridge": bridgeID, "cirak.role": "export"},
		Env:        []string{},
		Cmd:        []string{WrapperPath, wsrun.ExportCommand, strconv.FormatInt(maxBytes, 10)},
		Entrypoint: noEntrypoint(),
		HostConfig: hostConfig{
			NetworkMode: "none", CapDrop: []string{"ALL"}, ReadonlyRootfs: true, SecurityOpt: []string{"no-new-privileges"},
			Tmpfs:     map[string]string{"/tmp": "rw,noexec,nosuid,nodev,size=64m"},
			PidsLimit: 64, Memory: 512 << 20, NanoCpus: 1_000_000_000, RestartPolicy: restartPolicy{Name: "no"},
			Mounts: []mount{
				{Type: "bind", Source: appsDir, Target: AppsMount, ReadOnly: true},
				{Type: "bind", Source: filepath.Join(stateDir, string(id), "work"), Target: wsrun.ExportWork, ReadOnly: true},
				{Type: "bind", Source: ExportScratch(stateDir, id), Target: wsrun.ExportScratch},
			},
			LogConfig: &logConfig{Type: "json-file", Config: map[string]string{"max-size": "64k", "max-file": "1"}},
		},
	}
}

// ExportSource is the wslife.Source of this provider; maxBytes is artifact_max_bytes (each file the helper writes is cut off at it, and the export's own bound still counts them all).
func (p *Provider) ExportSource(maxBytes int64) wslife.Source { return helperExport{p, maxBytes} }

type helperExport struct {
	p   *Provider
	max int64
}

// Export runs the helper and emits the items. Only a stopped workspace is exported (a running one is changing under the helper's read); a workspace whose pinned directories are not
// as the Bridge made them, one with no parts volume and one whose image has no numeric non-root user are refused as they are for the cleaner.
func (s helperExport) Export(ctx context.Context, id workspace.ID, emit func(wslife.Item) error) (wslife.NotKept, error) {
	p := s.p
	storage := &workspace.Error{Code: workspace.CodeUpstream, Reason: workspace.ReasonStorage}
	if p.cfg.AppsDir == "" || s.max <= 0 {
		return wslife.NotKept{}, storage
	}
	r, err := p.known(ctx, id)
	if err != nil {
		return wslife.NotKept{}, err
	}
	if st, err := p.Status(ctx, id); err != nil || st != workspace.StatusStopped {
		if err != nil {
			return wslife.NotKept{}, err
		}
		return wslife.NotKept{}, &workspace.Error{Code: workspace.CodeForbidden, Reason: workspace.ReasonBusy}
	}
	tpl, ok := p.cfg.Templates.Lookup(r.Template)
	if !ok {
		return wslife.NotKept{}, storage
	}
	if !p.pinnedForRead(id, []string{"work", "claude"}, []string{CacheDirName}) {
		return wslife.NotKept{}, refuseOwnership()
	}
	user, err := p.imageUserFor(ctx, id)
	if err != nil {
		return wslife.NotKept{}, err
	}
	if !imageUser.MatchString(user) {
		return wslife.NotKept{}, storage
	}
	cuid, err := p.containerUIDFor(ctx, id)
	if err != nil {
		return wslife.NotKept{}, err
	}
	scratch := ExportScratch(p.cfg.StateDir, id)
	if err := p.freshScratch(scratch, cuid); err != nil {
		return wslife.NotKept{}, err
	}
	defer func() { _ = p.cfg.FS.RemoveAll(scratch) }() // the files were made 0660 under the Bridge's named entry; what cannot be removed is emptied by the next clear of the cache
	timeout := p.cfg.ExportTimeout
	if timeout <= 0 {
		timeout = defaultExportTimeout
	}
	code, err := p.runHelper(ctx, id, ExporterName(id), "export", BuildExportBody(id, p.cfg.BridgeID, p.cfg.StateDir, tpl.Image, user, p.cfg.AppsDir, s.max), timeout, p.cfg.CleanPoll)
	if err != nil {
		return wslife.NotKept{}, err
	}
	switch code {
	case 0:
	case wsrun.ExitExportOverBound:
		return wslife.NotKept{}, wslife.ErrOverBound
	case wsrun.ExitExportGitIgnoresOverrides:
		return wslife.NotKept{}, &workspace.Error{Code: workspace.CodeForbidden, Reason: workspace.ReasonExportUnverified} // the image's git cannot close what the repository names: no export, nothing removed
	case 125:
		return wslife.NotKept{}, &workspace.Error{Code: workspace.CodeUpstream, Reason: workspace.ReasonWrapperOld}
	case wsrun.ExitExportRepo: // FIX-NO-REPO-REMOVE (#2812): the part that failed, in a closed word, for the person and for the journal
		return wslife.NotKept{}, &workspace.Error{Code: workspace.CodeUpstream, Reason: workspace.ReasonExportRepository}
	case wsrun.ExitExportFiles:
		return wslife.NotKept{}, &workspace.Error{Code: workspace.CodeUpstream, Reason: workspace.ReasonExportFiles}
	case wsrun.ExitExportLists:
		return wslife.NotKept{}, &workspace.Error{Code: workspace.CodeUpstream, Reason: workspace.ReasonExportWriting}
	default:
		return wslife.NotKept{}, storage
	}
	read := p.readExport
	if read == nil {
		read = readExport
	}
	emitFailed := false
	nk, err := read(scratch, filepath.Join(p.cfg.StateDir, string(id), "claude"), s.max, func(it wslife.Item) error {
		e := emit(it)
		if e != nil && !errors.Is(e, wslife.ErrOverBound) && !errors.Is(e, context.Canceled) && !errors.Is(e, context.DeadlineExceeded) {
			emitFailed = true
		}
		return e
	})
	if err != nil && !errors.Is(err, wslife.ErrOverBound) {
		var we *workspace.Error
		if !errors.As(err, &we) && !errors.Is(err, context.Canceled) && !errors.Is(err, context.DeadlineExceeded) {
			if emitFailed || errors.Is(err, errExportFile) || errors.Is(err, fs.ErrNotExist) { // what the helper left, or the artifact directory, could not be read or written
				return wslife.NotKept{}, &workspace.Error{Code: workspace.CodeUpstream, Reason: workspace.ReasonExportWriting}
			}
			return wslife.NotKept{}, storage
		}
	}
	return nk, err
}

// freshScratch makes an empty scratch directory the helper's uid can write: a leftover of an earlier run is removed first.
func (p *Provider) freshScratch(scratch string, cuid uint32) error {
	storage := &workspace.Error{Code: workspace.CodeUpstream, Reason: workspace.ReasonStorage}
	fsys := p.cfg.FS
	if _, err := fsys.Lstat(scratch); err == nil {
		if fsys.RemoveAll(scratch) != nil {
			return storage
		}
	}
	list := WorkDefaultACL(p.cfg.BridgeUID, cuid)
	if fsys.Mkdir(scratch, 0o700) != nil || fsys.SetACL(scratch, false, list) != nil || fsys.SetACL(scratch, true, list) != nil {
		_ = fsys.RemoveAll(scratch)
		return storage
	}
	return nil
}

// readExport reads what the helper wrote under scratch and the transcripts under claudeDir, and emits the items in a fixed order: work.bundle (when there is one), working-tree.diff,
// untracked.tar, transcripts.tar. Nothing is followed: every name is looked up through a root of its directory, a file must be a regular one of a single link, and it is read at most max
// bytes. A helper that wrote something else leaves it unread.
func readExport(scratch, claudeDir string, max int64, emit func(wslife.Item) error) (wslife.NotKept, error) {
	root, err := os.OpenRoot(scratch)
	if err != nil {
		return wslife.NotKept{}, err
	}
	defer root.Close()
	nk, err := readStashes(root)
	if err != nil {
		return wslife.NotKept{}, err
	}
	if nk.Layout, err = readLayout(root); err != nil {
		return wslife.NotKept{}, err
	}
	prefixes, err := readRepos(root)
	if err != nil {
		return wslife.NotKept{}, err
	}
	if nk.Layout != "" { // a work tree with no repository: no repository file at all, only its files
		if len(prefixes) != 1 || prefixes[0] != "" {
			return wslife.NotKept{}, errExportInconsistent // a list of repositories and the word that there is none cannot both be true
		}
		prefixes = nil
	}
	for _, pre := range prefixes {
		for _, base := range []string{wsrun.ExportBundle, wsrun.ExportDiff, wsrun.ExportUntracked, wsrun.ExportRefs} {
			n := pre + base
			f, err := openRegular(root, n, max)
			if errors.Is(err, fs.ErrNotExist) && (base == wsrun.ExportBundle || base == wsrun.ExportRefs) {
				continue // a repository with no ref has no bundle; only the export of one agent has its refs (FIX-2270)
			}
			if err != nil {
				return wslife.NotKept{}, err
			}
			err = emit(wslife.Item{Name: n, Data: f})
			_ = f.Close()
			if err != nil {
				return wslife.NotKept{}, err
			}
		}
	}
	// the files that no repository holds (all of the work tree when there is none)
	switch f, err := openRegular(root, wsrun.ExportFiles, max); {
	case errors.Is(err, fs.ErrNotExist):
		if nk.Layout != "" {
			return wslife.NotKept{}, errExportFile // a work tree with no repository always has its tar, empty or not
		}
	case err != nil:
		return wslife.NotKept{}, err
	default:
		err = emit(wslife.Item{Name: wsrun.ExportFiles, Data: f})
		_ = f.Close()
		if err != nil {
			return wslife.NotKept{}, err
		}
	}
	tr, err := transcriptsTar(claudeDir, max)
	if err != nil {
		return wslife.NotKept{}, &workspace.Error{Code: workspace.CodeUpstream, Reason: workspace.ReasonExportTranscripts}
	}
	if err := emit(wslife.Item{Name: "transcripts.tar", Data: bytes.NewReader(tr)}); err != nil {
		return wslife.NotKept{}, err
	}
	return nk, nil
}

// readRepos is the prefixes of the files of each repository: "" for a work tree that is one repository (layout 1, no list), else "<agent>." for each agent of the helper's list (layout 2, ADR-022 A2 2.1).
// The list is a small regular file of lines of the closed agent-name shape, at most 32 and no name twice; anything else is refused.
func readRepos(root *os.Root) ([]string, error) {
	f, err := openRegular(root, wsrun.ExportRepos, 4<<10)
	if errors.Is(err, fs.ErrNotExist) {
		return []string{""}, nil
	}
	if err != nil {
		return nil, err
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, 4<<10+1))
	if err != nil || len(b) > 4<<10 || len(b) == 0 || b[len(b)-1] != '\n' {
		return nil, errExportFile
	}
	var out []string
	seen := map[string]bool{}
	for _, n := range strings.Split(strings.TrimSuffix(string(b), "\n"), "\n") {
		if !exportAgentName.MatchString(n) || seen[n] || len(out) >= 32 {
			return nil, errExportFile
		}
		seen[n] = true
		out = append(out, n+".")
	}
	return out, nil
}

var exportAgentName = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,31}$`)

// errExportInconsistent is the helper's own contradiction (a list of repositories and the word that there are none): not a file that could not be written, so not `export_failed_writing`
// (FIX-2815, A's P3-3 of #2826); the Bridge says the plain `export_failed`.
var errExportInconsistent = errors.New("docker: the export's layout word and its list of repositories contradict each other")

var errExportFile = errors.New("docker: an export file is not a regular file of one link within its bound")

// openRegular opens name under root without following a link and checks that what it opened is a regular file of one link that is not over max.
func openRegular(root *os.Root, name string, max int64) (*os.File, error) {
	li, err := root.Lstat(name)
	if err != nil {
		return nil, err
	}
	if !li.Mode().IsRegular() {
		return nil, errExportFile
	}
	f, err := root.OpenFile(name, os.O_RDONLY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return nil, err
	}
	fi, err := f.Stat()
	if err != nil || !fi.Mode().IsRegular() || !os.SameFile(li, fi) || fi.Size() > max {
		_ = f.Close()
		return nil, errExportFile
	}
	if st, ok := fi.Sys().(*syscall.Stat_t); !ok || st.Nlink != 1 {
		_ = f.Close()
		return nil, errExportFile
	}
	return f, nil
}

// readLayout reads the helper's word for a work tree that holds no repository: absent is "", the one closed word is it, anything else is refused.
func readLayout(root *os.Root) (string, error) {
	f, err := openRegular(root, wsrun.ExportLayout, 64)
	if errors.Is(err, fs.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, 65))
	if err != nil || string(b) != wsrun.LayoutNoRepository+"\n" {
		return "", errExportFile
	}
	return wslife.LayoutNoRepository, nil
}

func readStashes(root *os.Root) (wslife.NotKept, error) {
	f, err := openRegular(root, wsrun.ExportStashes, 16)
	if err != nil {
		return wslife.NotKept{}, err
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, 17))
	if err != nil {
		return wslife.NotKept{}, err
	}
	s := strings.TrimSuffix(string(b), "\n")
	n, err := strconv.Atoi(s)
	if err != nil || n < 0 || strconv.Itoa(n) != s {
		return wslife.NotKept{}, errExportFile
	}
	return wslife.NotKept{Stashes: n}, nil
}

// transcriptsTar is the session transcripts of the workspace: every regular `*.jsonl` file under claude/projects, by its path under claude/. The tree is walked through a root
// (a link is never followed and never read), and the tar is cut off at max.
func transcriptsTar(claudeDir string, max int64) ([]byte, error) {
	var buf bytes.Buffer
	lw := &boundWriter{w: &buf, left: max}
	tw := tar.NewWriter(lw)
	root, err := os.OpenRoot(claudeDir)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	if _, err := root.Lstat("projects"); err == nil {
		sub, err := root.OpenRoot("projects")
		if err != nil {
			return nil, err
		}
		defer sub.Close()
		err = fs.WalkDir(sub.FS(), ".", func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				if errors.Is(err, fs.ErrNotExist) {
					return nil
				}
				return err
			}
			if d.IsDir() || !d.Type().IsRegular() || !strings.HasSuffix(path, ".jsonl") { // a link, a device or anything else is not a transcript
				return nil
			}
			f, err := openRegularLinks(sub, path, max)
			if err != nil {
				return err
			}
			defer f.Close()
			fi, err := f.Stat()
			if err != nil {
				return err
			}
			if err := tw.WriteHeader(&tar.Header{Name: "projects/" + path, Mode: 0o600, Size: fi.Size(), ModTime: fi.ModTime(), Typeflag: tar.TypeReg}); err != nil {
				return err
			}
			_, err = io.Copy(tw, io.LimitReader(f, fi.Size()))
			return err
		})
		if err != nil {
			if lw.over {
				return nil, wslife.ErrOverBound
			}
			return nil, err
		}
	}
	if err := tw.Close(); err != nil {
		if lw.over {
			return nil, wslife.ErrOverBound
		}
		return nil, err
	}
	return buf.Bytes(), nil
}

// openRegularLinks is openRegular for a transcript: the tree under claude/ is the container's own, so a file there may have more than one link; it is still a regular file opened
// without following a link and within the bound.
func openRegularLinks(root *os.Root, name string, max int64) (*os.File, error) {
	f, err := root.OpenFile(name, os.O_RDONLY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return nil, err
	}
	fi, err := f.Stat()
	if err != nil || !fi.Mode().IsRegular() || fi.Size() > max {
		_ = f.Close()
		return nil, errExportFile
	}
	return f, nil
}

type boundWriter struct {
	w    io.Writer
	left int64
	over bool
}

func (b *boundWriter) Write(p []byte) (int, error) {
	if int64(len(p)) > b.left {
		b.over = true
		return 0, wslife.ErrOverBound
	}
	b.left -= int64(len(p))
	return b.w.Write(p)
}
