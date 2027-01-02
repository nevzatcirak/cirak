package main

import (
	"context"
	cryptorand "crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"github.com/nevzatcirak/cirak/internal/archives"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/nevzatcirak/cirak/internal/adapters/claudecode"
	"github.com/nevzatcirak/cirak/internal/adapters/claudecode/runner"
	"github.com/nevzatcirak/cirak/internal/audit"
	"github.com/nevzatcirak/cirak/internal/claudewire"
	"github.com/nevzatcirak/cirak/internal/lifecycle"
	"github.com/nevzatcirak/cirak/internal/mcp"
	"github.com/nevzatcirak/cirak/internal/overlay"
	"github.com/nevzatcirak/cirak/internal/owner"
	"github.com/nevzatcirak/cirak/internal/workspace"
	"github.com/nevzatcirak/cirak/internal/workspace/docker"
	"github.com/nevzatcirak/cirak/internal/workspace/seed"
	"github.com/nevzatcirak/cirak/internal/workspace/wslife"
)

// WIRE-1a (task #1508, ADR-038 W7 DQ-1, D89): what the Bridge builds when workspace.provider is docker and every startup check passed. The runtime is the Docker provider
// over a registry in the state directory (workspaces.json, the overlay store's own lock), the Bridge's identity label, and the Claude spawner router. It contacts nothing at
// construction (docker.New does not); the daemon is first asked at the first call. It creates no workspace and starts no run by itself: the create path (which directory a
// session of a templated root gets) is DESIGN-QUESTION 1 of the report on #1508. Default stays the host provider: with it startWorkspaces returns nil and nothing changes.

const (
	// bridgeIDFile holds the value of the `cirak.bridge` label: a random identity made once and kept, so a restarted Bridge finds the containers it labelled (List matches only
	// containers with it).
	bridgeIDFile = "bridge-id"
	// defaultClaudeRunMax is the runner's own default (executor.go): a run in a container is never uncapped, so the provider is given the cap the host run would have.
	defaultClaudeRunMax = 15 * time.Minute
)

var bridgeIDPattern = regexp.MustCompile(`^[a-f0-9]{32}$`)

type workspaceRuntime struct {
	codeRelay  bool               // workspace.code_server_exec_relay: the editor of a workspace can open (D212)
	openCodeIn bool               // workspace.opencode_in_workspaces: OpenCode runs in a workspace's container (OC-C1)
	provider   workspace.Provider // K8S-4: the Docker provider today; its Docker-only parts are asked by interface (workspacecaps.go)
	registry   *workspace.Registry
	store      *overlay.Store
	bridgeID   string
	state      string
	configured string
	ensurer    *workspaceEnsurer
	life       *workspaceLife // WIRE-1f: the lifecycle manager (idle stop, autostart, health, audit); nil in a test that builds a runtime without one
	runMax     time.Duration
	gateOpen   bool
	// defaultTemplate is workspace.default_template (ADR-022 A1 WP1): the template of a NEW binding of a cloned project; "" refuses one.
	defaultTemplate string
	// templates and hostMemoryMiB are what the console's limits of a project are checked against (LIMITS-1): the template's ceilings and workspace.host_memory_mib.
	templates     *workspace.Templates
	hostMemoryMiB int
	hostDiskGiB   int         // workspace.host_disk_gib or its default (SPLIT-1): the console's disk raise is checked against it
	diskQuota     func() bool // an xfs project quota bounds each workspace (docker.DiskBound): the disk sum is not counted
	artifactDir   string      // workspace.artifact_dir: where exports are made and read (WS-DELETE)
	once          sync.Once
}

func (r *workspaceRuntime) Provider() workspace.Provider  { return r.provider }
func (r *workspaceRuntime) Registry() *workspace.Registry { return r.registry }

// WorkspaceDirs is the registry's view for the Claude harness (WIRE-1d, D97 item 1): the work and claude directories of every workspace that is not deleted, under the state
// directory as the runtime resolved it.
func (r *workspaceRuntime) WorkspaceDirs(ctx context.Context) ([]claudewire.WorkspaceDir, error) {
	recs, err := r.registry.List(ctx)
	if err != nil {
		return nil, err
	}
	var out []claudewire.WorkspaceDir
	for _, rec := range recs {
		if rec.Status == workspace.StatusDeleted {
			continue
		}
		id := string(rec.ID)
		w := claudewire.WorkspaceDir{ID: id, Work: filepath.Join(r.state, id, "work"), Claude: filepath.Join(r.state, id, "claude"), Root: rec.Root, Project: rec.Binding.Project}
		// K8S-7b: a Kubernetes workspace's directories are in its claim
		w.Remote = historyRemoteOf(r.provider, rec.ID, w.Work, w.Claude)
		if w.Project != "" { // SHOW-PROJ (D138): a bound workspace's name in its project and its layout, for what get_session tells; a layout that cannot be read is 0 (nothing is guessed)
			w.Workspace = rec.Binding.Name()
			if l, err := seed.Layout(filepath.Join(r.state, id)); err == nil {
				w.Layout = l
			}
		}
		out = append(out, w)
	}
	return out, nil
}

