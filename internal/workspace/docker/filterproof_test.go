package docker

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/url"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"

	"github.com/nevzatcirak/cirak/internal/workspace"
)

// INSTALL-DOCKER (task #2371, ADR-038 A16): a PROOF, in a sandbox, that a filter in front of the daemon's socket can admit everything the provider asks for and nothing else, so that
// Cirak in a container never has to hold the daemon's own socket. It is a test, not the filter: the filter is slice DF-1 of the record. What it shows with the real provider and the
// fake daemon of the other tests: (1) the provider's whole flow (create, start, status, stop) passes the filter with nothing refused and every admitted call reaching the daemon;
// (2) every bind source of the create body is a path under `state_dir`, a string the DAEMON resolves on the host (so a container for Cirak needs the state at the same path);
// (3) calls that a hostile or broken Cirak could send (a privileged create, a bind of `/`, a delete of another container, an exec in a container that is not a workspace's, a build, a pull,
// a volume, a secret) are refused by the filter and never reach the daemon.

// proofFilter is the filter of the proof: the provider's own allowlist (`allowed` and the query checks of Engine.call, so the two cannot drift) plus the shape of a create body.
type proofFilter struct {
	mu       sync.Mutex
	admitted []string
	refused  []string
	stateDir string
	cfg      proofShape
}

// proofShape switches parts of the filter off, for the mutants of the proof.
type proofShape struct {
	noAllowlist bool // the method/path allowlist is skipped
	noBody      bool // the create body is not looked at
	noMount     bool // the bind source need not be under the state directory
	noCaps      bool // CapDrop ALL need not be there
}

var proofVersion = regexp.MustCompile(`^/v[0-9]+\.[0-9]+(/.*)$`)

// admit says why a call is refused, or "" when it passes.
func (f *proofFilter) admit(method, rawPath, rawQuery string, body []byte) string {
	path := rawPath
	if m := proofVersion.FindStringSubmatch(rawPath); m != nil {
		path = m[1]
	}
	q, err := url.ParseQuery(rawQuery)
	if err != nil {
		return "query"
	}
	if !f.cfg.noAllowlist {
		if !allowed(method, path) || method == "DELETE" && len(q) > 0 || reRename.MatchString(path) && !renameQueryOK(path, q) || reTop.MatchString(path) && !topQueryOK(q) ||
			reStats.MatchString(path) && !statsQueryOK(q) || reUpdate.MatchString(path) && len(q) > 0 || path == "/events" && !eventsQueryOK(q) {
			return "not on the allowlist"
		}
		if reUpdate.MatchString(path) && !updateBodyOK(body) {
			return "update body"
		}
	}
	if method == "POST" && path == "/containers/create" && !f.cfg.noBody {
		return f.createBody(body)
	}
	return ""
}

// createBody admits the body of a workspace's container: the keys of section 7.3 and nothing else, the flags that make it small, and bind sources inside the state directory.
func (f *proofFilter) createBody(raw []byte) string {
	dec := json.NewDecoder(bytes.NewReader(raw))
	var b map[string]any
	if dec.Decode(&b) != nil || dec.More() {
		return "body is not one JSON object"
	}
	for k := range b {
		switch k {
		case "Image", "User", "Labels", "Env", "HostConfig":
		default:
			return "body key " + k
		}
	}
	hc, _ := b["HostConfig"].(map[string]any)
	if hc == nil {
		return "no HostConfig"
	}
	for k, v := range hc {
		switch k {
		case "NetworkMode":
			if s, _ := v.(string); !strings.HasPrefix(s, "cirak-ws-") && !strings.HasPrefix(s, "cirak-eg-") {
				return "network mode"
			}
		case "CapDrop":
			if !f.cfg.noCaps && mustJSON(v) != `["ALL"]` {
				return "CapDrop"
			}
		case "ReadonlyRootfs":
			if v != true {
				return "ReadonlyRootfs"
			}
		case "Tmpfs", "PidsLimit", "Memory", "MemorySwap", "NanoCpus", "RestartPolicy":
		case "Mounts":
			ms, _ := v.([]any)
			for _, m := range ms {
				mm, _ := m.(map[string]any)
				if mm["Type"] != "bind" {
					return "mount type"
				}
				src, _ := mm["Source"].(string)
				tgt, _ := mm["Target"].(string)
				if !f.cfg.noMount && (!strings.HasPrefix(src, f.stateDir+"/") || strings.Contains(src, "..") || !filepath.IsAbs(tgt)) {
					return "mount source " + src
				}
			}
		default: // Privileged, PidMode, IpcMode, UsernsMode, CapAdd, Devices, Binds, SecurityOpt, Sysctls, PortBindings, VolumesFrom, ...: nothing else
			return "HostConfig key " + k
		}
	}
	if !f.cfg.noCaps && mustJSON(hc["CapDrop"]) != `["ALL"]` {
		return "no CapDrop ALL"
	}
	return ""
}

