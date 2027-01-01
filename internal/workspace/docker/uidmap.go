package docker

import (
	"bufio"
	"bytes"
	"errors"
	"strconv"
	"strings"

	"github.com/nevzatcirak/cirak/internal/workspace"
)

// CONTAINER-UID (task #1763): the user inside a workspace's container is not the daemon's user. In the rootless daemon only the container's uid 0 is the daemon's own user (`cirak-ws`);
// every other uid is a subordinate id of that user: the first id of the range plus the container uid minus one. D103's access lists named the daemon's user only, so the container's
// own user (10001 in the usual image) was "other" on `/work`, `/home/ws/.claude`, `settings.json` and `/run/secrets/*`. The lists now also name that mapped uid, taken from the
// daemon's real mapping and not guessed.

// IDRange is one line of /proc/<pid>/uid_map: `Inside` is the first id in the user namespace, `Outside` the id it is on the host, `Count` how many.
type IDRange struct{ Inside, Outside, Count uint64 }

// UIDMapSource gives the daemon's uid map (the production one reads /proc/<pid>/uid_map of the process that listens on the socket, cmd/cirak). Nil: no workspace can be made.
type UIDMapSource func(socket string, daemonUID uint32) ([]IDRange, error)

// MinMappedUID is the lowest host uid the container's user may map to. A subordinate range starts at 100000 on the usual systems; below 65536 are the host's own accounts, and a
// container user that lands on one of them would own that account's files.
const MinMappedUID = 65536

const maxMapLines = 340 // the kernel's own limit of lines in a map

var errUIDMap = errors.New("docker: the daemon's uid map is not understood")

// ParseUIDMap reads the text of /proc/<pid>/uid_map: lines of three decimal fields, at most 340 of them, no id above 2^32-1, no empty range, no overflow.
func ParseUIDMap(b []byte) ([]IDRange, error) {
	var out []IDRange
	sc := bufio.NewScanner(bytes.NewReader(b))
	for sc.Scan() {
		f := strings.Fields(sc.Text())
		if len(f) != 3 {
			return nil, errUIDMap
		}
		var v [3]uint64
		for i, s := range f {
			n, err := strconv.ParseUint(s, 10, 64)
			if err != nil || strconv.FormatUint(n, 10) != s || n > 0xFFFFFFFF {
				return nil, errUIDMap
			}
			v[i] = n
		}
		if v[2] == 0 || v[0]+v[2] > 1<<32 || v[1]+v[2] > 1<<32 {
			return nil, errUIDMap
		}
		if len(out) >= maxMapLines {
			return nil, errUIDMap
		}
		out = append(out, IDRange{v[0], v[1], v[2]})
	}
	if sc.Err() != nil || len(out) == 0 {
		return nil, errUIDMap
	}
	return out, nil
}

// ParseUIDMapText reads the map as the operator states it in the configuration (D256): the lines of /proc/<pid>/uid_map joined by `;` (`0 1005 1;1 100000 65536`), with the rules of ParseUIDMap.
func ParseUIDMapText(s string) ([]IDRange, error) {
	return ParseUIDMap([]byte(strings.ReplaceAll(s, ";", "\n")))
}

// StatedUIDMap is the UIDMapSource of a map the operator stated (D256): the same ranges for every call, whatever the socket. It is checked against the daemon's uid here: the map must say that the
// daemon's own user is the user of the namespace's id 0 (the line `0 <daemon uid> 1`, or a range that starts with it), or it is not the map of the daemon the operator named.
func StatedUIDMap(text string, daemonUID uint32) (UIDMapSource, error) {
	m, err := ParseUIDMapText(text)
	if err != nil {
		return nil, err
	}
	ok := false
	for _, r := range m {
		if r.Inside == 0 && r.Outside == uint64(daemonUID) {
			ok = true
		}
	}
	if !ok {
		return nil, errors.New("docker: the stated uid map does not map id 0 to the daemon's user")
	}
	return func(string, uint32) ([]IDRange, error) { return m, nil }, nil
}

// ContainerUID is the host uid of the user the image runs as (`10001` or `10001:10001`, never root), through the daemon's own map. It is refused when the user is not mapped, when it
// maps to the Bridge's or the daemon's uid, to root, or to a uid that is a host account (below MinMappedUID), and when the range it sits in contains the Bridge's or the daemon's uid
// (a container user that could be another of them).
func ContainerUID(m []IDRange, user string, bridge, daemon uint32) (uint32, error) {
	if !imageUser.MatchString(user) {
		return 0, errUserNotMapped()
	}
	n, err := strconv.ParseUint(strings.SplitN(user, ":", 2)[0], 10, 64)
	if err != nil || n == 0 {
		return 0, errUserNotMapped()
	}
	for _, r := range m {
		if n < r.Inside || n >= r.Inside+r.Count {
			continue
		}
		host := r.Outside + (n - r.Inside)
		for _, own := range []uint64{0, uint64(bridge), uint64(daemon)} {
			if host == own || own >= r.Outside && own < r.Outside+r.Count && own != 0 {
				return 0, errUserNotMapped()
			}
		}
		if host < MinMappedUID {
			return 0, errUserNotMapped()
		}
		return uint32(host), nil
	}
	return 0, errUserNotMapped()
}

func errUserNotMapped() error {
	return &workspace.Error{Code: workspace.CodeUpstream, Reason: workspace.ReasonUIDMap}
}