// installInto gives the Claude harness the registered workspaces and both spellings of the state directory (task #1657): a directory under the state directory that is no
// registered workspace's work directory is then refused, and a malformed registry entry refuses only its own directory.
func (r *workspaceRuntime) installInto(c *claudewire.Harness) {
	c.SetWorkspaces(r.WorkspaceDirs)
	c.SetWorkspaceStateDirs(r.state, filepath.Clean(r.configured))
	// WS-WRITE (D119): get_session tells the rights of a workspace's session; the word is the router's view of the directory, which is the provider's spawner's own
	c.SetWorkspaceRights(r.sessionRightsOf)
}

// sessionRightsOf is the rights word of a session directory: the router's view of it when the workspace runs (the provider's spawner's own word, decided from the container), and, when
// no spawner runs (a stopped workspace's provider refuses one), the rights of the workspace's template from its record, so a stopped work workspace is never told "read" (FIX-2767,
// A's P2 in #2777). "unknown" for a workspace directory whose record or template cannot be read; "" for a directory that is no workspace's.
func (r *workspaceRuntime) sessionRightsOf(dir string) string {
	rt := newWorkspaceRouter(r.state, nil, r.provider.ClaudeSpawner, r.configured)
	if v, ok := rt.ContainerView(dir); ok {
		if v.Rights == workspace.RightsWork {
			return workspace.RightsWork
		}
		return workspace.RightsRead
	}
	_, id, ok := rt.paths(dir)
	if !ok {
		return ""
	}
	ctx, cancel := context.WithTimeout(context.Background(), preflightStatusTimeout)
	defer cancel()
	rec, err := r.registry.Get(ctx, id)
	if err != nil || r.templates == nil {
		return mcpRightsUnknown
	}
	tpl, ok := r.templates.Lookup(rec.Template)
	if !ok {
		return mcpRightsUnknown
	}
	return tpl.EffectiveRights()
}

// mcpRightsUnknown is mcp.RightsUnknown.
const mcpRightsUnknown = mcp.RightsUnknown

// Ensurer makes the lazy workspace of a templated root and names its session directory (D95 item 1).
func (r *workspaceRuntime) Ensurer() *workspaceEnsurer { return r.ensurer }
func (r *workspaceRuntime) BridgeID() string           { return r.bridgeID }

// GateOpen is whether workspace.profile_secrets opened the secrets gate for this runtime (D98).
func (r *workspaceRuntime) GateOpen() bool { return r.gateOpen }

// StateDir is the state directory as the runtime uses it: resolved once at construction (no link in it), the spelling the router and the provider share.
func (r *workspaceRuntime) StateDir() string      { return r.state }
func (r *workspaceRuntime) RunMax() time.Duration { return r.runMax }

// Close releases the registry's lock. It stops no workspace: a Bridge that restarts finds them as it left them. Safe to call twice and on nil.
func (r *workspaceRuntime) Close() {
	if r == nil {
		return
	}
	r.once.Do(func() {
		r.life.Close() // the tick loop first: it reads the registry the store holds
		r.store.Close()
	})
}

// Spawner is the Claude spawner of the Bridge: the router over the provider, with host as the spawner of every other path. Without a runtime it is host as it is.
func (r *workspaceRuntime) Spawner(host runner.Spawner) runner.Spawner {
	if r == nil {
		return host
	}
	router := newWorkspaceRouter(r.state, host, r.provider.ClaudeSpawner, r.configured)
	if r.life == nil {
		return router
	}
	return r.life.wrap(router) // WIRE-1f: a run in a workspace starts it first when it is stopped, and is counted as evidence
}

// StartLifecycle starts the idle-stop loop of the lifecycle manager. It is called once by the Bridge after the runtime is built; a runtime without a manager does nothing.
func (r *workspaceRuntime) StartLifecycle() {
	if r == nil || r.life == nil {
		return
	}
	r.life.start(lifeTick)
}

// workspaceSpawnerFor is the one place the harness takes its spawner from: the router with a runtime, the host spawner as it is without.
func workspaceSpawnerFor(r *workspaceRuntime, host runner.Spawner) runner.Spawner {
	return r.Spawner(host)
}

