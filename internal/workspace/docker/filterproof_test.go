package docker

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/nevzatcirak/cirak/internal/workspace"
)

// INSTALL-DOCKER (task #2371, ADR-038 A17; FIX-2395-2, task #2407): a PROOF, in a sandbox, that a filter in front of the daemon's socket can admit everything the provider asks for and nothing
// else, so that Cirak in a container never has to hold the daemon's own socket. The filter itself is `filter.go` (slice DF-1, task #2418) and these tests now run against it; the tests of what only the production code does are in filter_test.go. What it shows with the real provider and
// the fake daemon of the other tests: (1) the provider's whole flow (create, start, status, stop) passes the filter with nothing refused and every admitted call reaching the daemon;
// (2) every bind source of the create body is a path under `state_dir`, a string the DAEMON resolves on the host (so a container for Cirak needs the state at the same path); (3) calls that a
// hostile or broken Cirak could send are refused by the filter and never reach the daemon, and EACH refusal is made by a named rule (the test asserts which one), so removing a rule is seen;
// (4) the shapes the first version of this proof left open (a create with no network mode, a root user, any image, extra mount keys, any mount target, the exec and network bodies, the name of a
// container) are closed here and tested; (5) a symlink in the tree Cirak itself writes is refused by a check that looks at the files. What it does NOT show is in section 12 of the record.

// serveProofFilter listens on sock and forwards what passes to upstream (the fake daemon's socket), through the production handler.
func serveProofFilter(t *testing.T, sock, upstream string, f *Filter) {
	t.Helper()
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: f.Handler(upstream)}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() { _ = srv.Close() })
}

// filteredRig is newRig with the provider's socket being the filter's: the provider never sees the daemon's own socket.
func filteredRig(t *testing.T, mod func(*Filter), cfgMod func(*Config)) (*rig, *Filter, string) {
	t.Helper()
	d := newFakeDaemon(t)
	d.ImageStays = true
	f := newFakeFS()
	sockDir := t.TempDir()
	filterSock := filepath.Join(sockDir, "filter.sock")
	f.socket(filterSock, 1005)
	pf := &Filter{stateDir: state, off: map[string]bool{}}
	if mod != nil {
		mod(pf)
	}
	serveProofFilter(t, filterSock, d.Socket, pf)
	ts, err := workspace.ParseTemplates([]byte(`{"formatVersion":1,"templates":{"go-worker":{"image":"` + image + `","harnesses":["opencode"],"cpus":2,"memory_mib":4096,"pids":1024,"disk_gib":20}}}`))
	if err != nil {
		t.Fatal(err)
	}
	st := &memState{}
	cfg := Config{
		UIDMap: testUIDMap, Socket: filterSock, BridgeID: bridg, StateDir: state, BridgeUID: 1000, Templates: ts, Registry: workspace.NewRegistry(st),
		CheckRoot: func(_ context.Context, r string) error {
			if r == "/srv/work/proj" {
				return nil
			}
			return io.EOF
		},
		MaxWorkspaces: 8, FS: f, Peer: func(net.Conn) (uint32, error) { return 1005, nil },
	}
	if cfgMod != nil {
		cfgMod(&cfg)
	}
	p, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	return &rig{d: d, fs: f, st: st, p: p}, pf, filterSock
}

// proofCall sends one raw call to the filter and returns the status.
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
	r, pf, _ := filteredRig(t, nil, nil)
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

// A workspace with Cirak's parts (VP1) mounts a source OUTSIDE state_dir, read-only: the filter must admit exactly that one, and no read-write mount of it. (The first version of this
// proof would have refused every workspace with parts: found while closing the shapes.)
func TestTheFilterAdmitsTheReadOnlyPartsMountAndNoOtherSourceOutsideTheStateDirectory(t *testing.T) {
	const apps = "/var/lib/cirak/apps/pin"
	_, pf, sock := filteredRig(t, func(f *Filter) { f.appsDir = apps }, nil)
	body := func(src string, ro bool) string {
		b := bodyJSON(t, "")
		b["HostConfig"].(map[string]any)["Mounts"] = []any{map[string]any{"Type": "bind", "Source": src, "Target": AppsMount, "ReadOnly": ro}}
		return mustJSON(b)
	}
	name := "?name=cirak-ws-ws_abcdefghijklmnopqrstuvwxyz"
	if got := proofCall(t, sock, "POST", "/"+APIVersion+"/containers/create"+name, body(apps, true)); got == http.StatusForbidden {
		t.Errorf("the read-only parts mount was refused: %v", pf.refused)
	}
	for _, c := range []struct {
		name, src string
		ro        bool
	}{{"the parts read-write", apps, false}, {"another directory read-only", "/var/lib/cirak/other", true}} {
		if got := proofCall(t, sock, "POST", "/v1.52/containers/create"+name, body(c.src, c.ro)); got != http.StatusForbidden {
			t.Errorf("%s: answered %d, want 403", c.name, got)
		}
	}
}

