package docker

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"

	"github.com/nevzatcirak/cirak/internal/adapters/claudecode"
)

// A fake Docker Engine API over a Unix socket: ADR-038 W2 is tested against it and nothing else (no live daemon; that is W7). It records every request so a test can say
// what the provider sent, in which order, and what it never sent (a DELETE, a start, an image pull).

type req struct {
	Method, Path, Query string
	Body                []byte
}

type fakeContainer struct {
	Name   string
	Labels map[string]string
	Image  string
	State  string // created, running, exited, dead
	Body   map[string]any
}

type fakeDaemon struct {
	t             *testing.T
	Socket        string
	mu            sync.Mutex
	reqs          []req
	containers    map[string]*fakeContainer
	networks      map[string]map[string]any
	connected     map[string][]string // network name -> the containers connected to it after creation
	rootless      bool
	imageUser     string
	noImage       bool
	failAll       bool
	failOn        string                                       // "METHOD /path-suffix": answer 500 to that request
	failExecStart bool                                         // the start of every exec answers 500
	relayDial     func(network, addr string) (net.Conn, error) // UP1: what the relay of an exec dials (the container's own loopback port, answered by a listener of the test)
	noExecIDs     bool                                         // the daemon's container inspect has no ExecIDs key (it cannot list the exec instances)
	afterInspect  func()                                       // called after an inspect read the container's state and before it answers (the lock is released around it): what the caller sees is then stale
	onStop        func()                                       // called when a workspace container's stop arrives, before the container changes state
	backingFS     string
	srv           *http.Server
	// W4: exec. execs are the exec instances; claudeMode and probeMode are the helper's behaviour for the claude child and for bubblewrap; execScript, when set,
	// replaces the wrapper (a stream that ends without the wrapper's marker, a busy group); execRunning makes inspect say the instance still runs.
	execs       map[string]*fakeExec
	claudeMode  string
	probeMode   string
	execScript  func(stdout, stderr, raw io.Writer) int
	execRunning bool
	// AG1: the holder question (`cirak-ws-agent holders <dir> <nonce>`). agentMode "" runs the REAL agent over agentFS (nil: a /proc with no candidate); other modes
	// are a hostile or broken agent: silent, exit1 (a good answer and exit 1), malformed, stale, replay, unknown.
	agentMode string
	agentHook func() // called once while a holder question runs (its exec is running), then cleared
	agentFS   claudecode.ProcFS
	appBig    map[string]bool // VP1: a probe that exits 0 and prints more than the provider reads
	appExit   map[string]int  // VP1: the exit code of an app's probe by program path (absent: 0); a failing probe writes DAEMONSECRET to stderr
}

type fakeExec struct {
	Container string
	Body      map[string]any
	Running   bool
	Exit      int
	Started   bool
}

func newFakeDaemon(t *testing.T) *fakeDaemon {
	t.Helper()
	dir, err := os.MkdirTemp("", "fd")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	d := &fakeDaemon{t: t, Socket: filepath.Join(dir, "d.sock"), containers: map[string]*fakeContainer{}, networks: map[string]map[string]any{}, connected: map[string][]string{}, execs: map[string]*fakeExec{}, claudeMode: "claude", probeMode: "true", rootless: true, imageUser: "10001", backingFS: "xfs"}
	ln, err := net.Listen("unix", d.Socket)
	if err != nil {
		t.Fatal(err)
	}
	d.srv = &http.Server{Handler: http.HandlerFunc(d.serve)}
	go func() { _ = d.srv.Serve(ln) }()
	t.Cleanup(func() { _ = d.srv.Shutdown(context.Background()) })
	// F1 (review #1162): at the end of EVERY test, every request the fake saw is one of the allowlisted calls of section 7, written out here and not taken from the
	// provider, and no delete and no prune was ever sent.
	t.Cleanup(func() {
		for _, r := range d.requests() {
			key := r.Method + " " + strings.TrimPrefix(r.Path, "/"+APIVersion)
			ok := false
			for _, re := range testAllowed {
				ok = ok || re.MatchString(key)
			}
			if !ok || strings.Contains(r.Path, "prune") || r.Query != "" && r.Method == "DELETE" {
				t.Errorf("the daemon was sent a call that is not on the allowlist: %s", key)
			}
		}
	})
	return d
}

