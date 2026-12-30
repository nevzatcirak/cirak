package kubernetes

import (
	"bytes"
	"context"
	"errors"
	"io"
	"path"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/nevzatcirak/cirak/internal/adapters/claudecode"
	"github.com/nevzatcirak/cirak/internal/adapters/claudecode/runner"
	"github.com/nevzatcirak/cirak/internal/workspace"
	"github.com/nevzatcirak/cirak/internal/workspace/docker"
	"github.com/nevzatcirak/cirak/internal/workspace/wsrun"
)

// K8S-5 (task #2640, D197 DQ-2633-3): Claude in the workspace pod, by pods/exec. The Bridge execs the wrapper of ADR-038 U4 (a), `cirak-ws-run run`, as in a Docker workspace: the
// exec's stdin carries the wrapper's frames (the child's input, its end, SIGINT and SIGTERM: never a kill), stdout is the child's, stderr ends with the wrapper's marker. A run's end is
// proven only by all three of: the marker (the group reaped), the exec's status on channel 3, which the kubelet gives and the run cannot write (the wrapper's normal exit), and a
// witness from outside the workspace container (Config.ReapWitness). Kubernetes has no process list of a container that the Bridge can read from outside it, so the witness is
// the operator's to give: without one no run is ever proven, the run's guard stays held, and that is the closed failure (ADR-038 A16 section 7, DQ-2640-1).
//
// The transcripts and the CLI's own state are on the claim (ClaudeDir), never in the Bridge (D185); the Spec's directory is a path of the pod (/work or below it), since the
// Bridge holds no copy of the workspace.

// claudeMaxRuns is how many Claude runs one workspace pod has at once (SHARE-1 asks the registry for max_runs; the Kubernetes provider has no registry yet, so one).
const claudeMaxRuns = 1

// maxMarker bounds what is kept of the wrapper's stderr after the first separator.
const maxMarker = 256

var (
	errUnmappable = errors.New("kubernetes: the spec cannot run in the workspace")
	errSandbox    = &workspace.Error{Code: workspace.CodeForbidden, Reason: "workspace_sandbox"}
)

// ClaudeSpawner is the workspace's Claude spawner. It refuses before any exec: an unknown workspace, a pod that does not run, a template without the Claude CLI, a provider
// configured without a run deadline.
func (p *Provider) ClaudeSpawner(id workspace.ID) (runner.Spawner, error) {
	if p.cfg.ClaudeRunMax <= 0 {
		return nil, notBuilt()
	}
	secs := int((p.cfg.ClaudeRunMax + time.Second - 1) / time.Second)
	if secs > wsrun.MaxDeadline {
		return nil, notBuilt()
	}
	ctx, cancel := context.WithTimeout(context.Background(), p.cfg.Wait)
	defer cancel()
	cl, err := p.claim(ctx, id)
	if err != nil {
		return nil, err
	}
	t, ok := p.cfg.Templates.Lookup(cl.Metadata.Annotations[AnnotationTemplate])
	if !ok || !t.Apps.ClaudeCLI {
		return nil, &workspace.Error{Code: workspace.CodeForbidden, Reason: workspace.ReasonAppsVolume}
	}
	o, found, err := p.pod(ctx, id, podName(id), ComponentWorkspace)
	if err != nil {
		return nil, err
	}
	if !found || o.Metadata.DeletionTimestamp != nil || o.Status.Phase != "Running" {
		return nil, &workspace.Error{Code: workspace.CodeInvalid, Reason: workspace.ReasonUnavailable}
	}
	return &spawner{p: p, id: id, deadline: secs}, nil
}

type spawner struct {
	p        *Provider
	id       workspace.ID
	deadline int
}

