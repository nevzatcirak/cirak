package docker

import (
	"bytes"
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

	"github.com/nevzatcirak/cirak/internal/workspace"
	"github.com/nevzatcirak/cirak/internal/workspace/wsrun"
)

// INSTALL-DOCKER (task #2371, ADR-038 A17; FIX-2395-2, task #2407): a PROOF, in a sandbox, that a filter in front of the daemon's socket can admit everything the provider asks for and nothing
// else, so that Cirak in a container never has to hold the daemon's own socket. It is a test, not the filter: the filter is slice DF-1 of the record. What it shows with the real provider and
// the fake daemon of the other tests: (1) the provider's whole flow (create, start, status, stop) passes the filter with nothing refused and every admitted call reaching the daemon;
// (2) every bind source of the create body is a path under `state_dir`, a string the DAEMON resolves on the host (so a container for Cirak needs the state at the same path); (3) calls that a
// hostile or broken Cirak could send are refused by the filter and never reach the daemon, and EACH refusal is made by a named rule (the test asserts which one), so removing a rule is seen;
// (4) the shapes the first version of this proof left open (a create with no network mode, a root user, any image, extra mount keys, any mount target, the exec and network bodies, the name of a
// container) are closed here and tested; (5) a symlink in the tree Cirak itself writes is refused by a check that looks at the files. What it does NOT show is in section 12 of the record.

// proofFilter is the filter of the proof: the provider's own allowlist (`allowed` and the query checks of Engine.call, so the two cannot drift) plus the closed shapes of the bodies.
type proofFilter struct {
	mu       sync.Mutex
	admitted []string
	refused  []string
	rules    []string // the rule that refused each call, in order
	stateDir string
	appsDir  string // the one bind source outside stateDir (VP1), read-only at AppsMount
	rootDir  string // when set, a bind source is looked at on the file system: every component below rootDir must exist and not be a symlink
	off      map[string]bool
}

// rule says whether a rule is on (the mutants of the proof switch one off).
func (f *proofFilter) rule(name string) bool { return !f.off[name] }

var proofVersion = regexp.MustCompile(`^/v[0-9]+\.[0-9]+(/.*)$`)

var (
	proofImage    = regexp.MustCompile(`^[a-z0-9][a-z0-9._/:-]*@sha256:[0-9a-f]{64}$`)
	proofUser     = regexp.MustCompile(`^[1-9][0-9]*(:[0-9]+)?$`)
	proofCreateNm = regexp.MustCompile(`^(cirak-(ws|px|clean|export)-ws_[a-z2-7]{26}(-new|-old)?|cirak-cn-[a-z2-7]{26})$`)
	proofNetNm    = regexp.MustCompile(`^cirak-(ws|eg)-ws_[a-z2-7]{26}$`)
)

// proofTargets are the container paths the provider mounts (BuildBody) and nothing else.
var proofTargets = map[string]bool{
	"/work": true, "/home/ws/.claude": true, "/home/ws/.claude/settings.json": true, GitConfigPath: true, ContainerCache: true, "/run/secrets/opencode": true,
	wsrun.CodeDataDir: true, AppsMount: true,
}

// admit says which rule refuses a call, or "" when it passes.
func (f *proofFilter) admit(method, rawPath, rawQuery string, body []byte) string {
	path := rawPath
	if m := proofVersion.FindStringSubmatch(rawPath); m != nil {
		path = m[1]
	}
	q, err := url.ParseQuery(rawQuery)
	if err != nil {
		return "query"
	}
	if f.rule("allowlist") && (!allowed(method, path) || method == "DELETE" && len(q) > 0 || reRename.MatchString(path) && !renameQueryOK(path, q) || reTop.MatchString(path) && !topQueryOK(q) ||
		reStats.MatchString(path) && !statsQueryOK(q) || reUpdate.MatchString(path) && len(q) > 0 || path == "/events" && !eventsQueryOK(q)) {
		return "allowlist"
	}
	if f.rule("update-body") && reUpdate.MatchString(path) && !updateBodyOK(body) {
		return "update-body"
	}
	switch {
	case method == "POST" && path == "/containers/create":
		if f.rule("name-query") && (len(q) != 1 || !proofCreateNm.MatchString(q.Get("name"))) {
			return "name-query"
		}
		return f.createBody(body)
	case method == "POST" && path == "/networks/create":
		return f.networkBody(body)
	case method == "POST" && reExecNew.MatchString(path):
		return f.execBody(body)
	}
	return ""
}

