package docker

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net"
	"os"
	"strings"
	"sync"
	"testing"

	"github.com/nevzatcirak/cirak/internal/workspace"
)

// ADR-038 slice W3 (sections 4.3, 7.4 and 12), Docker side: the password of a workspace, the egress proxy, the refusal of any port binding and the endpoint through the
// Unix-socket forwarder. Everything runs against the fake daemon and a fake file system; live is W7.

const proxyImage = "registry.example/cirak-egress@sha256:fedcba9876543210fedcba9876543210fedcba9876543210fedcba9876543210"

// seqReader gives the bytes 1, 2, 3, ... (wrapping at 251), so the password of a test is known and differs call by call.
type seqReader struct{ n byte }

func (s *seqReader) Read(p []byte) (int, error) {
	for i := range p {
		s.n = s.n%251 + 1
		p[i] = s.n
	}
	return len(p), nil
}

func seqPassword(skip int) string {
	r := &seqReader{}
	if skip > 0 {
		_, _ = r.Read(make([]byte, skip))
	}
	b := make([]byte, 32)
	_, _ = r.Read(b)
	return hex.EncodeToString(b)
}

// ocFS makes the writes of the provider visible: the file's bytes and its mode, owner Bridge.
type ocFS struct {
	f      *fakeFS
	mu     sync.Mutex
	data   map[string][]byte
	writes []string
}

func (o *ocFS) WriteNew(path string, b []byte, perm os.FileMode) error {
	o.mu.Lock()
	defer o.mu.Unlock()
	if _, ok := o.f.files[path]; ok {
		return os.ErrExist
	}
	o.data[path] = append([]byte(nil), b...)
	o.writes = append(o.writes, path)
	o.f.files[path] = FileInfo{Mode: perm, UID: 1000, GID: 1000, Nlink: 1}
	return nil
}

type fakeFwd struct {
	mu     sync.Mutex
	path   string
	closed bool
}

func (f *fakeFwd) Path() string   { return f.path }
func (f *fakeFwd) Close() error   { f.mu.Lock(); f.closed = true; f.mu.Unlock(); return nil }
func (f *fakeFwd) isClosed() bool { f.mu.Lock(); defer f.mu.Unlock(); return f.closed }

type ocRig struct {
	*rig
	o       *ocFS
	mu      sync.Mutex
	fwds    []*fakeFwd
	dials_  []func(context.Context) (net.Conn, error) // the dial function each forwarder was given (D72 R1)
	dials   int
	listens int
}

func newOCRig(t *testing.T, mod func(*Config, *OpenCodeConfig)) *ocRig {
	t.Helper()
	var o *ocFS
	var or *ocRig
	r := newRig(t, func(c *Config) {
		o = &ocFS{f: c.FS.(*fakeFS), data: map[string][]byte{}}
		oc := &OpenCodeConfig{
			Rand: &seqReader{}, ProxyImage: proxyImage, WriteNew: o.WriteNew,
			Upstream: func(context.Context, workspace.ID) (net.Conn, error) {
				or.dials++
				a, b := net.Pipe()
				_ = b.Close()
				return a, nil
			},
			Listen: func(dir string, dial func(context.Context) (net.Conn, error)) (Forwarder, error) {
				or.mu.Lock()
				defer or.mu.Unlock()
				or.listens++
				or.dials_ = append(or.dials_, dial)
				f := &fakeFwd{path: dir + "/opencode.sock"}
				or.fwds = append(or.fwds, f)
				return f, nil
			},
		}
		if mod != nil {
			mod(c, oc)
		}
		c.OpenCode = oc
	})
	or = &ocRig{rig: r, o: o}
	return or
}

func (r *ocRig) wsDir(id workspace.ID) string { return state + "/" + string(id) }

// everything the daemon, the records and an error say, as one text
func (r *ocRig) everything(errs ...error) string {
	var b strings.Builder
	for _, q := range r.d.Requests() {
		b.WriteString(q.Method + " " + q.Path + " " + q.Query + " " + string(q.Body) + "\n")
	}
	for _, c := range r.d.Containers {
		j, _ := json.Marshal(c)
		b.Write(j)
	}
	for _, rec := range r.st.recs {
		j, _ := json.Marshal(rec)
		b.Write(j)
	}
	for _, e := range errs {
		if e != nil {
			b.WriteString(e.Error())
		}
	}
	return b.String()
}

// ---- the password -----------------------------------------------------------------------------------------------------------------------------------------------

func TestNewPasswordIsThirtyTwoRandomBytesAsHex(t *testing.T) {
	got, err := NewPassword(&seqReader{})
	if err != nil || got != seqPassword(0) || len(got) != 64 {
		t.Fatalf("password %q %v", got, err)
	}
	b, err := NewPassword(&seqReader{n: 7})
	if err != nil || b == got {
		t.Fatalf("a second password equals the first: %q", b)
	}
	if _, err := NewPassword(bytes.NewReader(make([]byte, 31))); err == nil {
		t.Fatal("a short read made a password")
	}
	if _, err := NewPassword(nil); err == nil {
		t.Fatal("no source made a password")
	}
	// the production source is the system's: two passwords differ and are long
	x, e1 := NewPassword(rand0())
	y, e2 := NewPassword(rand0())
	if e1 != nil || e2 != nil || x == y || len(x) != 64 {
		t.Fatalf("system passwords %q %q", x, y)
	}
}

