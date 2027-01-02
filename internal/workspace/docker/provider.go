package docker

import (
	"context"
	"errors"
	"io/fs"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/nevzatcirak/cirak/internal/adapters/claudecode"
	"github.com/nevzatcirak/cirak/internal/owner"
	"github.com/nevzatcirak/cirak/internal/reasontext"
	"github.com/nevzatcirak/cirak/internal/workspace"
	"github.com/nevzatcirak/cirak/internal/workspace/egressproxy"
	"github.com/nevzatcirak/cirak/internal/workspace/wslife"
)

// Config is what the Docker provider needs. The wiring supplies the real file system (OSFS), the registry over workspaces.json and the admission check of ADR-022.
type Config struct {
	// UIDMap is the daemon's own uid map (CONTAINER-UID, #1763): the host uid of the container's user is read from it. Nil: no workspace can be made (the user is then unknown, and an
	// access list cannot name it).
	UIDMap UIDMapSource
	// FilterUID is the filter's uid (the owner of its socket) with Filtered in the bind mode: the folders the filter walks to look at a bind source carry its search entry (TRIAL-FIX-9). 0: none.
	FilterUID uint32
	// UIDMapStated says that UIDMap is the operator's statement (workspace.docker.uid_map, D256) and not the daemon's own process: the first workspace that starts then proves it (proveStatedUIDMap).
	UIDMapStated bool
	Socket       string // the rootless daemon's socket, a path (the `unix://` prefix of workspace.docker.host is cut by the caller)
	BridgeID     string // the value of the `cirak.bridge` label: List matches only containers with it
	StateDir     string // workspace.state_dir
	BridgeUID    uint32
	// Filtered is workspace.docker.mode filtered (DOCKER-1 DF-2): Socket is the filter's, accepted by its owner and its identity answer; the daemon's uid, which the state directory's access
	// lists name, is the filter's to tell.
	Filtered bool
	// Volume is volume mode (DOCKER-1b): for a daemon that runs as root, with no path of the host named. Only with Filtered; every bind of the state tree is sent as a mount of a volume.
	Volume *VolumeMode
	// DaemonUID, with Filtered, is the daemon's uid the operator configured (workspace.docker.daemon_uid, D189) and the caller already checked against the filter's identity answer: the provider does not ask again, and refuses a filtered config without it (FIX-2454-2, review #2487 P3-3).
	DaemonUID uint32
	// StartMinFreeGiB is workspace.start_min_free_gib (START-SPACE, task #2505): the free space a Start of an existing workspace needs; zero is DefaultStartMinFreeGiB. A Create keeps its own, larger bound.
	StartMinFreeGiB int
	Templates       *workspace.Templates
	Registry        *workspace.Registry
	CheckRoot       func(ctx context.Context, root string) error // exists and is admitted (ADR-022); nil refuses every create
	MaxWorkspaces   int                                          // lifecycle `max_workspaces`
	// HostMemoryMiB is workspace.host_memory_mib (LIMITS-1, ADR-022 A2 section 5.4): the most the memory limits of the running workspaces may add up to. A start that would pass it
	// is refused workspace_host_full. Zero: not checked.
	HostMemoryMiB int
	// HostMemoryRead reads the host's free memory for the memory gate of a run's start (MEMORY-GATE, D224 (2)): ReadHostMemory in the Bridge. Nil: no gate (a test, a provider
	// that is not wired).
	HostMemoryRead func() (HostMemory, error)
	// WantedLimits says what the limits of a workspace should be now (its project's settings under its template, LIMITS-2); false: nothing is wanted, the container keeps what it has. Nil: never.
	WantedLimits func(ctx context.Context, r workspace.Record) (workspace.Limits, bool)
	// HostDiskGiB is workspace.host_disk_gib (SPLIT-1, ADR-022 A2 section 5.4): the most the disk_gib of the workspaces that are not deleted may add up to. A create that would pass it is
	// refused workspace_disk_full; under an xfs project quota (DiskBound "quota") it is not counted, the quota is the bound. Zero: not checked.
	HostDiskGiB int
	// SecretPath is W3's: the host path of a workspace's `opencode.password` once W3 has made it. Without it no secret is mounted.
	SecretPath func(id workspace.ID) (string, bool)
	// VP1: AppsDir is the host directory of Cirak's parts volume (the operator's, built like an image), AppsFS reads it (nil: the real directory). Empty AppsDir: no workspace gets apps.
	AppsDir string
	AppsFS  func(dir string) fs.FS
	FS      FS
	Now     func() time.Time
	// WorkDirs names the folders whose work a stop reads once before it stops the container (WORK-STATE, D215): /work or /work/<agent>. nil: nothing is read, and a stopped workspace says "Not known while it sleeps".
	WorkDirs func(ctx context.Context, id workspace.ID) []string
	// PublishedCommit is the commit the publication record holds for the agent of a folder ("" when the Bridge never published it); ok is false when the record could not be read, and a nil hook is the
	// same: the work's "On GitHub" is then "Not known", never "never published" (FIX-2809 P2-2).
	PublishedCommit func(id workspace.ID, dir string) (commit string, ok bool)
	// OnRemake (WS-UPGRADE slice 2) is told the closed outcome (RemakeMade, RemakeForward, RemakeBack, RemakeStrayGone) of a replacement of a workspace's container and whether the old container's parts source was another directory than the configured one (yes or no, never the path); nil is not told.
	OnRemake func(id workspace.ID, outcome string, oldParts bool)
	// Profiles is the harness profile store (ADR-038 A2 HP2); nil: no profile, and a template that names one is refused profile_missing.
	Profiles *ProfilesConfig
	// Peer reads the uid at the other end of a connection to the daemon (SO_PEERCRED on Linux); nil means the operating system's. It is read at every new connection.
	Peer func(net.Conn) (uint32, error)
	// ClaudeRunMax is the run cap of a Claude run in a workspace (W4): the wrapper in the container stops the child at it, without the Bridge. Zero refuses the spawner.
	ClaudeRunMax time.Duration
	// ClaudeReapWitness answers, after a Claude run's wrapper ended, whether no process of the run is left in the workspace, as seen from OUTSIDE the container (the
	// daemon, never the container itself: review #1171 F1). The wrapper's marker is written where a same-uid child can write too, so it is advisory: the run's guard is
	// released only when the marker, the wrapper's normal exit and this witness all agree. nil (the mechanism is a maintainer decision, task #1173 DESIGN-QUESTION) means
	// no run is ever proven reaped: its execution ends unknown and the guard stays held.
	ClaudeReapWitness func(ctx context.Context, id workspace.ID) (bool, error)
	// ReapFromOutside makes the provider prove a Claude run's end itself, from the daemon's process list of the container (reap.go, ADR-038 A7): the baseline is taken when the run
	// starts and the rule is applied when it ended. It is what the running Bridge sets. ClaudeReapWitness, when set, is used instead (a test's witness); with neither, no run is ever
	// proven ended and its execution ends unknown.
	ReapFromOutside bool
	// OpenCode is slice W3's; nil keeps the provider as W2 built it.
	OpenCode *OpenCodeConfig
	// Egress is the egress proxy for every template whose harness calls a model (D106); nil means OpenCode's ProxyImage is read, and without either there is no proxy.
	Egress *EgressConfig
	// CodeServer is slice CS1's; nil leaves code-server unreachable.
	CodeServer *CodeServerConfig
	// Delete is slice W6's switch: nil (the default) means no workspace is ever deleted. It is set only when the operator turned delete on.
	Delete *DeleteConfig
	// CleanTimeout bounds one cleaner run (WS-CLEAN, ADR-038 A12: the removal by the workspace's own uid when the Bridge's failed); zero means ten minutes. CleanPoll is how often
	// the cleaner's end is asked for; zero means a quarter of a second.
	CleanTimeout, CleanPoll time.Duration
	// ExportTimeout bounds one export run (WS-DELETE-2, ADR-038 A14 slice 2: the helper container that reads the work tree); zero means thirty minutes.
	ExportTimeout time.Duration
}

