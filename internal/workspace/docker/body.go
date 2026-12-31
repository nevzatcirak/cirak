package docker

import (
	"path/filepath"
	"strconv"
	"strings"

	"github.com/nevzatcirak/cirak/internal/workspace"
	"github.com/nevzatcirak/cirak/internal/workspace/wsrun"
)

// ContainerBody is the create body of ADR-038 7.3, and nothing else: the struct has no field for a port, a device, a capability to add, a privileged flag, a network mode other
// than the workspace's own, a PID or user namespace, an extra security option or a bind list, so a body cannot carry them. The default seccomp profile stays on (no SecurityOpt);
// `no-new-privileges` is added once U5 is settled.
type ContainerBody struct {
	Image  string            `json:"Image"`
	User   string            `json:"User"`
	Labels map[string]string `json:"Labels"`
	Env    []string          `json:"Env,omitempty"`
	Cmd    []string          `json:"Cmd,omitempty"`
	// Entrypoint is set only to the EMPTY list: an image's own ENTRYPOINT must not wrap the main process the provider names (IDLE-MAIN). nil leaves the field out of the body.
	Entrypoint *[]string  `json:"Entrypoint,omitempty"`
	HostConfig hostConfig `json:"HostConfig"`
}

type hostConfig struct {
	NetworkMode    string            `json:"NetworkMode"`
	CapDrop        []string          `json:"CapDrop"`
	ReadonlyRootfs bool              `json:"ReadonlyRootfs"`
	Tmpfs          map[string]string `json:"Tmpfs"`
	PidsLimit      int               `json:"PidsLimit"`
	Memory         int64             `json:"Memory"`
	MemorySwap     int64             `json:"MemorySwap"` // = Memory (LIMITS-1, D139 DQ-8): no swap above the limit, so a later raise is not held by a daemon's default swap
	NanoCpus       int64             `json:"NanoCpus"`
	RestartPolicy  restartPolicy     `json:"RestartPolicy"`
	Mounts         []mount           `json:"Mounts"`
	LogConfig      *logConfig        `json:"LogConfig,omitempty"`
	SecurityOpt    []string          `json:"SecurityOpt,omitempty"` // only for a template with rights "work" (WS-WRITE): no-new-privileges
}

// logConfig bounds a container's log (EGRESS-CLAUDE review P2-1): the proxy logs one line per refused CONNECT and nothing else reads it.
type logConfig struct {
	Type   string            `json:"Type"`
	Config map[string]string `json:"Config,omitempty"`
}

type restartPolicy struct {
	Name string `json:"Name"`
}

type mount struct {
	Type          string         `json:"Type"`
	Source        string         `json:"Source"`
	Target        string         `json:"Target"`
	ReadOnly      bool           `json:"ReadOnly,omitempty"`
	VolumeOptions *volumeOptions `json:"VolumeOptions,omitempty"` // volume mode only (DF-1b, volumemode.go)
}

// SecretInside reports whether a secret file's host path is a clean absolute path strictly inside the workspace's own directory `<state_dir>/<id>/` (review #1162 F3) and not
// inside (or at) `work/`, `claude/` or `code/`, the directories the container writes to: a link planted there could make the daemon bind another file (review #1164 G1, D72 item 3).
func SecretInside(stateDir string, id workspace.ID, secret string) bool {
	dir := filepath.Join(stateDir, string(id)) + "/"
	if !(filepath.IsAbs(secret) && filepath.Clean(secret) == secret && len(secret) > len(dir) && secret[:len(dir)] == dir) {
		return false
	}
	first, _, _ := strings.Cut(secret[len(dir):], "/")
	return first != "work" && first != "claude" && first != "code" && first != CacheDirName
}

// LabelRights is the label of a container made for a template with rights "work" (WS-WRITE, D119), with that word as its value. A container without it has the read rights.
const LabelRights = "cirak.rights"

// LabelBody is the label that names the revision of the body a container was made with (WS-UPGRADE, ADR-038 A15): BodyRevision is raised by the release that changes the body. A
// container with no such label was made by a release before it (revision 1: up to rc.22). The label is a help for the message ("made by another release"); it decides nothing: what
// a container may do is decided from what the daemon reports of it, as ever.
const LabelBody = "cirak.body"

// LabelParts names the parts (the template's pin, the digest of the tree the Bridge verified) a container was made with. The parts folder is bound by path today, so the path says it;
// a stable path (ADR-038 A15 section 5) would not, and a container must never run parts that the current pin did not verify.
const LabelParts = "cirak.parts"

// BodyRevision is the revision of the body BuildBody makes. 1 = no label (rc.22 and earlier); 2 = rc.23 (the label itself); 3 = the environment of PACKAGE-MANAGER (corepack's registry, Node's proxy switch: a container of revision 2 lacks both, FIX-2785).
const BodyRevision = 3