// startWorkspaces validates the workspace settings (the same function as `cirak config check`) and, for the docker provider, builds the runtime. The host provider returns nil.
//
// A read-only ingress (review #1518 P2-1) validates only: it makes no file and takes no lock, so it cannot demote the writer that owns the state directory.
func startWorkspaces(env func(string) string, uid int, d workspaceDeps, readOnly bool) (*workspaceRuntime, error) {
	s, ts, err := workspaceStartupFull(env, uid, d)
	if err != nil {
		return nil, err
	}
	if s.Provider != "docker" && s.Provider != "kubernetes" || readOnly {
		return nil, nil
	}
	return openWorkspaceRuntime(env, uid, s, ts, d)
}

func openWorkspaceRuntime(env func(string) string, uid int, s workspace.Settings, ts *workspace.Templates, d workspaceDeps) (*workspaceRuntime, error) {
	if s.Provider == "kubernetes" && ts != nil {
		return openKubernetesRuntime(env, uid, s, ts, d)
	}
	if s.Provider != "docker" || ts == nil {
		return nil, errors.New("workspace runtime: only for workspace.provider docker with a templates file")
	}
	// Resolve the state directory ONCE (review #1518 P1-1): the single-user runner hands the spawner resolved run directories, so the router and the provider must
	// share that spelling, or a state_dir that is a link would make a workspace's own directories look like host paths.
	configured := s.StateDir
	real, err := filepath.EvalSymlinks(s.StateDir)
	if err != nil {
		return nil, fmt.Errorf("workspace.state_dir: %w", err)
	}
	s.StateDir = real
	id, err := ensureBridgeID(s.StateDir)
	if err != nil {
		return nil, fmt.Errorf("workspace.state_dir: %w", err)
	}
	// W7-ACL (D103, review #1672 P1-1): the state directory is the pinned one (0710, one `--x` entry for the daemon's user), which the overlay store's own 0700 rule would refuse;
	// the store is given the exact shape to accept instead, so that a host set up as the runbook says starts
	daemon, derr := daemonOf(d, s, uint32(uid))
	if derr != nil {
		return nil, fmt.Errorf("workspace.docker.host: %w", derr)
	}
	filterUID := filterUIDOf(d, s, uint32(uid))
	store, err := overlay.Open(s.StateDir, overlay.Options{Writer: true, LeafCheck: pinnedStateDirCheck(daemon, filterUID)})
	if err != nil {
		return nil, fmt.Errorf("workspace.state_dir: %v", err)
	}
	reg := workspace.NewRegistry(wsStateStore{store})
	maxWS, roots := lifecycle.DefaultMaxWorkspaces, map[string]string{}
	var lcfg *lifecycle.Config
	if cfg, _, lerr := lifecycleConfig(env, uid); lerr == nil && cfg != nil {
		lcfg = cfg
		maxWS = cfg.MaxWorkspaces
		for _, r := range cfg.Roots {
			if r.Template != "" {
				roots[r.Path] = r.Template
			}
		}
	}
	_, runMax, lerr := claudeLimits(env)
	if lerr != nil {
		store.Close()
		return nil, lerr
	}
	if runMax <= 0 {
		runMax = defaultClaudeRunMax
	}
	var egress *docker.EgressConfig
	if s.EgressProxyImage != "" {
		egress = &docker.EgressConfig{ProxyImage: s.EgressProxyImage}
	}
	var ens *workspaceEnsurer // set below; CheckRoot reads it at call time
	// CS2 (workspace.code_server_exec_relay, off by default): the editor's upstream is the wrapper's relay exec, and the editor is started on the first connection. Unset, code-server
	// stays unreachable (CS1's nil). This is the one place in the Bridge that selects the exec relay (the test in workspace_wire_test.go holds it to this).
	p, err := docker.New(docker.Config{
		Egress:          egress,
		HostMemoryMiB:   hostMemoryBound(s, d.hostMeminfo),          // LIMITS-1 (ADR-022 A2 5.4): the sum of the running workspaces' memory limits stays under it
		HostMemoryRead:  docker.ReadHostMemory,                      // MEMORY-GATE (D224 (2)): and a run starts only when the host's free memory can take it
		StartMinFreeGiB: s.StartMinFreeGiB,                          // START-SPACE: a Start needs less free space than a Create
		HostDiskGiB:     hostDiskBound(s, d.hostDiskTotal),          // SPLIT-1 (ADR-022 A2 5.4): the sum of the disk limits of the workspaces that exist stays under it
		OnRemake:        remakeAudit(audit.Default()),               // WS-UPGRADE slice 2 (ADR-038 A15): a container re-made for a new release is told in the audit trail
		Delete:          deleteConfigOf(s),                          // WS-DELETE (ADR-038 A14): the provider's delete is available; only the operator's removal (wslife.Manager.Remove) calls it, the timers stay off (Manual)
		UIDMap:          uidMapFor(d, s, uint32(uid)),               // CONTAINER-UID (#1763): the container user's mapped uid comes from the daemon's own map
		UIDMapStated:    s.DockerUIDMap != "", FilterUID: filterUID, // D256: or from the operator's statement, proved by the first workspace that starts
		CodeServer: codeServerConfig(s),
		OpenCode:   openCodeConfig(s), // OC-C1 (ADR-038 A19 part 3): OpenCode runs in a workspace only with workspace.opencode_in_workspaces
		Socket:     strings.TrimPrefix(s.DockerHost, "unix://"), Filtered: s.DockerMode == workspace.DockerModeFiltered, Volume: volumeModeOf(s), DaemonUID: filteredDaemonUID(s, daemon), BridgeID: id, StateDir: s.StateDir, BridgeUID: uint32(uid),
		Templates: ts, Registry: reg, Profiles: workspaceProfilesConfig(s.StateDir, s.ProfileGate), MaxWorkspaces: maxWS, AppsDir: s.AppsDir, AppsFS: d.appsFS, FS: d.fs, Peer: d.peer, ClaudeRunMax: runMax, ReapFromOutside: true,
		// a root is admitted for a workspace only when it is a lifecycle root that names a template, and it exists as a directory
		CheckRoot: func(_ context.Context, root string) error {
			if roots[root] == "" && !ens.isBoundRoot(root) { // the root of a cloned project is admitted by the binding rules (WorkDir), which ran before this
				return errors.New("not a templated lifecycle root")
			}
			if fi, err := os.Stat(root); err != nil || !fi.IsDir() {
				return errors.New("not a directory")
			}
			return nil
		},
		// no OpenCode (WIRE-2), no code-server (CS1's upstream), the profile store is WIRE-1p's (workspaceprofiles.go, SecretsGate false), the reap witness is ReapFromOutside above (the daemon's own process list, ADR-038 A7)
	})
	if err != nil {
		store.Close()
		return nil, fmt.Errorf("workspace.provider docker: %v", err)
	}
	giveBackRemovals(p, reg) // FIX-2063: a removal an earlier Bridge left unfinished is given back before anything can start a workspace
	thawFrozen(p)            // FREEZE (task #2749): a workspace an earlier Bridge paused for a bundle and never thawed goes on before anything can ask for it
	ens = newWorkspaceEnsurer(p, id, s.StateDir, roots)
	ens.openCode = p.OpenCode               // OC-C2: the endpoint of a workspace's OpenCode (an error unless workspace.opencode_in_workspaces is on and the template has the harness)
	ens.useTools(p.PrepareTools)            // TOOLCHAIN-3 (ADR-038 A11 slice 2): the first-open installer, after a start and before the first prompt
	ens.useACL(uint32(uid), p.ContainerUID) // W7-ACL (D103): a session directory it makes must inherit the work directory's list (the Bridge's and the container user's entries)
	life := newWorkspaceLife(lifeDeps{cfg: lcfg, provider: p, records: reg, audit: workspaceAudit{audit.Default()}, startGuard: seedStartGuard(s.StateDir, ens.boundIDs), templateIdle: templateIdleMinutes(ts)})
	ens.firstRequests = func() map[string]map[string]string { return firstRequestsOf(store) }
	ens.models = func() (map[string]map[string]string, map[string]map[string]string) { return modelsOf(store) }
	ens.shortJobs = func() map[string]map[string]string { return shortJobsOf(store) }
	ens.setShortJob = store.SetShortJob
	ens.useStart(life.autostart) // START-23-2: the start a create_session makes is the manager's (counted, guarded, audited)
	return &workspaceRuntime{provider: p, registry: reg, store: store, bridgeID: id, state: s.StateDir, configured: configured, runMax: runMax, gateOpen: s.ProfileGate, artifactDir: validArtifactDir(s), ensurer: ens, codeRelay: codeServerConfig(s) != nil, openCodeIn: openCodeConfig(s) != nil, defaultTemplate: s.DefaultTemplate, templates: ts, hostMemoryMiB: hostMemoryBound(s, d.hostMeminfo), hostDiskGiB: hostDiskBound(s, d.hostDiskTotal), diskQuota: p.DiskQuota,
		life: life}, nil
}