func TestCreateMakesThePasswordFileAndKeepsTheSecretOutOfEverythingElse(t *testing.T) {
	r := newOCRig(t, nil)
	ctx := context.Background()
	pw := seqPassword(0)
	ws, err := r.p.Create(ctx, spec)
	if err != nil {
		t.Fatal(err)
	}
	file := r.wsDir(wsA) + "/opencode.password"
	if got := string(r.o.data[file]); got != pw {
		t.Fatalf("the password file holds %q, want the first password", got)
	}
	if i := r.fs.files[file]; i.Mode.Perm() != 0o640 || i.UID != 1000 || i.Mode&os.ModeType != 0 || !i.Access.Equal(FileACL(tCont, false)) {
		t.Fatalf("the password file is %+v: it must be a regular file of the Bridge, 0640, with exactly the container user's read entry (CONTAINER-UID)", i)
	}
	// it is mounted read-only at /run/secrets/opencode, and that is the only place it goes
	c := r.d.Containers["cirak-ws-"+string(wsA)]
	mounts := c.Body["HostConfig"].(map[string]any)["Mounts"].([]any)
	found := false
	for _, m := range mounts {
		mm := m.(map[string]any)
		if mm["Source"] == file {
			found = mm["Target"] == "/run/secrets/opencode" && mm["ReadOnly"] == true
		}
	}
	if !found {
		t.Fatalf("the secret mount is missing or writable: %v", mounts)
	}
	if strings.Contains(r.everything(), pw) {
		t.Fatal("the password appears in a request, a label, an environment, a record or an error")
	}
	if ws.Status != workspace.StatusStopped {
		t.Fatalf("workspace %+v", ws)
	}
	// idempotent: the second create returns the workspace and neither makes nor changes a password
	n := len(r.o.writes)
	if _, err := r.p.Create(ctx, spec); err != nil || len(r.o.writes) != n || string(r.o.data[file]) != pw {
		t.Fatalf("second create: %v, writes %d->%d", err, n, len(r.o.writes))
	}
}

func TestAPasswordFileThatIsNotTheBridgesPrivateRegularFileRefusesTheCreate(t *testing.T) {
	file := state + "/" + string(wsA) + "/opencode.password"
	for name, fi := range map[string]FileInfo{
		"group-readable": {Mode: 0o640, UID: 1000, GID: 1000},
		"world-readable": {Mode: 0o644, UID: 1000, GID: 1000},
		"a link":         {Mode: os.ModeSymlink | 0o777, UID: 1000, GID: 1000},
		"a directory":    {Mode: os.ModeDir | 0o700, UID: 1000, GID: 1000},
		"another user's": {Mode: 0o600, UID: 1005, GID: 1005},
		"executable":     {Mode: 0o700, UID: 1000, GID: 1000},
	} {
		r := newOCRig(t, nil)
		// the workspace directory exists already, as it does after a failed create
		r.fs.files[r.wsDir(wsA)] = idDirInfo()
		r.fs.files[file] = fi
		_, err := r.p.Create(context.Background(), spec)
		wantErr(t, err, workspace.CodeForbidden, workspace.ReasonOwnership)
		if r.d.Count("POST", "/containers/create") != 0 || len(r.o.writes) != 0 {
			t.Errorf("%s: a container was made or a file written", name)
		}
	}
	// a private regular file of the Bridge's is kept as it is
	r := newOCRig(t, nil)
	r.fs.files[r.wsDir(wsA)] = idDirInfo()
	r.fs.files[file] = FileInfo{Mode: 0o600, UID: 1000, GID: 1000, Nlink: 1}
	if _, err := r.p.Create(context.Background(), spec); err != nil || len(r.o.writes) != 0 {
		t.Fatalf("an existing private file: %v, writes %v (the proxy needs no file)", err, r.o.writes)
	}
}

func TestAFailureAtEachStepNeverCarriesThePasswordAndDeletesNothing(t *testing.T) {
	pw := seqPassword(0)
	steps := []string{"POST /networks/create", "POST /containers/create", "POST /networks/cirak-eg-" + string(wsA) + "/connect", "GET /images/" + proxyImage + "/json"}
	for _, step := range steps {
		r := newOCRig(t, nil)
		r.d.FailOn = step
		_, err := r.p.Create(context.Background(), spec)
		if err == nil {
			t.Errorf("%s: the create went through", step)
			continue
		}
		if strings.Contains(r.everything(err), pw) || strings.Contains(err.Error(), "DAEMONSECRET") {
			t.Errorf("%s: the password or the daemon's text leaked", step)
		}
		if r.d.Count("DELETE", "") != 0 || r.d.Count("POST", "prune") != 0 || r.d.Count("POST", "/kill") != 0 {
			t.Errorf("%s: a delete, a prune or a kill was sent", step)
		}
		if rec := r.st.recs[wsA]; rec.Status != workspace.StatusFailed {
			t.Errorf("%s: the record is %+v", step, rec)
		}
	}
}

// ---- the proxy (7.3, 7.4) -----------------------------------------------------------------------------------------------------------------------------------------