// hostileCall is one call a broken or hostile Cirak could send, and the rule that must refuse it.
type hostileCall struct{ name, method, path, body, rule string }

func proofHostile(t *testing.T) []hostileCall {
	t.Helper()
	mut := func(f func(b map[string]any, hc map[string]any)) string {
		b := bodyJSON(t, "")
		f(b, b["HostConfig"].(map[string]any))
		return mustJSON(b)
	}
	const nm = "?name=cirak-ws-ws_abcdefghijklmnopqrstuvwxyz"
	const cr = "/v1.52/containers/create" + nm
	oneMount := func(m map[string]any) func(b, hc map[string]any) {
		return func(b, hc map[string]any) { hc["Mounts"] = []any{m} }
	}
	st := state + "/" + string(wsA)
	return []hostileCall{
		// the 21 of the first version
		{"a privileged create", "POST", cr, mut(func(b, h map[string]any) { h["Privileged"] = true }), "hostconfig-key"},
		{"a create with the host network", "POST", cr, mut(func(b, h map[string]any) { h["NetworkMode"] = "host" }), "network-mode"},
		{"a create with the default bridge network by name", "POST", cr, mut(func(b, h map[string]any) { h["NetworkMode"] = "bridge" }), "network-mode"},
		{"a create that joins another container's network", "POST", cr, mut(func(b, h map[string]any) { h["NetworkMode"] = "container:abc" }), "network-mode"},
		{"a create body followed by a second JSON object", "POST", cr, mut(func(b, h map[string]any) {}) + `{"Privileged":true}`, "body-json"},
		{"a network of the macvlan driver with an own name", "POST", "/v1.52/networks/create", `{"Name":"cirak-ws-ws_abcdefghijklmnopqrstuvwxyz","Driver":"macvlan"}`, "network-body"},
		{"a create with a bind of /", "POST", cr, mut(func(b, h map[string]any) { h["Binds"] = []any{"/:/host"} }), "hostconfig-key"},
		{"a create with a mount of /", "POST", cr, mut(oneMount(map[string]any{"Type": "bind", "Source": "/", "Target": "/work"})), "mount-source"},
		{"a create with a mount of the daemon socket", "POST", cr, mut(oneMount(map[string]any{"Type": "bind", "Source": "/var/run/docker.sock", "Target": "/work"})), "mount-source"},
		{"a create that drops no capability", "POST", cr, mut(func(b, h map[string]any) { h["CapDrop"] = []any{} }), "capdrop"},
		{"a create that adds a capability", "POST", cr, mut(func(b, h map[string]any) { h["CapAdd"] = []any{"SYS_ADMIN"} }), "hostconfig-key"},
		{"a create with the host pid namespace", "POST", cr, mut(func(b, h map[string]any) { h["PidMode"] = "host" }), "hostconfig-key"},
		{"a create with a device", "POST", cr, mut(func(b, h map[string]any) { h["Devices"] = []any{map[string]any{"PathOnHost": "/dev/sda"}} }), "hostconfig-key"},
		{"a create with a top-level WorkingDir the shape does not have", "POST", cr, mut(func(b, h map[string]any) { b["WorkingDir"] = "/" }), "body-key"},
		{"a delete of a container that is not a workspace's", "DELETE", "/v1.52/containers/some-other-container", "", "allowlist"},
		{"a kill", "POST", "/v1.52/containers/cirak-ws-ws_abcdefghijklmnopqrstuvwxyz/kill", "", "allowlist"},
		{"an attach", "POST", "/v1.52/containers/cirak-ws-ws_abcdefghijklmnopqrstuvwxyz/attach", "", "allowlist"},
		{"an exec in a container that is not a workspace's", "POST", "/v1.52/containers/some-other-container/exec", `{"Cmd":["sh"]}`, "allowlist"},
		{"a build", "POST", "/v1.52/build", "", "allowlist"},
		{"a pull", "POST", "/v1.52/images/create?fromImage=evil", "", "allowlist"},
		{"a volume", "POST", "/v1.52/volumes/create", `{"Name":"x"}`, "allowlist"},
		{"a secret", "GET", "/v1.52/secrets", "", "allowlist"},
		{"a prune", "POST", "/v1.52/containers/prune", "", "allowlist"},
		{"a swarm", "GET", "/v1.52/swarm", "", "allowlist"},
		{"a dot segment", "GET", "/v1.52/containers/../info", "", "allowlist"},
		// the shapes the first version left open (review #2404 P2), now closed
		{"a create with no NetworkMode (the daemon's default bridge)", "POST", cr, mut(func(b, h map[string]any) { delete(h, "NetworkMode") }), "required"},
		{"a create with no ReadonlyRootfs", "POST", cr, mut(func(b, h map[string]any) { delete(h, "ReadonlyRootfs") }), "required"},
		{"a create with no CapDrop at all", "POST", cr, mut(func(b, h map[string]any) { delete(h, "CapDrop") }), "required"},
		{"a create with ReadonlyRootfs false", "POST", cr, mut(func(b, h map[string]any) { h["ReadonlyRootfs"] = false }), "readonly"},
		{"a create as user 0", "POST", cr, mut(func(b, h map[string]any) { b["User"] = "0" }), "user"},
		{"a create as user root", "POST", cr, mut(func(b, h map[string]any) { b["User"] = "root" }), "user"},
		{"a create of an image named by a tag only", "POST", cr, mut(func(b, h map[string]any) { b["Image"] = "alpine:latest" }), "image"},
		{"a mount with a key the shape does not have (BindOptions)", "POST", cr, mut(oneMount(map[string]any{"Type": "bind", "Source": st + "/work", "Target": "/work", "BindOptions": map[string]any{"Propagation": "rshared"}})), "mount-key"},
		{"a mount of the workspace's own directory over /proc", "POST", cr, mut(oneMount(map[string]any{"Type": "bind", "Source": st + "/work", "Target": "/proc"})), "mount-target"},
		{"a mount that is a volume", "POST", cr, mut(oneMount(map[string]any{"Type": "volume", "Source": st + "/work", "Target": "/work"})), "mount-type"},
		{"a mount source with a dot segment", "POST", cr, mut(oneMount(map[string]any{"Type": "bind", "Source": st + "/work/../../..", "Target": "/work"})), "mount-source"},
		{"a mount source that is the state directory's name prefix without the slash", "POST", cr, mut(oneMount(map[string]any{"Type": "bind", "Source": state + "-evil/x", "Target": "/work"})), "mount-source"},
		{"a create whose name is another container's", "POST", "/v1.52/containers/create?name=prod-db", mut(func(b, h map[string]any) {}), "name-query"},
		{"a create with a second query key", "POST", cr + "&platform=linux/arm64", mut(func(b, h map[string]any) {}), "name-query"},
		{"a create with no name at all", "POST", "/v1.52/containers/create", mut(func(b, h map[string]any) {}), "name-query"},
		{"an exec with Privileged and root", "POST", "/v1.52/containers/cirak-ws-ws_abcdefghijklmnopqrstuvwxyz/exec", `{"AttachStdout":true,"Cmd":["sh"],"Privileged":true,"User":"root"}`, "exec-body"},
		{"a network of the macvlan driver on a host interface", "POST", "/v1.52/networks/create", `{"Name":"cirak-ws-ws_abcdefghijklmnopqrstuvwxyz","Driver":"macvlan","Options":{"parent":"eth0"}}`, "network-body"},
		{"a network named bridge", "POST", "/v1.52/networks/create", `{"Name":"bridge","Driver":"bridge","Internal":false}`, "network-body"},
		{"an update with a body the shape does not have", "POST", "/v1.52/containers/cirak-ws-ws_abcdefghijklmnopqrstuvwxyz/update", `{"Privileged":true}`, "update-body"},
		{"an update with a query", "POST", "/v1.52/containers/cirak-ws-ws_abcdefghijklmnopqrstuvwxyz/update?x=1", `{}`, "allowlist"},
		{"a delete with a query", "DELETE", "/v1.52/containers/cirak-ws-ws_abcdefghijklmnopqrstuvwxyz?force=true", "", "allowlist"},
		{"an events read of everything", "GET", "/v1.52/events", "", "allowlist"},
	}
}