// openCodeConfig is the provider's OpenCode configuration (OC-C1, ADR-038 A19 part 3): nil (OpenCode in a workspace stays refused, D95 item 3) unless workspace.opencode_in_workspaces is on. The one place
// the Bridge selects the exec relay for OpenCode.
func openCodeConfig(s workspace.Settings) *docker.OpenCodeConfig {
	if s.OpenCodeInWorkspaces {
		return &docker.OpenCodeConfig{ExecRelay: true}
	}
	return nil
}

// codeServerConfig is the provider's code-server configuration: nil (code-server unreachable, CS1's default) unless workspace.code_server_exec_relay is on (CS2). The one place the Bridge
// selects the exec relay.
func codeServerConfig(s workspace.Settings) *docker.CodeServerConfig {
	if s.CodeServerExecRelay {
		return &docker.CodeServerConfig{ExecRelay: true}
	}
	return nil
}

func uidMapOf(d workspaceDeps) docker.UIDMapSource {
	if d.uidMap != nil {
		return d.uidMap
	}
	return procUIDMap
}

// ensureBridgeID reads the bridge identity file of the state directory, or makes it: 16 random bytes in hex, mode 0600, never through a link. It is written to a temporary
// file and linked into place, so the identity file is never seen empty or half written and a crash leaves no zero-byte file to refuse (review #1518 P3-2). A file that is
// not exactly that is refused. A start that ended between the link and the removal of its temporary name left the identity with a second name, `.bridge-id.<12 hex>.tmp`:
// that stale name is removed here and the identity is kept (review #1542 P3-2, #1553 P3-3), since a new identity changes every workspace ID and orphans the containers that
// carry the old `cirak.bridge` label. Recovery for a bad file (not 32 hex digits, not 0600, a link, another hard link): stop the Bridge, remove `bridge-id` only when no workspace
// container carries the old label, start again.
func ensureBridgeID(stateDir string) (string, error) {
	path := filepath.Join(stateDir, bridgeIDFile)
	for tries := 0; tries < 8; tries++ {
		id, err := readBridgeID(path)
		if err == nil {
			return id, nil
		}
		if !errors.Is(err, os.ErrNotExist) {
			if errors.Is(err, errBridgeIDBusy) {
				// the second name is a temporary name of the identity: another Bridge process is between its link and its remove right now, or one crashed there. Removing that name
				// is what the other process does next (it ignores the error), so removing it here is safe either way and keeps the identity.
				if removeStaleIDNames(stateDir, path) == 0 {
					time.Sleep(20 * time.Millisecond)
				}
				continue
			}
			return "", err
		}
		var raw [16]byte
		if _, rerr := io.ReadFull(cryptorand.Reader, raw[:]); rerr != nil {
			return "", errors.New("no random source for " + bridgeIDFile)
		}
		var suffix [6]byte
		_, _ = io.ReadFull(cryptorand.Reader, suffix[:])
		tmp := filepath.Join(stateDir, "."+bridgeIDFile+"."+hex.EncodeToString(suffix[:])+".tmp")
		w, werr := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL|syscall.O_NOFOLLOW, 0o600)
		if werr != nil {
			return "", errors.New(bridgeIDFile + " cannot be written")
		}
		_, e1 := w.WriteString(hex.EncodeToString(raw[:]))
		e2 := w.Sync()
		if e := errors.Join(e1, e2, w.Close()); e != nil {
			_ = os.Remove(tmp)
			return "", errors.New(bridgeIDFile + " cannot be written")
		}
		lerr := os.Link(tmp, path) // fails when the file exists: whoever got there first wins and is read below
		_ = os.Remove(tmp)
		if lerr != nil && !errors.Is(lerr, os.ErrExist) {
			return "", errors.New(bridgeIDFile + " cannot be made")
		}
	}
	if _, err := readBridgeID(path); errors.Is(err, errBridgeIDBusy) {
		return "", errors.New(bridgeIDFile + " has another name that is not a stale ." + bridgeIDFile + ".<12 hex>.tmp of an interrupted start (those are removed by themselves): remove that other hard link by hand")
	}
	return "", errors.New(bridgeIDFile + " cannot be made")
}

