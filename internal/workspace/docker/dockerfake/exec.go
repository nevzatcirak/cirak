package dockerfake

import (
	"crypto/rand"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/nevzatcirak/cirak/internal/adapters/claudecode"
	"github.com/nevzatcirak/cirak/internal/workspace/wsagent"
	"github.com/nevzatcirak/cirak/internal/workspace/wsrun"
)

// The fake daemon's exec (ADR-038 W4, U4): create records the body; start is hijacked like the real one (101, then the raw stream: the client's stdin in, the
// multiplexed stdout/stderr out) and runs the REAL wrapper (wsrun.Run) in this process, with the container's view mapped to the host the way the bind mounts map it:
// a path under a mount's target becomes the same path under its source. The in-image claude and bubblewrap are this test binary in helper mode.

func newExecID() string {
	var b [32]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

// mapPath maps a container path to the host through the container's bind mounts (the longest target wins); a path under no mount is returned unchanged.
func mapPath(c *Container, p string) string {
	best, src := "", ""
	if hc, ok := c.Body["HostConfig"].(map[string]any); ok {
		ms, _ := hc["Mounts"].([]any)
		for _, m := range ms {
			mm, _ := m.(map[string]any)
			tgt, _ := mm["Target"].(string)
			s, _ := mm["Source"].(string)
			if (p == tgt || strings.HasPrefix(p, tgt+"/")) && len(tgt) > len(best) {
				best, src = tgt, s
			}
		}
	}
	if best == "" {
		return p
	}
	return src + strings.TrimPrefix(p, best)
}

type muxWriter struct {
	Mu     *sync.Mutex
	w      io.Writer
	stream byte
}

func (m muxWriter) Write(p []byte) (int, error) {
	m.Mu.Lock()
	defer m.Mu.Unlock()
	var h [8]byte
	h[0] = m.stream
	binary.BigEndian.PutUint32(h[4:], uint32(len(p)))
	if _, err := m.w.Write(h[:]); err != nil {
		return 0, err
	}
	return m.w.Write(p)
}

func Strs(v any) []string {
	a, _ := v.([]any)
	out := make([]string, 0, len(a))
	for _, x := range a {
		s, _ := x.(string)
		out = append(out, s)
	}
	return out
}

func (d *Daemon) ServeExec(w http.ResponseWriter, r *http.Request, p string, body []byte) bool {
	switch {
	case r.Method == http.MethodPost && strings.HasPrefix(p, "/containers/") && strings.HasSuffix(p, "/exec"):
		d.Mu.Lock()
		defer d.Mu.Unlock()
		name := strings.TrimSuffix(strings.TrimPrefix(p, "/containers/"), "/exec")
		c := d.Containers[name]
		if c == nil {
			writeJSON(w, 404, map[string]string{"message": "no such container"})
			return true
		}
		if c.State != "running" {
			writeJSON(w, 409, map[string]string{"message": "container is not running"})
			return true
		}
		var b map[string]any
		_ = json.Unmarshal(body, &b)
		id := newExecID()
		d.PidSeq++
		d.Execs[id] = &Exec{Container: name, Body: b, Pid: ExecPidBase + d.PidSeq}
		writeJSON(w, 201, map[string]string{"Id": id})
		return true
	case r.Method == http.MethodGet && strings.HasPrefix(p, "/exec/") && strings.HasSuffix(p, "/json"):
		d.Mu.Lock()
		defer d.Mu.Unlock()
		e := d.Execs[strings.TrimSuffix(strings.TrimPrefix(p, "/exec/"), "/json")]
		if e == nil || d.ForgetFinished && e.Started && !e.Running && isRelayExec(e.Body) {
			writeJSON(w, 404, map[string]string{"message": "no such exec"})
			return true
		}
		question := false // AG1: execRunning is about the run's exec, not the holder question before it
		if c := Strs(e.Body["Cmd"]); len(c) >= 2 && c[0] == d.P.AgentPath && c[1] == "holders" {
			question = true
		}
		writeJSON(w, 200, map[string]any{"Running": e.Running || d.ExecRunning && !question, "ExitCode": e.Exit, "Pid": e.Pid})
		return true
	case r.Method == http.MethodGet && strings.HasPrefix(p, "/containers/") && strings.HasSuffix(p, "/top"):
		return d.serveTop(w, r, strings.TrimSuffix(strings.TrimPrefix(p, "/containers/"), "/top"))
	case r.Method == http.MethodPost && strings.HasPrefix(p, "/exec/") && strings.HasSuffix(p, "/start"):
		d.Mu.Lock()
		eid := strings.TrimSuffix(strings.TrimPrefix(p, "/exec/"), "/start")
		e := d.Execs[eid]
		var c *Container
		if e != nil {
			c = d.Containers[e.Container]
		}
		if e == nil || c == nil || e.Started {
			d.Mu.Unlock()
			writeJSON(w, 404, map[string]string{"message": "no such exec"})
			return true
		}
		if d.FailExecStart {
			d.Mu.Unlock()
			writeJSON(w, 500, map[string]string{"message": "DAEMONSECRET"})
			return true
		}
		e.Started, e.Running = true, true
		script, claudeMode, probeMode, gitExec := d.ExecScript, d.ClaudeMode, d.ProbeMode, d.GitExec
		relayDial := d.RelayDial
		d.Mu.Unlock()
		conn, rw, err := w.(http.Hijacker).Hijack()
		if err != nil {
			return true
		}
		defer conn.Close()
		_, _ = rw.WriteString("HTTP/1.1 101 UPGRADED\r\nContent-Type: application/vnd.docker.raw-stream\r\nConnection: Upgrade\r\nUpgrade: tcp\r\n\r\n")
		_ = rw.Flush()
		var mu sync.Mutex
		so, se := muxWriter{&mu, conn, 1}, muxWriter{&mu, conn, 2}
		var code int
		scripted := false                                                // a test's ExecScript: it never reads the client's frames (wsrun.Run and the relay do, in their own goroutines, and own the reader until they end)
		if cmd := Strs(e.Body["Cmd"]); len(cmd) > 0 && cmd[0] == "git" { // CHANGED-LINES-2: the fixed git read of an agent's lines
			code = 127
			if gitExec != nil {
				wd, _ := e.Body["WorkingDir"].(string)
				code = gitExec(cmd, mapPath(c, wd), Strs(e.Body["Env"]), so, se)
			}
		} else if cmd := Strs(e.Body["Cmd"]); len(cmd) >= 2 && cmd[0] == d.P.AgentPath && cmd[1] == "holders" {
			code = d.ServeHolders(cmd[1:], so, se)
		} else if script != nil {
			code = script(so, se, conn)
			scripted = true
		} else {
			cmd := Strs(e.Body["Cmd"])
			if len(cmd) == 2 && cmd[0] != d.P.WrapperPath && strings.HasPrefix(cmd[0], d.P.AppsMount+"/bin/") && cmd[1] == "--version" { // VP1: an app's probe
				d.Mu.Lock()
				code = d.AppExit[cmd[0]]
				d.Mu.Unlock()
				if code != 0 {
					_, _ = se.Write([]byte("DAEMONSECRET"))
				} else if d.AppBigOf(cmd[0]) {
					_, _ = so.Write(make([]byte, 5000))
				} else {
					_, _ = so.Write([]byte("app 1.0\n"))
				}
			} else if len(cmd) == 3 && cmd[0] == "/bin/sh" && cmd[1] == "-c" && strings.HasPrefix(cmd[2], ": > /work/.cirak-uid-proof-") { // D256: the proof of a stated uid map (the host file is the test's FS)
				code = 0
			} else if len(cmd) == 0 || cmd[0] != d.P.WrapperPath {
				code = 126
			} else if len(cmd) == 2 && cmd[1] == "version" && d.AppExitOf(cmd[0]) != 0 { // VP1: the wrapper itself that cannot run
				code = d.AppExitOf(cmd[0])
				_, _ = se.Write([]byte("DAEMONSECRET"))
			} else if len(cmd) == 3 && cmd[1] == "serve-code" && d.serveCodeHook() != nil {
				code = d.serveCodeHook()(cmd[1:], so, se, d.ContainerDone(c.Name))
			} else {
				args := append([]string(nil), cmd[1:]...)
				o := wsrun.Options{Stdin: rw, Stdout: so, Stderr: se, Grace: 300 * time.Millisecond, GroupWait: 2 * time.Second, Dir: mapPath(c, e.Body["WorkingDir"].(string)), TokenFile: mapPath(c, wsrun.ClaudeTokenFile)} // HP3: the token file as the bind maps it
				o.Dial = relayDial
				mode := claudeMode
				for i, a := range args {
					if a == "--" && i+1 < len(args) && args[i+1] == d.P.ClaudePath {
						args[i+1] = os.Args[0]
					}
				}
				if len(args) == 1 && args[0] == "probe-sandbox" {
					mode = probeMode
					o.Bwrap, o.Socat, o.ProbeCmd = os.Args[0], os.Args[0], []string{"/bin/true"}
				}
				// a real exec starts with the container's own environment and the exec's own values replace it by name: the container's first, the exec's after (the last of a name wins)
				for _, kv := range append(Strs(c.Body["Env"]), Strs(e.Body["Env"])...) {
					k, v, _ := strings.Cut(kv, "=")
					o.Env = append(o.Env, k+"="+mapPath(c, v))
				}
				o.Env = append(o.Env, "DOCKER_HELPER="+mode, ExecMarker+"="+eid)
				code = wsrun.Run(args, o)
			}
		}
		d.Mu.Lock()
		e.Running, e.Exit = false, code
		d.Mu.Unlock()
		// End a scripted stream the way a daemon does (task #1838): a FIN first, then read what the client sent until it closes. Closing a socket that still holds the client's unread stdin frame
		// (a script that never reads stdin leaves it there) makes the kernel answer the client's next read with "connection reset by peer", after the marker, and the client rightly
		// refuses to prove a run whose stream it did not read to a clean end. The wait is bounded; the client closes at its Wait.
		if cw, ok := conn.(interface{ CloseWrite() error }); ok && scripted {
			_ = cw.CloseWrite()
			_ = conn.SetReadDeadline(time.Now().Add(2 * time.Second))
			_, _ = io.Copy(io.Discard, rw.Reader)
		}
		return true
	}
	return false
}

func (d *Daemon) serveCodeHook() func(args []string, stdout, stderr io.Writer, done <-chan struct{}) int {
	d.Mu.Lock()
	defer d.Mu.Unlock()
	return d.ServeCode
}

// ContainerDone is closed when the container stops (a stop request for it, or the daemon's close): a fake long-running process ends then, as a real one does with its container.
func (d *Daemon) ContainerDone(name string) <-chan struct{} {
	d.Mu.Lock()
	defer d.Mu.Unlock()
	if d.stopCh == nil {
		d.stopCh = map[string]chan struct{}{}
	}
	ch, ok := d.stopCh[name]
	if !ok {
		ch = make(chan struct{})
		d.stopCh[name] = ch
	}
	return ch
}

// relayExecs are the bodies of the execs whose command is the wrapper's relay.
func (d *Daemon) RelayExecs() []map[string]any {
	d.Mu.Lock()
	defer d.Mu.Unlock()
	var out []map[string]any
	for _, rq := range d.Reqs {
		if strings.HasSuffix(rq.Path, "/exec") {
			var b map[string]any
			_ = json.Unmarshal(rq.Body, &b)
			if c := Strs(b["Cmd"]); len(c) >= 2 && c[0] == d.P.WrapperPath && c[1] == "relay" {
				out = append(out, b)
			}
		}
	}
	return out
}

func (d *Daemon) AppExitOf(path string) int {
	d.Mu.Lock()
	defer d.Mu.Unlock()
	return d.AppExit[path]
}

func (d *Daemon) AppBigOf(path string) bool {
	d.Mu.Lock()
	defer d.Mu.Unlock()
	return d.AppBig[path]
}

// AgentProc is a fake /proc of a workspace for the real agent: pid -> exe, cwd (uid 1000, comm claude).
type AgentProc map[int][2]string

func (a AgentProc) PIDs() ([]int, error) {
	var out []int
	for pid := range a {
		out = append(out, pid)
	}
	return out, nil
}
func (a AgentProc) Owner(int) (uint32, error)     { return 1000, nil }
func (a AgentProc) Exe(pid int) (string, error)   { return a[pid][0], nil }
func (a AgentProc) Cwd(pid int) (string, error)   { return a[pid][1], nil }
func (a AgentProc) Cmdline(int) ([]string, error) { return nil, nil }
func (a AgentProc) Comm(int) (string, error)      { return "claude", nil }
func (a AgentProc) PPid(int) (int, error)         { return 1, nil }

// the pids of the processes every fake container has (a real one has them too): the wrapper's idle main process, a relay and the agent that answers the question.
const (
	mainIdlePid   = InitPid
	mainRelayPid  = 4_000_001
	mainAgentPid  = 4_000_002
	containerComm = "cirak-ws-run"
)

// withContainerMain adds the processes of a container's own parts to a fake /proc.
type withContainerMain struct {
	inner          claudecode.ProcFS
	wrapper, agent string
}

func (w withContainerMain) ours(pid int) (exe, cwd, comm string, ok bool) {
	switch pid {
	case mainIdlePid, mainRelayPid:
		return w.wrapper, "/", containerComm, true
	case mainAgentPid:
		return w.agent, "/", "cirak-ws-agent", true
	}
	return "", "", "", false
}

func (w withContainerMain) PIDs() ([]int, error) {
	ps, err := w.inner.PIDs()
	if err != nil {
		return nil, err
	}
	out := make([]int, 0, len(ps)+3)
	for _, p := range ps {
		if _, _, _, ours := w.ours(p); !ours {
			out = append(out, p)
		}
	}
	return append(out, mainIdlePid, mainRelayPid, mainAgentPid), nil
}
func (w withContainerMain) Owner(pid int) (uint32, error) {
	if _, _, _, ok := w.ours(pid); ok {
		return 1000, nil
	}
	return w.inner.Owner(pid)
}
func (w withContainerMain) Exe(pid int) (string, error) {
	if e, _, _, ok := w.ours(pid); ok {
		return e, nil
	}
	return w.inner.Exe(pid)
}
func (w withContainerMain) Cwd(pid int) (string, error) {
	if _, c, _, ok := w.ours(pid); ok {
		return c, nil
	}
	return w.inner.Cwd(pid)
}
func (w withContainerMain) Cmdline(pid int) ([]string, error) {
	if e, _, _, ok := w.ours(pid); ok {
		return []string{e}, nil
	}
	return w.inner.Cmdline(pid)
}
func (w withContainerMain) Comm(pid int) (string, error) {
	if _, _, c, ok := w.ours(pid); ok {
		return c, nil
	}
	return w.inner.Comm(pid)
}
func (w withContainerMain) PPid(pid int) (int, error) {
	if _, _, _, ok := w.ours(pid); ok {
		return 0, nil
	}
	return w.inner.PPid(pid)
}

// serveHolders is the agent's side of the holder question in the fake container: the real wrapper and agent, or a hostile one.
func (d *Daemon) ServeHolders(args []string, so, se io.Writer) int {
	d.Mu.Lock()
	mode, pfs, hook := d.AgentMode, d.AgentFS, d.AgentHook
	d.AgentHook = nil
	d.Mu.Unlock()
	if hook != nil {
		hook()
	}
	if pfs == nil {
		pfs = AgentProc{}
	}
	// HOTFIX-HOLDER (#1930): every real container has the wrapper's `idle` as its main process (pid 1, cwd /), a relay from the same directory and the agent itself, all of the
	// workspace's uid. They are in the list the agent scans, so a family that is the whole bin/ directory is found out by every rehearsal; the agent's own pid is the one the scan skips.
	pfs = withContainerMain{inner: pfs, wrapper: d.P.WrapperPath, agent: d.P.AgentPath}
	ag := &wsagent.Agent{Scan: claudecode.HolderScan{FS: pfs, UID: 1000, Families: wsagent.ClaudeFamily(d.P.AppsMount), NamesSession: true}, Self: mainAgentPid, Now: time.Now}
	answer := func(dir, nonce, verdict string, at time.Time) {
		b, _ := json.Marshal(wsagent.Answer{V: wsagent.Version, Dir: dir, Nonce: nonce, Verdict: verdict, At: at.UTC().Format(time.RFC3339Nano)})
		_, _ = so.Write(append(b, '\n'))
	}
	if len(args) != 3 {
		return 125
	}
	switch mode {
	case "silent":
		return 0
	case "exit1":
		answer(args[1], args[2], wsagent.VerdictNone, time.Now())
		return 1
	case "malformed":
		_, _ = so.Write([]byte("none\n"))
		return 0
	case "stale":
		answer(args[1], args[2], wsagent.VerdictNone, time.Now().Add(-time.Minute))
		return 0
	case "replay":
		answer(args[1], strings.Repeat("ab", 16), wsagent.VerdictNone, time.Now())
		return 0
	case "noisy": // review #1408 P3-4: a good answer behind a flood of stderr
		chunk := make([]byte, 32<<10)
		for i := 0; i < 64; i++ {
			if _, err := se.Write(chunk); err != nil {
				return 0
			}
		}
		answer(args[1], args[2], wsagent.VerdictNone, time.Now())
		return 0
	case "unknown":
		answer(args[1], args[2], wsagent.VerdictUnknown, time.Now())
		return 0
	}
	return wsagent.Main(args, so, *ag)
}

// isRelayExec says whether an exec body is the wrapper's relay (UP1/UP2).
func isRelayExec(b map[string]any) bool {
	c := Strs(b["Cmd"])
	return len(c) >= 2 && c[1] == "relay"
}