func TestEachWorkspaceGetsItsOwnProxyWithTheHardeningOf73(t *testing.T) {
	r := newOCRig(t, nil)
	ctx := context.Background()
	if _, err := r.p.Create(ctx, spec); err != nil {
		t.Fatal(err)
	}
	b := workspace.Spec{ID: wsB, Root: "/srv/work/proj", Template: "go-worker"}
	if _, err := r.p.Create(ctx, b); err != nil {
		t.Fatal(err)
	}
	for _, id := range []workspace.ID{wsA, wsB} {
		px := r.d.Containers["cirak-px-"+string(id)]
		if px == nil {
			t.Fatalf("no proxy for %s: %v", id, r.d.Containers)
		}
		if px.Image != proxyImage || px.Labels["cirak.workspace"] != string(id) || px.Labels["cirak.bridge"] != bridg || px.Labels["cirak.role"] != "egress-proxy" {
			t.Fatalf("proxy %+v", px)
		}
		hc := px.Body["HostConfig"].(map[string]any)
		if hc["NetworkMode"] != "cirak-ws-"+string(id) {
			t.Errorf("the proxy's network is %v: it starts on the workspace's internal network", hc["NetworkMode"])
		}
		if capdrop, _ := hc["CapDrop"].([]any); len(capdrop) != 1 || capdrop[0] != "ALL" || hc["ReadonlyRootfs"] != true {
			t.Errorf("hardening %v", hc)
		}
		if hc["PidsLimit"] == nil || hc["Memory"] == nil || hc["NanoCpus"] == nil || hc["PidsLimit"].(float64) <= 0 || hc["Memory"].(float64) <= 0 || hc["NanoCpus"].(float64) <= 0 {
			t.Errorf("the proxy has no limits: %v", hc)
		}
		if rp, _ := hc["RestartPolicy"].(map[string]any); rp["Name"] != "no" {
			t.Errorf("restart policy %v", rp)
		}
		if u, _ := px.Body["User"].(string); u == "" || u == "0" || strings.HasPrefix(u, "0:") || u == "root" {
			t.Errorf("the proxy runs as %q", u)
		}
		// no mount at all: the allow list is its environment (review P1-1), and its log is bounded (review P2-1)
		if ms, _ := hc["Mounts"].([]any); len(ms) != 0 {
			t.Fatalf("proxy mounts %v", ms)
		}
		lc, _ := hc["LogConfig"].(map[string]any)
		cfg, _ := lc["Config"].(map[string]any)
		if lc["Type"] != "json-file" || cfg["max-size"] != "1m" || cfg["max-file"] != "3" {
			t.Errorf("the proxy's log is not bounded: %v", lc)
		}
		// the egress network is its own, not internal, and only the proxy is connected to it
		eg := r.d.Networks["cirak-eg-"+string(id)]
		if eg == nil || eg["Internal"] == true || eg["Name"] != "cirak-eg-"+string(id) {
			t.Errorf("egress network %v", eg)
		}
		if got := r.d.Connected["cirak-eg-"+string(id)]; len(got) != 1 || got[0] != "cirak-px-"+string(id) {
			t.Errorf("connected to the egress network: %v", got)
		}
		if n := r.d.Networks["cirak-ws-"+string(id)]; n["Internal"] != true {
			t.Errorf("the workspace network must stay internal: %v", n)
		}
	}
	// a proxy serves one workspace: the two proxies, networks and configurations are different
	if r.d.Containers["cirak-px-"+string(wsA)] == r.d.Containers["cirak-px-"+string(wsB)] {
		t.Fatal("one proxy for two workspaces")
	}
	// the harness is never on the egress network
	for _, c := range r.d.Connected {
		for _, n := range c {
			if strings.HasPrefix(n, "cirak-ws-") {
				t.Errorf("a harness container was connected to an egress network: %v", r.d.Connected)
			}
		}
	}
}

func TestTheProxyConfigurationIsTheTemplatesDomainsAndNothingElse(t *testing.T) {
	r := newOCRig(t, nil)
	if _, err := r.p.Create(context.Background(), spec); err != nil {
		t.Fatal(err)
	}
	got := proxyAllowOf(t, r.d.Containers["cirak-px-"+string(wsA)].Body)
	want := ProxyAllow([]string{"github.com", "api.github.com", "codeload.github.com", "proxy.golang.org", "sum.golang.org"})
	if got != want || got == "" {
		t.Fatalf("allow list %q", got)
	}
	for _, l := range strings.Split(strings.TrimPrefix(got, ProxyAllowEnv+"="), ",") {
		if strings.ContainsAny(l, "*/: \t") || l == "" {
			t.Errorf("a line that is not an exact host name: %q", l)
		}
	}
	if _, ok := r.fs.files[r.wsDir(wsA)+"/proxy.conf"]; ok {
		t.Fatal("a proxy.conf file exists: the proxy cannot read a file the Bridge wrote (review P1-1)")
	}
	// the mount must not contain the password
	if strings.Contains(got, seqPassword(0)) {
		t.Fatal("the password is in the proxy configuration")
	}
	// a template's own list is the list
	ts, err := workspace.ParseTemplates([]byte(`{"formatVersion":1,"templates":{"go-worker":{"image":"` + image + `","harnesses":["opencode"],"cpus":2,"memory_mib":4096,"pids":1024,"disk_gib":20,"egress":["example.org"]}}}`))
	if err != nil {
		t.Fatal(err)
	}
	r2 := newOCRig(t, func(c *Config, _ *OpenCodeConfig) { c.Templates = ts })
	if _, err := r2.p.Create(context.Background(), spec); err != nil {
		t.Fatal(err)
	}
	if got := proxyAllowOf(t, r2.d.Containers["cirak-px-"+string(wsA)].Body); got != ProxyAllow([]string{"example.org"}) {
		t.Fatalf("allow list %q", got)
	}
}

