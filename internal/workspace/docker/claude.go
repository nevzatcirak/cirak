package docker

import (
	"bufio"
	"context"
	"encoding/binary"
	"errors"
	"io"
	"log"
	"net"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/nevzatcirak/cirak/internal/adapters/claudecode"
	"github.com/nevzatcirak/cirak/internal/adapters/claudecode/runner"
	"github.com/nevzatcirak/cirak/internal/reasontext"
	"github.com/nevzatcirak/cirak/internal/workspace"
	"github.com/nevzatcirak/cirak/internal/workspace/wsrun"
)

// ADR-038 W4: the Claude spawner of a Docker workspace. Start maps the runner's Spec onto one exec in the workspace's own container: the command is the in-image wrapper
// (U4 (a), wsrun) around the in-image `claude` with the Spec's argv unchanged, the environment is the Spec's mapped through a closed allowlist (containerEnvRules, D97 item 2: HOME and CLAUDE_CONFIG_DIR are the container's own, the host's PATH and
// host-only paths are dropped, an unclassified name refuses the run), and
// the working directory is the Spec's, mapped into /work. The worker profile starts only after the sandbox probe says the ADR-035 sandbox is active in the container (U6).
// The child's stop requests and stdin travel as wsrun frames; the release of the run's guard waits for the wrapper's marker of an empty process group.

const (
	containerWork   = "/work"
	containerHome   = "/home/ws"
	containerClaude = containerHome + "/.claude"
	maxMuxFrame     = 1 << 20
	maxMarker       = 256
)

// ClaudeSpawner returns the spawner of a known workspace. It is refused without a run cap: a run in a container is never uncapped.
func (p *Provider) ClaudeSpawner(id workspace.ID) (runner.Spawner, error) {
	ctx, cancel := context.WithTimeout(context.Background(), callTimeout)
	defer cancel()
	r, err := p.known(ctx, id)
	if err != nil {
		return nil, err
	}
	if p.cfg.ClaudeRunMax <= 0 {
		return nil, notBuilt()
	}
	// VP1: the wrapper and the Claude CLI come from the read-only volume, never from the image: the template must enable the Claude CLI and the volume must be the pinned one
	// AG1 (D86 item 2 DQ1): Claude in a workspace does not ship without the workspace agent's holder scan, so the template must enable the agent too.
	tpl, ok := p.cfg.Templates.Lookup(r.Template)
	if !ok || !tpl.Apps.ClaudeCLI || !tpl.Apps.Agent {
		return nil, refuseApps()
	}
	if err := p.checkApps(tpl); err != nil {
		return nil, err
	}
	if err := p.verify(ctx); err != nil { // the rootless daemon is asserted before the first exec, as before every other call (review #1171 F7)
		return nil, err
	}
	secs := int((p.cfg.ClaudeRunMax + time.Second - 1) / time.Second)
	if secs > wsrun.MaxDeadline {
		return nil, notBuilt()
	}
	if err := p.checkSettings(ctx, id); err != nil { // D97 item 2: the Bridge-pinned settings.json stays authoritative
		return nil, err
	}
	px := p.proxyFor(r.Template)
	if px { // D106: the run's only way out is its proxy; a proxy that is gone or stopped refuses the run before an exec exists, never a run that fails inside with the CLI's own API error
		c, err := p.eng.InspectContainer(ctx, ProxyName(id))
		if err != nil || stateOf(c.State.Status) != workspace.StatusRunning {
			return nil, unavailable()
		}
	}
	token, err := p.claudeToken(ctx, r) // HP3: an expired or gone token, or a gone profile, refuses before any exec exists
	if err != nil {
		return nil, err
	}
	// WS-WRITE (D119): the work rights are decided here from the container's own label and body and the template, before any exec of a run exists
	ci, err := p.eng.InspectContainer(ctx, ContainerName(id))
	if err != nil {
		return nil, fail(err)
	}
	work, err := p.workRights(ctx, id, tpl, ci)
	if err != nil {
		return nil, err
	}
	dir := filepath.Join(p.cfg.StateDir, string(id))
	return &spawner{writes: work, token: token, p: p, eng: p.eng, id: id, work: filepath.Join(dir, "work"), claude: filepath.Join(dir, "claude"), deadline: secs, witness: p.cfg.ClaudeReapWitness, proxy: px}, nil
}

