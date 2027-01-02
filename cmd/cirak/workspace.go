package main

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"net"
	"os"
	"path/filepath"
	"strings"

	"github.com/nevzatcirak/cirak/internal/workspace"
	"github.com/nevzatcirak/cirak/internal/workspace/docker"
)

// workspaceDeps is what the docker checks read: the file system (the daemon's socket) and the kernel's TCP tables (who runs the OpenCode server). The host provider reads
// neither.
type workspaceDeps struct {
	fs      docker.FS
	procNet func(string) ([]byte, error)
	// peer answers who is on the other end of the daemon's socket; nil is the real one (SO_PEERCRED). Only a test sets it (WIRE-1p).
	peer func(net.Conn) (uint32, error)
	// appsFS reads the parts directory; nil is the real one. Only a test sets it (the reap-witness test of task #1757 builds the volume in memory).
	appsFS func(dir string) fs.FS
	// uidMap is the daemon's uid map (CONTAINER-UID, #1763); nil is the real one (SO_PEERCRED and /proc/<pid>/uid_map). Only a test sets it.
	uidMap docker.UIDMapSource
	// hostMeminfo reads the kernel's memory total (LIMITS-1); nil is /proc/meminfo. Only a test sets it.
	hostMeminfo func() ([]byte, error)
	// hostDiskTotal reads the size of the state directory's file system (SPLIT-1); nil is statfs. Only a test sets it.
	hostDiskTotal func(dir string) (uint64, error)
	// serviceAccount and clusterEnv are the kubernetes runtime's seams (K8S-6): the directory of the pod's service account (empty: the kubelet's) and the cluster's address variables
	// (nil: the process's environment).
	serviceAccount string
	clusterEnv     map[string]string
}

func prodWorkspaceDeps() workspaceDeps { return workspaceDeps{fs: docker.OSFS(), procNet: prodProcNet} }

// ADR-038 W1 and W2: the workspace settings are validated before any listener opens, and by `cirak config check`, by this one function. The host provider is the
// default and changes nothing. A complete docker configuration is checked in this order: the keys, the templates file, the roots' templates, the daemon's socket (7.1:
// not root's, not the Bridge's own, not reachable by others), the state directory against the overlay directory (review #1146 P3-2: they must be two directories, neither
// inside the other) and the H1 check (a non-host provider is refused while the OpenCode server runs as the Bridge's own uid). A configuration that passes every one is
// accepted (WIRE-1a, task #1508): the Bridge builds the Docker provider from it (workspaceruntime.go) and routes the Claude runs of a workspace's directory to its
// container (workspacerouter.go); OpenCode per workspace stays refused until its Upstream is decided (WIRE-2).
func workspaceStartup(env func(string) string, uid int) (workspace.Settings, error) {
	return workspaceStartupWith(env, uid, prodWorkspaceDeps())
}

func workspaceStartupWith(env func(string) string, uid int, d workspaceDeps) (workspace.Settings, error) {
	s, _, err := workspaceStartupFull(env, uid, d)
	return s, err
}

