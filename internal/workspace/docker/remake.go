package docker

import (
	"context"
	"net/http"
	"os"
	"path/filepath"

	"github.com/nevzatcirak/cirak/internal/workspace"
)

// WS-UPGRADE slice 2 (task #2017, ADR-038 A15 section 4): a stopped workspace whose container another release made is re-made at its next start. The replacement is built from the
// record, the current configuration and the template exactly like a create (replacementBody: nothing is copied from the old container, so what the old one looked like decides only whether
// to replace it, never what the new one has), and it is swapped in with three daemon calls in an order that leaves a complete container under a name the next start can decide from at
// every moment. The containers' own names are the marker (there is no field in the record: the daemon's state is the truth, and a record write cannot be atomic with a rename).

// remakeSuffixNew and remakeSuffixOld name the two transitional containers of a replacement.
const (
	remakeSuffixNew = "-new"
	remakeSuffixOld = "-old"
)

// RemakeDone is what Config.OnRemake is told: the closed outcomes of a replacement or of the recovery of one that was cut short.
const (
	RemakeMade      = "remade"        // the old container was replaced by one made like a create
	RemakeForward   = "completed"     // a replacement that a crash had cut short was completed (the new container was complete)
	RemakeBack      = "rolled_back"   // a replacement that a crash had cut short was undone (no complete new container)
	RemakeStrayGone = "stray_removed" // a leftover transitional container of this workspace was removed
)

// RemakeRefusedPrefix starts the outcome of a re-make that was refused with workspace_ownership before anything was made (review #2018 P3-3): the word after it names the check that refused, from the
// closed set of RefusalChecks (a directory of the workspace and what was wrong with it, one of the two pinned files, the secret path), never a path.
const RemakeRefusedPrefix = "refused_"

// refuseAt tells the audit hook which check refused and returns the ownership refusal the start always answered.
func (p *Provider) refuseAt(id workspace.ID, check string) error {
	p.remakeNote(id, RemakeRefusedPrefix+check, false)
	return refuseOwnership()
}

// dirCheck is the word of what is wrong with a directory of the workspace, "" when it is as a re-make needs it (a real directory of the Bridge).
func dirCheck(i FileInfo, err error, owner uint32) string {
	switch {
	case err != nil:
		return "missing"
	case i.Mode&os.ModeSymlink != 0:
		return "link"
	case !i.Mode.IsDir():
		return "not_dir"
	case i.UID != owner:
		return "owner"
	}
	return ""
}

func (p *Provider) remakeNote(id workspace.ID, outcome string, oldParts bool) {
	if p.cfg.OnRemake != nil {
		p.cfg.OnRemake(id, outcome, oldParts)
	}
}

// ours is true for a container this Bridge made for this workspace (the labels the provider puts on every harness container).
func (p *Provider) ours(id workspace.ID, c containerInfo) bool {
	return c.Config.Labels["cirak.workspace"] == string(id) && c.Config.Labels["cirak.bridge"] == p.cfg.BridgeID
}

// peek inspects a container by name: (info, true, nil) when it exists, (_, false, nil) when the daemon says it does not, an error otherwise.
func (p *Provider) peek(ctx context.Context, name string) (containerInfo, bool, error) {
	c, err := p.eng.InspectContainer(ctx, name)
	if err == nil {
		return c, true, nil
	}
	if status(err) == http.StatusNotFound {
		return containerInfo{}, false, nil
	}
	return containerInfo{}, false, fail(err)
}

// dropStray removes a transitional container of this workspace, only when it is this Bridge's own for this workspace and is not running (a running one is left and told as an error).
func (p *Provider) dropStray(ctx context.Context, id workspace.ID, name string, c containerInfo) error {
	if !p.ours(id, c) || stateOf(c.State.Status) == workspace.StatusRunning {
		return refuseOwnership()
	}
	if err := p.eng.DeleteContainer(ctx, name); err != nil && status(err) != http.StatusNotFound {
		return fail(err)
	}
	p.remakeNote(id, RemakeStrayGone, false)
	return nil
}

