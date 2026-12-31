package docker

import (
	"context"
	"errors"
	"io/fs"
	"net/http"
	"path/filepath"
	"time"

	"github.com/nevzatcirak/cirak/internal/workspace"
	"github.com/nevzatcirak/cirak/internal/workspace/wsrun"
)

// WS-CLEAN (task #1913, ADR-038 A12): what a workspace's tools made is removed by the workspace's own uid when the Bridge's uid cannot remove it. The Bridge is only a named entry
// of the lists of the directories the container writes; a tool that makes a directory 0755 (or Go's module cache, 0555 and 0444) leaves that entry a mask of r-x, so neither
// ClearCache nor the delete of a workspace can empty it, and gigabytes stay on a disk that is short of them. The owner can always make its own directory writable again.
//
// The cleaner is a short-lived container of the workspace's own image and user, made only after the Bridge's own removal failed: its one command is `cirak-ws-run clean <word>` from
// the read-only parts volume, it has no network, no environment, no secret, no profile and no capability, a read-only root file system and no-new-privileges, and the only things
// it can write are the directories to empty, each one mounted at /clean/<name>. It is bounded in time; whatever happens it is removed. Fake daemon only.

// CleanerName is the name of a workspace's cleaner container.
func CleanerName(id workspace.ID) string { return "cirak-clean-" + string(id) }

// defaultCleanTimeout bounds one cleaner run (create, start, the clean itself, the wait); a cleaner that has not ended by then is stopped and removed, and the call is a storage
// failure.
const defaultCleanTimeout = 10 * time.Minute

// BuildCleanBody is the cleaner's create body. dirs are the directories to empty, by their name under `<state_dir>/<id>/` (each must be one of workDirs).
func BuildCleanBody(id workspace.ID, bridgeID, stateDir, image, user, appsDir, word string, dirs []string) ContainerBody {
	m := []mount{{Type: "bind", Source: appsDir, Target: AppsMount, ReadOnly: true}}
	for _, d := range dirs {
		m = append(m, mount{Type: "bind", Source: filepath.Join(stateDir, string(id), d), Target: wsrun.CleanMount + "/" + d})
	}
	return ContainerBody{
		Image:      image,
		User:       user,
		Labels:     map[string]string{"cirak.workspace": string(id), "cirak.bridge": bridgeID, "cirak.role": "clean"},
		Env:        []string{},
		Cmd:        []string{WrapperPath, wsrun.CleanCommand, word},
		Entrypoint: noEntrypoint(),
		HostConfig: hostConfig{
			NetworkMode: "none", CapDrop: []string{"ALL"}, ReadonlyRootfs: true, SecurityOpt: []string{"no-new-privileges"},
			PidsLimit: 32, Memory: 256 << 20, NanoCpus: 1_000_000_000, RestartPolicy: restartPolicy{Name: "no"}, Mounts: m,
			LogConfig: &logConfig{Type: "json-file", Config: map[string]string{"max-size": "64k", "max-file": "1"}},
		},
	}
}

// cleanDirs are the directories of workDirs that exist under `<state_dir>/<id>/` as the Bridge pinned them: a real directory of the Bridge's own (a link, another owner or anything
// else is never mounted into a cleaner).
func (p *Provider) cleanDirs(id workspace.ID, want []string) []string {
	var out []string
	for _, d := range want {
		i, err := p.cfg.FS.Lstat(filepath.Join(p.cfg.StateDir, string(id), d))
		if err != nil || i.Mode&fs.ModeSymlink != 0 || !i.Mode.IsDir() || i.UID != p.cfg.BridgeUID {
			continue
		}
		out = append(out, d)
	}
	return out
}

// pinnedForRead is true when the directories a helper reads are as the Bridge pinned them: every name of need exists as cleanDirs describes it, and a name of may (a directory the helper does
// not read, FIX-OLD-REMOVE) is either ABSENT (a workspace made before the download cache has no cache) or as pinned. One that exists and is a link, a file or another owner's refuses.
func (p *Provider) pinnedForRead(id workspace.ID, need, may []string) bool {
	if len(p.cleanDirs(id, need)) != len(need) {
		return false
	}
	for _, d := range may {
		if _, err := p.cfg.FS.Lstat(filepath.Join(p.cfg.StateDir, string(id), d)); errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if len(p.cleanDirs(id, []string{d})) != 1 {
			return false
		}
	}
	return true
}