// ContainerName and NetworkName are the names of a workspace's container and of its internal network.
func ContainerName(id workspace.ID) string { return "cirak-ws-" + string(id) }
func NetworkName(id workspace.ID) string   { return "cirak-ws-" + string(id) }

// BuildBody makes the body of 7.3 from the template's limits. user is the image's own numeric user (never root: the provider checked it); secret is the host path of the
// workspace's `opencode.password` (W3 makes it) and is mounted read-only when it is not empty; the provider refuses a secret that is not SecretInside, so every bind source
// is inside `<state_dir>/<id>/`. appsDir is the host directory of Cirak's parts volume (VP1; empty for a template without apps): it is the one bind source outside `<state_dir>`, and
// it is always read-only.
func BuildBody(t workspace.Template, id workspace.ID, bridgeID, stateDir, user, secret, appsDir string) ContainerBody {
	dir := filepath.Join(stateDir, string(id))
	m := []mount{
		{Type: "bind", Source: filepath.Join(dir, "work"), Target: "/work"},
		{Type: "bind", Source: filepath.Join(dir, "claude"), Target: "/home/ws/.claude"},
		// W4: the pinned settings.json over the config directory's own, read-only: the CLI in the container cannot change its own settings
		{Type: "bind", Source: filepath.Join(dir, "claude", "settings.json"), Target: "/home/ws/.claude/settings.json", ReadOnly: true},
		// D133: the global git configuration of the workspace (the safe.directory of /work, a fallback author), read-only like the settings: GIT_CONFIG_GLOBAL names it
		{Type: "bind", Source: filepath.Join(dir, "claude", gitConfigFile), Target: GitConfigPath, ReadOnly: true},
		// HOME-CACHE (D124): what the workspace downloads survives the container; one fixed path, never inside /work, this workspace's own directory
		{Type: "bind", Source: CacheDir(stateDir, id), Target: ContainerCache},
	}
	if secret != "" {
		m = append(m, mount{Type: "bind", Source: secret, Target: "/run/secrets/opencode", ReadOnly: true})
	}
	if t.Apps.CodeServer {
		// CS2: code-server's settings, extensions and state survive a restart of the container, in the workspace's own directory; nothing is preinstalled in it
		m = append(m, mount{Type: "bind", Source: filepath.Join(dir, "code"), Target: wsrun.CodeDataDir})
	}
	if appsDir != "" {
		// VP1: Cirak's parts, read-only at a fixed path: a workspace can never write the volume, and any image works
		m = append(m, mount{Type: "bind", Source: appsDir, Target: AppsMount, ReadOnly: true})
	}
	labels := map[string]string{"cirak.workspace": string(id), "cirak.bridge": bridgeID, LabelBody: strconv.Itoa(BodyRevision)}
	if t.Apps.Volume != "" && appsDir != "" {
		labels[LabelParts] = t.Apps.Volume
	}
	var secOpt []string
	if t.Writes() {
		// WS-WRITE (D119): the rights a workspace is made with are on the container itself, which cannot be changed afterwards; the container is the boundary of such a run, so it
		// also gets no-new-privileges (a workspace made without the label never has these rights, whatever its template says later)
		labels[LabelRights] = workspace.RightsWork
		secOpt = []string{"no-new-privileges"}
	}
	body := ContainerBody{
		Image:  t.Image,
		User:   user,
		Labels: labels,
		Env:    CacheEnv(), // HOME-CACHE: the tools write below the cache mount (a root file system that is read-only gives them nowhere else)
		HostConfig: hostConfig{
			NetworkMode: NetworkName(id), CapDrop: []string{"ALL"}, ReadonlyRootfs: true, Tmpfs: map[string]string{"/tmp": WorkTmpfsOptions},
			PidsLimit: t.PIDs, Memory: int64(t.MemoryMiB) << 20, MemorySwap: int64(t.MemoryMiB) << 20, NanoCpus: int64(t.CPUs) * 1_000_000_000, RestartPolicy: restartPolicy{Name: "no"}, Mounts: m, SecurityOpt: secOpt,
		},
	}
	if appsDir != "" {
		// IDLE-MAIN (D118): the container's main process is the wrapper's `idle` from the volume, never the image's own command (a Debian image's `bash` ends at once without a terminal)
		// and never its ENTRYPOINT: the provider names the process, so no image has to.
		body.Cmd, body.Entrypoint = []string{WrapperPath, wsrun.IdleCommand}, noEntrypoint()
	}
	return body
}

// noEntrypoint is the empty entrypoint list: a body that sets it and a Cmd runs exactly that Cmd.
func noEntrypoint() *[]string { return &[]string{} }