// workspaceStartupFull is the whole validation; it hands on the loaded templates, which the runtime is built with.
func workspaceStartupFull(env func(string) string, uid int, d workspaceDeps) (workspace.Settings, *workspace.Templates, error) {
	s, err := workspace.SettingsFromEnv(env)
	if err != nil {
		return workspace.Settings{}, nil, err
	}
	var ts *workspace.Templates
	if s.TemplatesFile != "" {
		ts, err = workspace.LoadTemplates(s.TemplatesFile, uint32(uid))
		if err != nil {
			return workspace.Settings{}, nil, fmt.Errorf("workspace.templates_file: %w", err)
		}
	}
	// The lifecycle file's own refusals are reported by the lifecycle check; here only a readable one is cross-checked.
	if cfg, _, lerr := lifecycleConfig(env, uid); lerr == nil && cfg != nil {
		roots := make([]workspace.RootTemplate, 0, len(cfg.Roots))
		for _, r := range cfg.Roots {
			roots = append(roots, workspace.RootTemplate{Path: r.Path, Template: r.Template})
		}
		if err := workspace.CheckRootTemplates(s, ts, roots); err != nil {
			return workspace.Settings{}, nil, err
		}
	}
	if s.Provider == workspace.DefaultKind {
		return s, ts, nil
	}
	// ADR-038 A1 RG1: validation only (no pull, no network): each template against the registry keys, and the credential file references by mode and owner (never opened).
	if err := workspace.CheckTemplateRegistries(s, ts); err != nil {
		return workspace.Settings{}, nil, fmt.Errorf("workspace.templates_file: %w", err)
	}
	if err := workspace.CheckOwnRegistryCredentials(s, uint32(uid), ownerUID); err != nil {
		return workspace.Settings{}, nil, err
	}
	// review #1518 P3-1: the root directory is no state directory (everything on the host would be "inside" it). Review #1542 P3-1: checked on the resolved path too,
	// so a link to / (or a path that only becomes / once its links are followed) is refused here, not only later by what cannot be written there.
	if s.StateDir == "/" || resolveExisting(s.StateDir) == "/" {
		return workspace.Settings{}, nil, errors.New("workspace.state_dir must not be /")
	}
	// review #1518 P2-2: only the single-user Claude mode takes the workspace router; a two-user Claude run would start on the host while the Bridge believes it is in a
	// container, so the combination is refused (fail closed) (D95 item 4: the first live run uses single_user inside the container; the worker profile in a container is a later step).
	if m, merr := claudeModeOf(env); merr == nil && m == claudeModeTwoUser && env("CIRAK_CLAUDE_COMMAND") != "" {
		return workspace.Settings{}, nil, errors.New("workspace.provider " + s.Provider + " needs harness.claude.mode single_user when Claude Code is on: the two-user mode would run on the host, not in the workspace (D95 item 4)")
	}
	if s.Provider == "kubernetes" {
		// K8S-6 (task #2660, ADR-038 A16): none of the Docker daemon's checks (its socket, the access lists, the pinned 0710 state directory, OpenCode's user on this host): Cirak runs in
		// its own pod and the workspaces' files are on their claims. The overlaps and the default template are checked as for Docker.
		if err := stateDirOverlaps(env, s.StateDir); err != nil {
			return workspace.Settings{}, nil, err
		}
		if err := workspace.CheckDefaultTemplate(s, ts); err != nil {
			return workspace.Settings{}, nil, err
		}
		return s, ts, nil
	}
	daemon, err := daemonOf(d, s, uint32(uid))
	if err != nil {
		return workspace.Settings{}, nil, fmt.Errorf("workspace.docker.host: %w", err)
	}
	// W7-ACL (D103): the workspace plane is reached through POSIX access lists, so the state directory's file system must hold them (a clear refusal, here and in `config check`),
	// and a state directory that exists must already be exactly what PinDirs expects of it: the Bridge's, 0710, one named entry for the daemon's user (the socket's owner)
	if err := d.fs.ACLSupported(s.StateDir); err != nil {
		return workspace.Settings{}, nil, errors.New("workspace.state_dir: its file system holds no POSIX access lists, which the workspace directories need (ADR-038 7.1, D103); use an ext4 or xfs directory with the acl option")
	}
	filter := filterUIDOf(d, s, uint32(uid))
	warn, err := checkStateDirFor(d.fs, s.StateDir, daemon, uint32(uid), filter)
	if warn != "" {
		log.Print(warn)
	}
	if err != nil {
		why := docker.StateDirWhy(d.fs, s.StateDir, daemon, uint32(uid), filter)
		if why != "" {
			why = ": " + why
		}
		return workspace.Settings{}, nil, errors.New("workspace.state_dir: it exists but is not the Bridge's directory with mode 0710 and exactly one access-list entry, the daemon's user with --x (the setfacl line of the W7 runbook, step 2.2)" + why)
	}
	// #1668 P3-1 (task #1694): the per-call check fences only what is under the state directory, so an approved root that is it, contains it or lies inside it would let host
	// sessions see the workspace trees: refused here (stateDirOverlaps).
	if err := stateDirOverlaps(env, s.StateDir); err != nil {
		return workspace.Settings{}, nil, err
	}
	base := env("OPENCODE_URL")
	if base == "" {
		base = defaultOpenCode
	}
	if level, msg := openCodeUserFinding(base, uid, d.procNet); level == "warn" {
		return workspace.Settings{}, nil, errors.New("workspace.provider " + s.Provider + " is refused while the OpenCode server runs as the Bridge's own user (ADR-038 H1, docs/deploy/OPENCODE-SEPARATE-USER.md): " + msg)
	}
	if err := workspace.CheckEgressProxy(s, ts); err != nil { // D106: the last check, so that every older refusal keeps its own words
		return workspace.Settings{}, nil, err
	}
	if err := workspace.CheckDefaultTemplate(s, ts); err != nil { // ADR-022 A1 WP1 (D117)
		return workspace.Settings{}, nil, err
	}
	return s, ts, nil
}