var testAllowed = []*regexp.Regexp{
	regexp.MustCompile(`^GET /info$`),
	regexp.MustCompile(`^GET /images/[a-z0-9][a-z0-9._:/@-]*/json$`),
	regexp.MustCompile(`^POST /networks/create$`),
	regexp.MustCompile(`^POST /containers/create$`),
	regexp.MustCompile(`^POST /containers/cirak-(ws|px)-ws_[a-z2-7]{26}/(start|stop)$`),
	regexp.MustCompile(`^GET /containers/json$`),
	regexp.MustCompile(`^GET /containers/cirak-(ws|px)-ws_[a-z2-7]{26}/json$`),
	regexp.MustCompile(`^GET /networks/cirak-(ws|eg)-ws_[a-z2-7]{26}$`),
	regexp.MustCompile(`^POST /networks/cirak-eg-ws_[a-z2-7]{26}/connect$`),
	regexp.MustCompile(`^DELETE /containers/cirak-(ws|px)-ws_[a-z2-7]{26}$`),
	regexp.MustCompile(`^DELETE /networks/cirak-(ws|eg)-ws_[a-z2-7]{26}$`),
	// W4: exec in the workspace's own harness container, its start and its inspect; never resize, never the proxy, never another container
	regexp.MustCompile(`^POST /containers/cirak-ws-ws_[a-z2-7]{26}/exec$`),
	regexp.MustCompile(`^POST /exec/[0-9a-f]{64}/start$`),
	regexp.MustCompile(`^GET /exec/[0-9a-f]{64}/json$`),
}

func (d *fakeDaemon) requests() []req {
	d.mu.Lock()
	defer d.mu.Unlock()
	return append([]req(nil), d.reqs...)
}