// checkSettings is the container-side counterpart of the runner's host settings check (D97 item 2, task #1585): the CLI in the container reads the Bridge-pinned
// settings.json, so the file must still be as PinDirs pinned it (the Bridge's, 0640 with exactly the daemon's read entry, a regular file, never a link) and the container must have it
// mounted read-only at the config directory's own path, as the daemon reports the mount. Anything else refuses the run before an exec exists.
func (p *Provider) checkSettings(ctx context.Context, id workspace.ID) error {
	host := p.pinSrc(filepath.Join(p.cfg.StateDir, string(id), "claude", "settings.json"))
	cuid, err := p.containerUIDFor(ctx, id)
	if err != nil {
		return refuseOwnership()
	}
	if !pinnedFile(p.cfg.FS, host, p.cfg.BridgeUID, 0o640, FileACL(cuid, false)) {
		return refuseOwnership()
	}
	c, err := p.eng.InspectContainer(ctx, ContainerName(id))
	if err != nil {
		return refuseOwnership()
	}
	n := 0
	for _, m := range c.Mounts {
		if m.Destination != containerClaude+"/settings.json" {
			continue
		}
		n++
		if m.Type != "bind" || m.Source != host || m.RW {
			return refuseOwnership()
		}
	}
	if n != 1 {
		return refuseOwnership()
	}
	return nil
}

type spawner struct {
	p            *Provider // the runner's own exec ids are recorded here (W5: any other running exec is an attached human)
	eng          *Engine
	id           workspace.ID
	work, claude string // host paths of the workspace's bind sources
	deadline     int
	token        bool // HP3 option A: the workspace was created with the profile's Claude token bound; the wrapper is told the PATH of the file, never the value
	witness      func(context.Context, workspace.ID) (bool, error)
	writes       bool // WS-WRITE (D119): the workspace was made with the work rights and every refusal of workRights passed; set only by ClaudeSpawner
	proxy        bool // D106: the workspace has an egress proxy; every run's environment names it (never an argument)
}

var errUnmappable = errors.New("docker: the spec cannot run in the workspace")

// mapSpec is the whole mapping of a Spec: anything it cannot map exactly is refused before an exec exists.
func (s *spawner) mapSpec(sp runner.Spec) (ExecBody, error) {
	if !filepath.IsAbs(sp.Path) {
		return ExecBody{}, errUnmappable
	}
	wd, ok := under(s.work, sp.Dir)
	if !ok {
		return ExecBody{}, errUnmappable
	}
	env, err := s.mapEnv(sp.Env)
	if err != nil {
		return ExecBody{}, err
	}
	if s.proxy {
		env = append(env, ProxyEnv(s.id)...)
	}
	pre := []string{WrapperPath, "run", "--deadline-seconds", strconv.Itoa(s.deadline)}
	if s.token {
		pre = append(pre, "--claude-token-file", wsrun.ClaudeTokenFile)
	}
	cmd := append(append(pre, "--", ClaudePath), sp.Argv...)
	return ExecBody{AttachStdin: true, AttachStdout: true, AttachStderr: true, Env: env, WorkingDir: wd, Cmd: cmd}, nil
}

// envKind is what a container run does with one variable of the runner's environment.
type envKind int

const (
	envSet    envKind = iota + 1 // the container's own value replaces the host's (added when the Spec has none)
	envDrop                      // a host value with no meaning in the container: never passed (the image's own value, or none, applies)
	envFixed                     // passed only with exactly the fixed value; any other value refuses the run
	envLang                      // a locale name: passed when it is one, refused otherwise
	envRefuse                    // never from the Bridge: the run is refused
)

