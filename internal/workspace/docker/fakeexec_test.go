package docker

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
func mapPath(c *fakeContainer, p string) string {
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
	mu     *sync.Mutex
	w      io.Writer
	stream byte
}

func (m muxWriter) Write(p []byte) (int, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var h [8]byte
	h[0] = m.stream
	binary.BigEndian.PutUint32(h[4:], uint32(len(p)))
	if _, err := m.w.Write(h[:]); err != nil {
		return 0, err
	}
	return m.w.Write(p)
}

func strs(v any) []string {
	a, _ := v.([]any)
	out := make([]string, 0, len(a))
	for _, x := range a {
		s, _ := x.(string)
		out = append(out, s)
	}
	return out
}

func (d *fakeDaemon) serveExec(w http.ResponseWriter, r *http.Request, p string, body []byte) bool {
	switch {
	case r.Method == http.MethodPost && strings.HasPrefix(p, "/containers/") && strings.HasSuffix(p, "/exec"):
		d.mu.Lock()
		defer d.mu.Unlock()
		name := strings.TrimSuffix(strings.TrimPrefix(p, "/containers/"), "/exec")
		c := d.containers[name]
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
		d.execs[id] = &fakeExec{Container: name, Body: b}
		writeJSON(w, 201, map[string]string{"Id": id})
		return true
	case r.Method == http.MethodGet && strings.HasPrefix(p, "/exec/") && strings.HasSuffix(p, "/json"):
		d.mu.Lock()
		defer d.mu.Unlock()
		e := d.execs[strings.TrimSuffix(strings.TrimPrefix(p, "/exec/"), "/json")]
		if e == nil {
			writeJSON(w, 404, map[string]string{"message": "no such exec"})
			return true
		}
		writeJSON(w, 200, map[string]any{"Running": e.Running || d.execRunning, "ExitCode": e.Exit, "Pid": 4242})
		return true
	case r.Method == http.MethodPost && strings.HasPrefix(p, "/exec/") && strings.HasSuffix(p, "/start"):
		d.mu.Lock()
		e := d.execs[strings.TrimSuffix(strings.TrimPrefix(p, "/exec/"), "/start")]
		var c *fakeContainer
		if e != nil {
			c = d.containers[e.Container]
		}
		if e == nil || c == nil || e.Started {
			d.mu.Unlock()
			writeJSON(w, 404, map[string]string{"message": "no such exec"})
			return true
		}
		if d.failExecStart {
			d.mu.Unlock()
			writeJSON(w, 500, map[string]string{"message": "DAEMONSECRET"})
			return true
		}
		e.Started, e.Running = true, true
		script, claudeMode, probeMode := d.execScript, d.claudeMode, d.probeMode
		d.mu.Unlock()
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
		if script != nil {
			code = script(so, se, conn)
		} else {
			cmd := strs(e.Body["Cmd"])
			if len(cmd) == 2 && cmd[0] != WrapperPath && strings.HasPrefix(cmd[0], AppsMount+"/bin/") && cmd[1] == "--version" { // VP1: an app's probe
				d.mu.Lock()
				code = d.appExit[cmd[0]]
				d.mu.Unlock()
				if code != 0 {
					_, _ = se.Write([]byte("DAEMONSECRET"))
				} else if d.appBigOf(cmd[0]) {
					_, _ = so.Write(make([]byte, 5000))
				} else {
					_, _ = so.Write([]byte("app 1.0\n"))
				}
			} else if len(cmd) == 0 || cmd[0] != WrapperPath {
				code = 126
			} else if len(cmd) == 2 && cmd[1] == "version" && d.appExitOf(cmd[0]) != 0 { // VP1: the wrapper itself that cannot run
				code = d.appExitOf(cmd[0])
				_, _ = se.Write([]byte("DAEMONSECRET"))
			} else {
				args := append([]string(nil), cmd[1:]...)
				o := wsrun.Options{Stdin: rw, Stdout: so, Stderr: se, Grace: 300 * time.Millisecond, GroupWait: 2 * time.Second, Dir: mapPath(c, e.Body["WorkingDir"].(string))}
				mode := claudeMode
				for i, a := range args {
					if a == "--" && i+1 < len(args) && args[i+1] == ClaudePath {
						args[i+1] = os.Args[0]
					}
				}
				if len(args) == 1 && args[0] == "probe-sandbox" {
					mode = probeMode
					o.Bwrap, o.Socat, o.ProbeCmd = os.Args[0], os.Args[0], []string{"/bin/true"}
				}
				for _, kv := range strs(e.Body["Env"]) {
					k, v, _ := strings.Cut(kv, "=")
					o.Env = append(o.Env, k+"="+mapPath(c, v))
				}
				o.Env = append(o.Env, "DOCKER_HELPER="+mode)
				code = wsrun.Run(args, o)
			}
		}
		d.mu.Lock()
		e.Running, e.Exit = false, code
		d.mu.Unlock()
		return true
	}
	return false
}

func (d *fakeDaemon) appExitOf(path string) int {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.appExit[path]
}

func (d *fakeDaemon) appBigOf(path string) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.appBig[path]
}