var (
	bridgeIDPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,63}$`)
	imageUser       = regexp.MustCompile(`^[1-9][0-9]*(:[1-9][0-9]*)?$`)
)

// Provider is the Docker provider of ADR-038 section 7: plain containers on a rootless daemon, one internal network per workspace.
type Provider struct {
	cfg           Config
	readExport    func(scratch, claudeDir string, max int64, emit func(wslife.Item) error) (wslife.NotKept, error) // a test replaces it (the fake daemon writes no files); nil is the real reader
	recheckDir    string                                                                                           // FIX-2270: a test points the recheck before an agent's removal at a real directory (the fake daemon writes none); empty is the scratch directory
	bundleDir     string                                                                                           // a test points the reading of the bundle at a real directory (the fake daemon and file system write none); empty is the scratch directory
	daemonUID     uint32                                                                                           // the owner of the daemon's socket (CheckSocket): the one named user of the workspace plane besides the Bridge (W7-ACL, D103)
	eng           *Engine
	rm            removalState // FIX-2063: the removals that are running (the mark that Start and Create refuse)
	mu            sync.Mutex
	ok            bool       // the daemon was seen to be rootless
	swap          bool       // and its kernel accounts swap (GET /info SwapLimit): the value of a container's MemorySwap is then its memory, else -1 (swapFor), under mu
	appsMu        sync.Mutex // A3 UP2: the answer of the apps volume's pin check for relay connections, kept for a minute
	appsSeen      map[string]appsStamp
	relayMu       sync.Mutex // A3 UP2: the relay connections per workspace and the ids of relay execs that ended
	relayN        map[workspace.ID]int
	relayQ        []string
	codeN         map[workspace.ID]int // the connections an open editor holds, under relayMu (CS2)
	csMu          sync.Mutex           // CS2: the code-server starts, one per workspace
	cs            map[workspace.ID]*codeRun
	relaySet      map[string]struct{}
	ownMu         sync.Mutex
	ownRun        map[string]execKind // which of own are Claude runs (the rest are service execs, attached.go)
	own           map[string]struct{} // the exec ids the runner started (W5: an exec that is not here is an attached human)
	fmu           sync.Mutex
	fwds          map[workspace.ID]Forwarder // the open forwarders (W3)
	cuidMu        sync.Mutex
	uidProven     atomic.Bool                      // D256: the stated uid map was proved by a file a container user made
	cuser         map[workspace.ID]string          // the image user of each workspace this process made or looked up (CONTAINER-UID): the uid is worked out from the map again every time
	cfwds         map[workspace.ID]Forwarder       // the open code-server forwarders (CS1), under the same lock
	limMu         sync.Mutex                       // LIMITS-2: one apply of limits at a time (the daemon's update and the record are one step)
	runMu         sync.Mutex                       // SHARE-1 (ADR-022 A2 2.5): the runs of each workspace that are starting or running, counted where the starts are made, against max_runs
	runN          map[workspace.ID][]string        // the container working directory of each run that holds a slot, per workspace
	archiving     map[workspace.ID]map[string]bool // AGENT-ARCHIVE: the container directories (/work/<agent>) of the agents being archived, per workspace (under runMu)
	stops         map[workspace.ID]uint64          // OOM-SENTENCE: how many times the Bridge itself stopped each workspace's container (under runMu); a run that saw it change ended by the Bridge's own kill
	projRunsMu    sync.Mutex                       // the source of a project's max_runs (SetProjectRuns)
	projRuns      func(project string) int
	memMu         sync.Mutex // FIX-2022: the check of the host memory bound and the reservation that follows it are one step under this lock
	memResv       map[workspace.ID]memReservation
	toolMu        sync.Mutex // TOOLCHAIN-3: the first-open installer, one at a time per workspace, and who is running it now
	toolLocks     map[workspace.ID]chan struct{}
	preparing     map[workspace.ID]int
	frzMu         sync.Mutex // FREEZE (task #2749): the freezes that are held, one per workspace
	frozen        map[workspace.ID]*freezeHold
	freezeMax     time.Duration // the longest freeze; 0 is maxFreeze (a test shortens it)
	unfreezeEvery time.Duration // how often a failed unpause is tried again; 0 is defaultUnfreezeEvery
}

// runAcquire takes one of the workspace's run slots when fewer than max runs hold one; false is a full workspace (the caller refuses the run: no queue, a queued run is a run whose start
// the person does not see, DQ-3). The count and the check are one step under the provider's own mutex, so two starts at the same moment cannot both take the last slot.
// AGENT-ARCHIVE: a run in the directory of an agent being archived (or below it) is refused (archiving true) in the same step, so that no run starts between the archive's check and its removal.
func (p *Provider) runAcquire(id workspace.ID, max int, wd string) (ok, archiving bool) {
	p.runMu.Lock()
	defer p.runMu.Unlock()
	for d := range p.archiving[id] {
		if wd == d || strings.HasPrefix(wd, d+"/") {
			return false, true
		}
	}
	if p.runN == nil {
		p.runN = map[workspace.ID][]string{}
	}
	if len(p.runN[id]) >= max {
		return false, false
	}
	p.runN[id] = append(p.runN[id], wd)
	return true, false
}

// runRelease gives the slot of the run in wd back; it drops an empty entry, and a release that has nothing to give back changes nothing.
func (p *Provider) runRelease(id workspace.ID, wd string) {
	p.runMu.Lock()
	defer p.runMu.Unlock()
	l := p.runN[id]
	for i, d := range l {
		if d == wd {
			l = append(l[:i:i], l[i+1:]...)
			break
		}
	}
	if len(l) == 0 {
		delete(p.runN, id)
	} else {
		p.runN[id] = l
	}
}

// stopsOf is how many times the Bridge itself stopped the workspace's container in this process; stopped counts one more, before the stop is asked for.
func (p *Provider) stopsOf(id workspace.ID) uint64 {
	p.runMu.Lock()
	defer p.runMu.Unlock()
	return p.stops[id]
}

func (p *Provider) stopped(id workspace.ID) {
	p.runMu.Lock()
	defer p.runMu.Unlock()
	if p.stops == nil {
		p.stops = map[workspace.ID]uint64{}
	}
	p.stops[id]++
}

// oomWatch is read at a run's start: when its window starts, the container's start time then, and the Bridge's own stops of it so far. ok is false when the daemon cannot say, and a
// run that started without it never says it ran out of memory (OOM-SENTENCE).
type oomWatch struct {
	ok        bool
	startedAt string
	stops     uint64
	since     time.Time // the run's window starts here (taken before the daemon is asked anything)
}

func (p *Provider) watchOOM(ctx context.Context, id workspace.ID) oomWatch {
	since := p.cfg.Now()
	stops := p.stopsOf(id)
	ci, err := p.eng.InspectContainer(ctx, ContainerName(id))
	if err != nil {
		return oomWatch{}
	}
	return oomWatch{ok: true, startedAt: ci.State.StartedAt, stops: stops, since: since}
}

// outOfMemory says whether a run that started with w (and ended by SIGKILL, or by itself: OUT-OF-MEMORY, task #2753) had an out-of-memory kill of the workspace in its window, and the workspace's memory limit: the daemon has an
// `oom` event of the container in the window (one per kill, FIX-2267: the container's OOMKilled flag stays true until its next start, so its change missed every kill after the first,
// also the one after a person raised the memory as the sentence advises), the container was not started again meanwhile, and no stop of the Bridge's own fell between (its stop ends a
// container by SIGKILL after the daemon's grace). Anything the daemon cannot say is "no": the sentence is never said on a guess.
func (p *Provider) outOfMemory(ctx context.Context, id workspace.ID, w oomWatch) (int, bool) {
	if !w.ok {
		return 0, false
	}
	ci, err := p.eng.InspectContainer(ctx, ContainerName(id))
	if err != nil || ci.State.StartedAt != w.startedAt || p.stopsOf(id) != w.stops {
		return 0, false
	}
	if n, err := p.eng.OOMEvents(ctx, ContainerName(id), w.since, p.cfg.Now()); err != nil || n == 0 {
		return 0, false
	}
	mib := 0
	if r, err := p.known(ctx, id); err == nil {
		if l, ok := p.limitsOf(r); ok {
			mib = l.MemoryMiB
		}
	}
	return mib, true
}

// RunsOf is the number of runs of a workspace that hold a slot now (starting or running).
func (p *Provider) RunsOf(id workspace.ID) int {
	p.runMu.Lock()
	defer p.runMu.Unlock()
	return len(p.runN[id])
}

// AgentRunning says whether a run holds a slot in the agent's directory (/work/<agent> or below it; layout 1's one agent is "" and its directory /work, which holds every run).
func (p *Provider) AgentRunning(id workspace.ID, dir string) bool {
	p.runMu.Lock()
	defer p.runMu.Unlock()
	for _, d := range p.runN[id] {
		if d == dir || strings.HasPrefix(d, dir+"/") {
			return true
		}
	}
	return false
}

// SetProjectRuns gives the provider the source of a project's max_runs (the console's, LIMITS-1: 0 is "not set"). It is read at each run, so a change takes effect at the next run, with no new
// container; nil (the default) reads none and the template's value counts.
func (p *Provider) SetProjectRuns(f func(project string) int) {
	p.projRunsMu.Lock()
	p.projRuns = f
	p.projRunsMu.Unlock()
}

func (p *Provider) projectRuns(project string) int {
	p.projRunsMu.Lock()
	f := p.projRuns
	p.projRunsMu.Unlock()
	if f == nil || project == "" {
		return 0
	}
	if n := f(project); n >= 1 && n <= workspace.MaxMaxRuns {
		return n
	}
	return 0 // not set, or a value outside 1 to 16 (the registry holds none): the template's counts
}

// runsLimit is max_runs of the workspace: its project's, when the console set one, else its template's (task #2044, ADR-022 A2 5.1), whose default follows the workspace's memory (MEMORY-GATE). It fails closed (task #2033, P3-2 of #2027): a registry that
// cannot answer is an error (the run is refused, nothing is exec'd), and with neither a project's value nor a template (gone) the workspace is limited to one run (the default may be above what
// the template said, so it is not used).
func (p *Provider) runsLimit(ctx context.Context, id workspace.ID) (int, error) {
	r, err := p.known(ctx, id)
	if err != nil {
		return 0, err
	}
	n := p.projectRuns(r.Binding.Project)
	if n < 1 {
		tpl, ok := p.cfg.Templates.Lookup(r.Template)
		if !ok {
			return 1, nil
		}
		mem := 0 // MEMORY-GATE: the template's max_runs, else the default of the memory the workspace was made with (its project's, or the template's)
		if lim, ok := p.limitsOf(r); ok {
			mem = lim.MemoryMiB
		}
		n = tpl.RunsLimitFor(mem)
	}
	if c := r.Chosen.Agents; c > 0 && c < n { // RESOURCES-BY-JOB: the agents Chat chose, never above the ceiling just read
		return c, nil
	}
	return n, nil
}

// CheckSpaceOf is the free-space watermark of a workspace, for the copy of an agent into a running workspace (ADR-022 A2 2.2 step 1): the disk_gib the record says the workspace was made with
// (LIMITS-1, the project's or the template's), as Start reads it; a record without limits (made before them) has its template's.
func (p *Provider) CheckSpaceOf(ctx context.Context, id workspace.ID) error {
	r, err := p.known(ctx, id)
	if err != nil {
		return err
	}
	disk := p.disk(r.Template)
	if !r.Limits.IsZero() {
		disk = r.Limits.DiskGiB
	}
	return CheckSpace(p.cfg.FS, p.cfg.StateDir, disk)
}

// memReservation is the memory a start in flight holds against the host bound from its check until its record is `running` (or it failed): n starts of one workspace hold one share.
type memReservation struct{ mib, n int }

// pinSrc is the path a pinned file of claude/ is written to, checked and mounted from: the file itself in the bind mode, the pinned file of the workspace's own directory in volume mode.
func (p *Provider) pinSrc(path string) string {
	if p.cfg.Volume != nil {
		return p.cfg.Volume.pinnedPath(path)
	}
	return path
}

// DaemonUID is the owner of the daemon's socket, the one named user of the workspace plane besides the Bridge (W7-ACL, D103).
func (p *Provider) DaemonUID() uint32 { return p.daemonUID }

// New validates the configuration and the socket (7.1) and contacts nothing: the daemon is first asked at the first call.
func New(cfg Config) (*Provider, error) {
	if !bridgeIDPattern.MatchString(cfg.BridgeID) || cfg.StateDir == "" || cfg.StateDir[0] != '/' || cfg.Registry == nil || cfg.Templates == nil ||
		cfg.FS == nil || cfg.MaxWorkspaces < 1 || cfg.BridgeUID == 0 {
		return nil, &workspace.Error{Code: workspace.CodeInvalid, Reason: workspace.ReasonInvalidSpec}
	}
	if cfg.Delete != nil {
		d := *cfg.Delete // a copy: the caller's value is never changed
		if err := checkDeleteConfig(cfg.StateDir, &d); err != nil {
			return nil, err
		}
		cfg.Delete = &d
	}
	if cfg.Egress != nil {
		eg := *cfg.Egress // a copy
		if !proxyImagePattern.MatchString(eg.ProxyImage) || cfg.OpenCode != nil && cfg.OpenCode.ProxyImage != "" && cfg.OpenCode.ProxyImage != eg.ProxyImage {
			return nil, &workspace.Error{Code: workspace.CodeInvalid, Reason: workspace.ReasonInvalidSpec} // one proxy image: two different ones are a mistake, not a choice
		}
		cfg.Egress = &eg
	}
	if cfg.OpenCode != nil {
		oc := *cfg.OpenCode // a copy: the caller's value is never changed
		if oc.ProxyImage == "" && cfg.Egress != nil {
			oc.ProxyImage = cfg.Egress.ProxyImage
		}
		if !proxyImagePattern.MatchString(oc.ProxyImage) || oc.ExecRelay && oc.Upstream != nil {
			return nil, &workspace.Error{Code: workspace.CodeInvalid, Reason: workspace.ReasonInvalidSpec}
		}
		if oc.WriteNew == nil {
			oc.WriteNew = OSWriteNew
		}
		if oc.Listen == nil {
			uid := cfg.BridgeUID
			oc.Listen = func(dir string, dial func(context.Context) (net.Conn, error)) (Forwarder, error) {
				return ListenForwarder(dir, uid, OSPeerUID, dial)
			}
		}
		cfg.OpenCode = &oc
		if cfg.Egress == nil { // the older place of the image still works: the same proxy, from the OpenCode wiring
			cfg.Egress = &EgressConfig{ProxyImage: oc.ProxyImage}
		}
	}
	if cfg.Profiles != nil {
		pc := *cfg.Profiles // a copy: the caller's value is never changed
		if pc.Source == nil {
			return nil, &workspace.Error{Code: workspace.CodeInvalid, Reason: workspace.ReasonInvalidSpec}
		}
		if pc.CreateFile == nil {
			pc.CreateFile = OSCreateFile
		}
		if pc.WriteFile == nil {
			pc.WriteFile = OSWriteFile
		}
		if pc.ReadFile == nil {
			pc.ReadFile = OSReadFile
		}
		cfg.Profiles = &pc
	}
	if cfg.CodeServer != nil {
		cs := *cfg.CodeServer // a copy: the caller's value is never changed
		if cs.ExecRelay && cs.Upstream != nil {
			return nil, &workspace.Error{Code: workspace.CodeInvalid, Reason: workspace.ReasonInvalidSpec}
		}
		if cs.Listen == nil {
			uid := cfg.BridgeUID
			cs.Listen = func(dir, name string, dial func(context.Context) (net.Conn, error)) (Forwarder, error) {
				return ListenForwarderAs(dir, name, uid, OSPeerUID, dial)
			}
		}
		cfg.CodeServer = &cs
	}
	if err := checkAppsDir(cfg.FS, cfg.AppsDir, cfg.StateDir, cfg.BridgeUID); err != nil {
		return nil, err
	}
	if cfg.Volume != nil && !cfg.Filtered {
		return nil, &workspace.Error{Code: workspace.CodeInvalid, Reason: workspace.ReasonInvalidSpec} // volume mode is the filter's: a root daemon is never reached without it
	}
	var owner, daemon uint32 // the socket's owner (the peer of every connection) and the daemon's user (the state directory's one named entry)
	var err error
	if cfg.Filtered && cfg.DaemonUID != 0 && cfg.Volume == nil {
		// the identity was asked once by the caller (the startup check) and is passed on: the socket is checked again by its file, never asked again
		owner, err = CheckFilterSocket(cfg.FS, cfg.Socket, cfg.BridgeUID)
		daemon = cfg.DaemonUID
		if err == nil && (daemon == cfg.BridgeUID || daemon == owner) {
			err = refuseSocket()
		}
	} else if cfg.Filtered {
		if cfg.Volume != nil {
			_, owner, err = ResolveFilteredDaemonMode(context.Background(), cfg.FS, cfg.Socket, cfg.BridgeUID, 0, cfg.Peer, true) // volume mode: no uid is configured (a root daemon has none to name); the identity must be a volume-mode one
		} else {
			err = refuseSocket() // the daemon's uid is the operator's (D189): a filtered provider is given it, it never learns it from the filter
		}
	} else {
		owner, err = checkSocketOwner(cfg.FS, cfg.Socket, cfg.BridgeUID)
		daemon = owner
	}
	if err != nil {
		return nil, err
	}
	if cfg.Volume != nil {
		daemon = VolumeDaemonUID // DOCKER-1b: the daemon is root's; the lists of the plane name a uid that is nobody's (VolumeDaemonUID)
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	p := &Provider{cfg: cfg, daemonUID: daemon, eng: newEngineFor(cfg, peerCheck(cfg.Peer, cfg.BridgeUID, owner)), fwds: map[workspace.ID]Forwarder{}, cfwds: map[workspace.ID]Forwarder{}}
	if cfg.OpenCode != nil && cfg.OpenCode.ExecRelay { // A3 UP2: the copies above are this provider's own
		cfg.OpenCode.Upstream = p.relayUpstream(OpenCodePort)
	}
	if cfg.CodeServer != nil && cfg.CodeServer.ExecRelay {
		cfg.CodeServer.Upstream = p.relayUpstream(CodeServerPort)
	}
	return p, nil
}

func (p *Provider) Kind() string { return "docker" }

// RefusedCalls is how many Engine calls the allowlist refused: the provider asks for none that is forbidden, so it stays 0.
func (p *Provider) RefusedCalls() int64 { return p.eng.Refused() }

func unavailable() error {
	return &workspace.Error{Code: workspace.CodeUpstream, Reason: workspace.ReasonUnavailable}
}
func openCodeNotWired() error {
	return &workspace.Error{Code: workspace.CodeForbidden, Reason: workspace.ReasonOpenCodeNotWired}
}

func notBuilt() error {
	return &workspace.Error{Code: workspace.CodeForbidden, Reason: workspace.ReasonNotBuilt}
}

// fail turns any daemon or file error into a closed reason; a context that ended stays itself.
func fail(err error) error {
	if err == nil {
		return nil
	}
	var we *workspace.Error
	switch {
	case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		return err
	case errors.As(err, &we):
		return err
	}
	return unavailable()
}

// proxyFail is fail for the start of the egress proxy: what fail would call workspace_unavailable is workspace_proxy (a cancelled context and a closed error pass through).
func proxyFail(err error) error {
	var we *workspace.Error
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) || errors.As(err, &we) {
		return fail(err)
	}
	return &workspace.Error{Code: workspace.CodeUpstream, Reason: workspace.ReasonProxy}
}

func status(err error) int {
	var e *engineError
	if errors.As(err, &e) {
		return e.Status
	}
	return 0
}

// verify asks the daemon, once, whether it is rootless (`SecurityOptions` has `name=rootless`): a rootful daemon is never used (7.1).
func (p *Provider) verify(ctx context.Context) error {
	p.mu.Lock()
	ok := p.ok
	p.mu.Unlock()
	if ok {
		return nil
	}
	i, err := p.eng.Info(ctx)
	if err != nil {
		if status(err) == http.StatusBadRequest { // a daemon answers 400 to a version outside its range: ask the range, so the refusal can be named (task #1755)
			if r, verr := p.eng.Version(ctx); verr == nil {
				if cerr := r.Check(); cerr != nil {
					return cerr
				}
			}
		}
		return fail(err)
	}
	if p.cfg.Volume != nil { // DOCKER-1b: a daemon that runs as root is taken in volume mode: the filter admits no bind, so there is no path of the host to reach
		p.mu.Lock()
		p.ok, p.swap = true, i.SwapLimit
		p.mu.Unlock()
		return nil
	}
	for _, o := range i.SecurityOptions {
		if o == "name=rootless" {
			p.mu.Lock()
			p.ok, p.swap = true, i.SwapLimit
			p.mu.Unlock()
			return nil
		}
	}
	return &workspace.Error{Code: workspace.CodeForbidden, Reason: workspace.ReasonDaemonNotRootless}
}

// swapFor is the MemorySwap a container made with the memory limit mem has: mem itself (no swap above the limit, D139 DQ-8) where the daemon's kernel accounts swap, and -1 where it does
// not (the daemon stores -1 for it, so asking for mem would make every container look changed: FIX-2022-2, review #2025 P3-5). It is read from GET /info, which verify asked first.
func (p *Provider) swapFor(mem int64) int64 {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.swap {
		return mem
	}
	return -1
}

func (p *Provider) disk(t string) int {
	if tpl, ok := p.cfg.Templates.Lookup(t); ok {
		return tpl.DiskGiB
	}
	return 1
}

// withLimits is the template with the limits a workspace is made with (its project's, checked by Effective) in place of its own.
func withLimits(t workspace.Template, l workspace.Limits) workspace.Template {
	t.MemoryMiB, t.CPUs, t.PIDs, t.DiskGiB = l.MemoryMiB, l.CPUs, l.PIDs, l.DiskGiB
	return t
}

// limitsOf are the limits the record's container carries: the recorded ones, or the template's own for a record made before they were recorded (and a template that is gone: none).
func (p *Provider) limitsOf(r workspace.Record) (workspace.Limits, bool) {
	if !r.Limits.IsZero() {
		return r.Limits, true
	}
	if tpl, ok := p.cfg.Templates.Lookup(r.Template); ok {
		return workspace.TemplateLimits(tpl), true
	}
	return workspace.Limits{}, false
}

// DiskQuota says whether an xfs project quota bounds each workspace (DiskBound "quota"): the disk sum of workspace.host_disk_gib is then not counted (SPLIT-1).
func (p *Provider) DiskQuota() bool { return DiskBound(p.cfg.FS, p.cfg.StateDir) == "quota" }

// checkDiskSum refuses a create whose disk_gib, with that of every workspace that is not deleted, would pass workspace.host_disk_gib (ADR-022 A2 section 5.4, SPLIT-1): several workspaces of
// one project count once each. A disk limit is not reserved by the file system, so the sum is the operator's bound on the overcommit, as the memory's is. Under an xfs project quota the
// quota bounds each workspace and the sum is not counted; without a bound nothing is checked. recs is the list Create read (under the provider's own create path: a workspace made
// concurrently by another ensure of another project may pass once, as the watermark may).
// recordLabel is how a refusal's sentence names a workspace (reasontext.Label): `<project>/<workspace>` of a project's, its ID otherwise.
func recordLabel(r workspace.Record) string {
	return reasontext.Label(r.Binding.Project, r.Binding.Workspace, string(r.ID))
}

func (p *Provider) checkDiskSum(recs []workspace.Record, disk int) error {
	if p.cfg.HostDiskGiB <= 0 || DiskBound(p.cfg.FS, p.cfg.StateDir) == "quota" {
		return nil
	}
	sum := disk
	var names []string
	for _, r := range recs {
		if r.Status == workspace.StatusDeleted {
			continue
		}
		l, _ := p.limitsOf(r) // the record's own disk, the template's where it records none
		sum += l.DiskGiB
		names = append(names, recordLabel(r))
	}
	if sum > p.cfg.HostDiskGiB {
		return &workspace.Error{Code: workspace.CodeForbidden, Reason: workspace.ReasonDiskFull,
			Detail: &reasontext.Detail{Used: int64(sum - disk), Own: int64(disk), Bound: int64(p.cfg.HostDiskGiB), Names: names}}
	}
	return nil
}

// memorySumLocked is the sum reserveHostMemory compares with workspace.host_memory_mib for a start of r whose memory is own: the running records (a raise in flight at its new value) and
// the reservations of the starts in flight, r itself once; the labels of what it counts, for the sentence (LIVE-1, task #2120). memMu is held by the caller.
func (p *Provider) memorySumLocked(recs []workspace.Record, r workspace.Record, own int) (int, []string) {
	sum := own
	running := map[workspace.ID]bool{}
	var names []string
	for _, o := range recs {
		if o.ID == r.ID || o.Status != workspace.StatusRunning {
			continue
		}
		running[o.ID] = true
		names = append(names, recordLabel(o))
		l, _ := p.limitsOf(o)
		m := l.MemoryMiB
		if h, ok := p.memResv[o.ID]; ok && h.mib > m { // FIX-2058 (review #2061 P2-1): a raise in flight of a running workspace counts at its new value until its record is put
			m = h.mib
		}
		sum += m
	}
	for id, h := range p.memResv {
		if id != r.ID && !running[id] {
			sum += h.mib
			for _, o := range recs { // a start in flight: its record is not running yet, but it counts
				if o.ID == id {
					names = append(names, recordLabel(o))
				}
			}
		}
	}
	return sum, names
}

// reserveHostMemory refuses a start that would take the memory limits of the running workspaces, with this one's, over workspace.host_memory_mib (ADR-022 A2 section 5.4: a limit is a
// cap, not a reservation, so the sum is the operator's bound on the overcommit). The check and the reservation are one step under memMu, because a workspace's record becomes `running`
// only at the end of Start, many daemon calls later (FIX-2022, review #2024 P2-1): the sum counts the running records and the reservations of the starts in flight (a workspace once: a
// running one at the larger of its record and its reservation, so that a raise in flight counts at its new value), and the caller releases its own with the returned function when its record is `running` or the start failed. The workspace being
// started is not counted twice. Without a bound it reserves nothing.
func (p *Provider) reserveHostMemory(ctx context.Context, r workspace.Record) (func(), error) {
	if p.cfg.HostMemoryMiB <= 0 {
		return func() {}, nil
	}
	p.memMu.Lock()
	defer p.memMu.Unlock()
	recs, err := p.cfg.Registry.List(ctx)
	if err != nil {
		return nil, fail(err)
	}
	own, _ := p.limitsOf(r)
	sumOf := func(recs []workspace.Record) (int, []string) { return p.memorySumLocked(recs, r, own.MemoryMiB) }
	sum, names := sumOf(recs)
	if sum > p.cfg.HostMemoryMiB && p.settleStopped(ctx, recs, r.ID) {
		// STOP-BTN (task #2123): a record that says `running` for a container the daemon says is stopped (by hand, a reboot, an OOM kill) counted for ever; the records are now the daemon's
		// word and the sum is made again before the start is refused
		if recs, err = p.cfg.Registry.List(ctx); err != nil {
			return nil, fail(err)
		}
		sum, names = sumOf(recs)
	}
	if sum > p.cfg.HostMemoryMiB {
		return nil, &workspace.Error{Code: workspace.CodeUpstream, Reason: workspace.ReasonHostFull,
			Detail: &reasontext.Detail{Used: int64(sum - own.MemoryMiB), Own: int64(own.MemoryMiB), Bound: int64(p.cfg.HostMemoryMiB), Names: names}}
	}
	if p.memResv == nil {
		p.memResv = map[workspace.ID]memReservation{}
	}
	h := p.memResv[r.ID]
	p.memResv[r.ID] = memReservation{mib: own.MemoryMiB, n: h.n + 1}
	var once sync.Once
	return func() {
		once.Do(func() {
			p.memMu.Lock()
			defer p.memMu.Unlock()
			if h := p.memResv[r.ID]; h.n > 1 {
				p.memResv[r.ID] = memReservation{mib: h.mib, n: h.n - 1}
			} else {
				delete(p.memResv, r.ID)
			}
		})
	}, nil
}

// settleStopped brings the records of the running workspaces (but the one being started and the ones with a start or a raise in flight) to the daemon's word where the daemon says
// `stopped`, and says whether it changed any. A daemon that cannot answer, or that does not know the container, changes nothing: the record stays and the memory counts. The caller holds memMu.
func (p *Provider) settleStopped(ctx context.Context, recs []workspace.Record, self workspace.ID) bool {
	changed := false
	for _, o := range recs {
		if o.ID == self || o.Status != workspace.StatusRunning {
			continue
		}
		if _, inFlight := p.memResv[o.ID]; inFlight {
			continue
		}
		if st, err := p.Status(ctx, o.ID); err != nil || st != workspace.StatusStopped {
			continue
		}
		if _, err := p.put(ctx, o, workspace.StatusStopped); err == nil {
			changed = true
		}
	}
	return changed
}

func workspaceOf(r workspace.Record) workspace.Workspace {
	return workspace.Workspace{ID: r.ID, Root: r.Root, Template: r.Template, Worker: r.Worker, Kind: "docker", Status: r.Status, Binding: r.Binding}
}

func (p *Provider) put(ctx context.Context, r workspace.Record, st workspace.Status) (workspace.Record, error) {
	r.Status, r.UpdatedAt = st, p.cfg.Now()
	if err := p.cfg.Registry.Put(ctx, r); err != nil {
		return r, err
	}
	return r, nil
}

func (p *Provider) Create(ctx context.Context, spec workspace.Spec) (workspace.Workspace, error) {
	if err := ctx.Err(); err != nil {
		return workspace.Workspace{}, err
	}
	invalid := &workspace.Error{Code: workspace.CodeInvalid, Reason: workspace.ReasonInvalidSpec}
	secret := ""
	if p.cfg.SecretPath != nil && workspace.ValidID(string(spec.ID)) {
		if s, ok := p.cfg.SecretPath(spec.ID); ok {
			if !SecretInside(p.cfg.StateDir, spec.ID, s) {
				return workspace.Workspace{}, refuseOwnership() // review #1162 F3: the secret is mounted only from the workspace's own directory
			}
			secret = s
		}
	}
	if p.Removing(spec.ID) {
		return workspace.Workspace{}, busyRemoving() // FIX-2063
	}
	if !workspace.ValidID(string(spec.ID)) || spec.Template == "" || spec.Root == "" || spec.Root[0] != '/' {
		return workspace.Workspace{}, invalid
	}
	tpl, ok := p.cfg.Templates.Lookup(spec.Template)
	if !ok {
		return workspace.Workspace{}, invalid
	}
	if tpl.Image == "" { // a format 2 template whose toolchain source is not "image" has none until the resolver is wired (review #1329 P3-3): never ask for the image ""
		return workspace.Workspace{}, invalid
	}
	if err := p.checkApps(tpl); err != nil { // VP1: before the daemon is touched
		return workspace.Workspace{}, err
	}
	if p.cfg.OpenCode != nil && p.cfg.OpenCode.ExecRelay && hasHarness(tpl, "opencode") && !hasApps(tpl.Apps) { // A3 UP2, D96 item 3: the relay's wrapper only comes from the pinned volume
		return workspace.Workspace{}, refuseApps()
	}
	useOC := p.cfg.OpenCode != nil && hasHarness(tpl, "opencode")
	usePx := p.proxyForTemplate(tpl) // D106: the proxy follows the harness that calls a model (Claude or OpenCode), not OpenCode alone
	if p.cfg.CheckRoot == nil || p.cfg.CheckRoot(ctx, spec.Root) != nil {
		return workspace.Workspace{}, &workspace.Error{Code: workspace.CodeForbidden, Reason: workspace.ReasonRootNotAdmitted}
	}
	recs, err := p.cfg.Registry.List(ctx)
	if err != nil {
		return workspace.Workspace{}, fail(err)
	}
	for _, r := range recs {
		if r.ID == spec.ID && r.Status != workspace.StatusDeleted { // a deleted workspace is a tombstone (WS-DELETE, task #1973): a create for its ID makes a new workspace over it
			if r.Root != spec.Root || r.Template != spec.Template || r.Worker != spec.Worker || r.Binding != spec.Binding || owner.Read(r.Owner) != owner.Read(spec.Owner) {
				return workspace.Workspace{}, &workspace.Error{Code: workspace.CodeForbidden, Reason: workspace.ReasonSpecConflict}
			}
			return workspaceOf(r), nil
		}
	}
	if err := p.countBound(recs); err != nil {
		return workspace.Workspace{}, err
	}
	plan, err := p.planProfile(ctx, spec.Template, tpl) // HP2: every refusal of the profile comes before the daemon or the disk is touched
	if err != nil {
		return workspace.Workspace{}, err
	}
	if err := p.verify(ctx); err != nil {
		return workspace.Workspace{}, err
	}
	lim, err := tpl.Effective(spec.Limits) // LIMITS-1: the project's values between the template's own and its ceiling; a zero field is the template's
	if err != nil {
		return workspace.Workspace{}, &workspace.Error{Code: workspace.CodeForbidden, Reason: workspace.ReasonLimits}
	}
	if err := CheckSpace(p.cfg.FS, p.cfg.StateDir, lim.DiskGiB); err != nil {
		return workspace.Workspace{}, err
	}
	if err := p.checkDiskSum(recs, lim.DiskGiB); err != nil {
		return workspace.Workspace{}, err
	}
	img, err := p.eng.InspectImage(ctx, tpl.Image)
	if err != nil {
		if status(err) == http.StatusNotFound {
			return workspace.Workspace{}, &workspace.Error{Code: workspace.CodeUpstream, Reason: workspace.ReasonImage}
		}
		return workspace.Workspace{}, fail(err)
	}
	if !imageUser.MatchString(img.Config.User) {
		return workspace.Workspace{}, &workspace.Error{Code: workspace.CodeUpstream, Reason: workspace.ReasonImageRoot}
	}
	cuid, err := p.containerUIDOf(img.Config.User)
	if err != nil {
		return workspace.Workspace{}, err
	}
	if _, err := pinDirsVol(p.cfg.FS, p.cfg.StateDir, spec.ID, p.daemonUID, p.cfg.BridgeUID, cuid, p.cfg.Volume != nil, p.cfg.FilterUID); err != nil {
		return workspace.Workspace{}, err
	}
	if err := p.writeGitConfig(spec.ID); err != nil { // D133
		return workspace.Workspace{}, err
	}
	if useOC {
		s, err := p.prepareOpenCodeFiles(spec.ID, cuid)
		if err != nil {
			return workspace.Workspace{}, err
		}
		secret = s
	}
	var pxHosts []string
	if usePx {
		h, err := p.proxyHosts(tpl, plan) // the allow list is the proxy's environment, checked before anything is made: there is no file for the proxy to read (review P1-1)
		if err != nil {
			return workspace.Workspace{}, err
		}
		pxHosts = h
	}
	now := p.cfg.Now()
	rec := workspace.Record{ID: spec.ID, Template: spec.Template, Root: spec.Root, Worker: spec.Worker, Status: workspace.StatusCreating, CreatedAt: now, UpdatedAt: now, Binding: spec.Binding, Limits: lim, Chosen: spec.Chosen, Owner: owner.Stored(owner.Read(spec.Owner))}
	if plan != nil {
		rec.Profile, rec.ProfileVersion, rec.ProfileFiles = plan.data.Name, plan.data.Version, plan.files
	}
	if err := p.cfg.Registry.Put(ctx, rec); err != nil {
		return workspace.Workspace{}, fail(err)
	}
	p.setImageUser(spec.ID, img.Config.User)
	labels := map[string]string{"cirak.workspace": string(spec.ID), "cirak.bridge": p.cfg.BridgeID}
	failed := func(err error) (workspace.Workspace, error) {
		_, _ = p.put(ctx, rec, workspace.StatusFailed) // the record says so; nothing is deleted, the leftovers are reported by List
		return workspace.Workspace{}, fail(err)
	}
	if plan != nil {
		if err := p.renderProfile(ctx, spec.ID, plan); err != nil {
			return failed(err)
		}
	}
	var pxUser string
	if usePx {
		pi, err := p.eng.InspectImage(ctx, p.cfg.Egress.ProxyImage)
		if err != nil {
			if status(err) == http.StatusNotFound {
				err = &workspace.Error{Code: workspace.CodeUpstream, Reason: workspace.ReasonImage}
			}
			return failed(err)
		}
		if !imageUser.MatchString(pi.Config.User) {
			_, _ = p.put(ctx, rec, workspace.StatusFailed)
			return workspace.Workspace{}, &workspace.Error{Code: workspace.CodeUpstream, Reason: workspace.ReasonImageRoot}
		}
		pxUser = pi.Config.User
	}
	// a network with this name may exist (a leftover): used only when it is this Bridge's own for this workspace and of the kind this slice makes (internal for the workspace,
	// not internal for the proxy's egress); otherwise refused, nothing deleted (review #1162 F4)
	makeNet := func(name string, internal bool) (workspace.Workspace, error, bool) {
		err := p.eng.CreateNetwork(ctx, name, labels, internal)
		if err == nil {
			return workspace.Workspace{}, nil, true
		}
		if status(err) != http.StatusConflict {
			w, e := failed(err)
			return w, e, false
		}
		n, ierr := p.eng.InspectNetwork(ctx, name)
		if ierr != nil {
			w, e := failed(ierr)
			return w, e, false
		}
		if n.Internal != internal || n.Labels["cirak.bridge"] != p.cfg.BridgeID || n.Labels["cirak.workspace"] != string(spec.ID) {
			_, _ = p.put(ctx, rec, workspace.StatusFailed)
			return workspace.Workspace{}, refuseOwnership(), false
		}
		return workspace.Workspace{}, nil, true
	}
	if w, err, ok := makeNet(NetworkName(spec.ID), true); !ok {
		return w, err
	}
	appsDir := ""
	if hasApps(tpl.Apps) {
		appsDir = p.cfg.AppsDir
	}
	body := BuildBody(withLimits(tpl, lim), spec.ID, p.cfg.BridgeID, p.cfg.StateDir, img.Config.User, secret, appsDir)
	body.HostConfig.MemorySwap = p.swapFor(body.HostConfig.Memory) // what this daemon stores for it (FIX-2022-2)
	if plan != nil {
		body.HostConfig.Mounts = append(body.HostConfig.Mounts, profileMounts(p.cfg.StateDir, spec.ID, plan.files)...)
	}
	if usePx {
		if w, err, ok := makeNet(EgressNetworkName(spec.ID), false); !ok {
			return w, err
		}
		if err := p.eng.CreateContainer(ctx, ProxyName(spec.ID), BuildProxyBody(spec.ID, p.cfg.BridgeID, p.cfg.Egress.ProxyImage, pxUser, pxHosts)); err != nil {
			if status(err) == http.StatusNotFound {
				err = &workspace.Error{Code: workspace.CodeUpstream, Reason: workspace.ReasonImage}
			}
			return failed(err)
		}
		if err := p.eng.ConnectNetwork(ctx, EgressNetworkName(spec.ID), ProxyName(spec.ID)); err != nil {
			return failed(err)
		}
		body = proxyEnv(body, spec.ID)
	}
	if useOC {
		body = openCodeBody(body, spec.ID, openCodeProgram(tpl))
	}
	if err := p.eng.CreateContainer(ctx, ContainerName(spec.ID), body); err != nil {
		if status(err) == http.StatusNotFound {
			err = &workspace.Error{Code: workspace.CodeUpstream, Reason: workspace.ReasonImage}
		}
		return failed(err)
	}
	rec, err = p.put(ctx, rec, workspace.StatusStopped)
	if err != nil {
		return workspace.Workspace{}, fail(err)
	}
	return workspaceOf(rec), nil
}

func (p *Provider) known(ctx context.Context, id workspace.ID) (workspace.Record, error) {
	if err := ctx.Err(); err != nil {
		return workspace.Record{}, err
	}
	if !workspace.ValidID(string(id)) {
		return workspace.Record{}, &workspace.Error{Code: workspace.CodeInvalid, Reason: workspace.ReasonInvalidSpec}
	}
	r, err := p.cfg.Registry.Get(ctx, id)
	if err != nil {
		return workspace.Record{}, err // an unknown ID is FORBIDDEN workspace_unknown, an unreadable state file is workspace_unavailable
	}
	return r, nil
}

func (p *Provider) Start(ctx context.Context, id workspace.ID) error {
	if p.isFrozen(id) { // FREEZE
		return busyError()
	}
	r, err := p.known(ctx, id)
	if err != nil {
		return err
	}
	leave, err := p.enterStart(id) // FIX-2063: a workspace being removed is not started (workspace_busy), and a start already inside is waited for by the removal
	if err != nil {
		return err
	}
	defer leave()
	if err := p.verify(ctx); err != nil {
		return err
	}
	if nr, _, err := p.settleLimits(ctx, id); err != nil { // LIMITS-2: a container that is not running takes every wanted limit before it starts (a lowering of memory included)
		return err
	} else {
		r = nr
	}
	disk := p.disk(r.Template)
	if !r.Limits.IsZero() {
		disk = r.Limits.DiskGiB
	}
	if err := CheckSpaceStart(p.cfg.FS, p.cfg.StateDir, disk, p.cfg.StartMinFreeGiB); err != nil { // START-SPACE: starting what exists needs less than making a workspace
		return err
	}
	release, err := p.reserveHostMemory(ctx, r)
	if err != nil {
		return err
	}
	defer release() // after the record is put `running` below (the defer runs when Start returns), or on any failure: the reservation is given back

	if err := p.checkCacheRoom(ctx, r); err != nil { // HOME-CACHE (D124): a cache that has reached its limit is told, never grown without end
		return err
	}
	if err := p.refreshProfile(ctx, &r); err != nil { // HP2: a missing profile or an expired secret refuses the start before anything runs
		return err
	}
	tpl, haveTpl := p.cfg.Templates.Lookup(r.Template)
	if haveTpl { // VP1: the volume must still be the pinned one before anything starts (a template that disappeared keeps the container it was created with)
		if err := p.checkApps(tpl); err != nil {
			return err
		}
	}
	if err := p.settleRemake(ctx, id, r); err != nil { // WS-UPGRADE slice 2 (ADR-038 A15): a stopped workspace whose container another release made is re-made before anything starts
		return err
	}
	oc := p.openCodeFor(r.Template)
	px, err := p.hasProxy(ctx, id)
	if err != nil {
		return err
	}
	if px {
		if err := p.eng.StartContainer(ctx, ProxyName(id)); err != nil && status(err) != http.StatusNotModified {
			return proxyFail(err) // the proxy first: the harness has no other way out
		}
	}
	if err := p.eng.StartContainer(ctx, ContainerName(id)); err != nil && status(err) != http.StatusNotModified {
		return fail(err)
	}
	if err := p.stillRunning(ctx, id); err != nil { // IDLE-MAIN: a container that has ended already is told as that, before any probe races it
		_ = p.Stop(ctx, id)
		return err
	}
	if haveTpl && hasApps(tpl.Apps) { // VP1: an app that cannot run from the volume in this image refuses the start
		if err := p.startApps(ctx, id, tpl); err != nil {
			return err
		}
	}
	if err := p.proveStatedUIDMap(ctx, id); err != nil { // D256: a map the operator stated is proved by the first workspace that starts
		_ = p.Stop(ctx, id)
		return err
	}
	if oc {
		if err := p.ensureForwarder(id); err != nil {
			return err
		}
	}
	if p.codeServerFor(r.Template) {
		if err := p.ensureCodeForwarder(id); err != nil {
			return err
		}
	}
	_, err = p.put(ctx, r, workspace.StatusRunning)
	return fail(err)
}

func (p *Provider) Stop(ctx context.Context, id workspace.ID) error {
	r, err := p.known(ctx, id)
	if err != nil {
		return err
	}
	if p.isFrozen(id) { // FREEZE: a paused container is neither stopped nor started until the freeze ends (retryable)
		return busyError()
	}
	if err := p.verify(ctx); err != nil {
		return err
	}
	oc := p.openCodeFor(r.Template)
	px, err := p.hasProxy(ctx, id)
	if err != nil {
		return err
	}
	if oc {
		p.closeForwarder(id) // the way in closes before the harness stops
	}
	p.closeCodeForwarder(id) // CS1: so does code-server's
	p.snapshotWork(ctx, id)  // WORK-STATE: asked once, bounded by WorkStopWait, never fails the stop
	p.stopped(id)            // OOM-SENTENCE: a run that ends by this stop's SIGKILL is the Bridge's own kill, never an out-of-memory
	if err := p.eng.StopContainer(ctx, ContainerName(id)); err != nil && status(err) != http.StatusNotModified {
		return fail(err)
	}
	p.closeCodeForwarder(id) // a call that landed while the container still ran may have opened another: a stopped workspace has no way in
	p.codeServerGone(id)     // CS2: the container's processes are gone with it; the next connection starts code-server afresh
	if px {
		if err := p.eng.StopContainer(ctx, ProxyName(id)); err != nil && status(err) != http.StatusNotModified && status(err) != http.StatusNotFound { // a proxy that is gone is stopped
			return fail(err)
		}
	}
	if oc {
		p.closeForwarder(id) // an OpenCode call that landed while the container still ran may have opened another: a stopped workspace has no way in (review #1169 F3)
	}
	_, err = p.put(ctx, r, workspace.StatusStopped)
	return fail(err)
}

// stateOf maps a container's state word to a workspace status; a word it does not know is unknown, never a guess.
func stateOf(s string) workspace.Status {
	switch s {
	case "running", "restarting", "paused":
		return workspace.StatusRunning
	case "created", "exited":
		return workspace.StatusStopped
	case "dead", "removing":
		return workspace.StatusFailed
	}
	return workspace.StatusUnknown
}

func (p *Provider) Status(ctx context.Context, id workspace.ID) (workspace.Status, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if !workspace.ValidID(string(id)) {
		return "", &workspace.Error{Code: workspace.CodeInvalid, Reason: workspace.ReasonInvalidSpec}
	}
	if _, err := p.cfg.Registry.Get(ctx, id); err != nil {
		var we *workspace.Error
		if errors.As(err, &we) && we.Reason == workspace.ReasonUnknown {
			return workspace.StatusUnknown, nil
		}
		return "", err
	}
	if err := p.verify(ctx); err != nil {
		return "", err
	}
	c, err := p.eng.InspectContainer(ctx, ContainerName(id))
	if err != nil {
		if status(err) == http.StatusNotFound {
			return workspace.StatusFailed, nil
		}
		return "", fail(err)
	}
	return stateOf(c.State.Status), nil
}

// List is this Bridge's workspaces: every record of workspaces.json with its container's state, and every container that has this Bridge's label and is not in the records,
// reported as an orphan (Orphaned, status unknown). An orphan is never deleted, stopped or adopted.
func (p *Provider) List(ctx context.Context) ([]workspace.Workspace, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	recs, err := p.cfg.Registry.List(ctx)
	if err != nil {
		return nil, err
	}
	if err := p.verify(ctx); err != nil {
		return nil, err
	}
	cs, err := p.eng.ListByLabel(ctx, "cirak.bridge", p.cfg.BridgeID)
	if err != nil {
		return nil, fail(err)
	}
	live := map[workspace.ID]string{}
	var nameless []workspace.Workspace
	known := map[workspace.ID]bool{}
	for _, r := range recs {
		known[r.ID] = true
	}
	for _, c := range cs {
		if id := workspace.ID(c.Labels["cirak.workspace"]); workspace.ValidID(string(id)) && c.Labels["cirak.role"] == "egress-proxy" {
			// an egress proxy is not a workspace: it belongs to its workspace's record, and one without a record is an orphan reported by its name
			if !known[id] {
				nameless = append(nameless, namelessOrphan(c.Names))
			}
		} else if workspace.ValidID(string(id)) {
			live[id] = c.State
		} else {
			// this Bridge's label, an unusable workspace label (review #1162 F5): reported by its name, never skipped
			nameless = append(nameless, namelessOrphan(c.Names))
		}
	}
	var out []workspace.Workspace
	seen := map[workspace.ID]bool{}
	for _, r := range recs {
		w := workspaceOf(r)
		if st, ok := live[r.ID]; ok {
			w.Status = stateOf(st)
			if r.Status == workspace.StatusCreating && w.Status == workspace.StatusStopped {
				w.Status = workspace.StatusStopped
			}
		} else if r.Status != workspace.StatusCreating && r.Status != workspace.StatusDeleted && r.Status != workspace.StatusDormant {
			w.Status = workspace.StatusFailed // a record that should have a container and has none; a tombstone and a dormant workspace have none by definition (WS-DELETE, #1986)
		}
		seen[r.ID] = true
		out = append(out, w)
	}
	for id := range live {
		if !seen[id] {
			out = append(out, workspace.Workspace{ID: id, Kind: "docker", Status: workspace.StatusUnknown, Orphaned: true})
		}
	}
	out = append(out, nameless...)
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out, nil
}

// OrphanPrefix starts the ID of a nameless orphan whose container name has the shape of a workspace ID. `safeName` never produces a colon, so the result is never a workspace ID
// and never equals another orphan's name (review #1164 G2, D72 item 3).
const OrphanPrefix = "container:"

// namelessOrphan is the report of a container of this Bridge that is not a workspace of its records: its (sanitized) name is the ID, validated against the workspace ID format:
// a name that has that shape is reported with OrphanPrefix, so List never shows two entries with one ID and a caller that trusts the shape never takes the orphan for a workspace.
func namelessOrphan(names []string) workspace.Workspace {
	n := safeName(names)
	if workspace.ValidID(n) {
		n = OrphanPrefix + n
	}
	return workspace.Workspace{ID: workspace.ID(n), Kind: "docker", Status: workspace.StatusUnknown, Orphaned: true}
}

// safeName is a container's name for a report: the first name without its slash, every character outside [A-Za-z0-9_.-] replaced, at most 128 characters.
func safeName(names []string) string {
	n := "container"
	if len(names) > 0 {
		n = strings.TrimPrefix(names[0], "/")
	}
	b := []byte(n)
	if len(b) > 128 {
		b = b[:128]
	}
	for i, c := range b {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '_' || c == '.' || c == '-') {
			b[i] = '_'
		}
	}
	if len(b) == 0 {
		return "container"
	}
	return string(b)
}

// What a later slice builds is refused, never half-done.
func (p *Provider) Archive(context.Context, workspace.ID, workspace.ArtifactSink) (workspace.Receipt, error) {
	return workspace.Receipt{}, notBuilt()
}

// OpenCode is the endpoint of a **running** workspace's OpenCode: the forwarder's Unix socket and a reference to the password file, never the password. The daemon is asked
// (a record that says running is not enough); a stopped, created or unknown-state workspace has no endpoint, and without an Upstream (7.4's mechanism, not built) there is none.
func (p *Provider) OpenCode(ctx context.Context, id workspace.ID) (workspace.Endpoint, error) {
	if p.cfg.OpenCode == nil {
		return workspace.Endpoint{}, openCodeNotWired()
	}
	r, err := p.known(ctx, id)
	if err != nil {
		return workspace.Endpoint{}, err
	}
	if !p.openCodeFor(r.Template) || p.cfg.OpenCode.Upstream == nil {
		return workspace.Endpoint{}, openCodeNotWired()
	}
	if err := p.verify(ctx); err != nil {
		return workspace.Endpoint{}, err
	}
	c, err := p.eng.InspectContainer(ctx, ContainerName(id))
	if err != nil {
		return workspace.Endpoint{}, fail(err)
	}
	if stateOf(c.State.Status) != workspace.StatusRunning {
		return workspace.Endpoint{}, unavailable()
	}
	if err := p.ensureForwarder(id); err != nil {
		return workspace.Endpoint{}, err
	}
	dir := filepath.Join(p.cfg.StateDir, string(id))
	return workspace.Endpoint{URL: "unix://" + filepath.Join(dir, "opencode.sock"), Credential: filepath.Join(dir, "opencode.password")}, nil
}

func hasHarness(t workspace.Template, h string) bool {
	for _, x := range t.Harnesses {
		if x == h {
			return true
		}
	}
	return false
}

// proxyFor says whether a workspace of this template has the egress proxy: the proxy is configured and the template has a harness that calls a model (D106).
func (p *Provider) proxyFor(template string) bool {
	t, ok := p.cfg.Templates.Lookup(template)
	return ok && p.proxyForTemplate(t)
}

// hasProxy says whether THIS workspace has an egress proxy, from the container itself and not from today's configuration (review P2-2): removing `workspace.egress_proxy_image` or
// editing the template must not orphan a running proxy, and a workspace made before D106 has none. A container of that name that is not this Bridge's proxy for this workspace is
// refused, nothing touched.
func (p *Provider) hasProxy(ctx context.Context, id workspace.ID) (bool, error) {
	c, err := p.eng.InspectContainer(ctx, ProxyName(id))
	if err != nil {
		if status(err) == http.StatusNotFound {
			return false, nil
		}
		return false, fail(err)
	}
	l := c.Config.Labels
	if l["cirak.role"] != "egress-proxy" || l["cirak.workspace"] != string(id) || l["cirak.bridge"] != p.cfg.BridgeID {
		return false, refuseOwnership()
	}
	return true, nil
}

func (p *Provider) proxyForTemplate(t workspace.Template) bool {
	return p.cfg.Egress != nil && (hasHarness(t, "opencode") || hasHarness(t, "claudecode"))
}

// openCodeFor says whether a workspace of this template has W3's parts (the proxy, the password, the forwarder).
func (p *Provider) openCodeFor(template string) bool {
	if p.cfg.OpenCode == nil {
		return false
	}
	t, ok := p.cfg.Templates.Lookup(template)
	return ok && hasHarness(t, "opencode")
}

// prepareOpenCodeFiles makes the file W3 puts in the workspace's private directory for OpenCode: the password (made once, 0600, the Bridge's; one that exists must be exactly that
// kind of file and is kept). It returns the password file's path for the secret mount. The proxy's allow list is prepareProxyConf's (D106).
func (p *Provider) prepareOpenCodeFiles(id workspace.ID, cuid uint32) (string, error) {
	oc := p.cfg.OpenCode
	dir := filepath.Join(p.cfg.StateDir, string(id))
	pwFile := filepath.Join(dir, "opencode.password")
	if i, err := p.cfg.FS.Lstat(pwFile); err == nil {
		// exactly one name (a hard link elsewhere is another way to the secret); 0600 is a file not shaped yet, 0640 with exactly the container user's read entry is a shaped one
		if i.Mode&os.ModeType != 0 || i.UID != p.cfg.BridgeUID || i.Nlink != 1 || i.Mode.Perm() != 0o600 && !(i.Mode.Perm() == 0o640 && aclIs(i, false, FileACL(cuid, false))) {
			return "", refuseOwnership()
		}
	} else {
		pw, err := newPassword(oc)
		if err != nil {
			return "", &workspace.Error{Code: workspace.CodeUpstream, Reason: workspace.ReasonUnavailable}
		}
		if oc.WriteNew(pwFile, []byte(pw), 0o600) != nil {
			return "", refuseOwnership()
		}
	}
	// CONTAINER-UID (#1763): the file is bound read-only for the container's own user, which is "other" to a 0600 file of the Bridge: it gets its read entry and nobody else does
	if err := p.containerFile(pwFile, cuid, false); err != nil {
		return "", err
	}
	return pwFile, nil
}

// proxyHosts is the proxy's allow list: the template's hosts, with the fixed Claude hosts first when the template has the Claude harness. Every name is checked as W3 checks
// them: one exact host name, no address literal, no wildcard.
func (p *Provider) proxyHosts(t workspace.Template, plan *profilePlan) ([]string, error) {
	hosts := ProxyHosts(t)
	if p.cfg.OpenCode == nil { // OC-C1b (P2-1 of #3206): with workspace.opencode_in_workspaces off the list is the one of rc.32, for every template
		return p.checkHosts(hosts)
	}
	if plan != nil && hasHarness(t, "opencode") { // OC-C1: the hosts of the accounts the profile holds a key for (a static table: modelhosts.go)
		seen := map[string]bool{}
		for _, h := range hosts {
			seen[h] = true
		}
		for _, h := range AccountHosts(plan.data) {
			if !seen[h] {
				seen[h] = true
				hosts = append(hosts, h)
			}
		}
	}
	if len(hosts) == 0 { // a proxy that allows nothing is a mistake, and it exits: said before anything is made
		return nil, &workspace.Error{Code: workspace.CodeForbidden, Reason: workspace.ReasonNoModelHost}
	}
	return p.checkHosts(hosts)
}

// checkHosts is the rc.32 check of a proxy list: every name is one exact host.
func (p *Provider) checkHosts(hosts []string) ([]string, error) {
	for _, d := range hosts {
		if !claudecode.ValidEgressHost(d) || egressproxy.IsLiteral(d) { // the name check lets an address through ("10.0.0.1" is a dotted name): the proxy refuses it too, and so does the list
			return nil, &workspace.Error{Code: workspace.CodeInvalid, Reason: workspace.ReasonInvalidSpec}
		}
	}
	return hosts, nil
}

// ensureForwarder opens the workspace's forwarder once (a second call keeps the open one).
func (p *Provider) ensureForwarder(id workspace.ID) error {
	oc := p.cfg.OpenCode
	if oc == nil || oc.Upstream == nil {
		return nil
	}
	p.fmu.Lock()
	defer p.fmu.Unlock()
	if _, ok := p.fwds[id]; ok {
		return nil
	}
	f, err := oc.Listen(filepath.Join(p.cfg.StateDir, string(id)), func(ctx context.Context) (net.Conn, error) { return oc.Upstream(ctx, id) })
	if err != nil || f == nil {
		return unavailable()
	}
	p.fwds[id] = f
	return nil
}

// closeForwarder closes a workspace's forwarder under the same lock that opens one, so a close never overlaps a listen (review #1169 F3).
func (p *Provider) closeForwarder(id workspace.ID) {
	p.fmu.Lock()
	defer p.fmu.Unlock()
	if f := p.fwds[id]; f != nil {
		delete(p.fwds, id)
		_ = f.Close()
	}
}

// containerUIDOf is the host uid of the user an image runs as, through the daemon's own uid map, read now (a changed range is seen by the next call).
func (p *Provider) containerUIDOf(user string) (uint32, error) {
	if p.cfg.UIDMap == nil {
		return 0, errUserNotMapped()
	}
	m, err := p.cfg.UIDMap(p.cfg.Socket, p.daemonUID)
	if err != nil {
		return 0, errUserNotMapped()
	}
	return ContainerUID(m, user, p.cfg.BridgeUID, p.daemonUID)
}

func (p *Provider) setImageUser(id workspace.ID, user string) {
	p.cuidMu.Lock()
	defer p.cuidMu.Unlock()
	if p.cuser == nil {
		p.cuser = map[workspace.ID]string{}
	}
	p.cuser[id] = user
}

// containerUIDFor is the container user's mapped uid of a workspace: its image's user (kept from the create, or, after the Bridge restarted, read again from its template's image) through
// the daemon's map as it is now. The map is never cached: a changed range is seen by the next call and the lists made for the old one then refuse.
func (p *Provider) containerUIDFor(ctx context.Context, id workspace.ID) (uint32, error) {
	user, err := p.imageUserFor(ctx, id)
	if err != nil {
		return 0, err
	}
	return p.containerUIDOf(user)
}

// ContainerUID is the exported form for the Bridge's own helpers (the session directory check of the ensurer).
func (p *Provider) ContainerUID(ctx context.Context, id workspace.ID) (uint32, error) {
	return p.containerUIDFor(ctx, id)
}

// newEngineFor is the engine of a provider: the volume mode's when it has one.
func newEngineFor(cfg Config, check func(net.Conn) error) *Engine {
	if cfg.Volume != nil {
		return NewEngineVolume(cfg.Socket, check, *cfg.Volume)
	}
	return NewEngine(cfg.Socket, check)
}