type envRule struct {
	kind  envKind
	value string
}

// containerEnvRules is the closed allowlist of a Claude run in a container (D97 item 2, #1528 DQ-6): every variable claudecode.ScrubEnv can set has a rule, and a name
// that is not here refuses the run before an exec exists; nothing is passed through unclassified. W7 may correct the list.
var containerEnvRules = map[string]envRule{
	"HOME":              {envSet, containerHome},   // the container's home, never the host's
	"CLAUDE_CONFIG_DIR": {envSet, containerClaude}, // U3's bind target; the Spec's value, when it has one, must be the workspace's own claude directory
	"PATH":              {kind: envDrop},           // the image's PATH: the host's never reaches the container
	"LANG":              {kind: envLang},
	"TERM":              {envFixed, "dumb"},
	// the CLI's switches the runner sets (ADR-021, ADR-035, ADR-036): only their fixed value
	"CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC": {envFixed, "1"},
	"DISABLE_ERROR_REPORTING":                  {envFixed, "1"},
	"DISABLE_FEEDBACK_COMMAND":                 {envFixed, "1"},
	"CLAUDE_CODE_DISABLE_FEEDBACK_SURVEY":      {envFixed, "1"},
	"DISABLE_AUTOUPDATER":                      {envFixed, "1"},
	"DISABLE_UPDATES":                          {envFixed, "1"},
	"CLAUDE_CODE_DISABLE_AUTO_MEMORY":          {envFixed, "1"},
	"CLAUDE_CODE_DISABLE_FILE_CHECKPOINTING":   {envFixed, "1"},
	// a worker run's host paths (ADR-035): caches, temp and the gh and git configuration of the host worker directory, meaningless in the container
	"GOCACHE":           {kind: envDrop},
	"GOMODCACHE":        {kind: envDrop},
	"TMPDIR":            {kind: envDrop},
	"GOTMPDIR":          {kind: envDrop},
	"GH_CONFIG_DIR":     {kind: envDrop},
	"GIT_CONFIG_GLOBAL": {kind: envDrop},
	// the Bridge never sets it: only the wrapper does, in the child, from the bound file (HP3)
	wsrun.ClaudeTokenEnv: {kind: envRefuse},
}

var containerLang = regexp.MustCompile(`^[A-Za-z0-9_.@-]{1,64}$`)

// mapEnv maps the Spec's environment through containerEnvRules, in the Spec's order; HOME and CLAUDE_CONFIG_DIR are always the container's own.
func (s *spawner) mapEnv(in []string) ([]string, error) { return MapClaudeEnv(in, s.claude) }

// MapClaudeEnv is the closed allowlist of a Claude run in a container, for every provider that runs one (the Kubernetes provider's too, K8S-5): claude is the only value the Spec's
// CLAUDE_CONFIG_DIR may have. Anything it cannot map is errUnmappable.
func MapClaudeEnv(in []string, claude string) ([]string, error) {
	env := make([]string, 0, len(in)+2)
	seen := map[string]bool{}
	for _, kv := range in {
		k, v, ok := strings.Cut(kv, "=")
		if !ok || k == "" || seen[k] || strings.ContainsAny(kv, "\x00\n\r") {
			return nil, errUnmappable
		}
		seen[k] = true
		rule, known := containerEnvRules[k]
		if !known {
			return nil, errUnmappable
		}
		switch rule.kind {
		case envSet:
			if k == "CLAUDE_CONFIG_DIR" && v != claude {
				return nil, errUnmappable
			}
			env = append(env, k+"="+rule.value)
		case envDrop:
		case envFixed:
			if v != rule.value {
				return nil, errUnmappable
			}
			env = append(env, kv)
		case envLang:
			if !containerLang.MatchString(v) {
				return nil, errUnmappable
			}
			env = append(env, kv)
		default:
			return nil, errUnmappable
		}
	}
	for _, k := range []string{"HOME", "CLAUDE_CONFIG_DIR"} {
		if !seen[k] {
			env = append(env, k+"="+containerEnvRules[k].value)
		}
	}
	return env, nil
}