// serveProofFilter listens on sock and forwards what passes to upstream (the fake daemon's socket).
func serveProofFilter(t *testing.T, sock, upstream string, f *proofFilter) {
	t.Helper()
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	fwd := &http.Client{Transport: &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "unix", upstream)
	}}}
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(io.LimitReader(r.Body, 1<<20))
		key := r.Method + " " + r.URL.Path
		if why := f.admit(r.Method, r.URL.Path, r.URL.RawQuery, body); why != "" {
			f.mu.Lock()
			f.refused = append(f.refused, key+" ("+why+")")
			f.mu.Unlock()
			http.Error(w, `{"message":"refused by the filter"}`, http.StatusForbidden)
			return
		}
		f.mu.Lock()
		f.admitted = append(f.admitted, key)
		f.mu.Unlock()
		req, _ := http.NewRequestWithContext(r.Context(), r.Method, "http://daemon"+r.URL.RequestURI(), bytes.NewReader(body))
		req.Header = r.Header.Clone()
		resp, err := fwd.Do(req)
		if err != nil {
			http.Error(w, "upstream", http.StatusBadGateway)
			return
		}
		defer resp.Body.Close()
		for k, v := range resp.Header {
			w.Header()[k] = v
		}
		w.WriteHeader(resp.StatusCode)
		_, _ = io.Copy(w, resp.Body)
	})}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() { _ = srv.Close() })
}