func TestTheHarnessGetsTheProxyAndNoPort(t *testing.T) {
	r := newOCRig(t, nil)
	if _, err := r.p.Create(context.Background(), spec); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"cirak-ws-" + string(wsA), "cirak-px-" + string(wsA)} {
		if r.d.Containers[name] == nil {
			t.Fatalf("no container %s", name)
		}
		raw, _ := json.Marshal(r.d.Containers[name].Body)
		if err := CheckNoPorts(raw); err != nil {
			t.Errorf("%s: %v", name, err)
		}
		low := strings.ToLower(string(raw))
		for _, bad := range []string{"portbindings", "exposedports", "publishallports", "hostport", "hostip", "privileged", "capadd", "devices", "pidmode", "usernsmode", "securityopt", "127.0.0.1"} {
			if strings.Contains(low, bad) {
				t.Errorf("%s: the body mentions %q", name, bad)
			}
		}
		if nm := r.d.Containers[name].Body["HostConfig"].(map[string]any)["NetworkMode"]; nm != "cirak-ws-"+string(wsA) {
			t.Errorf("%s: network mode %v", name, nm)
		}
	}
	c := r.d.Containers["cirak-ws-"+string(wsA)].Body
	env, _ := c["Env"].([]any)
	want := "HTTPS_PROXY=http://cirak-px-" + string(wsA) + ":3128"
	hasProxy := false
	for _, e := range env {
		s, _ := e.(string)
		if s == want {
			hasProxy = true
		}
		if strings.Contains(strings.ToLower(s), "password") || strings.Contains(s, seqPassword(0)) {
			t.Errorf("the environment carries the secret: %q", s)
		}
	}
	if !hasProxy {
		t.Fatalf("the harness environment %v lacks %s", env, want)
	}
	cmd, _ := c["Cmd"].([]any)
	if len(cmd) < 2 || cmd[0] != "opencode" || cmd[1] != "serve" {
		t.Fatalf("command %v", cmd)
	}
	for _, a := range cmd {
		if s, _ := a.(string); strings.Contains(s, seqPassword(0)) || strings.Contains(strings.ToLower(s), "pass") {
			t.Errorf("the password or its name is in the command line: %q", s)
		}
	}
}

func TestNoPortBindingIsEverSent(t *testing.T) {
	bad := []string{
		`{"HostConfig":{"PortBindings":{"4096/tcp":[{"HostIp":"127.0.0.1","HostPort":"4096"}]}}}`,
		`{"HostConfig":{"PortBindings":{"4096/tcp":[{"HostPort":"4096"}]}}}`,
		`{"HostConfig":{"PortBindings":{}}}`,
		`{"HostConfig":{"portbindings":{"4096/tcp":[{"HostIp":"::1","HostPort":"1"}]}}}`,
		`{"HostConfig":{"PUBLISHALLPORTS":true}}`,
		`{"HostConfig":{"PublishAllPorts":true}}`,
		`{"ExposedPorts":{"4096/tcp":{}}}`,
		`{"exposedports":{"4096/tcp":{}}}`,
		`{"HostConfig":{"Mounts":[]},"NetworkingConfig":{"EndpointsConfig":{"x":{"PortBindings":{"1/tcp":[]}}}}}`,
		`{"Image":"x","HostConfig":{"PortBindings":null}}`,
	}
	for _, b := range bad {
		if err := CheckNoPorts([]byte(b)); err == nil {
			t.Errorf("accepted: %s", b)
		}
	}
	good := []string{`{"Image":"x","HostConfig":{"NetworkMode":"n","Mounts":[{"Type":"bind","Source":"/a","Target":"/b"}]}}`, `{}`}
	for _, b := range good {
		if err := CheckNoPorts([]byte(b)); err != nil {
			t.Errorf("refused %s: %v", b, err)
		}
	}
	if err := CheckNoPorts([]byte(`not json`)); err == nil {
		t.Error("a body that cannot be read was accepted")
	}
	if err := CheckNoPorts(nil); err == nil {
		t.Error("an empty body was accepted")
	}
}