// under maps a host path inside the work directory to its container path; anything else (outside, not clean, relative) is refused.
func under(work, p string) (string, bool) {
	if !filepath.IsAbs(p) || filepath.Clean(p) != p {
		return "", false
	}
	if p == work {
		return containerWork, true
	}
	if !strings.HasPrefix(p, work+"/") {
		return "", false
	}
	return containerWork + p[len(work):], true
}

// singleUser reports whether the argv says the single-user profile's permission mode (`--permission-mode default`), exactly once and no other mode. Everything else (the
// worker profile and its create run in dontAsk) is probed for the sandbox first.
func singleUser(argv []string) bool { return SingleUser(argv) }

// SingleUser is singleUser for the other providers.
func SingleUser(argv []string) bool {
	n := 0
	for i, a := range argv {
		if a == "--permission-mode" {
			if i+1 >= len(argv) || argv[i+1] != "default" {
				return false
			}
			n++
		}
	}
	return n == 1
}

func (s *spawner) Start(sp runner.Spec) (runner.Child, error) {
	body, err := s.mapSpec(sp)
	if err != nil {
		return nil, refusedBeforeExec(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), callTimeout)
	defer cancel()
	// SHARE-1 (ADR-022 A2 2.5): at most max_runs runs of this workspace at once; one more is refused, with the limit in the refusal so that the sentence can say it. The slot is held from here
	// to the end of the child (execChild.release), and given back on every refusal and failure before that.
	limit, lerr := s.p.runsLimit(ctx, s.id)
	if lerr != nil {
		return nil, refusedBeforeExec(fail(lerr)) // the registry cannot say the limit: no run starts on a guess
	}
	if ok, archiving := s.p.runAcquire(s.id, limit, body.WorkingDir); archiving {
		return nil, refusedBeforeExec(&workspace.Error{Code: workspace.CodeForbidden, Reason: workspace.ReasonAgentArchiving})
	} else if !ok {
		return nil, &startRefused{we: &workspace.Error{Code: workspace.CodeForbidden, Reason: workspace.ReasonRunsFull}, limit: limit}
	}
	slot := true
	defer func() {
		if slot {
			s.p.runRelease(s.id, body.WorkingDir)
		}
	}()
	// MEMORY-GATE (D224 (2)): with its slot held, the run starts only when the host's free memory (and, beside other runs, the workspace's own) can take it; refused with the numbers.
	if err := s.p.memoryGate(ctx, s.id); err != nil {
		return nil, err
	}
	// AG1: no Claude starts in a workspace without the agent's fresh "none" for the run's own directory (fail closed, before any exec of the run).
	if _, err := s.p.agentCheck(s.id).Holders(ctx, body.WorkingDir); err != nil {
		return nil, refusedBeforeExec(holderRefusal(err))
	}
	// The tool sandbox is asked for by a run that can execute or write. The single-user profile has its own settings document; the create bootstrap has no tool at all
	// (claudecode.IsToolless, a closed rule over the whole argv); a work run (WS-WRITE, D119) has the container as its boundary and its own checks instead of the probe.
	// Everything else, including every argv none of these rules knows, is probed.
	if claudecode.IsWorkArgv(sp.Argv) {
		if err := s.checkWorkStart(sp.Argv); err != nil {
			return nil, refusedBeforeExec(err) // a closed word before any exec, like every other refusal of Start (R1868-C P3-2)
		}
	} else if !singleUser(sp.Argv) && !claudecode.IsToolless(sp.Argv) {
		if err := s.probe(ctx); err != nil {
			return nil, refusedBeforeExec(err)
		}
	}
	// the processes that are there before this run: they are not its (ADR-038 A7). A list that cannot be read leaves the baseline nil, and the witness then proves nothing.
	var baseline reapBaseline
	if s.witness == nil && s.p.cfg.ReapFromOutside {
		var berr error
		if baseline, berr = s.p.reapSnapshot(ctx, s.id); berr != nil {
			log.Printf("workspace: reap baseline unavailable, this run cannot be proven ended: %v", berr) // the error text is the engine's constant text, never the daemon's
		}
	}
	oom := s.p.watchOOM(ctx, s.id) // OOM-SENTENCE: the run's window starts here; only an oom event inside it speaks (FIX-2267)
	id, err := s.eng.CreateExec(ctx, ContainerName(s.id), body)
	if err != nil {
		return nil, fail(err)
	}
	s.p.ownAddRun(id)
	conn, br, err := s.eng.StartExec(ctx, id)
	if err != nil {
		s.p.ownDrop(id)
		return nil, fail(err)
	}
	c := newChild(s.eng, id, conn, br)
	slot = false // the child owns the slot now: its end gives it back
	wd0 := body.WorkingDir
	var once sync.Once // Wait may be called twice: the slot is given back once
	c.release = func() { s.p.ownDrop(id); once.Do(func() { s.p.runRelease(s.id, wd0) }) }
	if claudecode.IsWorkArgv(sp.Argv) { // D122: only a work run may end as proven with a process of its own left behind, and only on the agent's fresh "none"
		wd := body.WorkingDir
		c.work = true
		c.holders = func(ctx context.Context) error { _, err := s.p.agentCheck(s.id).Holders(ctx, wd); return err }
		if s.witness == nil && s.p.cfg.ReapFromOutside {
			ws, p, base := s.id, s.p, baseline
			c.count = func(ctx context.Context) (int, error) { return p.leftoverCount(ctx, ws, base) }
		}
	}
	switch {
	case s.witness != nil:
		ws, w := s.id, s.witness
		c.witness = func(ctx context.Context) (bool, error) { return w(ctx, ws) }
	case s.p.cfg.ReapFromOutside:
		ws, p, base := s.id, s.p, baseline
		c.witness = func(ctx context.Context) (bool, error) { return p.reapedFromOutside(ctx, ws, base) }
	}
	if i, err := s.eng.InspectExec(ctx, id); err == nil {
		c.pid = i.Pid
	}
	p, ws := s.p, s.id
	c.oom = func(ctx context.Context) (int, bool) { return p.outOfMemory(ctx, ws, oom) }
	return c, nil
}