var staleIDName = regexp.MustCompile(`^\.` + bridgeIDFile + `\.[0-9a-f]{12}\.tmp$`)

// removeStaleIDNames removes every temporary name of the state directory that is a hard link of the identity file itself (the same file, not a copy), and returns how many it
// removed. A temporary file that is another file (a crash before the link) is not touched: it may be another process's file being written.
func removeStaleIDNames(stateDir, path string) int {
	id, err := os.Lstat(path)
	if err != nil || !id.Mode().IsRegular() {
		return 0
	}
	ents, err := os.ReadDir(stateDir)
	if err != nil {
		return 0
	}
	n := 0
	for _, e := range ents {
		if !staleIDName.MatchString(e.Name()) {
			continue
		}
		p := filepath.Join(stateDir, e.Name())
		if fi, err := os.Lstat(p); err == nil && fi.Mode().IsRegular() && os.SameFile(fi, id) && os.Remove(p) == nil {
			n++
		}
	}
	return n
}

// errBridgeIDBusy marks an identity file with more than one name: momentarily while a start removes its temporary name, for good when a start crashed there (removed by
// ensureBridgeID) or when an operator linked it (refused).
var errBridgeIDBusy = errors.New("bridge identity file is being made")

func readBridgeID(path string) (string, error) {
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return "", err
		}
		return "", errors.New(bridgeIDFile + " cannot be opened")
	}
	defer f.Close()
	fi, serr := f.Stat()
	if serr != nil || !fi.Mode().IsRegular() || fi.Mode().Perm() != 0o600 || fi.Size() != 32 {
		return "", errors.New(bridgeIDFile + " is not a private regular file of 32 hex digits")
	}
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !ok || int(st.Uid) != os.Geteuid() {
		return "", errors.New(bridgeIDFile + " is not this user's file")
	}
	if st.Nlink != 1 {
		return "", errBridgeIDBusy // a second name: a temporary name of a start in progress or of an interrupted one, or an operator's link (ensureBridgeID tells them apart)
	}
	b, rerr := io.ReadAll(io.LimitReader(f, 33))
	if rerr != nil || !bridgeIDPattern.Match(b) {
		return "", errors.New(bridgeIDFile + " is not 32 hex digits")
	}
	return string(b), nil
}

