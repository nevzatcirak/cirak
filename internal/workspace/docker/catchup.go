package docker

import (
	"context"
	"io"
	"os"
	"syscall"

	"github.com/nevzatcirak/cirak/internal/workspace"
	"github.com/nevzatcirak/cirak/internal/workspace/wsrun"
)

// BRANCH-CATCH-UP (D220): the commits a person made on the published branch go into the agent's copy by a helper of the bundle's kind (no network, no capability, read-only root, no environment) whose
// only difference is that the agent's work tree is writable and the one file in its scratch directory is the bundle the Bridge made from its own clone. The Bridge never runs git over the agent's files.

// CatchUpOutcome is what the helper said.
type CatchUpOutcome int

// The outcomes of CatchUp.
const (
	CatchUpMoved     CatchUpOutcome = iota // the agent's branch moved forward to the tip
	CatchUpOwn                             // the agent has commits of its own since the last publication: the commits wait as refs/remotes/github/<branch>
	CatchUpDirty                           // the tree is not clean (or HEAD is not the branch): the commits wait
	CatchUpNoRepo                          // no repository for the agent
	CatchUpNoBranch                        // no branch cirak/<agent>
	CatchUpBadBase                         // the repository has no such commit as the last published one
	CatchUpBadBundle                       // the bundle is not the one named
	CatchUpLayoutOne                       // never produced by the helper; kept so a caller's switch is closed
)

// BuildCatchUpBody is the catch-up container's create body: the bundle's closed container with the agent's work tree writable and the catch-up command.
func BuildCatchUpBody(id workspace.ID, bridgeID, stateDir, image, user, appsDir, agent, branch, last, tip string) ContainerBody {
	b := BuildExportBody(id, bridgeID, stateDir, image, user, appsDir, 0)
	b.Cmd = []string{WrapperPath, wsrun.CatchUpCommand, agent, branch, last, tip}
	for i := range b.HostConfig.Mounts {
		if b.HostConfig.Mounts[i].Target == wsrun.ExportWork {
			b.HostConfig.Mounts[i].ReadOnly = false
		}
	}
	return b
}

// CatchUp puts the bundle at bundlePath (a regular file of the Bridge's own) into the stopped workspace's repository of the agent through the helper. A running workspace is refused (workspace_not_stopped): the helper
// writes a tree that must not change under it.
func (p *Provider) CatchUp(ctx context.Context, id workspace.ID, agent, branch, last, tip, bundlePath string) (CatchUpOutcome, error) {
	storage := &workspace.Error{Code: workspace.CodeUpstream, Reason: workspace.ReasonStorage}
	if p.cfg.AppsDir == "" {
		return 0, storage
	}
	r, err := p.known(ctx, id)
	if err != nil {
		return 0, err
	}
	// the agent's mark (as the archive of one agent holds it): a door on the workspace's Start, no run of the agent, and the daemon must say the workspace is stopped (workspace_not_stopped)
	end, err := p.BeginAgentArchive(ctx, id, agent)
	if err != nil {
		return 0, err
	}
	defer end()
	tpl, ok := p.cfg.Templates.Lookup(r.Template)
	if !ok {
		return 0, storage
	}
	if !p.pinnedForRead(id, []string{"work", "claude"}, []string{CacheDirName}) {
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
	put := scratch
	if p.bundleDir != "" {
		put = p.bundleDir
	}
	if err := putBundle(put, bundlePath); err != nil {
		return 0, storage
	}
	timeout := p.cfg.ExportTimeout
	if timeout <= 0 {
		timeout = defaultExportTimeout
	}
	code, err := p.runHelper(ctx, id, ExporterName(id), "export", BuildCatchUpBody(id, p.cfg.BridgeID, p.cfg.StateDir, tpl.Image, user, p.cfg.AppsDir, agent, branch, last, tip), timeout, p.cfg.CleanPoll)
	if err != nil {
		return 0, err
	}
	switch code {
	case 0:
		return CatchUpMoved, nil
	case wsrun.ExitCatchUpOwn:
		return CatchUpOwn, nil
	case wsrun.ExitCatchUpDirty:
		return CatchUpDirty, nil
	case wsrun.ExitBundleNoRepo:
		return CatchUpNoRepo, nil
	case wsrun.ExitBundleNoBranch:
		return CatchUpNoBranch, nil
	case wsrun.ExitBundleBadBase:
		return CatchUpBadBase, nil
	case wsrun.ExitCatchUpBadBundle:
		return CatchUpBadBundle, nil
	case wsrun.ExitExportGitIgnoresOverrides:
		return 0, &workspace.Error{Code: workspace.CodeForbidden, Reason: workspace.ReasonExportUnverified}
	case 125:
		return 0, &workspace.Error{Code: workspace.CodeUpstream, Reason: workspace.ReasonWrapperOld}
	}
	return 0, storage
}

// putBundle copies the bundle into dir as the one file the helper reads: a new regular file (never an existing one, never through a link) that the directory's default access list gives to the
// helper's uid. The source is opened without following a link and must be a regular file.
func putBundle(dir, src string) error {
	in, err := os.OpenFile(src, os.O_RDONLY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return err
	}
	defer in.Close()
	if fi, err := in.Stat(); err != nil || !fi.Mode().IsRegular() {
		return os.ErrInvalid
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer root.Close()
	out, err := root.OpenFile(wsrun.BundleFile, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o660)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()
		return err
	}
	return out.Close()
}
