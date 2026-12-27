package docker

import (
	"context"
	"errors"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/nevzatcirak/cirak/internal/workspace"
	"github.com/nevzatcirak/cirak/internal/workspace/wslife"
	"github.com/nevzatcirak/cirak/internal/workspace/wsrun"
)

// ADR-038 slice W6 (sections 6.2, 12; D67 Q2): delete of a provider-created workspace, default off. It accepts only the receipt of this workspace's own dormant export,
// re-verifies that export (hashes, sizes, modes, owner) at delete time, refuses a workspace with stashes, removes the compute (the proxy, then the harness container), the networks
// (egress, then the workspace's) and `<state_dir>/<id>`, in that order, and records the workspace `deleted`. The export is never touched. Fake daemon only.

// DeleteConfig is what turns delete on. ArtifactDir is where the exports are: it is only read, and it must not be, lie inside or contain the state directory (an export is never
// deleted with its workspace).
type DeleteConfig struct {
	ArtifactDir string
}

var (
	stampPattern = regexp.MustCompile(`^[0-9]{8}T[0-9]{6}Z$`)
	shaPattern   = regexp.MustCompile(`^[0-9a-f]{64}$`)
)

// CheckDeleteConfig is checkDeleteConfig for the Bridge's wiring: whether an artifact directory is one the provider would accept (WS-DELETE).
func CheckDeleteConfig(stateDir string, d *DeleteConfig) error { return checkDeleteConfig(stateDir, d) }

func checkDeleteConfig(stateDir string, d *DeleteConfig) error {
	bad := &workspace.Error{Code: workspace.CodeInvalid, Reason: workspace.ReasonInvalidSpec}
	if d.ArtifactDir == "" || !filepath.IsAbs(d.ArtifactDir) || filepath.Clean(d.ArtifactDir) != d.ArtifactDir {
		return bad
	}
	a, s := d.ArtifactDir, filepath.Clean(stateDir)
	if a == s || strings.HasPrefix(a, s+"/") || strings.HasPrefix(s, a+"/") {
		return bad
	}
	return nil
}

func refuse(reason string) error {
	return &workspace.Error{Code: workspace.CodeForbidden, Reason: reason}
}

// DeleteEnabled says whether the provider's delete is configured (an artifact directory it accepted): the removal asks first, so that nothing is stopped, exported or archived to end in
// workspace_delete_off (WS-DELETE, review #1983 P3-2).
func (p *Provider) DeleteEnabled() bool { return p.cfg.Delete != nil }

// Delete removes a dormant workspace the provider created. Default off: without Config.Delete nothing is sent or removed. Every refusal is a closed reason; a failure after the
// first removal leaves the record dormant, and the same call can be repeated (what is already gone is not an error).
func (p *Provider) Delete(ctx context.Context, id workspace.ID, r workspace.Receipt) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if p.cfg.Delete == nil {
		return refuse(workspace.ReasonDeleteOff)
	}
	rec, err := p.known(ctx, id)
	if err != nil {
		return err
	}
	stamp, sha, found := strings.Cut(rec.Receipt, ":")
	if !found || !stampPattern.MatchString(stamp) || !shaPattern.MatchString(sha) || r.ID != id || r.Kind != "docker" || !r.Exported || r.Ref == "" || r.Ref != rec.Receipt {
		return refuse(workspace.ReasonReceipt)
	}
	if rec.Status != workspace.StatusDormant {
		return refuse(workspace.ReasonNotDormant)
	}
	if err := p.verify(ctx); err != nil {
		return err
	}
	oc, err := p.hasProxy(ctx, id) // from the container, not from today's configuration: a proxy left by a removed key still goes (review P2-2)
	if err != nil {
		return err
	}
	names := []string{ContainerName(id)}
	if oc {
		names = []string{ProxyName(id), ContainerName(id)}
	}
	for _, n := range names {
		c, err := p.eng.InspectContainer(ctx, n)
		switch {
		case err != nil && status(err) == http.StatusNotFound:
		case err != nil:
			return fail(err)
		case stateOf(c.State.Status) == workspace.StatusRunning:
			return refuse(workspace.ReasonNotDormant)
		}
	}
	if started, err := p.startedSince(ctx, id, names); err != nil {
		return err
	} else if started {
		return refuse(workspace.ReasonBusy) // FIX-2063: a container was started since the removal began: the export may not hold what it has done, so nothing is deleted
	}
	nk, err := wslife.Verify(filepath.Join(p.cfg.Delete.ArtifactDir, string(id), stamp), sha)
	if err != nil {
		return refuse(workspace.ReasonExportUnverified)
	}
	if nk.Stashes > 0 {
		return refuse(workspace.ReasonStashes)
	}
	dir := filepath.Join(p.cfg.StateDir, string(id))
	haveDir := false
	switch i, err := p.cfg.FS.Lstat(dir); {
	case err == nil:
		if i.Mode&os.ModeSymlink != 0 || !i.Mode.IsDir() || i.UID != p.cfg.BridgeUID {
			return refuseOwnership() // checked before anything is removed
		}
		haveDir = true
	case errors.Is(err, fs.ErrNotExist):
		// already gone (an earlier attempt removed it): nothing to remove
	default:
		// a permission or I/O error, a path that is not a directory: the directory's owner is not known, so nothing is deleted and nothing is recorded (review #1190 P2-1)
		return &workspace.Error{Code: workspace.CodeUpstream, Reason: workspace.ReasonStorage}
	}
	p.closeForwarder(id) // no way in outlives the workspace: a container that stopped without the Bridge's Stop (OOM, an outside `docker stop`) left its listeners open (review #1426 P3-2)
	p.closeCodeForwarder(id)
	p.codeServerGone(id)
	for _, n := range names {
		if err := p.eng.DeleteContainer(ctx, n); err != nil && status(err) != http.StatusNotFound {
			return fail(err)
		}
	}
	nets := []string{NetworkName(id)}
	if oc {
		nets = []string{EgressNetworkName(id), NetworkName(id)}
	}
	for _, n := range nets {
		if err := p.eng.DeleteNetwork(ctx, n); err != nil && status(err) != http.StatusNotFound {
			return fail(err)
		}
	}
	if haveDir {
		if err := p.cfg.FS.RemoveAll(dir); err != nil {
			// WS-CLEAN (ADR-038 A12): the Bridge's uid could not remove what the workspace's tools made; the workspace's own uid empties the directories its container wrote,
			// and then the Bridge removes the rest. A failure leaves the record dormant, and the same delete can be repeated.
			if cerr := p.runCleaner(ctx, id, wsrun.CleanAll, p.cleanDirs(id, workDirs)); cerr != nil {
				return &workspace.Error{Code: workspace.CodeUpstream, Reason: workspace.ReasonStorage} // the cause (a path, a permission) never leaves
			}
			if err := p.cfg.FS.RemoveAll(dir); err != nil {
				return &workspace.Error{Code: workspace.CodeUpstream, Reason: workspace.ReasonStorage}
			}
		}
	}
	rec.Status, rec.UpdatedAt = workspace.StatusDeleted, p.cfg.Now()
	if err := p.cfg.Registry.Put(ctx, rec); err != nil {
		return fail(err)
	}
	return nil
}