// resolveExisting resolves the links of the longest existing prefix of p and keeps the rest as written (review #1162 F6): a directory that does not exist yet is compared by where it
// would be, and two spellings of one directory are one directory.
// stateDirOverlaps refuses a state directory that is the overlay directory or an approved root, or nested with one of them.
func stateDirOverlaps(env func(string) string, state string) error {
	if ov := env(envOverlayDir); ov != "" && nestedOrSame(state, ov) {
		return errors.New("workspace.state_dir must be a directory of its own: it is the overlay directory (" + envOverlayDir + "), or one of them is inside the other, and both take overlay.lock")
	}
	for _, r := range splitList(env("CIRAK_ALLOWED_ROOTS"), string(os.PathListSeparator)) {
		if r != "" && nestedOrSame(state, r) {
			return errors.New("workspace.state_dir must not overlap an approved root (CIRAK_ALLOWED_ROOTS): " + r + " is the state directory, contains it or lies inside it, and host sessions there would see the workspaces")
		}
	}
	return nil
}

func resolveExisting(p string) string {
	p = filepath.Clean(p)
	var rest []string
	for q := p; ; q = filepath.Dir(q) {
		if r, err := filepath.EvalSymlinks(q); err == nil {
			for i := len(rest) - 1; i >= 0; i-- {
				r = filepath.Join(r, rest[i])
			}
			return filepath.Clean(r)
		}
		if q == filepath.Dir(q) {
			return p
		}
		rest = append(rest, filepath.Base(q))
	}
}

// nestedOrSame reports whether a and b are the same path or one is inside the other (on path-component boundaries), after their links are resolved.
func nestedOrSame(a, b string) bool {
	a, b = resolveExisting(a), resolveExisting(b)
	return a == b || strings.HasPrefix(a, strings.TrimSuffix(b, "/")+"/") || strings.HasPrefix(b, strings.TrimSuffix(a, "/")+"/")
}

// defaultTemplateLines says what workspace.default_template means (ADR-022 A1 section 4, D117). Unset is the product's default and says what that costs Chat. A template other than
// `untrusted` is a warning: every project under projects.remote_allow would be built with that template's build files, which is the operator's trust statement about them.
func defaultTemplateLines(rep *report, s workspace.Settings) {
	switch {
	case s.DefaultTemplate == "":
		rep.ok("workspace.default_template is not set: Chat opens only the projects that are already bound to a workspace")
	case workspace.DefaultTemplateTrustsBuildFiles(s):
		rep.warn("workspace.default_template %s is not untrusted: every project under projects.remote_allow that Chat binds is built with this template's build files (devcontainer.json, Dockerfile, hooks), which is your statement that you trust them; keep projects.remote_allow to the organisations you trust, or use untrusted (build files ignored, no secret, so no push)", s.DefaultTemplate)
	default:
		rep.ok("workspace.default_template untrusted: a project that Chat binds ignores its own build files and holds no secret (Claude Code has no login in it)")
	}
}

func checkWorkspace(rep *report, env func(string) string, uid int) {
	checkWorkspaceWith(rep, env, uid, prodWorkspaceDeps())
}

func checkWorkspaceWith(rep *report, env func(string) string, uid int, d workspaceDeps) {
	s, ts, err := workspaceStartupFull(env, uid, d)
	if err != nil {
		rep.refuse("workspace: %v", err)
		return
	}
	warnWorkRights(rep, ts)
	if s.Provider == "docker" {
		defaultTemplateLines(rep, s)
		profileSecretsGateLines(rep, s.ProfileGate)
		checkWorkspaceProfiles(rep, env, ts, s.ProfileGate)
		dockerModeLine(rep, s)
		rep.ok("workspace provider docker (every check passed; the Bridge builds the provider for Claude Code, OpenCode per workspace is refused until WIRE-2)")
		return
	}
	if s.Provider == "kubernetes" {
		defaultTemplateLines(rep, s)
		rep.ok("workspace provider kubernetes (every check passed; the Bridge builds the provider for Claude Code from the pod's service account; OpenCode, the console's workspace pages and publishing are Docker's only)")
		return
	}
	if s.TemplatesFile != "" {
		rep.ok("workspace provider host (templates file valid)")
		return
	}
	rep.ok("workspace provider host")
}