// startRefused is a refusal before any exec of the run existed (runner.StartRefusal): its closed word is the workspace error's reason.
type startRefused struct {
	we    *workspace.Error
	limit int // workspace_runs_full: max_runs, for the sentence; 0 for every other word
}

// StartRefusedLimit is the limit a workspace_runs_full refusal was made against (0 for any other refusal).
func (e *startRefused) StartRefusedLimit() int { return e.limit }

func (e *startRefused) Error() string            { return e.we.Error() }
func (e *startRefused) Unwrap() error            { return e.we }
func (e *startRefused) StartRefusedWord() string { return e.we.Reason }

// StartRefusedDetail is the numbers of the refusal, for its sentence (LIVE-1, task #2120).
func (e *startRefused) StartRefusedDetail() *reasontext.Detail { return e.we.Detail }

// refusedBeforeExec marks a closed workspace error returned before the run's own exec was created; any other error is returned as it is.
func refusedBeforeExec(err error) error {
	var we *workspace.Error
	if errors.As(err, &we) && we.Reason != "" {
		return &startRefused{we: we}
	}
	return err
}

var errSandbox = &workspace.Error{Code: workspace.CodeForbidden, Reason: "workspace_sandbox"}

// probe runs the wrapper's sandbox probe in the container (U6): the worker profile starts only when it printed exactly its line and exited 0.
func (s *spawner) probe(ctx context.Context) error {
	id, err := s.eng.CreateExec(ctx, ContainerName(s.id), ExecBody{AttachStdout: true, AttachStderr: true, Env: []string{}, WorkingDir: containerWork, Cmd: []string{WrapperPath, "probe-sandbox"}})
	if err != nil {
		return fail(err)
	}
	s.p.ownAdd(id)
	defer s.p.ownDrop(id)
	conn, br, err := s.eng.StartExec(ctx, id)
	if err != nil {
		return fail(err)
	}
	_ = conn.SetDeadline(time.Now().Add(callTimeout))
	var out strings.Builder
	err = demux(br, func(stream byte, p []byte) error {
		if stream == 1 {
			if out.Len()+len(p) > 4096 {
				return errSandbox
			}
			out.Write(p)
		}
		return nil
	})
	_ = conn.Close()
	if err != nil {
		return errSandbox
	}
	i, err := s.eng.InspectExec(ctx, id)
	if err != nil || i.Running || i.ExitCode != 0 || out.String() != wsrun.SandboxActive+"\n" {
		return errSandbox
	}
	return nil
}