// settleRemake runs at the start of a workspace, before anything is started. It finishes or undoes a replacement that a crash cut short, and re-makes the container of a stopped work
// workspace that another release made. A running workspace is never touched, and a workspace of read rights, or whose template is gone, is left as it is.
func (p *Provider) settleRemake(ctx context.Context, id workspace.ID, r workspace.Record) error {
	again, err := p.settleOnce(ctx, id, r)
	if err != nil || !again {
		return err
	}
	_, err = p.settleOnce(ctx, id, r) // a recovery put the names right: one more look, in case the container it left is itself one that another release made
	return err
}

// settleOnce is one look at the three names; it says whether it finished or undid a replacement that a crash had cut short.
func (p *Provider) settleOnce(ctx context.Context, id workspace.ID, r workspace.Record) (again bool, err error) {
	tpl, ok := p.cfg.Templates.Lookup(r.Template)
	if !ok || !tpl.Writes() {
		return false, nil
	}
	lim, _ := p.limitsOf(r) // LIMITS-1: the container is pinned to the limits the record says (the template's where it says none), and the replacement is made with them
	main, newName, oldName := ContainerName(id), ContainerName(id)+remakeSuffixNew, ContainerName(id)+remakeSuffixOld
	mc, haveMain, err := p.peek(ctx, main)
	if err != nil {
		return false, err
	}
	nc, haveNew, err := p.peek(ctx, newName)
	if err != nil {
		return false, err
	}
	oc, haveOld, err := p.peek(ctx, oldName)
	if err != nil {
		return false, err
	}
	if !haveMain {
		switch {
		case haveNew && p.ours(id, nc) && p.pinnedWorkBody(id, tpl, lim, nc): // cut short after the old one was renamed away: forward
			if err := p.eng.RenameContainer(ctx, newName, main); err != nil {
				return false, fail(err)
			}
			if haveOld && p.ours(id, oc) {
				if err := p.eng.DeleteContainer(ctx, oldName); err != nil && status(err) != http.StatusNotFound {
					return false, fail(err)
				}
			}
			p.remakeNote(id, RemakeForward, false)
			return true, nil
		case haveOld && p.ours(id, oc): // no complete new one: back
			if err := p.eng.RenameContainer(ctx, oldName, main); err != nil {
				return false, fail(err)
			}
			if haveNew && p.ours(id, nc) && stateOf(nc.State.Status) != workspace.StatusRunning {
				_ = p.eng.DeleteContainer(ctx, newName) // a leftover that is no longer wanted; the next start sees it again if this failed
			}
			p.remakeNote(id, RemakeBack, false)
			return true, nil
		}
		return false, nil // nothing of ours: the start finds no container and says so as it always did
	}
	if stateOf(mc.State.Status) == workspace.StatusRunning {
		return false, nil // never replaced under a run, a terminal or a dev server: only a stopped workspace is re-made
	}
	current := p.pinnedWorkBody(id, tpl, lim, mc)
	if current {
		if haveOld { // cut short after the swap: the old one is what is left
			if err := p.dropStray(ctx, id, oldName, oc); err != nil {
				return false, err
			}
		}
		if haveNew { // a replacement that nobody needs any more
			return false, p.dropStray(ctx, id, newName, nc)
		}
		return false, nil
	}
	if !p.madeByAnotherRelease(id, tpl, lim, mc) {
		return false, nil // somebody else's change: refused by the run as workspace_work_body, never replaced
	}
	if haveOld { // a leftover of an earlier attempt: the main name is the workspace's, so this is not the old one of a swap in progress
		if err := p.dropStray(ctx, id, oldName, oc); err != nil {
			return false, err
		}
	}
	if haveNew && !(p.ours(id, nc) && p.pinnedWorkBody(id, tpl, lim, nc)) { // the replacement of an earlier attempt, but not what this release makes now
		if err := p.dropStray(ctx, id, newName, nc); err != nil {
			return false, err
		}
		haveNew = false
	}
	oldParts := p.partsOld(mc)
	if !haveNew {
		body, err := p.replacementBody(ctx, id, r, tpl)
		if err != nil {
			return false, err
		}
		if err := p.eng.CreateContainer(ctx, newName, body); err != nil {
			if status(err) == http.StatusNotFound {
				err = &workspace.Error{Code: workspace.CodeUpstream, Reason: workspace.ReasonImage}
			}
			return false, fail(err)
		}
	}
	if err := p.eng.RenameContainer(ctx, main, oldName); err != nil {
		return false, fail(err)
	}
	if err := p.eng.RenameContainer(ctx, newName, main); err != nil {
		return false, fail(err) // the next start finds the new one and no main: forward
	}
	if err := p.eng.DeleteContainer(ctx, oldName); err != nil && status(err) != http.StatusNotFound {
		return false, fail(err) // the next start finds a current main and a leftover: removed
	}
	p.remakeNote(id, RemakeMade, oldParts)
	return false, nil
}