// wsStateStore is workspace.StateStore over the overlay store: the provider's Record and the store's WorkspaceRecord. The template state the store keeps and the provider
// does not know (the recorded template version, the options, the options to ask again) is carried over when a record is replaced, so a status change never wipes it.
type wsStateStore struct{ s *overlay.Store }

func (w wsStateStore) Records(ctx context.Context) ([]workspace.Record, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	rs, err := w.s.WorkspaceRecords()
	if err != nil {
		return nil, err
	}
	out := make([]workspace.Record, 0, len(rs))
	for _, r := range rs {
		out = append(out, wsRecordOf(r))
	}
	return out, nil
}

// wsRecordOf is the provider's Record of a store record.
func wsRecordOf(r overlay.WorkspaceRecord) workspace.Record {
	return workspace.Record{ID: workspace.ID(r.ID), Template: r.Template, Root: r.Root, Worker: r.Worker, Status: workspace.Status(r.State), CreatedAt: r.CreatedAt,
		UpdatedAt: r.UpdatedAt, Receipt: r.Receipt, Profile: r.Profile, ProfileVersion: r.ProfileVersion, ProfileFiles: r.ProfileFiles,
		Binding: workspace.Binding{Project: r.Project, Remote: r.ProjectRemote, Dev: r.RootDev, Ino: r.RootIno, Workspace: r.ProjectWorkspace},
		Limits:  workspace.Limits{MemoryMiB: r.Limits.MemoryMiB, CPUs: r.Limits.CPUs, PIDs: r.Limits.PIDs, DiskGiB: r.Limits.DiskGiB}, Owner: owner.Stored(r.Owner),
		Chosen: workspace.Choice{MemoryMiB: r.Chosen.MemoryMiB, CPUs: r.Chosen.CPUs, DiskGiB: r.Chosen.DiskGiB, Agents: r.Chosen.Agents}}
}

// storeRecordOf is the store record of a provider's Record (the template state the provider does not know is left empty).
func storeRecordOf(r workspace.Record) overlay.WorkspaceRecord {
	return overlay.WorkspaceRecord{ID: string(r.ID), Template: r.Template, Root: r.Root, Worker: r.Worker, State: string(r.Status), CreatedAt: r.CreatedAt, UpdatedAt: r.UpdatedAt,
		Receipt: r.Receipt, Profile: r.Profile, ProfileVersion: r.ProfileVersion, ProfileFiles: r.ProfileFiles,
		Project: r.Binding.Project, ProjectRemote: r.Binding.Remote, RootDev: r.Binding.Dev, RootIno: r.Binding.Ino, ProjectWorkspace: r.Binding.Workspace,
		Limits: overlay.WorkspaceLimits{MemoryMiB: r.Limits.MemoryMiB, CPUs: r.Limits.CPUs, PIDs: r.Limits.PIDs, DiskGiB: r.Limits.DiskGiB}, Owner: r.Owner,
		Chosen: overlay.WorkspaceChoice{MemoryMiB: r.Chosen.MemoryMiB, CPUs: r.Chosen.CPUs, DiskGiB: r.Chosen.DiskGiB, Agents: r.Chosen.Agents}}
}

