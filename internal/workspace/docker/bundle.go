package docker

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strconv"

	"github.com/nevzatcirak/cirak/internal/workspace"
	"github.com/nevzatcirak/cirak/internal/workspace/wsrun"
)

// PUB-1 (ADR-022 A3, task #2137): the bundle of one agent's branch, made inside an export-style helper (no network, no environment, no capability, read-only root, work tree read-only at /work,
// one scratch directory) whose one command is `cirak-ws-run bundle <agent> <base|-> <max-bytes>`. The Bridge never runs git over the agent's files; it only receives one file.

// BundleOutcome is what the helper said, in the closed words the publish layer maps to its own.
type BundleOutcome int

// The outcomes of Bundle besides a made bundle.
const (
	BundleMade BundleOutcome = iota
	BundleNoRepo
	BundleNoBranch
	BundleNothingNew
	BundleTooBig
	BundleBadBase   // the repository has no such commit as the base named
	BundleLayoutOne // FIX-W25: a workspace of layout 1 (the repository is /work itself), which the bundle does not read
)

// The bundle helper is the workspace's export helper by name and role: the engine's allowlist has no new name, and an export and a bundle of one workspace can never run at once (the second finds the first's container and is refused).

// BuildBundleBody is the bundle container's create body: the export's body with the bundle command.
func BuildBundleBody(id workspace.ID, bridgeID, stateDir, image, user, appsDir, agent, base string, maxBytes int64) ContainerBody {
	b := BuildExportBody(id, bridgeID, stateDir, image, user, appsDir, maxBytes)
	b.Cmd = []string{WrapperPath, wsrun.BundleCommand, agent, base, strconv.FormatInt(maxBytes, 10)}
	return b
}

// Bundle runs the helper over a stopped workspace and, when it made a bundle, calls use with the host path of the one file (a regular file of one link, already checked and within maxBytes);
// the scratch directory is removed when use returns. A running workspace is refused as the export refuses it (workspace_busy): the helper reads a tree that must not change under it.
func (p *Provider) Bundle(ctx context.Context, id workspace.ID, agent, base string, maxBytes int64, use func(path string) error) (BundleOutcome, error) {
	storage := &workspace.Error{Code: workspace.CodeUpstream, Reason: workspace.ReasonStorage}
	if p.cfg.AppsDir == "" || maxBytes <= 0 {
		return 0, storage
	}
	r, err := p.known(ctx, id)
	if err != nil {
		return 0, err
	}
	st, err := p.Status(ctx, id)
	if err != nil {
		return 0, err
	}
	// FREEZE (task #2749): a running workspace is paused for the helper's read and goes on after it; a workspace in any other state, or one the daemon will not pause, is refused as before
	if st != workspace.StatusStopped && st != workspace.StatusRunning {
		return 0, &workspace.Error{Code: workspace.CodeForbidden, Reason: workspace.ReasonBusy}
	}
	tpl, ok := p.cfg.Templates.Lookup(r.Template)
	if !ok {
		return 0, storage
	}
	if dirs := p.cleanDirs(id, []string{"work", "claude", CacheDirName}); len(dirs) != 3 {
		return 0, refuseOwnership()
	}
	user, err := p.imageUserFor(ctx, id)
	if err != nil {
		return 0, err
	}
	if !imageUser.MatchString(user) {
		return 0, storage
	}
	cuid, err := p.containerUIDFor(ctx, id)
	if err != nil {
		return 0, err
	}
	scratch := ExportScratch(p.cfg.StateDir, id)
	if err := p.freshScratch(scratch, cuid); err != nil {
		return 0, err
	}
	defer func() { _ = p.cfg.FS.RemoveAll(scratch) }()
	timeout := p.cfg.ExportTimeout
	if timeout <= 0 {
		timeout = defaultExportTimeout
	}
	var hold *freezeHold
	if st == workspace.StatusRunning { // the last step before the helper: the workspace stays paused only as long as the helper reads
		if hold, err = p.freeze(ctx, id); err != nil {
			return 0, err
		}
		defer hold.release() // whatever happens below, also a panic; release is once-only and uses a context of its own
		if lim := p.freezeLimit(); timeout > lim-lim/8 {
			timeout = lim - lim/8 // the helper ends before the timer would
		}
	}
	code, err := p.runHelper(ctx, id, ExporterName(id), "export", BuildBundleBody(id, p.cfg.BridgeID, p.cfg.StateDir, tpl.Image, user, p.cfg.AppsDir, agent, base, maxBytes), timeout, p.cfg.CleanPoll)
	if hold != nil { // the helper has ended (or failed): the workspace goes on now, before anything of the answer is read
		if n := freezeNoteOf(ctx); n != nil {
			n.Paused, n.Millis = true, hold.held().Milliseconds()
		}
		hold.release()
	}
	if err != nil {
		return 0, err
	}
	switch code {
	case 0:
	case wsrun.ExitBundleNoRepo:
		return BundleNoRepo, nil
	case wsrun.ExitBundleNoBranch:
		return BundleNoBranch, nil
	case wsrun.ExitBundleNothingNew:
		return BundleNothingNew, nil
	case wsrun.ExitBundleBadBase:
		return BundleBadBase, nil
	case wsrun.ExitBundleLayoutOne:
		return BundleLayoutOne, nil
	case wsrun.ExitExportOverBound:
		return BundleTooBig, nil
	case wsrun.ExitExportGitIgnoresOverrides:
		return 0, &workspace.Error{Code: workspace.CodeForbidden, Reason: workspace.ReasonExportUnverified}
	case 125:
		return 0, &workspace.Error{Code: workspace.CodeUpstream, Reason: workspace.ReasonWrapperOld}
	default:
		return 0, storage
	}
	read := scratch
	if p.bundleDir != "" {
		read = p.bundleDir
	}
	root, err := os.OpenRoot(read)
	if err != nil {
		return 0, storage
	}
	defer root.Close()
	f, err := openRegular(root, wsrun.BundleFile, maxBytes)
	if err != nil {
		if errors.Is(err, errExportFile) || errors.Is(err, os.ErrNotExist) {
			return 0, storage
		}
		return 0, storage
	}
	_ = f.Close()
	if ents, err := os.ReadDir(read); err != nil || len(ents) != 1 { // exactly the one file: anything else the helper wrote means it was not the helper
		return 0, storage
	}
	return BundleMade, use(filepath.Join(read, wsrun.BundleFile))
}