// What a hostile or broken Cirak could send is refused by the filter, BY THE RULE THAT IS MEANT TO, and never reaches the daemon.
func TestAHostileCallIsRefusedByTheFilterAndNeverReachesTheDaemon(t *testing.T) {
	r, pf, sock := filteredRig(t, nil, nil)
	hostile := proofHostile(t)
	before := len(r.d.Requests())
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
	for i, h := range hostile {
		if pf.rules[i] != h.rule {
			t.Errorf("%s: refused by %q, want the rule %q", h.name, pf.rules[i], h.rule)
		}
	}
}

// Every rule has a call that only it refuses: with that rule off (and every other on) the call reaches the stand-in daemon, and with all on it does not. This is what makes the proof's
// teeth a property of each rule, not of four big switches (review #2404 P3).
func TestEachRuleOfTheFilterIsTheOnlyThingThatRefusesItsCall(t *testing.T) {
	seen := map[string]bool{}
	for _, h := range proofHostile(t) {
		if seen[h.rule] {
			continue
		}
		seen[h.rule] = true
		up, n := countingUpstream(t)
		sock := filepath.Join(t.TempDir(), "f.sock")
		serveProofFilter(t, sock, up, &Filter{stateDir: state, off: map[string]bool{h.rule: true}})
		if got := proofCall(t, sock, h.method, h.path, h.body); got == http.StatusForbidden || *n != 1 {
			t.Errorf("rule %q off: %q was still refused (%d) or did not reach the daemon (%d): another rule refuses it too, so this rule is not tested by it", h.rule, h.name, got, *n)
		}
		up2, n2 := countingUpstream(t)
		sock2 := filepath.Join(t.TempDir(), "f2.sock")
		serveProofFilter(t, sock2, up2, &Filter{stateDir: state, off: map[string]bool{}})
		if got := proofCall(t, sock2, h.method, h.path, h.body); got != http.StatusForbidden || *n2 != 0 {
			t.Errorf("rule %q: the whole filter let %q through (%d, %d reached)", h.rule, h.name, got, *n2)
		}
	}
	if len(seen) < 17 {
		t.Errorf("only %d rules are tested: %v", len(seen), seen)
	}
}