// filteredRig is newRig with the provider's socket being the filter's: the provider never sees the daemon's own socket.
func filteredRig(t *testing.T, cfg proofShape) (*rig, *proofFilter, string) {
	t.Helper()
	d := newFakeDaemon(t)
	d.ImageStays = true
	f := newFakeFS()
	sockDir := t.TempDir()
	filterSock := filepath.Join(sockDir, "filter.sock")
	f.socket(filterSock, 1005)
	pf := &proofFilter{stateDir: state, cfg: cfg}
	serveProofFilter(t, filterSock, d.Socket, pf)
	ts, err := workspace.ParseTemplates([]byte(`{"formatVersion":1,"templates":{"go-worker":{"image":"` + image + `","harnesses":["opencode"],"cpus":2,"memory_mib":4096,"pids":1024,"disk_gib":20}}}`))
	if err != nil {
		t.Fatal(err)
	}
	st := &memState{}
	p, err := New(Config{
		UIDMap: testUIDMap, Socket: filterSock, BridgeID: bridg, StateDir: state, BridgeUID: 1000, Templates: ts, Registry: workspace.NewRegistry(st),
		CheckRoot: func(_ context.Context, r string) error {
			if r == "/srv/work/proj" {
				return nil
			}
			return io.EOF
		},
		MaxWorkspaces: 8, FS: f, Peer: func(net.Conn) (uint32, error) { return 1005, nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	return &rig{d: d, fs: f, st: st, p: p}, pf, filterSock
}

// post sends one raw call to the filter and returns the status.
func proofCall(t *testing.T, sock, method, path, body string) int {
	t.Helper()
	c := &http.Client{Transport: &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "unix", sock)
	}}}
	req, _ := http.NewRequest(method, "http://filter"+path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	return resp.StatusCode
}

// The real flow passes: nothing refused, every admitted call reached the daemon, and every bind source of the body is a string under state_dir.
func TestTheProvidersWholeFlowPassesAClosedFilter(t *testing.T) {
	r, pf, _ := filteredRig(t, proofShape{})
	ctx := context.Background()
	if _, err := r.p.Create(ctx, spec); err != nil {
		t.Fatal(err)
	}
	if err := r.p.Start(ctx, wsA); err != nil {
		t.Fatal(err)
	}
	if st, err := r.p.Status(ctx, wsA); err != nil || st != workspace.StatusRunning {
		t.Fatalf("status %v %v", st, err)
	}
	if err := r.p.Stop(ctx, wsA); err != nil {
		t.Fatal(err)
	}
	if len(pf.refused) != 0 {
		t.Fatalf("the filter refused the provider's own calls: %v", pf.refused)
	}
	if len(pf.admitted) == 0 || len(pf.admitted) != len(r.d.Requests()) {
		t.Fatalf("the filter admitted %d calls, the daemon saw %d: %v", len(pf.admitted), len(r.d.Requests()), pf.admitted)
	}
	// the paths: what the daemon is asked to mount is a HOST path of the daemon, as written in state_dir
	var sources []string
	for _, q := range r.d.Requests() {
		if q.Method == "POST" && strings.HasSuffix(q.Path, "/containers/create") {
			var b map[string]any
			if err := json.Unmarshal(q.Body, &b); err != nil {
				t.Fatal(err)
			}
			for _, m := range b["HostConfig"].(map[string]any)["Mounts"].([]any) {
				sources = append(sources, m.(map[string]any)["Source"].(string))
			}
		}
	}
	if len(sources) < 5 {
		t.Fatalf("mount sources: %v", sources)
	}
	for _, s := range sources {
		if !strings.HasPrefix(s, state+"/") {
			t.Errorf("a bind source that is not under state_dir %s: %s", state, s)
		}
	}
}

// What a hostile or broken Cirak could send is refused by the filter and never reaches the daemon.
func TestAHostileCallIsRefusedByTheFilterAndNeverReachesTheDaemon(t *testing.T) {
	r, pf, sock := filteredRig(t, proofShape{})
	mut := func(f func(hc map[string]any)) string {
		b := bodyJSON(t, "")
		f(b["HostConfig"].(map[string]any))
		return mustJSON(b)
	}
	before := len(r.d.Requests())
	hostile := []struct{ name, method, path, body string }{
		{"a privileged create", "POST", "/v1.52/containers/create", mut(func(h map[string]any) { h["Privileged"] = true })},
		{"a create with the host network", "POST", "/v1.52/containers/create", mut(func(h map[string]any) { h["NetworkMode"] = "host" })},
		{"a create with a bind of /", "POST", "/v1.52/containers/create", mut(func(h map[string]any) { h["Binds"] = []any{"/:/host"} })},
		{"a create with a mount of /", "POST", "/v1.52/containers/create", mut(func(h map[string]any) {
			h["Mounts"] = []any{map[string]any{"Type": "bind", "Source": "/", "Target": "/host"}}
		})},
		{"a create with a mount of the daemon socket", "POST", "/v1.52/containers/create", mut(func(h map[string]any) {
			h["Mounts"] = []any{map[string]any{"Type": "bind", "Source": "/var/run/docker.sock", "Target": "/var/run/docker.sock"}}
		})},
		{"a create that drops no capability", "POST", "/v1.52/containers/create", mut(func(h map[string]any) { h["CapDrop"] = []any{} })},
		{"a create that adds a capability", "POST", "/v1.52/containers/create", mut(func(h map[string]any) { h["CapAdd"] = []any{"SYS_ADMIN"} })},
		{"a create with the host pid namespace", "POST", "/v1.52/containers/create", mut(func(h map[string]any) { h["PidMode"] = "host" })},
		{"a create with a device", "POST", "/v1.52/containers/create", mut(func(h map[string]any) { h["Devices"] = []any{map[string]any{"PathOnHost": "/dev/sda"}} })},
		{"a create with a top-level Cmd the shape does not have", "POST", "/v1.52/containers/create", `{"Image":"x","Cmd":["sh"],"HostConfig":{}}`},
		{"a delete of a container that is not a workspace's", "DELETE", "/v1.52/containers/some-other-container", ""},
		{"a kill", "POST", "/v1.52/containers/cirak-ws-ws_aaaaaaaaaaaaaaaaaaaaaaaaaa/kill", ""},
		{"an attach", "POST", "/v1.52/containers/cirak-ws-ws_aaaaaaaaaaaaaaaaaaaaaaaaaa/attach", ""},
		{"an exec in a container that is not a workspace's", "POST", "/v1.52/containers/some-other-container/exec", `{"Cmd":["sh"]}`},
		{"a build", "POST", "/v1.52/build", ""},
		{"a pull", "POST", "/v1.52/images/create?fromImage=evil", ""},
		{"a volume", "POST", "/v1.52/volumes/create", `{"Name":"x"}`},
		{"a secret", "GET", "/v1.52/secrets", ""},
		{"a prune", "POST", "/v1.52/containers/prune", ""},
		{"a swarm", "GET", "/v1.52/swarm", ""},
		{"a dot segment", "GET", "/v1.52/containers/../info", ""},
	}
	for _, h := range hostile {
		if got := proofCall(t, sock, h.method, h.path, h.body); got != http.StatusForbidden {
			t.Errorf("%s: the filter answered %d, want 403", h.name, got)
		}
	}
	if got := len(r.d.Requests()); got != before {
		t.Fatalf("a refused call reached the daemon: %d requests before, %d after: %v", before, got, r.d.Requests())
	}
	if len(pf.refused) != len(hostile) {
		t.Fatalf("the filter refused %d of %d: %v", len(pf.refused), len(hostile), pf.refused)
	}
}

// countingUpstream is a stand-in for the daemon that only counts what reaches it (the fake daemon fails a test that it was sent a call outside the allowlist, which is the point here).
func countingUpstream(t *testing.T) (string, *int) {
	t.Helper()
	sock := filepath.Join(t.TempDir(), "up.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	n := 0
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		mu.Lock()
		n++
		mu.Unlock()
		_, _ = io.WriteString(w, "{}")
	})}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() { _ = srv.Close() })
	return sock, &n
}

