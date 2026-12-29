package docker

import (
	"errors"
	"net"
	"strings"
)

// DOCKER-1b / DF-1b (task #2501, ADR-038 A17 2.2a): volume mode, for a daemon that runs as root (ordinary Docker, Docker Desktop). On such a daemon a bind source is a path of the HOST the
// daemon resolves, and a filter in front of it can only look at a string; so no path of the host is named at all. The state tree is one named volume, mounted in the Bridge's container (it
// writes and reads there) and in a workspace's containers by `Type: volume` with the path inside the volume as `VolumeOptions.Subpath`; Cirak's parts are another volume, read-only. The
// Engine API version is v1.45, the first that has `Subpath` (Docker Engine 26.0).

// APIVersionVolume is the Engine API version of volume mode.
const APIVersionVolume = "v1.45"

// VolumeMode says which volumes the state tree and the parts are, and which host paths they stand for in the provider's own bodies (which still name the paths of the state tree: the Bridge
// reads and writes them through its own mount of the volume).
type VolumeMode struct {
	StateDir    string // the path of the state tree in the Bridge's container (and in the bodies the provider builds)
	StateVolume string // the named volume that holds it
	AppsDir     string // the path of the parts directory ("" for none)
	AppsVolume  string // the named volume that holds the parts
}

// volumeOptions is set only for a volume mount of volume mode: the path inside the volume. A bind mount never has it, and its JSON is the one of before.
type volumeOptions struct {
	Subpath string `json:"Subpath"`
}

// VolumeDaemonUID is the uid the Bridge's directory lists name as "the daemon's user" in volume mode. The real daemon runs as root and reads the volume whatever a list says, so the entry is
// never what lets it in; the uid is only a name that is not root's, not the Bridge's and not a container user's (a container user is from 65536), so that every check of the plane that
// wants a named daemon user (the state directory's mode and list, the workspace directories' lists) holds unchanged.
const VolumeDaemonUID = 65534

var errVolumeSource = errors.New("a bind source that is not in a volume of the volume mode")

// rewrite is the body with every bind of the provider turned into a mount of a volume: a source inside the state tree is the state volume with the rest of the path as Subpath; the parts
// directory is the parts volume, whole and read-only. Any other source (a path outside both, a relative or unclean one, one with a NUL) and any mount that is not a bind is an error: the
// body is not sent. The body of the caller is not changed.
func (v VolumeMode) rewrite(b ContainerBody) (ContainerBody, error) {
	out := b
	out.HostConfig.Mounts = make([]mount, 0, len(b.HostConfig.Mounts))
	for _, m := range b.HostConfig.Mounts {
		if m.Type != "bind" || strings.ContainsRune(m.Source, 0) {
			return ContainerBody{}, errVolumeSource
		}
		switch {
		case v.AppsDir != "" && v.AppsVolume != "" && m.Source == v.AppsDir:
			if !m.ReadOnly {
				return ContainerBody{}, errVolumeSource
			}
			out.HostConfig.Mounts = append(out.HostConfig.Mounts, mount{Type: "volume", Source: v.AppsVolume, Target: m.Target, ReadOnly: true})
		case v.StateVolume != "" && strings.HasPrefix(m.Source, v.StateDir+"/"):
			sub := strings.TrimPrefix(m.Source, v.StateDir+"/")
			if sub == "" || strings.HasPrefix(sub, "/") || hasDotSegment(sub) {
				return ContainerBody{}, errVolumeSource
			}
			out.HostConfig.Mounts = append(out.HostConfig.Mounts, mount{Type: "volume", Source: v.StateVolume, Target: m.Target, ReadOnly: m.ReadOnly, VolumeOptions: &volumeOptions{Subpath: sub}})
		default:
			return ContainerBody{}, errVolumeSource
		}
	}
	return out, nil
}

func hasDotSegment(p string) bool {
	for _, s := range strings.Split(p, "/") {
		if s == "" || s == "." || s == ".." {
			return true
		}
	}
	return false
}

// NewEngineVolume is NewEngine for volume mode: it speaks API v1.45 and sends every create with its binds turned into volume mounts.
func NewEngineVolume(socket string, check func(net.Conn) error, v VolumeMode) *Engine {
	e := NewEngine(socket, check)
	e.vm = &v
	return e
}

// version is the Engine API version this engine speaks.
func (e *Engine) version() string {
	if e.vm != nil {
		return APIVersionVolume
	}
	return APIVersion
}

// VolumeUIDMap is the uid map of a daemon that does not remap users (a daemon that runs as root, volume mode): a uid inside the container is the same on the host, except the Bridge's own
// uid and root's, which no container user may have (ContainerUID refuses them by the map having no entry for them). The two ranges cover 1 to 2^31-1 less the Bridge's uid.
func VolumeUIDMap(bridgeUID uint32) UIDMapSource {
	return func(string, uint32) ([]IDRange, error) {
		const top = uint64(1)<<31 - 1
		b := uint64(bridgeUID)
		if b < 1 || b > top {
			return []IDRange{{Inside: 1, Outside: 1, Count: top}}, nil
		}
		out := []IDRange{}
		if b > 1 {
			out = append(out, IDRange{Inside: 1, Outside: 1, Count: b - 1})
		}
		return append(out, IDRange{Inside: b + 1, Outside: b + 1, Count: top - b}), nil
	}
}
