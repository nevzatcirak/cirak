package docker

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"time"

	"github.com/nevzatcirak/cirak/internal/workspace"
)

// DOCKER-1 / DF-2 (task #2472, ADR-038 A17 section 2.4): the filtered daemon mode. The Bridge reaches the daemon through the filter's socket and accepts that socket by WHO HOLDS IT (the
// peer credential of every connection must be the socket's owner, as for the rootless daemon) and by WHAT ANSWERS ON IT (the filter's identity request), not by access lists: the filter
// runs as its own uid in another container, so the Bridge has no named entry on its socket. The real daemon's uid, which the state directory's access lists name, is told by the filter.

// FilterIdentityPath is the one path the filter answers itself and never forwards. It has no version prefix and is not on the provider's allowlist (a daemon answers it with its own 404).
const FilterIdentityPath = "/_cirak/filter"

// FilterIdentity is the filter's answer: that it is a filter, whether the daemon behind it is rootless, and the uid that owns the daemon's socket (the daemon's user).
type FilterIdentity struct {
	Filter    bool   `json:"filter"`
	V         int    `json:"v"`
	Rootless  bool   `json:"rootless"`
	DaemonUID uint32 `json:"daemon_uid"`
	// Unreachable says the filter could not ask the daemon behind it (its /info did not answer, or not with a reading): Rootless is then false for a reason that is NOT "the daemon is not rootless" (TRIAL-FIX-4).
	Unreachable bool `json:"unreachable,omitempty"`
	// VolumeMode says the filter is in volume mode (DOCKER-1b): it admits volume mounts and no bind, which is the only way a daemon that runs as root is taken.
	VolumeMode bool `json:"volume_mode"`
}

// CheckFilterSocket is CheckSocket for the filter's socket: the same refusals (a rootful name, a link, not a socket, root's, the Bridge's own, open to others, a directory above that others
// or the group can write or that is anybody's but root's or the socket's owner) and no access list at all. The owner it returns is the filter's uid, the peer of every connection.
func CheckFilterSocket(fs FS, path string, bridgeUID uint32) (uint32, error) {
	if path == "/var/run/docker.sock" || path == "/run/docker.sock" || !filepath.IsAbs(path) || filepath.Clean(path) != path {
		return 0, refuseSocket()
	}
	i, err := fs.Lstat(path)
	if err != nil || i.Mode&os.ModeSymlink != 0 || i.Mode&os.ModeSocket == 0 {
		return 0, refuseSocket()
	}
	if i.UID == 0 || i.UID == bridgeUID || i.Mode.Perm()&0o007 != 0 {
		return 0, refuseSocket()
	}
	for d := filepath.Dir(path); ; d = filepath.Dir(d) {
		p, err := fs.Lstat(d)
		if err != nil || p.Mode&os.ModeSymlink != 0 || !p.Mode.IsDir() || p.Mode.Perm()&0o022 != 0 || (p.UID != 0 && p.UID != i.UID) {
			return 0, refuseSocket()
		}
		if d == "/" {
			break
		}
	}
	return i.UID, nil
}

// FilterIdentity asks the peer of the engine's socket who it is. The answer is bounded and strict; anything that is not exactly a filter's identity is an error.
func (e *Engine) FilterIdentity(ctx context.Context) (FilterIdentity, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://daemon"+FilterIdentityPath, nil)
	if err != nil {
		return FilterIdentity{}, err
	}
	resp, err := e.c.Do(req)
	if err != nil {
		return FilterIdentity{}, refuseSocket()
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, 4096))
	if err != nil || resp.StatusCode != http.StatusOK {
		return FilterIdentity{}, refuseSocket()
	}
	var id FilterIdentity
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	if dec.Decode(&id) != nil || dec.More() || !id.Filter || id.V != 1 {
		return FilterIdentity{}, refuseSocket()
	}
	return id, nil
}

// ResolveFilteredDaemon is ResolveFilteredDaemonMode for the bind mode (a rootless daemon whose uid is the operator's).
func ResolveFilteredDaemon(ctx context.Context, fs FS, socket string, bridgeUID, configured uint32, peer func(net.Conn) (uint32, error)) (daemon, filter uint32, err error) {
	return ResolveFilteredDaemonMode(ctx, fs, socket, bridgeUID, configured, peer, false)
}

// ResolveFilteredDaemonMode is the whole check of a filtered daemon: the socket's file (CheckFilterSocket), the peer of the connection (the socket's owner, never root or the Bridge), the
// identity request, and what it says. The mode must be the same on both sides (the filter's volume_mode is the Bridge's volume). In the bind mode the daemon is rootless and its uid is the
// operator's (D189, DQ-R2482-1: workspace.docker.daemon_uid, `configured`), never the filter's own word: it must not be root's, the Bridge's or the filter's, and what the filter reports must be
// the same number, or the daemon behind the socket is not the one the operator named. In volume mode no uid is configured (a daemon that runs as root has none to name, and no path of the
// host is bound): the daemon is taken rootless (a user that is neither the Bridge nor the filter) or root (uid 0), and the uid returned is 0, which the caller replaces by VolumeDaemonUID.
// It returns the daemon's uid and the filter's.
func ResolveFilteredDaemonMode(ctx context.Context, fs FS, socket string, bridgeUID, configured uint32, peer func(net.Conn) (uint32, error), volume bool) (daemon, filter uint32, err error) {
	filter, err = CheckFilterSocket(fs, socket, bridgeUID)
	if err != nil {
		return 0, 0, err
	}
	if !volume && (configured == 0 || configured == bridgeUID || configured == filter) { // the filter's uid is the socket's owner and is not the daemon's (ADR-038 A17 2.4: two uids)
		return 0, 0, refuseSocket()
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	id, err := NewEngine(socket, peerCheck(peer, bridgeUID, filter)).FilterIdentity(ctx)
	if err != nil {
		return 0, 0, err
	}
	if id.VolumeMode != volume {
		return 0, 0, refuseSocket() // the two ends are not in the same mode: nothing would work, and a bind filter must not be taken for a volume one
	}
	if id.Unreachable { // the filter could not ask: that is not "not rootless", and the sentence the caller adds names the socket. In volume mode too (FIX-3109 P3-3135): "could not ask" is not "is root's"
		return 0, 0, &workspace.Error{Code: workspace.CodeForbidden, Reason: workspace.ReasonDaemonUnreachable}
	}
	if volume {
		if id.Rootless && (id.DaemonUID == 0 || id.DaemonUID == bridgeUID || id.DaemonUID == filter) || !id.Rootless && id.DaemonUID != 0 { // a root daemon says 0; a rootless one a user of its own
			return 0, 0, refuseSocket()
		}
		return 0, filter, nil
	}
	if !id.Rootless {
		return 0, 0, &workspace.Error{Code: workspace.CodeForbidden, Reason: workspace.ReasonDaemonNotRootless}
	}
	if id.DaemonUID != configured { // the filter's word is a cross-check, not the source
		return 0, 0, refuseSocket()
	}
	return configured, filter, nil
}