func (d *fakeDaemon) count(method, pathContains string) int {
	n := 0
	for _, r := range d.requests() {
		if r.Method == method && strings.Contains(r.Path, pathContains) {
			n++
		}
	}
	return n
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func (d *fakeDaemon) serve(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	d.mu.Lock()
	d.reqs = append(d.reqs, req{r.Method, r.URL.Path, r.URL.RawQuery, body})
	d.mu.Unlock()
	if h := d.onStop; h != nil && r.Method == http.MethodPost && strings.HasPrefix(r.URL.Path, "/"+APIVersion+"/containers/cirak-ws-") && strings.HasSuffix(r.URL.Path, "/stop") {
		h()
	}
	if d.failOn != "" && r.Method+" "+strings.TrimPrefix(r.URL.Path, "/"+APIVersion) == d.failOn {
		writeJSON(w, 500, map[string]string{"message": "DAEMONSECRET: forced failure"})
		return
	}
	if d.failAll {
		writeJSON(w, 500, map[string]string{"message": "DAEMONSECRET: boom at /var/lib/docker/overlay2/xyz"})
		return
	}
	p := strings.TrimPrefix(r.URL.Path, "/"+APIVersion)
	if d.serveExec(w, r, p, body) {
		return
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	switch {
	case r.Method == http.MethodGet && p == "/info":
		sec := []string{"name=seccomp,profile=builtin"}
		if d.rootless {
			sec = append(sec, "name=rootless")
		}
		writeJSON(w, 200, map[string]any{"SecurityOptions": sec, "DriverStatus": [][]string{{"Backing Filesystem", d.backingFS}}})
	case r.Method == http.MethodGet && strings.HasPrefix(p, "/images/") && strings.HasSuffix(p, "/json"):
		if d.noImage {
			writeJSON(w, 404, map[string]string{"message": "No such image: SECRETREF"})
			return
		}
		writeJSON(w, 200, map[string]any{"Config": map[string]any{"User": d.imageUser}})
	case r.Method == http.MethodPost && p == "/networks/create":
		var b map[string]any
		_ = json.Unmarshal(body, &b)
		name, _ := b["Name"].(string)
		if _, dup := d.networks[name]; dup {
			writeJSON(w, 409, map[string]string{"message": "exists"})
			return
		}
		d.networks[name] = b
		writeJSON(w, 201, map[string]string{"Id": "net-" + name})
	case r.Method == http.MethodPost && strings.HasPrefix(p, "/networks/") && strings.HasSuffix(p, "/connect"):
		n := strings.TrimSuffix(strings.TrimPrefix(p, "/networks/"), "/connect")
		var b map[string]any
		_ = json.Unmarshal(body, &b)
		c, _ := b["Container"].(string)
		if _, ok := d.networks[n]; !ok || d.containers[c] == nil {
			writeJSON(w, 404, map[string]string{"message": "no such network or container"})
			return
		}
		d.connected[n] = append(d.connected[n], c)
		w.WriteHeader(200)
	case r.Method == http.MethodDelete && strings.HasPrefix(p, "/containers/"):
		name := strings.TrimPrefix(p, "/containers/")
		c := d.containers[name]
		if c == nil {
			writeJSON(w, 404, map[string]string{"message": "no such container"})
			return
		}
		if c.State == "running" {
			writeJSON(w, 409, map[string]string{"message": "you cannot remove a running container"})
			return
		}
		delete(d.containers, name)
		w.WriteHeader(204)
	case r.Method == http.MethodDelete && strings.HasPrefix(p, "/networks/"):
		name := strings.TrimPrefix(p, "/networks/")
		if _, ok := d.networks[name]; !ok {
			writeJSON(w, 404, map[string]string{"message": "no such network"})
			return
		}
		delete(d.networks, name)
		w.WriteHeader(204)
	case r.Method == http.MethodGet && strings.HasPrefix(p, "/networks/"):
		n, ok := d.networks[strings.TrimPrefix(p, "/networks/")]
		if !ok {
			writeJSON(w, 404, map[string]string{"message": "no such network"})
			return
		}
		writeJSON(w, 200, map[string]any{"Name": n["Name"], "Internal": n["Internal"], "Labels": n["Labels"]})
	case r.Method == http.MethodPost && p == "/containers/create":
		name := r.URL.Query().Get("name")
		if _, dup := d.containers[name]; dup {
			writeJSON(w, 409, map[string]string{"message": "name in use"})
			return
		}
		var b map[string]any
		_ = json.Unmarshal(body, &b)
		labels := map[string]string{}
		if l, ok := b["Labels"].(map[string]any); ok {
			for k, v := range l {
				labels[k], _ = v.(string)
			}
		}
		img, _ := b["Image"].(string)
		d.containers[name] = &fakeContainer{Name: name, Labels: labels, Image: img, State: "created", Body: b}
		writeJSON(w, 201, map[string]string{"Id": "c-" + name})
	case r.Method == http.MethodPost && strings.HasPrefix(p, "/containers/") && strings.HasSuffix(p, "/start"):
		c := d.containers[strings.TrimSuffix(strings.TrimPrefix(p, "/containers/"), "/start")]
		if c == nil {
			writeJSON(w, 404, map[string]string{"message": "no such container"})
			return
		}
		if c.State == "running" {
			w.WriteHeader(304)
			return
		}
		c.State = "running"
		w.WriteHeader(204)
	case r.Method == http.MethodPost && strings.HasPrefix(p, "/containers/") && strings.HasSuffix(p, "/stop"):
		c := d.containers[strings.TrimSuffix(strings.TrimPrefix(p, "/containers/"), "/stop")]
		if c == nil {
			writeJSON(w, 404, map[string]string{"message": "no such container"})
			return
		}
		if c.State != "running" {
			w.WriteHeader(304)
			return
		}
		c.State = "exited"
		w.WriteHeader(204)
	case r.Method == http.MethodGet && p == "/containers/json":
		var filters map[string][]string
		_ = json.Unmarshal([]byte(r.URL.Query().Get("filters")), &filters)
		var out []map[string]any
		for _, c := range d.containers {
			ok := true
			for _, l := range filters["label"] {
				k, v, _ := strings.Cut(l, "=")
				if c.Labels[k] != v {
					ok = false
				}
			}
			if ok {
				out = append(out, map[string]any{"Id": "c-" + c.Name, "Names": []string{"/" + c.Name}, "Labels": c.Labels, "State": c.State})
			}
		}
		writeJSON(w, 200, out)
	case r.Method == http.MethodGet && strings.HasPrefix(p, "/containers/") && strings.HasSuffix(p, "/json"):
		c := d.containers[strings.TrimSuffix(strings.TrimPrefix(p, "/containers/"), "/json")]
		if c == nil {
			writeJSON(w, 404, map[string]string{"message": "no such container"})
			return
		}
		out := map[string]any{"Id": "c-" + c.Name, "Config": map[string]any{"Labels": c.Labels}, "State": map[string]any{"Status": c.State}}
		if !d.noExecIDs {
			var ids []string
			for id, e := range d.execs {
				if e == nil || e.Container == c.Name { // a nil entry is an id the container lists and the exec inspect does not know
					ids = append(ids, id)
				}
			}
			if len(ids) == 0 {
				out["ExecIDs"] = nil // the daemon says null for none
			} else {
				out["ExecIDs"] = ids
			}
		}
		if h := d.afterInspect; h != nil {
			d.mu.Unlock()
			h()
			d.mu.Lock()
		}
		writeJSON(w, 200, out)
	default:
		writeJSON(w, 405, map[string]string{"message": "not supported by the fake: " + r.Method + " " + url.PathEscape(p)})
	}
}

// plantNetwork puts a network of that name into the daemon (a leftover, or a foreign one).
func (d *fakeDaemon) plantNetwork(name string, internal bool, labels map[string]string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.networks[name] = map[string]any{"Name": name, "Internal": internal, "Labels": labelsAny(labels)}
}

func labelsAny(l map[string]string) map[string]any {
	out := map[string]any{}
	for k, v := range l {
		out[k] = v
	}
	return out
}

// plant puts a container the provider did not create (an orphan) into the daemon.
func (d *fakeDaemon) plant(name, workspace, bridge, state string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.containers[name] = &fakeContainer{Name: name, Labels: map[string]string{"cirak.workspace": workspace, "cirak.bridge": bridge}, State: state}
}

func (d *fakeDaemon) setState(name, state string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if c := d.containers[name]; c != nil {
		c.State = state
	}
}

// plantProxy puts an egress proxy container the provider did not create (an orphan of the proxy kind).
func (d *fakeDaemon) plantProxy(name, workspace, bridge, state string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.containers[name] = &fakeContainer{Name: name, Labels: map[string]string{"cirak.workspace": workspace, "cirak.bridge": bridge, "cirak.role": "egress-proxy"}, State: state}
}

// srvDelete removes a container as an earlier, half-done delete would have (no request is recorded).
func (d *fakeDaemon) srvDelete(name string) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	delete(d.containers, name)
	return nil
}

// VP1 helpers: what the provider asked of the daemon, in order.
func (d *fakeDaemon) hasContainer(name string) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.containers[name] != nil
}

func (d *fakeDaemon) running(name string) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	c := d.containers[name]
	return c != nil && c.State == "running"
}

func (d *fakeDaemon) started(name string) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	for _, r := range d.reqs {
		if r.Method == http.MethodPost && strings.HasSuffix(r.Path, "/containers/"+name+"/start") {
			return true
		}
	}
	return false
}

// execCmds is the Cmd of every exec the provider created, in order.
func (d *fakeDaemon) execCmds() [][]string {
	d.mu.Lock()
	defer d.mu.Unlock()
	var out [][]string
	for _, r := range d.reqs {
		if r.Method == http.MethodPost && strings.HasSuffix(r.Path, "/exec") {
			var b map[string]any
			_ = json.Unmarshal(r.Body, &b)
			out = append(out, strs(b["Cmd"]))
		}
	}
	return out
}