// warnWorkRights is the warning of WS-WRITE (task #1858, D119): a template with rights "work" lets a Claude session in its workspaces write files and run commands, with the
// container as the only boundary. It is a warning, not an error: it is the operator's choice, and it states what that choice is.
func warnWorkRights(rep *report, ts *workspace.Templates) {
	if ts == nil {
		return
	}
	for _, n := range ts.Names() {
		if t, ok := ts.Lookup(n); ok && t.Writes() {
			rep.warn("workspace template %s has rights work (D119): a Claude session in its workspaces may write files and run commands there, and the container is the only boundary: no tool sandbox, no read-only mode; "+
				"its Claude CLI is run with the permission mode bypassPermissions (D153): the CLI's own questions are lifted, and what stays refused to its file tools is the files that hold a secret (/run/secrets, the CLI's, the GitHub CLI's and OpenCode's directories, the environment, memory, descriptor and root/cwd files of processes under /proc): that list is a belt for the file tools only, and Bash reads whatever the container's user can read, those files included; "+
				"it can read what the container's user can read (the workspace tree, its Claude token as a file and in the environment of its commands, and its profile files), and reach what its egress proxy allows; it gets no push right; "+
				"a process a run leaves behind (a dev server, nohup, setsid) stays in the workspace and does not hold the session (D122): the run ends as completed, the result says how many processes stayed, the next prompt works, "+
				"and the workspace's stop ends them (an idle workspace with one is stopped after the configured idle time or 240 minutes, whichever is longer); a workspace made before this key keeps the rights it was made with", n)
		}
	}
}

// dockerModeLine says which row of ADR-038 A17 2.2 the filtered mode puts the person in (the identity request already refused anything but a rootless daemon behind the filter); the plain
// mode says nothing new.
func dockerModeLine(rep *report, s workspace.Settings) {
	if s.DockerMode == workspace.DockerModeFiltered && s.DockerStateVolume != "" { // DOCKER-1b: ADR-038 A17 2.2a
		rep.ok("workspace.docker.mode filtered, volume mode (the state volume %s): EXPERIMENTAL; the daemon may run as root (ordinary Docker, Docker Desktop), and then the filter is its one wall and is root-equivalent if it has a bug. No path of the host is bound, so a broken Cirak reaches only the volumes named here; it still holds every workspace's files in the state volume, and one workspace's agent cannot reach another's through a link (the filter admits no mount path inside a directory an agent writes). With a rootless daemon the bind mode (no volume keys) is the safer way", s.DockerStateVolume)
		return
	}
	if s.DockerMode == workspace.DockerModeFiltered {
		rep.ok("workspace.docker.mode filtered: the socket answered as a filter in front of a ROOTLESS daemon (row 1 of ADR-038 A17 2.2: the wall is the operating system's, the filter a second); the daemon's own socket is not held by this process")
	}
}

// checkStateDirFor is docker.CheckStateDir for the state directory with the filter's entry (TRIAL-FIX-9) and the tolerance of TRIAL-FIX-10 (#3171): a state directory an EARLIER release made has the
// daemon's entry and not the filter's, and the Bridge starts (one plain warning, returned), as it did before; a workspace cannot start until the filter's search entry is there (the script's upgrade
// gives it, or the line the warning prints). Any other shape is the refusal.
func checkStateDirFor(fs docker.FS, stateDir string, daemon, bridge, filter uint32) (warn string, err error) {
	err = docker.CheckStateDir(fs, stateDir, daemon, bridge, filter)
	if err != nil && filter != 0 && docker.CheckStateDir(fs, stateDir, daemon, bridge) == nil {
		return fmt.Sprintf("workspace.state_dir: it has no access-list entry for the filter's user %d (made by an earlier release): the Bridge starts, and a workspace cannot start until you run: setfacl -m u:%d:x,u:%d:x,g::--- %s", filter, daemon, filter, stateDir), nil
	}
	return "", err
}