// The engine itself refuses a create body with a port binding, whoever built it: nothing is sent and the call is counted.
func TestTheEngineRefusesACreateBodyWithAPortBeforeItIsSent(t *testing.T) {
	r := newRig(t, nil)
	ctx := context.Background()
	n := int64(0)
	for _, body := range []map[string]any{
		{"Image": image, "HostConfig": map[string]any{"PortBindings": map[string]any{"4096/tcp": []any{map[string]any{"HostIp": "127.0.0.1", "HostPort": "4096"}}}}},
		{"Image": image, "HostConfig": map[string]any{"PublishAllPorts": true}},
		{"Image": image, "ExposedPorts": map[string]any{"4096/tcp": map[string]any{}}},
		{"Image": image, "HostConfig": map[string]any{"portbindings": map[string]any{"1/tcp": []any{}}}},
	} {
		n++
		err := r.p.eng.call(ctx, "POST", "/containers/create", map[string][]string{"name": {"cirak-ws-" + string(wsA)}}, body, nil)
		if err == nil {
			t.Fatalf("a body with a port was sent: %v", body)
		}
	}
	if len(r.d.Requests()) != 0 {
		t.Fatalf("a refused body reached the daemon: %v", r.d.Requests())
	}
	if got := r.p.RefusedCalls(); got != n {
		t.Fatalf("refused %d, want %d", got, n)
	}
	r.refusedWant = n
}

// ---- start, stop and the endpoint --------------------------------------------------------------------------------------------------------------------------------

func order(r *ocRig, method, suffix string) []string {
	var out []string
	for _, q := range r.d.Requests() {
		if q.Method == method && strings.HasSuffix(q.Path, suffix) {
			out = append(out, strings.TrimPrefix(strings.TrimSuffix(q.Path, suffix), "/"+APIVersion+"/containers/"))
		}
	}
	return out
}

func TestStartStartsTheProxyBeforeTheHarnessAndStopStopsTheHarnessFirst(t *testing.T) {
	r := newOCRig(t, nil)
	ctx := context.Background()
	if _, err := r.p.Create(ctx, spec); err != nil {
		t.Fatal(err)
	}
	if err := r.p.Start(ctx, wsA); err != nil {
		t.Fatal(err)
	}
	if got := order(r, "POST", "/start"); len(got) != 2 || got[0] != "cirak-px-"+string(wsA) || got[1] != "cirak-ws-"+string(wsA) {
		t.Fatalf("start order %v", got)
	}
	if r.listens != 1 || len(r.fwds) != 1 || r.fwds[0].path != r.wsDir(wsA)+"/opencode.sock" || r.fwds[0].isClosed() {
		t.Fatalf("the forwarder: listens %d %+v", r.listens, r.fwds)
	}
	if err := r.p.Stop(ctx, wsA); err != nil {
		t.Fatal(err)
	}
	if got := order(r, "POST", "/stop"); len(got) != 2 || got[0] != "cirak-ws-"+string(wsA) || got[1] != "cirak-px-"+string(wsA) {
		t.Fatalf("stop order %v", got)
	}
	if !r.fwds[0].isClosed() {
		t.Fatal("the forwarder stayed open after Stop")
	}
	// start twice does not listen twice; a second start after a stop listens again
	if err := r.p.Start(ctx, wsA); err != nil {
		t.Fatal(err)
	}
	if err := r.p.Start(ctx, wsA); err != nil {
		t.Fatal(err)
	}
	if r.listens != 2 {
		t.Fatalf("listens %d", r.listens)
	}
}

func TestOpenCodeIsAnEndpointOfTheForwarderForARunningWorkspaceAndNothingElse(t *testing.T) {
	r := newOCRig(t, nil)
	ctx := context.Background()
	if _, err := r.p.OpenCode(ctx, wsA); err == nil {
		t.Fatal("an unknown workspace has an endpoint")
	} else {
		wantErr(t, err, workspace.CodeForbidden, workspace.ReasonUnknown)
	}
	if _, err := r.p.Create(ctx, spec); err != nil {
		t.Fatal(err)
	}
	// created, never started: not an endpoint
	_, err := r.p.OpenCode(ctx, wsA)
	wantErr(t, err, workspace.CodeUpstream, workspace.ReasonUnavailable)
	if err := r.p.Start(ctx, wsA); err != nil {
		t.Fatal(err)
	}
	ep, err := r.p.OpenCode(ctx, wsA)
	if err != nil {
		t.Fatal(err)
	}
	if ep.URL != "unix://"+r.wsDir(wsA)+"/opencode.sock" || ep.Credential != r.wsDir(wsA)+"/opencode.password" {
		t.Fatalf("endpoint %+v", ep)
	}
	if strings.Contains(ep.String(), seqPassword(0)) || strings.Contains(ep.URL, "127.0.0.1") || strings.Contains(ep.URL, "localhost") || strings.Contains(ep.URL, "http") {
		t.Fatalf("endpoint text %q", ep.String())
	}
	// the container stopped behind the record's back (the daemon is the truth): no endpoint
	r.d.SetState("cirak-ws-"+string(wsA), "exited")
	_, err = r.p.OpenCode(ctx, wsA)
	wantErr(t, err, workspace.CodeUpstream, workspace.ReasonUnavailable)
	r.d.SetState("cirak-ws-"+string(wsA), "running")
	if _, err := r.p.OpenCode(ctx, wsA); err != nil {
		t.Fatalf("running again: %v", err)
	}
	// Stop: no endpoint
	if err := r.p.Stop(ctx, wsA); err != nil {
		t.Fatal(err)
	}
	_, err = r.p.OpenCode(ctx, wsA)
	wantErr(t, err, workspace.CodeUpstream, workspace.ReasonUnavailable)
	if r.dials != 0 {
		t.Fatalf("the upstream was dialled %d times by the provider itself", r.dials)
	}
}