// UpdateRecord makes the adapter a workspace.RecordUpdater (FIX-2865): the change of one record under the overlay store's write lock; the store's own state of the record (the
// template version, the options, the seed state) is kept as it is.
func (w wsStateStore) UpdateRecord(ctx context.Context, id workspace.ID, change func(*workspace.Record) error) (workspace.Record, error) {
	var out workspace.Record
	_, err := w.s.UpdateWorkspace(ctx, string(id), func(o *overlay.WorkspaceRecord) error {
		r := wsRecordOf(*o)
		if err := change(&r); err != nil {
			return err
		}
		n := storeRecordOf(r)
		n.TemplateVersion, n.Options, n.AsksAgain, n.Machine, n.Seed, n.Layout, n.Agents = o.TemplateVersion, o.Options, o.AsksAgain, o.Machine, o.Seed, o.Layout, o.Agents
		*o, out = n, r
		return nil
	})
	if errors.Is(err, overlay.ErrNoWorkspaceRecord) {
		return workspace.Record{}, workspace.ErrNoRecord
	}
	return out, err
}

func (w wsStateStore) Put(ctx context.Context, r workspace.Record) error {
	rec := storeRecordOf(r)
	if old, err := w.s.WorkspaceRecords(); err == nil {
		for _, o := range old {
			if o.ID == rec.ID {
				rec.TemplateVersion, rec.Options, rec.AsksAgain = o.TemplateVersion, o.Options, o.AsksAgain
			}
		}
	}
	return w.s.PutWorkspace(ctx, rec)
}

func (w wsStateStore) Remove(ctx context.Context, id workspace.ID) error {
	return w.s.RemoveWorkspace(ctx, string(id))
}

// pinnedStateDirCheck is the overlay store's rule for the state directory (overlay.Options.LeafCheck): the exact shape PinDirs and `config check` pin, read on the open handle: mode
// 0710, no setuid, setgid or sticky bit, exactly the entry `daemon:--x` (and `group::`, `mask::`, `other::` empty), and no default list.
//
// stateDirListOK is the access list of the state directory the Bridge takes (TRIAL-FIX-10): the one of this release (the daemon's entry and, in the filtered bind mode, the filter's) or, in that mode, the
// one an EARLIER release made (the daemon's entry only), which the startup check warns about.
func stateDirListOK(access docker.ACL, daemon uint32, filter []uint32) bool {
	return access.Equal(docker.TraverseACL(daemon, filter...)) || (len(filter) == 1 && filter[0] != 0 && access.Equal(docker.TraverseACL(daemon)))
}

// What the tests do not reach (#1682 P3-2, P3-3): the mode test is implied by the exact list (chmod sets the mask and other:: entries the list compares), `unknown` matters only when
// the default list's read alone fails (docker.ReadACLFile's own tests make it fail; this package cannot), and the owner rule before this check needs a directory of another uid
// (root to make). Those three rest on review.
func pinnedStateDirCheck(daemon uint32, filter ...uint32) func(*os.File) error {
	return func(d *os.File) error {
		st, err := d.Stat()
		if err != nil {
			return err
		}
		access, def, unknown := docker.ReadACLFile(d)
		// TRIAL-FIX-10 (#3171): the list of an EARLIER release (the daemon's entry, none for the filter) is taken too, with the warning the startup check gave; the new one is what a workspace needs
		listOK := stateDirListOK(access, daemon, filter)
		if !st.IsDir() || st.Mode()&(os.ModeSetuid|os.ModeSetgid|os.ModeSticky) != 0 || st.Mode().Perm() != 0o710 || unknown || !listOK || len(def) != 0 {
			// TRIAL-FIX-4: what differs is said, not only that something does
			var why []string
			if !st.IsDir() || st.Mode()&(os.ModeSetuid|os.ModeSetgid|os.ModeSticky) != 0 {
				why = append(why, "it is not a plain directory (or has a setuid, setgid or sticky bit)")
			}
			if st.Mode().Perm() != 0o710 {
				why = append(why, fmt.Sprintf("its mode is %04o, wanted 0710", uint32(st.Mode().Perm())))
			}
			if unknown {
				why = append(why, "its access list could not be read")
			} else if diff := access.Diff(docker.TraverseACL(daemon, filter...)); diff != "" {
				mend := fmt.Sprintf("u:%d:x", daemon)
				if len(filter) == 1 && filter[0] != 0 {
					mend += fmt.Sprintf(",u:%d:x", filter[0])
				}
				why = append(why, fmt.Sprintf("its access list differs: %s (mend it with: setfacl -m %s,g::--- %s)", diff, mend, d.Name()))
			}
			if len(def) != 0 {
				why = append(why, "it has a default access list, which it must not have (setfacl -k)")
			}
			return errors.New("the state directory must be the Bridge's, mode 0710, with exactly one access-list entry, the daemon's user with --x (the W7 runbook, 2.2): " + strings.Join(why, "; "))
		}
		return nil
	}
}