// runCleaner empties dirs (names under `<state_dir>/<id>/`) as the workspace's own uid. The template names the image; the user is the image's, as the workspace's container has it.
// No parts volume, a user that is not a numeric non-root one, or nothing to empty: a storage failure, nothing made. An old wrapper (no `clean`: exit 125) is wrapper_old.
func (p *Provider) runCleaner(ctx context.Context, id workspace.ID, word string, dirs []string) error {
	storage := &workspace.Error{Code: workspace.CodeUpstream, Reason: workspace.ReasonStorage}
	if p.cfg.AppsDir == "" || len(dirs) == 0 {
		return storage
	}
	r, err := p.known(ctx, id)
	if err != nil {
		return err
	}
	tpl, ok := p.cfg.Templates.Lookup(r.Template)
	if !ok {
		return storage
	}
	user, err := p.imageUserFor(ctx, id)
	if err != nil {
		return err
	}
	if !imageUser.MatchString(user) {
		return storage
	}
	timeout := p.cfg.CleanTimeout
	if timeout <= 0 {
		timeout = defaultCleanTimeout
	}
	code, err := p.runHelper(ctx, id, CleanerName(id), "clean", BuildCleanBody(id, p.cfg.BridgeID, p.cfg.StateDir, tpl.Image, user, p.cfg.AppsDir, word, dirs), timeout, p.cfg.CleanPoll)
	if err != nil {
		return err
	}
	switch code {
	case 0:
		return nil
	case 125:
		return &workspace.Error{Code: workspace.CodeUpstream, Reason: workspace.ReasonWrapperOld}
	default:
		return storage
	}
}

// runHelper runs one short-lived helper container of this workspace (role "clean" or "export") to its end and returns the exit code it ended with. A container of that name that is not
// this Bridge's helper of that role for this workspace is refused and never removed; whatever happens after the create, the helper is stopped and removed; a helper that has not ended
// within timeout is a storage failure (the deferred stop and delete end it).
func (p *Provider) runHelper(ctx context.Context, id workspace.ID, name, role string, body ContainerBody, timeout, poll time.Duration) (int, error) {
	storage := &workspace.Error{Code: workspace.CodeUpstream, Reason: workspace.ReasonStorage}
	cctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	if err := p.removeStaleHelper(cctx, id, name, role); err != nil {
		return 0, err
	}
	if err := p.eng.CreateContainer(cctx, name, body); err != nil {
		return 0, fail(err) // nothing was made by this call, so nothing of that name is removed (review #1921 P3-1): a container of that name is someone else's
	}
	defer func() { // whatever happened after the create, the helper goes, on a context of its own
		rc, done := context.WithTimeout(context.Background(), 15*time.Second)
		_ = p.eng.StopContainer(rc, name)
		_ = p.eng.DeleteContainer(rc, name)
		done()
	}()
	if err := p.eng.StartContainer(cctx, name); err != nil {
		return 0, fail(err)
	}
	if poll <= 0 {
		poll = 250 * time.Millisecond
	}
	for {
		c, err := p.eng.InspectContainer(cctx, name)
		if err != nil {
			if cctx.Err() != nil {
				return 0, storage
			}
			return 0, fail(err)
		}
		if c.State.Status == "exited" || c.State.Status == "dead" {
			return c.State.ExitCode, nil
		}
		select {
		case <-cctx.Done():
			return 0, storage // the bound
		case <-time.After(poll):
		}
	}
}

// removeStaleHelper removes a helper (role "clean" or "export") of this workspace that an earlier run left (a crash between its create and its delete). A container of that name that is not this Bridge's
// cleaner of this workspace is refused, never removed.
func (p *Provider) removeStaleHelper(ctx context.Context, id workspace.ID, name, role string) error {
	c, err := p.eng.InspectContainer(ctx, name)
	if err != nil {
		if status(err) == http.StatusNotFound {
			return nil
		}
		return fail(err)
	}
	l := c.Config.Labels
	if l["cirak.role"] != role || l["cirak.workspace"] != string(id) || l["cirak.bridge"] != p.cfg.BridgeID {
		return refuseOwnership()
	}
	_ = p.eng.StopContainer(ctx, name)
	if err := p.eng.DeleteContainer(ctx, name); err != nil && status(err) != http.StatusNotFound {
		return fail(err)
	}
	return nil
}

// imageUserFor is the user of a workspace's image: kept from the create, or read again from its template's image after a restart of the Bridge.
func (p *Provider) imageUserFor(ctx context.Context, id workspace.ID) (string, error) {
	p.cuidMu.Lock()
	user, ok := p.cuser[id]
	p.cuidMu.Unlock()
	if ok {
		return user, nil
	}
	r, err := p.known(ctx, id)
	if err != nil {
		return "", err
	}
	tpl, found := p.cfg.Templates.Lookup(r.Template)
	if !found {
		return "", &workspace.Error{Code: workspace.CodeForbidden, Reason: workspace.ReasonUnknown}
	}
	img, err := p.eng.InspectImage(ctx, tpl.Image)
	if err != nil {
		if status(err) == http.StatusNotFound {
			return "", &workspace.Error{Code: workspace.CodeUpstream, Reason: workspace.ReasonImage}
		}
		return "", fail(err)
	}
	p.setImageUser(id, img.Config.User)
	return img.Config.User, nil
}