func TestWithoutAnUpstreamTheEndpointIsNotBuilt(t *testing.T) {
	r := newOCRig(t, func(_ *Config, oc *OpenCodeConfig) { oc.Upstream = nil })
	ctx := context.Background()
	if _, err := r.p.Create(ctx, spec); err != nil {
		t.Fatal(err)
	}
	if err := r.p.Start(ctx, wsA); err != nil {
		t.Fatal(err)
	}
	_, err := r.p.OpenCode(ctx, wsA)
	wantErr(t, err, workspace.CodeForbidden, workspace.ReasonOpenCodeNotWired)
	if r.listens != 0 {
		t.Fatalf("a forwarder was opened with no upstream: %d", r.listens)
	}
	// and without any OpenCode configuration the provider is W2: no endpoint, no password, no proxy
	r2 := newRig(t, nil)
	if _, err := r2.p.Create(ctx, spec); err != nil {
		t.Fatal(err)
	}
	_, err = r2.p.OpenCode(ctx, wsA)
	wantErr(t, err, workspace.CodeForbidden, workspace.ReasonOpenCodeNotWired)
	if r2.d.Containers["cirak-px-"+string(wsA)] != nil || r2.d.Networks["cirak-eg-"+string(wsA)] != nil {
		t.Fatal("W2 behaviour changed: a proxy was made without the configuration")
	}
}

// ---- the egress network and the listing -------------------------------------------------------------------------------------------------------------------------

func TestAnExistingEgressNetworkIsUsedOnlyWhenItIsNotInternalAndThisBridgesOwn(t *testing.T) {
	ctx := context.Background()
	ours := map[string]string{"cirak.workspace": string(wsA), "cirak.bridge": bridg}
	name := "cirak-eg-" + string(wsA)
	r := newOCRig(t, nil)
	r.d.PlantNetwork(name, false, ours)
	if _, err := r.p.Create(ctx, spec); err != nil {
		t.Fatalf("a leftover egress network of ours: %v", err)
	}
	for what, c := range map[string]struct {
		internal bool
		labels   map[string]string
	}{
		"internal (the proxy would have no route out, and it is not what was made)": {true, ours},
		"another Bridge's":    {false, map[string]string{"cirak.workspace": string(wsA), "cirak.bridge": "other"}},
		"another workspace's": {false, map[string]string{"cirak.workspace": string(wsB), "cirak.bridge": bridg}},
		"without labels":      {false, nil},
	} {
		x := newOCRig(t, nil)
		x.d.PlantNetwork(name, c.internal, c.labels)
		_, err := x.p.Create(ctx, spec)
		wantErr(t, err, workspace.CodeForbidden, workspace.ReasonOwnership)
		if x.d.Count("POST", "/containers/create") > 1 || x.d.Count("DELETE", "") != 0 {
			t.Errorf("%s: containers were made or something was deleted", what)
		}
	}
}

func TestListJoinsTheHarnessAndLeavesItsProxyAlone(t *testing.T) {
	r := newOCRig(t, nil)
	ctx := context.Background()
	if _, err := r.p.Create(ctx, spec); err != nil {
		t.Fatal(err)
	}
	if err := r.p.Start(ctx, wsA); err != nil {
		t.Fatal(err)
	}
	got, err := r.p.List(ctx)
	if err != nil || len(got) != 1 || got[0].ID != wsA || got[0].Orphaned || got[0].Status != workspace.StatusRunning {
		t.Fatalf("list %+v %v", got, err)
	}
	// a proxy whose workspace is not in the records is an orphan, reported by its name and never touched
	r.d.PlantProxy("cirak-px-"+string(wsB), string(wsB), bridg, "running")
	got, err = r.p.List(ctx)
	if err != nil || len(got) != 2 {
		t.Fatalf("list %+v %v", got, err)
	}
	var orphan *workspace.Workspace
	for i := range got {
		if got[i].Orphaned {
			orphan = &got[i]
		}
	}
	if orphan == nil || orphan.Status != workspace.StatusUnknown || string(orphan.ID) != "cirak-px-"+string(wsB) {
		t.Fatalf("orphan %+v", orphan)
	}
	if r.d.Count("DELETE", "") != 0 || r.d.Count("POST", "/stop") != 0 {
		t.Fatal("an orphan was touched")
	}
}

func rand0() *osRand { return &osRand{} }

type osRand struct{}

func (*osRand) Read(p []byte) (int, error) {
	if len(p) > 0 && p[0] == 0 && false {
		return 0, errors.New("unreachable")
	}
	return sysRandRead(p)
}