// filterUIDOf is the filter's uid in the filtered bind mode, the owner of the filter's socket (already checked by daemonOf): the folders the filter walks carry its search entry (TRIAL-FIX-9). 0 in
// every other mode, where nothing else looks at the tree.
func filterUIDOf(d workspaceDeps, s workspace.Settings, bridgeUID uint32) uint32 {
	if s.DockerMode != workspace.DockerModeFiltered || s.DockerStateVolume != "" {
		return 0
	}
	f, err := docker.CheckFilterSocket(d.fs, strings.TrimPrefix(s.DockerHost, "unix://"), bridgeUID)
	if err != nil {
		return 0
	}
	return f
}

// daemonOf is the daemon's uid by the mode: the owner of the rootless daemon's own socket (its access list is checked), or, in filtered mode (DOCKER-1 DF-2), the operator's workspace.docker.daemon_uid (D189) once the filter on that
// socket, its owner and its identity (which must report the same uid) were checked. The check is the same here, in `config check` and in the runtime.
func daemonOf(d workspaceDeps, s workspace.Settings, bridgeUID uint32) (uint32, error) {
	sock := strings.TrimPrefix(s.DockerHost, "unix://")
	if s.DockerMode == workspace.DockerModeFiltered {
		volume := s.DockerStateVolume != ""
		daemon, _, err := docker.ResolveFilteredDaemonMode(context.Background(), d.fs, sock, bridgeUID, s.DockerDaemonUID, d.peer, volume)
		var we *workspace.Error
		if errors.As(err, &we) && we.Reason == workspace.ReasonDaemonUnreachable { // TRIAL-FIX-4: the filter answered and could not ask the daemon: the sentence names the socket and what to look at
			err = fmt.Errorf("%s answered as the filter, but the filter could not ask the daemon behind it (its /info): %w; is the rootless daemon running, and can the filter's user open the daemon's socket (the socket's group is the usual cause: look at the filter's log)", s.DockerHost, err)
		}
		if err == nil && s.DockerUIDMap != "" { // D256: the map the operator stated is judged at the start, in `config check` and here, before anything runs
			if _, merr := docker.StatedUIDMap(s.DockerUIDMap, s.DockerDaemonUID); merr != nil {
				return 0, fmt.Errorf("workspace.docker.uid_map: %v (the lines of the daemon's /proc/<pid>/uid_map joined by ';', and one of them maps id 0 to workspace.docker.daemon_uid)", merr)
			}
		}
		if err == nil && volume {
			daemon = docker.VolumeDaemonUID // DOCKER-1b: the daemon is root's; the plane's lists name a uid that is nobody's
		}
		return daemon, err
	}
	return docker.CheckSocketOwner(d.fs, sock, bridgeUID)
}

// filteredDaemonUID is the daemon's uid to hand to the provider in filtered mode: the one the startup check already learned from the filter's identity answer, so that the provider does
// not ask again (FIX-2454-2); zero in the plain mode, where the daemon's uid is the socket's owner.
func filteredDaemonUID(s workspace.Settings, daemon uint32) uint32 {
	if s.DockerMode == workspace.DockerModeFiltered && s.DockerStateVolume == "" { // volume mode asks again (its daemon's uid is the name VolumeDaemonUID, not an answer)
		return daemon
	}
	return 0
}

// volumeModeOf is the volume mode of the settings for the provider (DOCKER-1b): the state tree's path in the Bridge's container with its volume, the parts directory with its volume; nil
// in the bind mode.
func volumeModeOf(s workspace.Settings) *docker.VolumeMode {
	if s.DockerStateVolume == "" {
		return nil
	}
	return &docker.VolumeMode{StateDir: s.StateDir, StateVolume: s.DockerStateVolume, AppsDir: s.AppsDir, AppsVolume: s.DockerAppsVolume}
}

// uidMapFor is the uid map the provider reads: the daemon's own in the bind mode, the identity map (VolumeUIDMap) in volume mode, where the daemon runs as root and remaps nobody.
func uidMapFor(d workspaceDeps, s workspace.Settings, bridgeUID uint32) docker.UIDMapSource {
	if s.DockerStateVolume != "" {
		return docker.VolumeUIDMap(bridgeUID)
	}
	if s.DockerUIDMap != "" { // D256: Cirak in a container cannot read the daemon's /proc/<pid>/uid_map; the operator's statement is used, and proved by the first workspace
		if src, err := docker.StatedUIDMap(s.DockerUIDMap, s.DockerDaemonUID); err == nil {
			return src
		}
		return func(string, uint32) ([]docker.IDRange, error) {
			return nil, errors.New("workspace.docker.uid_map is not usable")
		}
	}
	return uidMapOf(d)
}
