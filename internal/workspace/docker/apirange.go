package docker

import (
	"context"
	"net"
	"regexp"
	"strconv"
	"strings"

	"github.com/nevzatcirak/cirak/internal/workspace"
)

// APIRange is a daemon's Engine API range as its GET /version says it: MinAPIVersion and ApiVersion, "major.minor" without the "v" (task #1755).
type APIRange struct{ Min, Max string }

var reAPINumber = regexp.MustCompile(`^[0-9]{1,3}\.[0-9]{1,3}$`)

// apiNumber reads "major.minor" as one comparable number (1.9 is below 1.44, which is below 1.100); anything else is not a version.
func apiNumber(v string) (int, bool) {
	if !reAPINumber.MatchString(v) {
		return 0, false
	}
	major, minor, _ := strings.Cut(v, ".")
	a, _ := strconv.Atoi(major)
	b, _ := strconv.Atoi(minor)
	return a*1000 + b, true
}

// Check is nil when the range includes APIVersion, else the closed refusal that names the side: the daemon's newest version is older (Docker 24 and older) or its oldest
// is newer (a Docker that dropped v1.44). A range that cannot be read is too old: it is never accepted.
func (r APIRange) Check() error {
	want, _ := apiNumber(strings.TrimPrefix(APIVersion, "v"))
	max, okMax := apiNumber(r.Max)
	min, okMin := apiNumber(r.Min)
	switch {
	case !okMax || !okMin || max < want:
		return &workspace.Error{Code: workspace.CodeForbidden, Reason: workspace.ReasonDaemonAPITooOld}
	case min > want:
		return &workspace.Error{Code: workspace.CodeForbidden, Reason: workspace.ReasonDaemonAPITooNew}
	}
	return nil
}

// peerCheck is the check of every new connection to the daemon: the other end is the socket's owner, never root, never the Bridge (a rootful daemon behind the path would
// be root). peer nil is the real one (SO_PEERCRED).
func peerCheck(peer func(net.Conn) (uint32, error), bridgeUID, owner uint32) func(net.Conn) error {
	if peer == nil {
		peer = OSPeerUID
	}
	return func(c net.Conn) error {
		uid, err := peer(c)
		if err != nil || uid == 0 || uid == bridgeUID || uid != owner {
			return refuseSocket()
		}
		return nil
	}
}

// DaemonRange reads the API range of the daemon behind socket with the provider's own checks: the socket's (CheckSocketOwner: not root's, not the Bridge's, not reachable
// by others, no link in its path), the peer of the connection, then the one call GET /version. It is the probe of `cirak config check --daemon-socket` and sends nothing else.
func DaemonRange(ctx context.Context, fs FS, socket string, bridgeUID uint32, peer func(net.Conn) (uint32, error)) (APIRange, error) {
	owner, err := checkSocketOwner(fs, socket, bridgeUID)
	if err != nil {
		return APIRange{}, err
	}
	return NewEngine(socket, peerCheck(peer, bridgeUID, owner)).Version(ctx)
}