// demux reads the daemon's multiplexed stream (8-byte headers: the stream, three zero bytes, the big-endian length) to its end.
func demux(r io.Reader, f func(stream byte, p []byte) error) error {
	var h [8]byte
	for {
		if _, err := io.ReadFull(r, h[:]); err != nil {
			if err == io.EOF {
				return nil
			}
			return err
		}
		n := binary.BigEndian.Uint32(h[4:])
		if h[0] > 2 || h[1]|h[2]|h[3] != 0 || n > maxMuxFrame {
			return errors.New("docker: the stream is not understood")
		}
		p := make([]byte, n)
		if _, err := io.ReadFull(r, p); err != nil {
			return err
		}
		if err := f(h[0], p); err != nil {
			return err
		}
	}
}

// execChild is a runner.Child whose process lives in the container. It is reaped (Wait known, GroupEmpty true) only on proof: the wrapper's marker reports an empty group
// and is the last thing on the stream, the daemon says the instance no longer runs and the wrapper exited 0 (its normal end, after its own reap), AND the witness, which
// looks from outside the container, sees nothing of the run left. The marker alone is advisory: a same-uid child can write the wrapper's stderr and kill the wrapper
// (review #1171 F1), and one that may ptrace its parent can force the wrapper's exit 0 as well (review #1174 N1): only the witness is independent, the other
// conditions are necessary and never a substitute for it. Without a witness nothing is ever proven.
type execChild struct {
	eng     *Engine
	id      string
	conn    net.Conn
	out     *io.PipeReader
	pid     int
	witness func(context.Context) (bool, error)
	release func() // forgets the exec id when the stream ended (W5)

	// D122, a work run only (WS-WRITE): work is set, holders is the agent's holder question for the run's directory (nil error: a fresh "none") and count is the number of processes
	// the daemon's list shows that are not the run's, not an own exec's and not in the baseline (nil: no list). A run that left something behind and is proven by them has Exit.Left.
	work    bool
	holders func(context.Context) error
	count   func(context.Context) (int, error)
	// oom says, at the end of a run that ended by SIGKILL, whether the workspace had an out-of-memory kill in the run's window, and its memory limit (OOM-SENTENCE).
	oom func(context.Context) (int, bool)

	wmu       sync.Mutex // the frames to the wrapper
	stdinDone bool

	streamDone chan struct{}
	marker     []byte
	seps       int
	trailing   bool // bytes after the marker's newline
	streamErr  error

	mu        sync.Mutex
	reaped    bool
	waited    bool
	proofDone chan struct{} // closed when the first Wait's proof ended (a second Wait waits for it)
	exit      runner.Exit
}

func newChild(eng *Engine, id string, conn net.Conn, br *bufio.Reader) *execChild {
	pr, pw := io.Pipe()
	c := &execChild{eng: eng, id: id, conn: conn, out: pr, streamDone: make(chan struct{})}
	go func() {
		err := demux(br, func(stream byte, p []byte) error {
			switch stream {
			case 1:
				_, err := pw.Write(p)
				if err != nil {
					return nil // the reader went away: keep draining for the marker
				}
			case 2:
				c.stderr(p)
			}
			return nil
		})
		c.streamErr = err
		_ = pw.Close()
		close(c.streamDone)
	}()
	return c
}