func decodeOne(raw []byte, strict bool) (map[string]any, bool) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	var b map[string]any
	if dec.Decode(&b) != nil || strict && dec.More() {
		return nil, false
	}
	return b, true
}

// networkBody admits the body of a workspace's network: the four keys CreateNetwork sends, a bridge, an own name.
func (f *proofFilter) networkBody(raw []byte) string {
	b, ok := decodeOne(raw, f.rule("body-json"))
	if !ok {
		return "network-body"
	}
	if !f.rule("network-body") {
		return ""
	}
	for k := range b {
		switch k {
		case "Name", "Driver", "Internal", "Labels":
		default:
			return "network-body"
		}
	}
	if n, _ := b["Name"].(string); !proofNetNm.MatchString(n) || b["Driver"] != "bridge" {
		return "network-body"
	}
	return ""
}

// execBody admits the body of an exec: the seven keys of ExecBody and nothing else (no Privileged, no User, no Detach).
func (f *proofFilter) execBody(raw []byte) string {
	b, ok := decodeOne(raw, f.rule("body-json"))
	if !ok {
		return "exec-body"
	}
	if !f.rule("exec-body") {
		return ""
	}
	for k := range b {
		switch k {
		case "AttachStdin", "AttachStdout", "AttachStderr", "Tty", "Env", "WorkingDir", "Cmd":
		default:
			return "exec-body"
		}
	}
	return ""
}

// createBody admits the body of a workspace's container: the keys of section 7.3, required and closed, the flags that make it small, and bind sources inside the state directory.
func (f *proofFilter) createBody(raw []byte) string {
	b, ok := decodeOne(raw, f.rule("body-json"))
	if !ok {
		return "body-json"
	}
	for k := range b {
		switch k {
		case "Image", "User", "Labels", "Env", "HostConfig":
		default:
			if f.rule("body-key") {
				return "body-key"
			}
		}
	}
	if f.rule("image") {
		if img, _ := b["Image"].(string); !proofImage.MatchString(img) {
			return "image"
		}
	}
	if f.rule("user") {
		if u, _ := b["User"].(string); !proofUser.MatchString(u) {
			return "user"
		}
	}
	hc, _ := b["HostConfig"].(map[string]any)
	if hc == nil {
		return "required"
	}
	if f.rule("required") {
		for _, k := range []string{"NetworkMode", "CapDrop", "ReadonlyRootfs", "Mounts"} {
			if _, ok := hc[k]; !ok {
				return "required"
			}
		}
	}
	for k, v := range hc {
		switch k {
		case "NetworkMode":
			if s, _ := v.(string); f.rule("network-mode") && !strings.HasPrefix(s, "cirak-ws-") && !strings.HasPrefix(s, "cirak-eg-") {
				return "network-mode"
			}
		case "CapDrop":
			if f.rule("capdrop") && mustJSON(v) != `["ALL"]` {
				return "capdrop"
			}
		case "ReadonlyRootfs":
			if f.rule("readonly") && v != true {
				return "readonly"
			}
		case "Tmpfs", "PidsLimit", "Memory", "MemorySwap", "NanoCpus", "RestartPolicy":
		case "Mounts":
			ms, _ := v.([]any)
			for _, m := range ms {
				if why := f.mount(m); why != "" {
					return why
				}
			}
		default: // Privileged, PidMode, IpcMode, UsernsMode, CapAdd, Devices, Binds, SecurityOpt, Sysctls, PortBindings, VolumesFrom, ...: nothing else
			if f.rule("hostconfig-key") {
				return "hostconfig-key"
			}
		}
	}
	return ""
}

