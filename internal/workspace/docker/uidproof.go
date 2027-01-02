package docker

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"path/filepath"

	"github.com/nevzatcirak/cirak/internal/workspace"
)

// D256 (TRIAL-FIX-8): Cirak in a container cannot read the daemon's /proc/<pid>/uid_map, so the operator states the map (workspace.docker.uid_map) and the provider PROVES it on the first
// workspace that starts: the container's own user makes a file in /work, and the owner the host file has must be the uid the map says (ContainerUID). A map that is not the daemon's refuses the
// start with workspace_uid_map, the workspace is stopped, and the proof is tried again at the next start; one that passes is not asked again until the Bridge restarts. The file is the
// Bridge's to remove (the directory's access list names the Bridge), and a proof that cannot remove it says nothing more than it could not.
func (p *Provider) proveStatedUIDMap(ctx context.Context, id workspace.ID) error {
	if !p.cfg.UIDMapStated || p.uidProven.Load() {
		return nil
	}
	want, err := p.containerUIDFor(ctx, id)
	if err != nil {
		return err
	}
	var rb [8]byte
	if _, err := rand.Read(rb[:]); err != nil {
		return fail(err)
	}
	name := ".cirak-uid-proof-" + hex.EncodeToString(rb[:])
	pctx, cancel := context.WithTimeout(ctx, callTimeout)
	defer cancel()
	made := p.probeOne(pctx, id, []string{"/bin/sh", "-c", ": > " + containerWork + "/" + name})
	host := filepath.Join(p.cfg.StateDir, string(id), "work", name)
	fi, serr := p.cfg.FS.Lstat(host)
	if serr == nil {
		_ = p.cfg.FS.RemoveAll(host) // the Bridge's own directory, a file the container's user made: taken away whatever it said
	}
	if made != nil || serr != nil {
		return errUserNotMapped() // the container's user could not make the file the map is judged by: the map is not shown to be the daemon's
	}
	if fi.UID != want {
		return errUserNotMapped()
	}
	p.uidProven.Store(true)
	return nil
}