// stderr keeps only what follows the first record separator (the wrapper strips every separator from the child's own stderr, so that is the marker), bounded.
func (c *execChild) stderr(p []byte) {
	for _, b := range p {
		switch {
		case b == wsrun.Sep:
			c.seps++
			if c.seps == 1 {
				c.marker = append(c.marker, b)
			}
		case c.seps == 0:
		case c.trailing || len(c.marker) > 0 && c.marker[len(c.marker)-1] == '\n':
			c.trailing = true
		case len(c.marker) < maxMarker:
			c.marker = append(c.marker, b)
		default:
			c.trailing = true
		}
	}
}

func (c *execChild) Stdout() io.Reader { return c.out }
func (c *execChild) Pid() int          { return c.pid }

func (c *execChild) frame(typ byte, p []byte) error {
	c.wmu.Lock()
	defer c.wmu.Unlock()
	_, err := c.conn.Write(wsrun.AppendFrame(nil, typ, p))
	return err
}

func (c *execChild) WriteStdin(p []byte) (int, error) {
	c.wmu.Lock()
	done := c.stdinDone
	c.wmu.Unlock()
	if done {
		return 0, errors.New("docker: the child's stdin is closed")
	}
	n := 0
	for len(p) > 0 {
		k := min(len(p), wsrun.MaxFrame)
		if err := c.frame(wsrun.FrameData, p[:k]); err != nil {
			return n, err
		}
		n += k
		p = p[k:]
	}
	return n, nil
}

func (c *execChild) CloseStdin() error {
	c.wmu.Lock()
	if c.stdinDone {
		c.wmu.Unlock()
		return nil
	}
	c.stdinDone = true
	c.wmu.Unlock()
	return c.frame(wsrun.FrameEOF, nil)
}

// Signal asks the wrapper for SIGINT or SIGTERM to the child's group; nothing else exists. After a proven reap it refuses.
func (c *execChild) Signal(sig runner.Signal) error {
	c.mu.Lock()
	reaped := c.reaped
	c.mu.Unlock()
	if reaped {
		return errors.New("docker: the child was already reaped")
	}
	switch sig {
	case runner.SigInt:
		return c.frame(wsrun.FrameInt, nil)
	case runner.SigTerm:
		return c.frame(wsrun.FrameTerm, nil)
	}
	return errors.New("docker: only SIGINT and SIGTERM are ever sent")
}

// Wait waits for the stream to end and then asks the daemon. Anything short of the full proof is Exit{Unknown: true}: the run's guard stays held.
func (c *execChild) Wait() runner.Exit {
	<-c.streamDone
	if c.release != nil {
		c.release()
	}
	c.mu.Lock()
	if c.waited {
		// a second Wait is the first one's answer: it waits for the proof that is under way, never guesses meanwhile
		done := c.proofDone
		c.mu.Unlock()
		<-done
		c.mu.Lock()
		defer c.mu.Unlock()
		return c.exit
	}
	c.waited = true
	c.proofDone = make(chan struct{})
	defer close(c.proofDone)
	_ = c.conn.Close()
	c.exit = runner.Exit{Unknown: true}
	res, ok := wsrun.ParseMarker(string(c.marker))
	if c.streamErr != nil || c.seps != 1 || c.trailing || !ok || !strings.HasSuffix(string(c.marker), "\n") || (!res.GroupEmpty && !c.work) {
		x := c.exit
		c.mu.Unlock()
		return x
	}
	// the daemon and the witness are asked WITHOUT the child's lock (D72 item 3, review #1174 N3): Signal and GroupEmpty do not wait for a slow witness. The answer stays
	// Unknown (and the child unreaped) until the whole proof is in.
	c.mu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), callTimeout)
	defer cancel()
	i, err := c.eng.InspectExec(ctx, c.id)
	if err != nil || i.Running || i.ExitCode != 0 || (c.witness == nil && !c.work) { // the wrapper did not end normally (a signal, a kill): its marker proves nothing; no witness, no proof
		return runner.Exit{Unknown: true}
	}
	left := 0
	if c.work {
		l, proven := c.proveWork(ctx, res)
		if !proven {
			return runner.Exit{Unknown: true}
		}
		left = l
	} else if empty, err := c.witness(ctx); err != nil || !empty {
		return runner.Exit{Unknown: true}
	}
	x := runner.Exit{Code: res.Code, Left: left}
	if res.Signal != 0 {
		x.Signal = syscall.Signal(res.Signal).String()
	}
	switch {
	case c.oom == nil:
	case res.Signal == int(syscall.SIGKILL):
		x.MemoryMiB, x.OutOfMemory = c.oom(ctx)
	default: // OUT-OF-MEMORY (task #2753): the run went on; a process of it may have been ended for memory (live: `npm install` exit 137), which only the daemon's event says
		x.MemoryMiB, x.MemoryKilled = c.oom(ctx)
	}
	c.mu.Lock()
	c.exit, c.reaped = x, true
	c.mu.Unlock()
	return x
}