// replacementBody is the create body of the workspace's harness container, built the way Create builds it: the image's user, the state directories, the git configuration, the OpenCode
// files and secret, the apps, the profile's files and the proxy and OpenCode decorations. Create itself is not changed; a test holds the two bodies equal.
func (p *Provider) replacementBody(ctx context.Context, id workspace.ID, r workspace.Record, tpl workspace.Template) (ContainerBody, error) {
	img, err := p.eng.InspectImage(ctx, tpl.Image)
	if err != nil {
		if status(err) == http.StatusNotFound {
			return ContainerBody{}, &workspace.Error{Code: workspace.CodeUpstream, Reason: workspace.ReasonImage}
		}
		return ContainerBody{}, fail(err)
	}
	if !imageUser.MatchString(img.Config.User) {
		return ContainerBody{}, &workspace.Error{Code: workspace.CodeUpstream, Reason: workspace.ReasonImageRoot}
	}
	cuid, err := p.containerUIDOf(img.Config.User)
	if err != nil {
		return ContainerBody{}, err
	}
	root := filepath.Join(p.cfg.StateDir, string(id))
	for _, d := range workDirs { // the directories exist as they were made (they hold what the person made and are not pinned again); only the two files of claude/ are made good
		i, err := p.cfg.FS.Lstat(filepath.Join(root, d))
		if w := dirCheck(i, err, p.cfg.BridgeUID); w != "" {
			return ContainerBody{}, p.refuseAt(id, "dir_"+d+"_"+w)
		}
	}
	if check, err := pinFilesAtVol(p.cfg.FS, root, p.cfg.BridgeUID, cuid, p.cfg.Volume != nil); err != nil {
		if check != "" {
			return ContainerBody{}, p.refuseAt(id, check)
		}
		return ContainerBody{}, err
	}
	if err := p.writeGitConfig(id); err != nil {
		return ContainerBody{}, err
	}
	secret := ""
	if p.cfg.SecretPath != nil {
		if s, ok := p.cfg.SecretPath(id); ok {
			if !SecretInside(p.cfg.StateDir, id, s) {
				return ContainerBody{}, p.refuseAt(id, "secret_path")
			}
			secret = s
		}
	}
	useOC := p.cfg.OpenCode != nil && hasHarness(tpl, "opencode")
	if useOC {
		s, err := p.prepareOpenCodeFiles(id, cuid)
		if err != nil {
			return ContainerBody{}, err
		}
		secret = s
	}
	appsDir := ""
	if hasApps(tpl.Apps) {
		appsDir = p.cfg.AppsDir
	}
	lim, _ := p.limitsOf(r)
	body := BuildBody(withLimits(tpl, lim), id, p.cfg.BridgeID, p.cfg.StateDir, img.Config.User, secret, appsDir)
	body.HostConfig.MemorySwap = p.swapFor(body.HostConfig.Memory) // what this daemon stores for it (FIX-2022-2)
	if len(r.ProfileFiles) > 0 {
		body.HostConfig.Mounts = append(body.HostConfig.Mounts, profileMounts(p.cfg.StateDir, id, r.ProfileFiles)...)
	}
	if p.proxyForTemplate(tpl) {
		body = proxyEnv(body, id)
	}
	if useOC {
		body = openCodeBody(body, id, openCodeProgram(tpl))
	}
	return body, nil
}