// mount admits one mount: a bind with the four keys, a known target, a source in the state directory (or the read-only parts directory) that is not reached through a symlink.
func (f *proofFilter) mount(m any) string {
	mm, _ := m.(map[string]any)
	if f.rule("mount-type") && mm["Type"] != "bind" {
		return "mount-type"
	}
	for k := range mm {
		switch k {
		case "Type", "Source", "Target", "ReadOnly":
		default:
			if f.rule("mount-key") {
				return "mount-key"
			}
		}
	}
	src, _ := mm["Source"].(string)
	tgt, _ := mm["Target"].(string)
	inState := strings.HasPrefix(src, f.stateDir+"/")
	isApps := f.appsDir != "" && src == f.appsDir && tgt == AppsMount && mm["ReadOnly"] == true
	if f.rule("mount-source") && (!(inState || isApps) || strings.Contains(src, "..") || !filepath.IsAbs(src) || filepath.Clean(src) != src) {
		return "mount-source"
	}
	if f.rule("mount-target") && !proofTargets[tgt] {
		return "mount-target"
	}
	if f.rule("mount-link") && f.rootDir != "" && !noSymlinkBelow(f.rootDir, src) {
		return "mount-link"
	}
	return ""
}

// noSymlinkBelow looks at the file system: every component of src below root exists and is not a symlink. (A check at one moment: between it and the daemon's own resolution at the container's
// START there is a window a compromised Cirak could use if it can swap a path: the record names it and DF-1 gates the start too. This test cannot show the window.)
func noSymlinkBelow(root, src string) bool {
	rel, err := filepath.Rel(root, src)
	if err != nil || strings.HasPrefix(rel, "..") {
		return false
	}
	cur := root
	for _, part := range strings.Split(rel, string(filepath.Separator)) {
		cur = filepath.Join(cur, part)
		fi, err := os.Lstat(cur)
		if err != nil || fi.Mode()&os.ModeSymlink != 0 {
			return false
		}
	}
	return true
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
			f.rules = append(f.rules, why)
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
func filteredRig(t *testing.T, mod func(*proofFilter), cfgMod func(*Config)) (*rig, *proofFilter, string) {
	t.Helper()
	d := newFakeDaemon(t)
	d.ImageStays = true
	f := newFakeFS()
	sockDir := t.TempDir()
	filterSock := filepath.Join(sockDir, "filter.sock")
	f.socket(filterSock, 1005)
	pf := &proofFilter{stateDir: state, off: map[string]bool{}}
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
	_, pf, sock := filteredRig(t, func(f *proofFilter) { f.appsDir = apps }, nil)
	body := func(src string, ro bool) string {
		b := bodyJSON(t, "")
		b["HostConfig"].(map[string]any)["Mounts"] = []any{map[string]any{"Type": "bind", "Source": src, "Target": AppsMount, "ReadOnly": ro}}
		return mustJSON(b)
	}
	name := "?name=cirak-ws-ws_aaaaaaaaaaaaaaaaaaaaaaaaaa"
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
	const nm = "?name=cirak-ws-ws_aaaaaaaaaaaaaaaaaaaaaaaaaa"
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
		{"a network of the macvlan driver with an own name", "POST", "/v1.52/networks/create", `{"Name":"cirak-ws-ws_aaaaaaaaaaaaaaaaaaaaaaaaaa","Driver":"macvlan"}`, "network-body"},
		{"a create with a bind of /", "POST", cr, mut(func(b, h map[string]any) { h["Binds"] = []any{"/:/host"} }), "hostconfig-key"},
		{"a create with a mount of /", "POST", cr, mut(oneMount(map[string]any{"Type": "bind", "Source": "/", "Target": "/work"})), "mount-source"},
		{"a create with a mount of the daemon socket", "POST", cr, mut(oneMount(map[string]any{"Type": "bind", "Source": "/var/run/docker.sock", "Target": "/work"})), "mount-source"},
		{"a create that drops no capability", "POST", cr, mut(func(b, h map[string]any) { h["CapDrop"] = []any{} }), "capdrop"},
		{"a create that adds a capability", "POST", cr, mut(func(b, h map[string]any) { h["CapAdd"] = []any{"SYS_ADMIN"} }), "hostconfig-key"},
		{"a create with the host pid namespace", "POST", cr, mut(func(b, h map[string]any) { h["PidMode"] = "host" }), "hostconfig-key"},
		{"a create with a device", "POST", cr, mut(func(b, h map[string]any) { h["Devices"] = []any{map[string]any{"PathOnHost": "/dev/sda"}} }), "hostconfig-key"},
		{"a create with a top-level Cmd the shape does not have", "POST", cr, mut(func(b, h map[string]any) { b["Cmd"] = []any{"sh"} }), "body-key"},
		{"a delete of a container that is not a workspace's", "DELETE", "/v1.52/containers/some-other-container", "", "allowlist"},
		{"a kill", "POST", "/v1.52/containers/cirak-ws-ws_aaaaaaaaaaaaaaaaaaaaaaaaaa/kill", "", "allowlist"},
		{"an attach", "POST", "/v1.52/containers/cirak-ws-ws_aaaaaaaaaaaaaaaaaaaaaaaaaa/attach", "", "allowlist"},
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
		{"an exec with Privileged and root", "POST", "/v1.52/containers/cirak-ws-ws_aaaaaaaaaaaaaaaaaaaaaaaaaa/exec", `{"AttachStdout":true,"Cmd":["sh"],"Privileged":true,"User":"root"}`, "exec-body"},
		{"a network of the macvlan driver on a host interface", "POST", "/v1.52/networks/create", `{"Name":"cirak-ws-ws_aaaaaaaaaaaaaaaaaaaaaaaaaa","Driver":"macvlan","Options":{"parent":"eth0"}}`, "network-body"},
		{"a network named bridge", "POST", "/v1.52/networks/create", `{"Name":"bridge","Driver":"bridge","Internal":false}`, "network-body"},
		{"an update with a body the shape does not have", "POST", "/v1.52/containers/cirak-ws-ws_aaaaaaaaaaaaaaaaaaaaaaaaaa/update", `{"Privileged":true}`, "update-body"},
		{"an update with a query", "POST", "/v1.52/containers/cirak-ws-ws_aaaaaaaaaaaaaaaaaaaaaaaaaa/update?x=1", `{}`, "allowlist"},
		{"a delete with a query", "DELETE", "/v1.52/containers/cirak-ws-ws_aaaaaaaaaaaaaaaaaaaaaaaaaa?force=true", "", "allowlist"},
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
		serveProofFilter(t, sock, up, &proofFilter{stateDir: state, off: map[string]bool{h.rule: true}})
		if got := proofCall(t, sock, h.method, h.path, h.body); got == http.StatusForbidden || *n != 1 {
			t.Errorf("rule %q off: %q was still refused (%d) or did not reach the daemon (%d): another rule refuses it too, so this rule is not tested by it", h.rule, h.name, got, *n)
		}
		up2, n2 := countingUpstream(t)
		sock2 := filepath.Join(t.TempDir(), "f2.sock")
		serveProofFilter(t, sock2, up2, &proofFilter{stateDir: state, off: map[string]bool{}})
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
	f := &proofFilter{stateDir: state, off: map[string]bool{}}
	raw, err := json.Marshal(ExecBody{AttachStdin: true, AttachStdout: true, AttachStderr: true, Tty: false, Env: []string{"A=b"}, WorkingDir: "/work", Cmd: []string{"claude"}})
	if err != nil {
		t.Fatal(err)
	}
	if why := f.admit("POST", "/v1.52/containers/cirak-ws-ws_aaaaaaaaaaaaaaaaaaaaaaaaaa/exec", "", raw); why != "" {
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
	f := &proofFilter{stateDir: root, rootDir: root, off: map[string]bool{}}
	for _, c := range []struct {
		name, src string
		want      bool
	}{
		{"a real directory", filepath.Join(root, "ws_real", "work"), true},
		{"a workspace directory that is a symlink", filepath.Join(root, "ws_link", "work"), false},
		{"a directory inside a workspace that is a symlink to /", filepath.Join(root, "ws_real", "claude"), false},
		{"a source that does not exist", filepath.Join(root, "ws_real", "nope"), false},
	} {
		why := f.mount(map[string]any{"Type": "bind", "Source": c.src, "Target": "/work"})
		if (why == "") != c.want {
			t.Errorf("%s: refused by %q, admitted=%v want %v", c.name, why, why == "", c.want)
		}
		if !c.want && why != "mount-link" {
			t.Errorf("%s: refused by %q, want mount-link", c.name, why)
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