// The ADR and CONTRACTS say what W3 built, the mechanism chosen for the way in, and the questions it leaves open.
func TestADR038AsBuiltW3AndTheContractNameTheMechanismAndWhatIsOpen(t *testing.T) {
	a, err := os.ReadFile("../../../docs/adr/ADR-038-workspace-providers.md")
	if err != nil {
		t.Fatal(err)
	}
	s := string(a)
	i := strings.Index(s, "**As built (W3, task #1165).**")
	if i < 0 {
		t.Fatal("ADR-038 lacks the W3 as-built note")
	}
	note := s[i:]
	if j := strings.Index(note, "\n## "); j >= 0 {
		note = note[:j]
	}
	for _, want := range []string{"fake daemon", "`opencode.password`", "0600", "`/run/secrets/opencode`", "never in an argument, a label, an environment variable or a log", "`ListenForwarder`", "`SO_PEERCRED`",
		"`CheckNoPorts`", "loopback", "one proxy per workspace", "`cirak-px-`", "`cirak-eg-`", "`HTTPS_PROXY`", "`ocroute`", "never from a tool argument", "client per endpoint", "`session_ambiguous`",
		"last snapshot", "never called natively", "UNVERIFIED", "DESIGN-QUESTIONs", "`Upstream`", "`egress_proxy_image`", "not used by the Bridge yet", "`POST /networks/{name}/connect`", "every object key that is not ASCII", "the connect body is bound too", "`Nlink`", "First claim wins", "owner: the maintainer", "the proxy image's non-root user"} {
		if !strings.Contains(note, want) {
			t.Errorf("the W3 note lacks %q", want)
		}
	}
	c, err := os.ReadFile("../../../docs/CONTRACTS.md")
	if err != nil {
		t.Fatal(err)
	}
	k := strings.Index(string(c), "### ADR-038 W3: OpenCode per workspace")
	if k < 0 {
		t.Fatal("CONTRACTS lacks the W3 section")
	}
	sec := string(c)[k:]
	if e := strings.Index(sec[3:], "\n### "); e >= 0 {
		sec = sec[:e+3]
	}
	for _, want := range []string{"fake daemon", "`opencode.password`", "0600", "the forwarder", "any port binding", "one proxy per workspace", "never from a tool argument", "`session_unknown`", "`session_ambiguous`", "UNVERIFIED", "non-ASCII object key"} {
		if !strings.Contains(sec, want) {
			t.Errorf("the CONTRACTS W3 section lacks %q", want)
		}
	}
}

// ---- review #1169 (task #1170) ---------------------------------------------------------------------------------------------------------------------------------

// F1 (P2): the daemon's JSON decoding matches a key with Unicode simple folding (U+017F "long s" matches s, U+212A "Kelvin sign" matches k), not only ASCII case. The check must
// refuse what the daemon would read as a port key: it refuses every object key that is not ASCII, at any depth, and keeps the ASCII case-insensitive rule.
func TestCheckNoPortsRefusesWhatTheDaemonFoldsIntoAPortKey(t *testing.T) {
	// the premise, with the decoder the daemon uses: these bodies DO decode into the port fields
	var probe struct {
		ExposedPorts    map[string]struct{}
		PublishAllPorts bool
		HostConfig      struct{ PublishAllPorts bool }
	}
	if err := json.Unmarshal([]byte(`{"Expo\u017fedPorts":{"4096/tcp":{}},"HostConfig":{"Publi\u017fhAllPorts":true}}`), &probe); err != nil || len(probe.ExposedPorts) != 1 || !probe.HostConfig.PublishAllPorts {
		t.Fatalf("the premise does not hold with this Go version: %+v %v", probe, err)
	}
	bad := []string{
		"{\"Expo\u017fedPorts\":{\"4096/tcp\":{}}}", // the long s as an escape
		"{\"HostConfig\":{\"Publi\u017fhAllPorts\":true}}",
		"{\"Expo\u017fedPorts\":{\"4096/tcp\":{}}}",
		`{"ExpoſedPorts":{"4096/tcp":{}}}`, // B's probes, raw UTF-8
		`{"HostConfig":{"PubliſhAllPorts":true}}`,
		`{"HostConfig":{"PortBindings":{"4096/tcp":[{"HostIp":"127.0.0.1","HostPort":"1"}]},"Image":"x"},"Labels":{"\u212a":"v"}}`, // the Kelvin sign as a key, anywhere
		`{"Image":"x","Labels":{"Kelvin\u212a":"v"}}`,
		`{"Image":"x","HostConfig":{"Tmpfs":{"/t\u00e9mp":"size=1g"}}}`,  // any non-ASCII key is refused, not only the ones that fold
		"{\"Image\":\"x\",\"\xff\":1}",                                   // a key that is not UTF-8 reads as U+FFFD
		`{"HostConfig":{"Mounts":[{"Type":"bind","Sourc\u00e9":"/a"}]}}`, // nested in an array
		`{"A":{"B":{"C":{"D\u212a":1}}}}`,
		`{"hostIP":"x"}`, `{"HOSTPORT":"1"}`, // the ASCII rule stays
	}
	for _, b := range bad {
		if err := CheckNoPorts([]byte(b)); err == nil {
			t.Errorf("accepted: %s", b)
		}
	}
	// ASCII bodies of the provider's kind are still fine
	for _, b := range []string{`{"Image":"x","Labels":{"cirak.workspace":"w","cirak.role":"egress-proxy"},"HostConfig":{"Tmpfs":{"/tmp":"size=1g"},"Mounts":[{"Type":"bind","Source":"/a","Target":"/b","ReadOnly":true}]}}`} {
		if err := CheckNoPorts([]byte(b)); err != nil {
			t.Errorf("refused %s: %v", b, err)
		}
	}
	// and the engine applies it to a body whoever built it
	r := newRig(t, nil)
	n := int64(0)
	for _, body := range []map[string]any{
		{"Image": image, "ExpoſedPorts": map[string]any{"4096/tcp": map[string]any{}}},
		{"Image": image, "HostConfig": map[string]any{"PubliſhAllPorts": true}},
		{"Image": image, "Labels": map[string]any{"\u212a": "v"}},
	} {
		n++
		if err := r.p.eng.call(context.Background(), "POST", "/containers/create", map[string][]string{"name": {"cirak-ws-" + string(wsA)}}, body, nil); err == nil {
			t.Fatalf("a folded port key was sent: %v", body)
		}
	}
	if len(r.d.Requests()) != 0 || r.p.RefusedCalls() != n {
		t.Fatalf("requests %v refused %d want %d", r.d.Requests(), r.p.RefusedCalls(), n)
	}
	r.refusedWant = n
}