// mapSpec is the whole mapping of a Spec to the exec's argv; anything it cannot map exactly is refused before an exec exists. pods/exec has neither an environment nor a working
// directory of its own: the environment is the closed allowlist of a Docker run (docker.MapClaudeEnv), set by `/usr/bin/env -i` in front of the wrapper (nothing of the pod's own
// environment passes), and the directory is the wrapper's `--dir`.
func (s *spawner) mapSpec(sp runner.Spec) ([]string, error) {
	if !path.IsAbs(sp.Path) || sp.Dir != WorkDir && (!strings.HasPrefix(sp.Dir, WorkDir+"/") || path.Clean(sp.Dir) != sp.Dir) {
		return nil, errUnmappable
	}
	env, err := docker.MapClaudeEnv(sp.Env, ClaudeDir)
	if err != nil {
		return nil, errUnmappable
	}
	// HOME and CLAUDE_CONFIG_DIR are the allowlist's own values, /home/ws and /home/ws/.claude: the pod's HomeDir and ClaudeDir (the argv test pins them)
	argv := append([]string{"/usr/bin/env", "-i", "GIT_CONFIG_GLOBAL=" + docker.GitConfigPath}, env...)
	argv = append(argv, s.p.cfg.WrapperPath, "run", "--deadline-seconds", strconv.Itoa(s.deadline), "--dir", sp.Dir, "--", s.p.cfg.ClaudePath)
	return append(argv, sp.Argv...), nil
}

// Start refuses before any exec what Docker refuses there (the work runs of WS-WRITE are not built here; the worker profile needs the sandbox probe), takes the run's slot, and
// starts the exec.
func (s *spawner) Start(sp runner.Spec) (runner.Child, error) {
	argv, err := s.mapSpec(sp)
	if err != nil {
		return nil, err
	}
	if claudecode.IsWorkArgv(sp.Argv) {
		return nil, refusedBeforeExec(notBuilt())
	}
	if !s.p.runAcquire(s.id) {
		return nil, &startRefused{we: &workspace.Error{Code: workspace.CodeForbidden, Reason: workspace.ReasonRunsFull}, limit: claudeMaxRuns}
	}
	slot := true
	defer func() {
		if slot {
			s.p.runRelease(s.id)
		}
	}()
	if !docker.SingleUser(sp.Argv) && !claudecode.IsToolless(sp.Argv) {
		if err := s.probe(); err != nil {
			return nil, refusedBeforeExec(err)
		}
	}
	c := s.p.newChild(s.id, argv, time.Duration(s.deadline+60)*time.Second)
	slot = false
	return c, nil
}

// probe runs the wrapper's sandbox probe in the pod (U6): the worker profile starts only when it printed exactly its line and exited 0.
func (s *spawner) probe() error {
	ctx, cancel := context.WithTimeout(context.Background(), s.p.cfg.ExecTimeout)
	defer cancel()
	var out limitBuffer
	out.max = 4096
	code, err := s.p.c.exec(ctx, podName(s.id), "workspace", []string{s.p.cfg.WrapperPath, "probe-sandbox"}, nil, &out, io.Discard)
	if err != nil || code != 0 || out.over || out.b.String() != wsrun.SandboxActive+"\n" {
		return errSandbox
	}
	return nil
}

type limitBuffer struct {
	b    bytes.Buffer
	max  int
	over bool
}

func (l *limitBuffer) Write(p []byte) (int, error) {
	if l.b.Len()+len(p) > l.max {
		l.over = true
		return len(p), nil
	}
	return l.b.Write(p)
}

// runAcquire takes one of the workspace's run slots; runRelease gives it back.
func (p *Provider) runAcquire(id workspace.ID) bool {
	p.runMu.Lock()
	defer p.runMu.Unlock()
	if p.runs == nil {
		p.runs = map[workspace.ID]int{}
	}
	if p.runs[id] >= claudeMaxRuns {
		return false
	}
	p.runs[id]++
	return true
}

func (p *Provider) runRelease(id workspace.ID) {
	p.runMu.Lock()
	defer p.runMu.Unlock()
	if p.runs[id]--; p.runs[id] <= 0 {
		delete(p.runs, id)
	}
}

// startRefused is a refusal before any exec of the run existed (runner.StartRefusal).
type startRefused struct {
	we    *workspace.Error
	limit int
}

func (e *startRefused) Error() string            { return e.we.Error() }
func (e *startRefused) Unwrap() error            { return e.we }
func (e *startRefused) StartRefusedWord() string { return e.we.Reason }
func (e *startRefused) StartRefusedLimit() int   { return e.limit }

func refusedBeforeExec(err error) error {
	var we *workspace.Error
	if errors.As(err, &we) && we.Reason != "" {
		return &startRefused{we: we}
	}
	return err
}