// deleteConfigOf is the provider's delete configuration (ADR-038 A14): the artifact directory, when it is one the provider accepts (an absolute clean path that is not, lies inside or
// contains the state directory: an export is never deleted with its workspace). Anything else leaves delete off (nil), so a configuration the provider would refuse never stops the
// Bridge from starting; the removal then answers workspace_delete_off.
func deleteConfigOf(s workspace.Settings) *docker.DeleteConfig {
	if err := docker.CheckDeleteConfig(s.StateDir, &docker.DeleteConfig{ArtifactDir: s.ArtifactDir}); err != nil {
		return nil
	}
	return &docker.DeleteConfig{ArtifactDir: s.ArtifactDir}
}

// validArtifactDir is the artifact directory only when the provider accepts it (deleteConfigOf), so that the removal never exports into a directory its delete would then refuse.
func validArtifactDir(s workspace.Settings) string {
	if dc := deleteConfigOf(s); dc != nil {
		return dc.ArtifactDir
	}
	return ""
}

// installRemoval gives the lifecycle manager the parts of a removal that open after the runtime: the sessions of a workspace (the Claude harness's listing and the overlay's archive
// label) and the artifact directory. The export's source is the provider's helper container (WS-DELETE-2); the removal has no surface yet (slice 3), so nothing calls Remove in production.
// nil list or store keeps the removal off.
func (r *workspaceRuntime) installRemoval(list func(context.Context) ([]claudecode.Session, map[string]string, error), store sessionOverlay) {
	if r == nil || r.life == nil || list == nil || store == nil {
		return
	}
	rem := wslife.Removal{Sessions: workspaceSessions{state: r.state, list: list, store: store, principal: "operator"}, ArtifactDir: r.artifactDir}
	if r.artifactDir != "" {
		rem.Archives = archives.Recorder{Dir: r.artifactDir} // ARCHIVE-DOWNLOAD (D213)
	}
	if src := removalSourceOf(r.provider); src != nil { // never a typed nil in the interface; a provider without the export has no removal
		rem.Deleter = src
		rem.Source = src.ExportSource(r.life.artifactMax) // WS-DELETE-2: git runs in a helper container of the workspace's own image, never on the host
	}
	r.life.mgr.SetRemoval(rem)
}

// giveBackRemovals runs once when the runtime is built: every workspace of the registry that has the provider's file `removing` had a removal that did not end; the provider gives it back
// (the file is removed, nothing else is touched) and writes one line, and the workspace's page says so.
func giveBackRemovals(p workspace.Provider, reg *workspace.Registry) {
	rec := recovererOf(p)
	if rec == nil {
		return
	}
	recs, err := reg.List(context.Background())
	if err != nil {
		return
	}
	ids := make([]workspace.ID, 0, len(recs))
	for _, r := range recs {
		ids = append(ids, r.ID)
	}
	rec.RecoverRemovals(context.Background(), ids)
}

// frozenThawer is what a provider that can pause a workspace's container offers (the Docker provider's RecoverFrozen).
type frozenThawer interface {
	RecoverFrozen(ctx context.Context) (int, error)
}

// thawFrozen runs once when the runtime is built (FREEZE, task #2749): every paused workspace container that carries this Bridge's label is unpaused, one line says how many. A Bridge
// that was killed between the pause and the unpause of a bundle would otherwise leave the workspace's processes frozen for good. A provider that cannot pause has nothing to thaw; an error
// is said and the start goes on (the freeze's own timer and the next bundle's refusal do not depend on it).
func thawFrozen(p workspace.Provider) {
	t, ok := p.(frozenThawer)
	if !ok {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	n, err := t.RecoverFrozen(ctx)
	switch {
	case err != nil:
		slog.Warn("workspaces paused by an earlier Bridge could not be looked for", "event", "workspace_unfreeze", "outcome", "unknown")
	case n > 0:
		slog.Info("workspaces paused by an earlier Bridge went on", "event", "workspace_unfreeze", "outcome", "recovered", "count", n)
	}
}