// proveWork is the end of a WORK run (D122): the wrapper reaped the CLI itself and ended normally with its marker (checked by the caller), and then
//
//   - the daemon's own list shows nothing of the run left (the witness, as for every run): proven, nothing stayed; or
//   - something stayed (the marker says its group is busy, or the list shows a process that is not the run's, not an own exec's and not in the baseline) and the workspace agent
//     answers a fresh "none" for Claude holders of the run's directory, which is the check that stands before every start: a second CLI on the same transcript is what the guard is for.
//     Proven, with how many stayed.
//
// Every other case is not proven (the guard stays held): a marker that says nothing stayed while the list cannot be read or disagrees, an agent that cannot answer or finds a holder, a
// work run with no way to ask the agent. Nothing is signalled and nothing is killed: what stayed belongs to the workspace and ends with its stop.
func (c *execChild) proveWork(ctx context.Context, res wsrun.Result) (int, bool) {
	if res.GroupEmpty && c.witness != nil {
		if empty, err := c.witness(ctx); err == nil && empty {
			return 0, true
		}
	}
	n, cerr := 0, errors.New("docker: no process list to count from")
	if c.count != nil {
		n, cerr = c.count(ctx)
	}
	if res.GroupEmpty && (cerr != nil || n == 0) { // the marker says nothing stayed: a list that cannot say otherwise, or that disagrees with the witness, proves nothing
		return 0, false
	}
	if !res.GroupEmpty && cerr == nil && n == 0 { // the marker said something stayed and the list says it is gone: the independent evidence agrees with a clean end
		return 0, true
	}
	if c.holders == nil || c.holders(ctx) != nil {
		return 0, false
	}
	if cerr != nil || n < 1 {
		n = max(res.Left, 1) // the wrapper's own count of its group, and never less than one: something stayed
	}
	return min(n, wsrun.MaxLeft), true
}

// GroupEmpty is true only after Wait proved the reap: the marker, the wrapper's normal exit and the witness outside the container all agree.
func (c *execChild) GroupEmpty() (bool, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.reaped, nil
}

// claudeToken reports whether a run of this workspace uses the profile's Claude token (option A), and refuses a run whose profile, token or expiry is no longer good.
// Only the NAME of the bound file is read from the record; the value is never read here (the wrapper in the container reads the file).
func (p *Provider) claudeToken(ctx context.Context, r workspace.Record) (bool, error) {
	bound := false
	for _, n := range r.ProfileFiles {
		bound = bound || n == claudeTokenName
	}
	if !bound {
		return false, nil
	}
	if p.cfg.Profiles == nil {
		return false, profileRefusal(workspace.ReasonProfileMissing)
	}
	d, err := p.resolveProfile(ctx, r.Profile)
	if err != nil {
		return false, err
	}
	if err := p.checkSecrets(r.Template, d, []string{claudeTokenName}); err != nil {
		return false, err
	}
	return true, nil
}