// F2 (P3): the connect call's body is bound too: the container is exactly the proxy of the same workspace as the network.
func TestTheConnectBodyMustNameTheSameWorkspacesProxyAndNothingElse(t *testing.T) {
	r := newOCRig(t, nil)
	ctx := context.Background()
	if _, err := r.p.Create(ctx, spec); err != nil { // the real flow connects its own proxy to its own egress network
		t.Fatal(err)
	}
	if got := r.d.Connected["cirak-eg-"+string(wsA)]; len(got) != 1 || got[0] != "cirak-px-"+string(wsA) {
		t.Fatalf("connected %v", got)
	}
	before := len(r.d.Requests())
	path := "/networks/cirak-eg-" + string(wsA) + "/connect"
	n := int64(0)
	for name, body := range map[string]any{
		"the harness container":            map[string]string{"Container": "cirak-ws-" + string(wsA)},
		"another workspace's proxy":        map[string]string{"Container": "cirak-px-" + string(wsB)},
		"another workspace's harness":      map[string]string{"Container": "cirak-ws-" + string(wsB)},
		"an empty container":               map[string]string{"Container": ""},
		"a lower-case key":                 map[string]string{"container": "cirak-px-" + string(wsA)},
		"a second key":                     map[string]any{"Container": "cirak-px-" + string(wsA), "EndpointConfig": map[string]any{"Aliases": []string{"x"}}},
		"no body":                          nil,
		"a container that is not a string": map[string]any{"Container": 7},
		"a name with a suffix":             map[string]string{"Container": "cirak-px-" + string(wsA) + "x"},
	} {
		n++
		sent := len(r.d.Requests())
		err := r.p.eng.call(ctx, "POST", path, nil, body, nil)
		if err == nil || len(r.d.Requests()) != sent {
			t.Errorf("%s: the connect was sent (%v)", name, err)
		}
	}
	if len(r.d.Requests()) != before || r.p.RefusedCalls() != n {
		t.Fatalf("a refused connect reached the daemon (%d -> %d requests) or was not counted (%d, want %d)", before, len(r.d.Requests()), r.p.RefusedCalls(), n)
	}
	r.refusedWant = n
	// the right one is sent
	if err := r.p.eng.ConnectNetwork(ctx, "cirak-eg-"+string(wsA), "cirak-px-"+string(wsA)); err != nil && !strings.Contains(err.Error(), "404") {
		t.Fatalf("the proper connect: %v", err)
	}
}

// F3 (P3): Stop closes the forwarder, and one that an OpenCode call opened while the container was still running does not outlive the stop.
func TestAForwarderOpenedWhileStopIsStoppingDoesNotOutliveTheStop(t *testing.T) {
	r := newOCRig(t, nil)
	ctx := context.Background()
	if _, err := r.p.Create(ctx, spec); err != nil {
		t.Fatal(err)
	}
	if err := r.p.Start(ctx, wsA); err != nil {
		t.Fatal(err)
	}
	// Stop closes the first forwarder, then stops the harness: an OpenCode call that lands in between still sees a running container and opens another forwarder
	r.d.OnStop = func() {
		if _, err := r.p.OpenCode(ctx, wsA); err != nil {
			t.Errorf("the interleaved OpenCode: %v", err)
		}
	}
	if err := r.p.Stop(ctx, wsA); err != nil {
		t.Fatal(err)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.listens != 2 || len(r.fwds) != 2 {
		t.Fatalf("the interleaving did not happen: listens %d", r.listens)
	}
	for i, f := range r.fwds {
		if !f.isClosed() {
			t.Errorf("forwarder %d is still open after Stop: a stopped workspace has an open way in", i)
		}
	}
}

// F6 (P3): an existing password file must have exactly one link; a hard link to it from anywhere else is another name for the secret.
func TestAnExistingPasswordFileWithAnotherHardLinkRefusesTheCreate(t *testing.T) {
	file := state + "/" + string(wsA) + "/opencode.password"
	for name, n := range map[string]uint32{"two links": 2, "many links": 7, "the count unknown": 0} {
		r := newOCRig(t, nil)
		r.fs.files[r.wsDir(wsA)] = idDirInfo()
		r.fs.files[file] = FileInfo{Mode: 0o600, UID: 1000, GID: 1000, Nlink: n}
		_, err := r.p.Create(context.Background(), spec)
		wantErr(t, err, workspace.CodeForbidden, workspace.ReasonOwnership)
		if r.d.Count("POST", "/containers/create") != 0 {
			t.Errorf("%s: a container was made", name)
		}
	}
}