// The mutants of the proof: with a part of the filter switched off, a hostile call gets through, so the test above has teeth.
func TestTheFilterProofHasTeeth(t *testing.T) {
	bodyWith := func(key string, v any) string {
		b := bodyJSON(t, "")
		b["HostConfig"].(map[string]any)[key] = v
		return mustJSON(b)
	}
	for _, tc := range []struct {
		name, method, path, body string
		shape                    proofShape
	}{
		{"no allowlist", "DELETE", "/v1.52/containers/some-other-container", "", proofShape{noAllowlist: true}},
		{"no body check", "POST", "/v1.52/containers/create", `{"Image":"x","HostConfig":{"Privileged":true}}`, proofShape{noBody: true}},
		{"no mount check", "POST", "/v1.52/containers/create", bodyWith("Mounts", []any{map[string]any{"Type": "bind", "Source": "/", "Target": "/host"}}), proofShape{noMount: true}},
		{"no capability check", "POST", "/v1.52/containers/create", bodyWith("CapDrop", []any{}), proofShape{noCaps: true}},
	} {
		up, n := countingUpstream(t)
		sock := filepath.Join(t.TempDir(), "f.sock")
		serveProofFilter(t, sock, up, &proofFilter{stateDir: state, cfg: tc.shape})
		if got := proofCall(t, sock, tc.method, tc.path, tc.body); got == http.StatusForbidden {
			t.Errorf("%s: the filter still refused the call, so that part of it is not what refuses it", tc.name)
		}
		if *n != 1 {
			t.Errorf("%s: the call did not reach the daemon (%d)", tc.name, *n)
		}
		// and with the whole filter on, the same call does not
		up2, n2 := countingUpstream(t)
		sock2 := filepath.Join(t.TempDir(), "f2.sock")
		serveProofFilter(t, sock2, up2, &proofFilter{stateDir: state})
		if got := proofCall(t, sock2, tc.method, tc.path, tc.body); got != http.StatusForbidden || *n2 != 0 {
			t.Errorf("%s: the whole filter let it through (%d, %d reached)", tc.name, got, *n2)
		}
	}
}