// execChild is one run: the exec runs in its own goroutine until the wrapper ends.
type execChild struct {
	p       *Provider
	id      workspace.ID
	out     *io.PipeReader
	stdin   *io.PipeWriter
	release func()

	wmu       sync.Mutex
	stdinDone bool

	done     chan struct{}
	code     int
	execErr  error
	marker   []byte
	seps     int
	trailing bool

	mu        sync.Mutex
	reaped    bool
	waited    bool
	proofDone chan struct{}
	exit      runner.Exit
}

func (p *Provider) newChild(id workspace.ID, argv []string, bound time.Duration) *execChild {
	or, ow := io.Pipe()
	ir, iw := io.Pipe()
	c := &execChild{p: p, id: id, out: or, stdin: iw, done: make(chan struct{})}
	var once sync.Once
	c.release = func() { once.Do(func() { p.runRelease(id) }) }
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), bound)
		defer cancel()
		stdout := writerFunc(func(b []byte) (int, error) {
			if _, err := ow.Write(b); err != nil {
				return len(b), nil // the reader went away: keep draining for the marker
			}
			return len(b), nil
		})
		c.code, c.execErr = p.c.exec(ctx, podName(id), "workspace", argv, ir, stdout, writerFunc(c.stderr))
		_ = ow.Close()
		_ = ir.Close()
		close(c.done)
	}()
	return c
}

type writerFunc func([]byte) (int, error)

func (f writerFunc) Write(p []byte) (int, error) { return f(p) }

// stderr keeps only what follows the first record separator (the wrapper strips every separator from the child's own stderr, so that is the marker), bounded.
func (c *execChild) stderr(p []byte) (int, error) {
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
	return len(p), nil
}

func (c *execChild) Stdout() io.Reader { return c.out }

// Pid is unknown: pods/exec does not say the process's id.
func (c *execChild) Pid() int { return 0 }

func (c *execChild) frame(typ byte, p []byte) error {
	c.wmu.Lock()
	defer c.wmu.Unlock()
	_, err := c.stdin.Write(wsrun.AppendFrame(nil, typ, p))
	return err
}

func (c *execChild) WriteStdin(p []byte) (int, error) {
	c.wmu.Lock()
	done := c.stdinDone
	c.wmu.Unlock()
	if done {
		return 0, errors.New("kubernetes: the child's stdin is closed")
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

// CloseStdin closes the child's stdin by the wrapper's frame; the exec's own stdin stays open for a later signal.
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
		return errors.New("kubernetes: the child was already reaped")
	}
	switch sig {
	case runner.SigInt:
		return c.frame(wsrun.FrameInt, nil)
	case runner.SigTerm:
		return c.frame(wsrun.FrameTerm, nil)
	}
	return errors.New("kubernetes: only SIGINT and SIGTERM are ever sent")
}

// Wait waits for the exec to end, then proves it: anything short of marker, status and witness is Exit{Unknown: true}, and the run's guard stays held.
func (c *execChild) Wait() runner.Exit {
	<-c.done
	c.release()
	c.mu.Lock()
	if c.waited {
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
	c.exit = runner.Exit{Unknown: true}
	res, ok := wsrun.ParseMarker(string(c.marker))
	if c.execErr != nil || c.code != 0 || c.seps != 1 || c.trailing || !ok || !strings.HasSuffix(string(c.marker), "\n") || !res.GroupEmpty || c.p.cfg.ReapWitness == nil {
		x := c.exit
		c.mu.Unlock()
		return x
	}
	c.mu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), c.p.cfg.ExecTimeout)
	defer cancel()
	if empty, err := c.p.cfg.ReapWitness(ctx, c.id); err != nil || !empty {
		return runner.Exit{Unknown: true}
	}
	x := runner.Exit{Code: res.Code}
	if res.Signal != 0 {
		x.Signal = syscall.Signal(res.Signal).String()
	}
	c.mu.Lock()
	c.exit, c.reaped = x, true
	c.mu.Unlock()
	return x
}

// GroupEmpty is true only after Wait proved the reap.
func (c *execChild) GroupEmpty() (bool, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.reaped, nil
}