// The exec body the provider really sends passes the closed shape, and the exec calls it makes are the only ones.
func TestTheProvidersOwnExecBodyPassesTheClosedShape(t *testing.T) {
	f := &Filter{stateDir: state, off: map[string]bool{}}
	raw, err := json.Marshal(ExecBody{AttachStdin: true, AttachStdout: true, AttachStderr: true, Tty: false, Env: []string{"A=b"}, WorkingDir: "/work", Cmd: []string{"claude"}})
	if err != nil {
		t.Fatal(err)
	}
	if why := f.Admit("POST", "/v1.52/containers/cirak-ws-ws_abcdefghijklmnopqrstuvwxyz/exec", "", raw); why != "" {
		t.Errorf("the provider's own exec body was refused by %q", why)
	}
}

// A symlink in the tree Cirak itself writes is refused by a check that looks at the files, on a real temporary tree (no daemon). It shows what the check does, not that the daemon would
// have followed the link (UNVERIFIED: no daemon here), and not the window between the check and the daemon's own resolution at start (the record names it).
func TestASymlinkInTheTreeCirakWritesIsRefusedByAFilterThatLooksAtTheFiles(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "ws_real", "work"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, "elsewhere", "work"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(root, "elsewhere"), filepath.Join(root, "ws_link")); err != nil { // a workspace directory that is a link
		t.Fatal(err)
	}
	if err := os.Symlink("/", filepath.Join(root, "ws_real", "claude")); err != nil { // a directory inside a workspace that is a link to /
		t.Fatal(err)
	}
	f := &Filter{stateDir: root, rootDir: root, off: map[string]bool{}}
	for _, c := range []struct {
		name, src string
		want      bool
		rule      string
	}{
		{"a real directory", filepath.Join(root, "ws_real", "work"), true, ""},
		{"a workspace directory that is a symlink", filepath.Join(root, "ws_link", "work"), false, "mount-link"},
		{"a directory inside a workspace that is a symlink to /", filepath.Join(root, "ws_real", "claude"), false, "mount-link"},
		{"a source that does not exist", filepath.Join(root, "ws_real", "nope"), false, "mount-unseen"}, // TRIAL-FIX-9: could not be looked at is not "is a link"
	} {
		why := f.mount(map[string]any{"Type": "bind", "Source": c.src, "Target": "/work"}, filepath.Base(filepath.Dir(c.src)))
		if (why == "") != c.want {
			t.Errorf("%s: refused by %q, admitted=%v want %v", c.name, why, why == "", c.want)
		}
		if !c.want && why != c.rule {
			t.Errorf("%s: refused by %q, want %s", c.name, why, c.rule)
		}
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
