package docker

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/nevzatcirak/cirak/internal/workspace"
)

// ADR-038 slice W2 (sections 7.1, 7.3, 7.6 and 12): the Docker provider over the Engine API, tested against a fake daemon only. No Docker SDK, no live daemon, no
// host change; the provider never deletes anything (W6) and never starts a harness (W3, W4).

const (
	wsA   workspace.ID = "ws_abcdefghijklmnopqrstuvwxyz"
	wsB   workspace.ID = "ws_bbbbbbbbbbbbbbbbbbbbbbbbbb"
	bridg              = "bridge-1"
	state              = "/var/lib/cirak/ws"
	image              = "registry.example/cirak-ws-go@sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
)

// ---- a fake file system ---------------------------------------------------------------------------------------------------------------------------------------

type fakeFS struct {
	files   map[string]FileInfo
	groups  map[string]uint32
	free    uint64
	fstype  string
	options []string
	chowns  []string
	chmods  []string
	mkdirs  []string
}

func newFakeFS() *fakeFS {
	return &fakeFS{
		files:  map[string]FileInfo{state: {Mode: os.ModeDir | 0o700, UID: 1000, GID: 1000}, "/run/user/1005": {Mode: os.ModeDir | 0o700, UID: 1005, GID: 1005}, "/run/user/1005/docker.sock": {Mode: os.ModeSocket | 0o660, UID: 1005, GID: 2000}},
		groups: map[string]uint32{"cirak-wsx": 2000},
		free:   200 << 30, fstype: "xfs", options: []string{"rw", "prjquota"},
	}
}
func (f *fakeFS) Lstat(p string) (FileInfo, error) {
	if i, ok := f.files[p]; ok {
		return i, nil
	}
	return FileInfo{}, os.ErrNotExist
}
func (f *fakeFS) Mkdir(p string, perm os.FileMode) error {
	if _, ok := f.files[p]; ok {
		return os.ErrExist
	}
	f.mkdirs = append(f.mkdirs, p)
	f.files[p] = FileInfo{Mode: os.ModeDir | perm, UID: 1000, GID: 1000}
	return nil
}
func (f *fakeFS) Chown(p string, uid, gid int) error {
	f.chowns = append(f.chowns, p)
	i := f.files[p]
	if gid >= 0 {
		i.GID = uint32(gid)
	}
	f.files[p] = i
	return nil
}
func (f *fakeFS) Chmod(p string, m os.FileMode) error {
	f.chmods = append(f.chmods, p)
	i := f.files[p]
	i.Mode = i.Mode&os.ModeType | m&^os.ModeType | m&(os.ModeSetgid|os.ModeSetuid|os.ModeSticky)
	f.files[p] = i
	return nil
}
func (f *fakeFS) LookupGroup(n string) (uint32, error) {
	if g, ok := f.groups[n]; ok {
		return g, nil
	}
	return 0, errors.New("no such group")
}
func (f *fakeFS) FreeBytes(string) (uint64, error)         { return f.free, nil }
func (f *fakeFS) Backing(string) (string, []string, error) { return f.fstype, f.options, nil }

func wantErr(t *testing.T, err error, code, reason string) {
	t.Helper()
	var e *workspace.Error
	if !errors.As(err, &e) {
		t.Fatalf("want %s %s, got %v", code, reason, err)
	}
	if e.Code != code || e.Reason != reason {
		t.Fatalf("got %s %s, want %s %s", e.Code, e.Reason, code, reason)
	}
}

// ---- the rootless socket check (7.1) ---------------------------------------------------------------------------------------------------------------------------

func TestTheSocketCheckRefusesWhatIsNotTheRootlessDaemonsSocket(t *testing.T) {
	const sock = "/run/user/1005/docker.sock"
	ok := newFakeFS()
	if err := CheckSocket(ok, sock, 1000); err != nil {
		t.Fatalf("a rootless daemon's socket: %v", err)
	}
	for name, mod := range map[string]func(*fakeFS){
		"owned by root":                  func(f *fakeFS) { f.files[sock] = FileInfo{Mode: os.ModeSocket | 0o660, UID: 0, GID: 2000} },
		"owned by the Bridge's own user": func(f *fakeFS) { f.files[sock] = FileInfo{Mode: os.ModeSocket | 0o660, UID: 1000, GID: 2000} },
		"a symbolic link":                func(f *fakeFS) { f.files[sock] = FileInfo{Mode: os.ModeSymlink | 0o777, UID: 1005, GID: 1005} },
		"not a socket":                   func(f *fakeFS) { f.files[sock] = FileInfo{Mode: 0o660, UID: 1005, GID: 1005} },
		"reachable by any user":          func(f *fakeFS) { f.files[sock] = FileInfo{Mode: os.ModeSocket | 0o666, UID: 1005, GID: 1005} },
		"writable by others":             func(f *fakeFS) { f.files[sock] = FileInfo{Mode: os.ModeSocket | 0o662, UID: 1005, GID: 1005} },
		"missing":                        func(f *fakeFS) { delete(f.files, sock) },
		"a world-writable parent":        func(f *fakeFS) { f.files["/run/user/1005"] = FileInfo{Mode: os.ModeDir | 0o777, UID: 1005, GID: 1005} },
		"a parent that is a link": func(f *fakeFS) {
			f.files["/run/user/1005"] = FileInfo{Mode: os.ModeSymlink | 0o777, UID: 1005, GID: 1005}
		},
	} {
		f := newFakeFS()
		mod(f)
		wantErr(t, CheckSocket(f, sock, 1000), workspace.CodeForbidden, workspace.ReasonDaemonSocket)
		_ = name
	}
	// the rootful daemon's socket is refused by name, whatever its owner
	for _, p := range []string{"/var/run/docker.sock", "/run/docker.sock"} {
		f := newFakeFS()
		f.files[p] = FileInfo{Mode: os.ModeSocket | 0o660, UID: 1005, GID: 2000}
		f.files[filepath.Dir(p)] = FileInfo{Mode: os.ModeDir | 0o755, UID: 1005, GID: 1005}
		wantErr(t, CheckSocket(f, p, 1000), workspace.CodeForbidden, workspace.ReasonDaemonSocket)
	}
	// the refusal never carries the path
	err := CheckSocket(newFakeFS(), "/run/user/9/docker.sock", 1000)
	if err == nil || strings.Contains(err.Error(), "/run/user") {
		t.Fatalf("error %v", err)
	}
}

// ---- the create body (7.3) -------------------------------------------------------------------------------------------------------------------------------------

func goTemplate(t *testing.T) workspace.Template {
	t.Helper()
	ts, err := workspace.ParseTemplates([]byte(`{"formatVersion":1,"templates":{"go-worker":{"image":"` + image + `","harnesses":["opencode"],"cpus":2,"memory_mib":4096,"pids":1024,"disk_gib":20}}}`))
	if err != nil {
		t.Fatal(err)
	}
	tpl, _ := ts.Lookup("go-worker")
	return tpl
}

func bodyJSON(t *testing.T, secret string) map[string]any {
	t.Helper()
	b := BuildBody(goTemplate(t), wsA, bridg, state, "10001", secret)
	raw, err := json.Marshal(b)
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatal(err)
	}
	return m
}

// The create body has exactly the flags of section 7.3 and nothing more.
func TestTheCreateBodyIsExactlySection73(t *testing.T) {
	got := bodyJSON(t, state+"/"+string(wsA)+"/opencode.password")
	want := map[string]any{
		"Image":  image,
		"User":   "10001",
		"Labels": map[string]any{"cirak.workspace": string(wsA), "cirak.bridge": bridg},
		"HostConfig": map[string]any{
			"NetworkMode": "cirak-ws-" + string(wsA), "CapDrop": []any{"ALL"}, "ReadonlyRootfs": true, "Tmpfs": map[string]any{"/tmp": "size=1g"},
			"PidsLimit": float64(1024), "Memory": float64(4096 << 20), "NanoCpus": float64(2e9), "RestartPolicy": map[string]any{"Name": "no"},
			"Mounts": []any{
				map[string]any{"Type": "bind", "Source": state + "/" + string(wsA) + "/work", "Target": "/work"},
				map[string]any{"Type": "bind", "Source": state + "/" + string(wsA) + "/claude", "Target": "/home/ws/.claude"},
				map[string]any{"Type": "bind", "Source": state + "/" + string(wsA) + "/opencode.password", "Target": "/run/secrets/opencode", "ReadOnly": true},
			},
		},
	}
	if g, w := mustJSON(got), mustJSON(want); g != w {
		t.Fatalf("body\n got %s\nwant %s", g, w)
	}
	// without a secret file (W3 makes it) there is no secret mount: two mounts, nothing else changes
	no := bodyJSON(t, "")
	if m := no["HostConfig"].(map[string]any)["Mounts"].([]any); len(m) != 2 {
		t.Fatalf("mounts without a secret: %d", len(m))
	}
}

func mustJSON(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}

// What must never be in a workspace's create body, whatever the template says.
func TestTheCreateBodyNeverHasWhatSection73Forbids(t *testing.T) {
	for _, secret := range []string{"", state + "/" + string(wsA) + "/opencode.password"} {
		raw := mustJSON(bodyJSON(t, secret))
		for _, bad := range []string{
			`"Privileged":true`, `"NetworkMode":"host"`, `"NetworkMode":"bridge"`, `"NetworkMode":"container:`, `"PidMode"`, `"IpcMode"`, `"UsernsMode"`, `"UTSMode"`, `"PortBindings"`, `"PublishAllPorts"`, `"ExposedPorts"`,
			`"Devices"`, `"DeviceCgroupRules"`, `"CapAdd"`, `"Binds"`, `"Sysctls"`, `"SecurityOpt"`, `"Cgroup"`, `"Links"`, `"VolumesFrom"`, `docker.sock`, `/var/run`, `"Volumes"`, `"Env"`, `"Cmd"`, `"Entrypoint"`,
		} {
			if strings.Contains(raw, bad) {
				t.Errorf("the body contains %s: %s", bad, raw)
			}
		}
		// every bind source is inside the workspace's own directory of state_dir
		for _, m := range bodyJSON(t, secret)["HostConfig"].(map[string]any)["Mounts"].([]any) {
			src := m.(map[string]any)["Source"].(string)
			if !strings.HasPrefix(src, state+"/"+string(wsA)+"/") || strings.Contains(src, "..") {
				t.Errorf("a mount source outside the workspace directory: %q", src)
			}
		}
	}
	// the body comes from the template: a larger template gives larger limits, never a missing one
	big := goTemplate(t)
	big.CPUs, big.MemoryMiB, big.PIDs = 8, 32768, 4096
	b := BuildBody(big, wsA, bridg, state, "10001", "")
	hc := mustJSON(b)
	for _, want := range []string{`"PidsLimit":4096`, `"NanoCpus":8000000000`, `"Memory":34359738368`} {
		if !strings.Contains(hc, want) {
			t.Errorf("the body lacks %s: %s", want, hc)
		}
	}
}

// ---- directories (7.1: cirak-wsx, 2770, never the primary group) ---------------------------------------------------------------------------------------------

func TestPinDirsCreatesTheThreeDirectoriesWithTheDedicatedGroup(t *testing.T) {
	f := newFakeFS()
	if err := PinDirs(f, state, wsA, "cirak-wsx", 1000, 1000); err != nil {
		t.Fatal(err)
	}
	for _, d := range []string{"work", "claude", "opencode"} {
		i, ok := f.files[state+"/"+string(wsA)+"/"+d]
		if !ok || !i.Mode.IsDir() || i.Mode.Perm() != 0o770 || i.Mode&os.ModeSetgid == 0 || i.GID != 2000 {
			t.Errorf("%s: %+v", d, i)
		}
	}
	if i := f.files[state+"/"+string(wsA)]; i.Mode.Perm() != 0o700 {
		t.Errorf("the workspace directory is %v, want 0700 (the password file lives there)", i.Mode)
	}
	// a second call changes nothing (idempotent) and touches no existing directory
	before := len(f.chmods) + len(f.chowns)
	if err := PinDirs(f, state, wsA, "cirak-wsx", 1000, 1000); err != nil {
		t.Fatal(err)
	}
	if len(f.chmods)+len(f.chowns) != before {
		t.Fatal("an existing directory was chmod-ed or chown-ed")
	}
}

func TestPinDirsRefusesAWrongGroupOrAnUnsafeDirectory(t *testing.T) {
	// never the Bridge's primary group
	f := newFakeFS()
	f.groups["cirak-wsx"] = 1000
	wantErr(t, PinDirs(f, state, wsA, "cirak-wsx", 1000, 1000), workspace.CodeForbidden, workspace.ReasonOwnership)
	// the group does not exist
	g := newFakeFS()
	delete(g.groups, "cirak-wsx")
	wantErr(t, PinDirs(g, state, wsA, "cirak-wsx", 1000, 1000), workspace.CodeForbidden, workspace.ReasonOwnership)
	// an existing directory that is not as pinned is refused, never repaired
	for name, info := range map[string]FileInfo{
		"world readable": {Mode: os.ModeDir | os.ModeSetgid | 0o775, UID: 1000, GID: 2000},
		"no setgid":      {Mode: os.ModeDir | 0o770, UID: 1000, GID: 2000},
		"wrong group":    {Mode: os.ModeDir | os.ModeSetgid | 0o770, UID: 1000, GID: 1000},
		"a link":         {Mode: os.ModeSymlink | 0o777, UID: 1000, GID: 2000},
		"a file":         {Mode: 0o770, UID: 1000, GID: 2000},
		"another owner":  {Mode: os.ModeDir | os.ModeSetgid | 0o770, UID: 4242, GID: 2000},
	} {
		h := newFakeFS()
		h.files[state+"/"+string(wsA)] = FileInfo{Mode: os.ModeDir | 0o700, UID: 1000, GID: 1000}
		h.files[state+"/"+string(wsA)+"/work"] = info
		wantErr(t, PinDirs(h, state, wsA, "cirak-wsx", 1000, 1000), workspace.CodeForbidden, workspace.ReasonOwnership)
		if len(h.chmods)+len(h.chowns) != 0 {
			t.Errorf("%s: an existing directory was repaired", name)
		}
	}
	// a state directory that is not private is refused
	for _, bad := range []os.FileMode{os.ModeDir | 0o755, os.ModeDir | 0o770, os.ModeDir | 0o777} {
		h := newFakeFS()
		h.files[state] = FileInfo{Mode: bad, UID: 1000, GID: 1000}
		wantErr(t, PinDirs(h, state, wsA, "cirak-wsx", 1000, 1000), workspace.CodeForbidden, workspace.ReasonOwnership)
	}
}

// ---- disk quota or watermark (7.6) ------------------------------------------------------------------------------------------------------------------------------

func TestTheWatermarkRefusesWhenTheFileSystemIsTooFull(t *testing.T) {
	f := newFakeFS()
	f.fstype, f.options = "ext4", []string{"rw"} // no xfs project quota: the Bridge-side watermark is the bound (U1 fallback)
	if got := DiskBound(f, state); got != "watermark" {
		t.Fatalf("bound %q", got)
	}
	for _, c := range []struct {
		freeGiB uint64
		disk    int
		ok      bool
	}{
		{10, 1, true}, {9, 1, false}, {10, 5, true}, {19, 10, false}, {20, 10, true}, {39, 20, false}, {40, 20, true}, {400, 200, true}, {399, 200, false},
	} {
		f.free = c.freeGiB << 30
		err := CheckSpace(f, state, c.disk)
		if c.ok && err != nil {
			t.Errorf("free %d GiB, disk %d: %v", c.freeGiB, c.disk, err)
		}
		if !c.ok {
			wantErr(t, err, workspace.CodeUpstream, workspace.ReasonQuota)
		}
	}
	// xfs with project quotas: the maintainer's quota is the bound, the watermark is not applied
	q := newFakeFS()
	q.free = 1 << 30
	if got := DiskBound(q, state); got != "quota" {
		t.Fatalf("bound %q", got)
	}
	if err := CheckSpace(q, state, 20); err != nil {
		t.Fatalf("under a quota the watermark is not applied: %v", err)
	}
	// xfs without the project-quota option is not a quota
	x := newFakeFS()
	x.options = []string{"rw", "noatime"}
	if got := DiskBound(x, state); got != "watermark" {
		t.Fatalf("xfs without pquota: %q", got)
	}
}

// ---- the provider against the fake daemon ---------------------------------------------------------------------------------------------------------------------

type memState struct {
	recs map[workspace.ID]workspace.Record
	err  error
}

func (m *memState) Records(context.Context) ([]workspace.Record, error) {
	if m.err != nil {
		return nil, m.err
	}
	var out []workspace.Record
	for _, r := range m.recs {
		out = append(out, r)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out, nil
}
func (m *memState) Put(_ context.Context, r workspace.Record) error {
	if m.err != nil {
		return m.err
	}
	if m.recs == nil {
		m.recs = map[workspace.ID]workspace.Record{}
	}
	m.recs[r.ID] = r
	return nil
}
func (m *memState) Remove(_ context.Context, id workspace.ID) error {
	if m.err != nil {
		return m.err
	}
	delete(m.recs, id)
	return nil
}

type rig struct {
	d  *fakeDaemon
	fs *fakeFS
	st *memState
	p  *Provider
}

func newRig(t *testing.T, mod func(*Config)) *rig {
	t.Helper()
	d := newFakeDaemon(t)
	f := newFakeFS()
	f.files[filepath.Dir(d.Socket)] = FileInfo{Mode: os.ModeDir | 0o700, UID: 1005, GID: 1005}
	f.files[d.Socket] = FileInfo{Mode: os.ModeSocket | 0o660, UID: 1005, GID: 2000}
	ts, err := workspace.ParseTemplates([]byte(`{"formatVersion":1,"templates":{"go-worker":{"image":"` + image + `","harnesses":["opencode"],"cpus":2,"memory_mib":4096,"pids":1024,"disk_gib":20}}}`))
	if err != nil {
		t.Fatal(err)
	}
	st := &memState{}
	cfg := Config{
		Socket: d.Socket, BridgeID: bridg, StateDir: state, Group: "cirak-wsx", BridgeUID: 1000, BridgeGID: 1000, Templates: ts, Registry: workspace.NewRegistry(st),
		CheckRoot: func(_ context.Context, r string) error {
			if r == "/srv/work/proj" {
				return nil
			}
			return errors.New("no")
		},
		MaxWorkspaces: 8, FS: f,
	}
	if mod != nil {
		mod(&cfg)
	}
	p, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	return &rig{d, f, st, p}
}

var spec = workspace.Spec{ID: wsA, Root: "/srv/work/proj", Template: "go-worker"}

func TestCreateMakesTheNetworkAndTheContainerAndStartsNothing(t *testing.T) {
	r := newRig(t, nil)
	ws, err := r.p.Create(context.Background(), spec)
	if err != nil {
		t.Fatal(err)
	}
	if ws.ID != wsA || ws.Kind != "docker" || ws.Status != workspace.StatusStopped || ws.Template != "go-worker" || ws.Root != "/srv/work/proj" {
		t.Fatalf("workspace %+v", ws)
	}
	// in this order: the daemon is checked, the image is inspected (never pulled), the internal network, the container
	var seq []string
	for _, q := range r.d.requests() {
		seq = append(seq, q.Method+" "+strings.TrimPrefix(strings.SplitN(q.Path, "/images/", 2)[0], "/"+APIVersion))
	}
	want := []string{"GET /info", "GET ", "POST /networks/create", "POST /containers/create"}
	if len(seq) != len(want) {
		t.Fatalf("requests %v", seq)
	}
	for i := range want {
		if want[i] != "GET " && seq[i] != want[i] {
			t.Errorf("request %d is %q, want %q", i, seq[i], want[i])
		}
	}
	if r.d.count("POST", "/start") != 0 || r.d.count("DELETE", "") != 0 || r.d.count("POST", "/images/create") != 0 {
		t.Fatalf("a start, a delete or a pull was sent: %v", r.d.requests())
	}
	net := r.d.networks["cirak-ws-"+string(wsA)]
	if net == nil || net["Internal"] != true || net["CheckDuplicate"] != true {
		t.Fatalf("the network %v: it must be internal", net)
	}
	c := r.d.containers["cirak-ws-"+string(wsA)]
	if c == nil || c.Labels["cirak.workspace"] != string(wsA) || c.Labels["cirak.bridge"] != bridg || c.State != "created" {
		t.Fatalf("container %+v", c)
	}
	if hc, _ := c.Body["HostConfig"].(map[string]any); hc["NetworkMode"] != "cirak-ws-"+string(wsA) || hc["ReadonlyRootfs"] != true {
		t.Fatalf("host config %v", hc)
	}
	// the record says stopped, and the three directories exist as pinned
	if rec := r.st.recs[wsA]; rec.Status != workspace.StatusStopped || rec.Template != "go-worker" {
		t.Fatalf("record %+v", rec)
	}
	if _, ok := r.fs.files[state+"/"+string(wsA)+"/work"]; !ok {
		t.Fatal("the work directory was not made")
	}
}

func TestCreateIsIdempotentAndRefusesAConflictingSpec(t *testing.T) {
	r := newRig(t, nil)
	ctx := context.Background()
	first, err := r.p.Create(ctx, spec)
	if err != nil {
		t.Fatal(err)
	}
	n := len(r.d.requests())
	again, err := r.p.Create(ctx, spec)
	if err != nil || again != first {
		t.Fatalf("a second create: %+v %v", again, err)
	}
	if len(r.d.requests()) != n {
		t.Fatalf("an idempotent create called the daemon again: %d requests more", len(r.d.requests())-n)
	}
	other := spec
	other.Worker = "w9"
	_, err = r.p.Create(ctx, other)
	wantErr(t, err, workspace.CodeForbidden, workspace.ReasonSpecConflict)
}

func TestCreateRefusesWhatIsNotAnAdmittedDockerSpec(t *testing.T) {
	ctx := context.Background()
	for name, s := range map[string]workspace.Spec{
		"no template":      {ID: wsA, Root: "/srv/work/proj"},
		"unknown template": {ID: wsA, Root: "/srv/work/proj", Template: "nope"},
		"bad ID":           {ID: "ws_x", Root: "/srv/work/proj", Template: "go-worker"},
		"unclean root":     {ID: wsA, Root: "/srv/work/../work/proj", Template: "go-worker"},
	} {
		r := newRig(t, nil)
		if _, err := r.p.Create(ctx, s); err == nil {
			t.Errorf("%s: accepted", name)
		}
		if len(r.d.requests()) != 0 || len(r.st.recs) != 0 {
			t.Errorf("%s: the daemon was called or a record was written", name)
		}
	}
	r := newRig(t, nil)
	_, err := r.p.Create(ctx, workspace.Spec{ID: wsA, Root: "/srv/elsewhere", Template: "go-worker"})
	wantErr(t, err, workspace.CodeForbidden, workspace.ReasonRootNotAdmitted)
	nocheck := newRig(t, func(c *Config) { c.CheckRoot = nil })
	_, err = nocheck.p.Create(ctx, spec)
	wantErr(t, err, workspace.CodeForbidden, workspace.ReasonRootNotAdmitted)
}

func TestCreateRefusesADaemonThatIsNotRootlessAndAnImageThatCannotRun(t *testing.T) {
	ctx := context.Background()
	r := newRig(t, nil)
	r.d.rootless = false
	_, err := r.p.Create(ctx, spec)
	wantErr(t, err, workspace.CodeForbidden, workspace.ReasonDaemonNotRootless)
	if r.d.count("POST", "/containers/create") != 0 || r.d.count("POST", "/networks/create") != 0 || len(r.st.recs) != 0 {
		t.Fatal("a rootful daemon was used")
	}
	// the Bridge never pulls: a missing image is a closed reason, and no pull is sent
	m := newRig(t, nil)
	m.d.noImage = true
	_, err = m.p.Create(ctx, spec)
	wantErr(t, err, workspace.CodeUpstream, workspace.ReasonImage)
	if m.d.count("POST", "/images/create") != 0 || m.d.count("POST", "/containers/create") != 0 {
		t.Fatal("a pull or a create was sent for a missing image")
	}
	if strings.Contains(err.Error(), "SECRETREF") {
		t.Fatalf("the daemon's text leaked: %v", err)
	}
	// an image that would run as root, or as no declared user, or as a name, is refused
	for _, u := range []string{"", "0", "root", "0:0", "1000:0x", "ws", "-1"} {
		x := newRig(t, nil)
		x.d.imageUser = u
		_, err := x.p.Create(ctx, spec)
		wantErr(t, err, workspace.CodeUpstream, workspace.ReasonImage)
		if x.d.count("POST", "/containers/create") != 0 {
			t.Errorf("user %q: a container was created", u)
		}
	}
	// a numeric uid, with or without a group, is the user of the container
	y := newRig(t, nil)
	y.d.imageUser = "10001:10001"
	if _, err := y.p.Create(ctx, spec); err != nil {
		t.Fatal(err)
	}
	if got := y.d.containers["cirak-ws-"+string(wsA)].Body["User"]; got != "10001:10001" {
		t.Fatalf("user %v", got)
	}
}

func TestADaemonThatFailsGivesAClosedReasonAndNeverItsText(t *testing.T) {
	r := newRig(t, nil)
	r.d.failAll = true
	_, err := r.p.Create(context.Background(), spec)
	wantErr(t, err, workspace.CodeUpstream, workspace.ReasonUnavailable)
	if strings.Contains(err.Error(), "DAEMONSECRET") || strings.Contains(err.Error(), "overlay2") {
		t.Fatalf("the daemon's text leaked: %v", err)
	}
	// a daemon that is not there is the same refusal
	gone := newRig(t, func(c *Config) {})
	_ = os.Remove(gone.d.Socket)
	_, err = gone.p.Create(context.Background(), spec)
	wantErr(t, err, workspace.CodeUpstream, workspace.ReasonUnavailable)
}

func TestCreateWithACorruptStateFileRefusesBeforeTheDaemonIsTouched(t *testing.T) {
	r := newRig(t, nil)
	r.st.err = errors.New("workspaces.json is invalid")
	_, err := r.p.Create(context.Background(), spec)
	wantErr(t, err, workspace.CodeUpstream, workspace.ReasonUnavailable)
	if r.d.count("POST", "/containers/create") != 0 || r.d.count("POST", "/networks/create") != 0 {
		t.Fatal("a container or network was made without a readable state file")
	}
	// before the daemon is touched, and before the host is: no request at all, and no directory made
	if len(r.d.requests()) != 0 || len(r.fs.mkdirs) != 0 {
		t.Fatalf("a corrupt state file did not stop the create at once: %d requests, %d directories", len(r.d.requests()), len(r.fs.mkdirs))
	}
}

func TestCreateStopsAtTheWorkspaceCapAndAtTheDiskWatermark(t *testing.T) {
	ctx := context.Background()
	r := newRig(t, func(c *Config) { c.MaxWorkspaces = 1 })
	if _, err := r.p.Create(ctx, spec); err != nil {
		t.Fatal(err)
	}
	second := workspace.Spec{ID: wsB, Root: "/srv/work/proj", Template: "go-worker"}
	_, err := r.p.Create(ctx, second)
	wantErr(t, err, workspace.CodeUpstream, workspace.ReasonQuota)
	if r.d.containers["cirak-ws-"+string(wsB)] != nil {
		t.Fatal("a container was created past the cap")
	}
	w := newRig(t, nil)
	w.fs.fstype, w.fs.options, w.fs.free = "ext4", []string{"rw"}, 30<<30 // 20 GiB template: needs 40 GiB free
	_, err = w.p.Create(ctx, spec)
	wantErr(t, err, workspace.CodeUpstream, workspace.ReasonQuota)
	if w.d.count("POST", "/containers/create") != 0 || len(w.st.recs) != 0 {
		t.Fatal("a workspace was made on a file system under the watermark")
	}
}

func TestStartAndStopDriveTheContainerAndTheRecord(t *testing.T) {
	ctx := context.Background()
	r := newRig(t, nil)
	if _, err := r.p.Create(ctx, spec); err != nil {
		t.Fatal(err)
	}
	if err := r.p.Start(ctx, wsA); err != nil {
		t.Fatal(err)
	}
	if st, _ := r.p.Status(ctx, wsA); st != workspace.StatusRunning || r.st.recs[wsA].Status != workspace.StatusRunning {
		t.Fatalf("status %s, record %s", st, r.st.recs[wsA].Status)
	}
	if err := r.p.Start(ctx, wsA); err != nil {
		t.Fatalf("a second start (the daemon answers not modified): %v", err)
	}
	if err := r.p.Stop(ctx, wsA); err != nil {
		t.Fatal(err)
	}
	if st, _ := r.p.Status(ctx, wsA); st != workspace.StatusStopped || r.st.recs[wsA].Status != workspace.StatusStopped {
		t.Fatalf("status %s, record %s", st, r.st.recs[wsA].Status)
	}
	if err := r.p.Stop(ctx, wsA); err != nil {
		t.Fatalf("a second stop: %v", err)
	}
	if r.d.count("DELETE", "") != 0 {
		t.Fatal("a delete was sent")
	}
	// the watermark also guards Start
	r.fs.fstype, r.fs.options, r.fs.free = "ext4", []string{"rw"}, 1<<30
	wantErr(t, r.p.Start(ctx, wsA), workspace.CodeUpstream, workspace.ReasonQuota)
}

// An acting provider refuses an unknown ID (review #1140 P3-3, DQ-G); Status of a never-created ID reads unknown.
func TestAnActingProviderRefusesAnUnknownID(t *testing.T) {
	ctx := context.Background()
	r := newRig(t, nil)
	wantErr(t, r.p.Start(ctx, wsB), workspace.CodeForbidden, workspace.ReasonUnknown)
	wantErr(t, r.p.Stop(ctx, wsB), workspace.CodeForbidden, workspace.ReasonUnknown)
	wantErr(t, r.p.Start(ctx, "ws_x"), workspace.CodeInvalid, workspace.ReasonInvalidSpec)
	if st, err := r.p.Status(ctx, wsB); err != nil || st != workspace.StatusUnknown {
		t.Fatalf("status of an unknown ID: %s %v", st, err)
	}
	if len(r.d.requests()) != 0 {
		t.Fatalf("the daemon was called for an unknown ID: %v", r.d.requests())
	}
}

func TestStatusReadsTheContainerAndNeverBelievesAStaleRecord(t *testing.T) {
	ctx := context.Background()
	r := newRig(t, nil)
	if _, err := r.p.Create(ctx, spec); err != nil {
		t.Fatal(err)
	}
	name := "cirak-ws-" + string(wsA)
	for state, want := range map[string]workspace.Status{"created": workspace.StatusStopped, "running": workspace.StatusRunning, "restarting": workspace.StatusRunning, "paused": workspace.StatusRunning, "exited": workspace.StatusStopped, "dead": workspace.StatusFailed, "removing": workspace.StatusFailed, "weird": workspace.StatusUnknown} {
		r.d.setState(name, state)
		if got, err := r.p.Status(ctx, wsA); err != nil || got != want {
			t.Errorf("container %s: %s %v, want %s", state, got, err, want)
		}
	}
	delete(r.d.containers, name)
	if got, err := r.p.Status(ctx, wsA); err != nil || got != workspace.StatusFailed {
		t.Errorf("a container that vanished: %s %v", got, err)
	}
}

// List matches only this Bridge's containers; a container with the label that the state file does not know is reported as an orphan and never deleted.
func TestListFiltersByLabelsAndReportsAnOrphanWithoutDeletingIt(t *testing.T) {
	ctx := context.Background()
	r := newRig(t, nil)
	if _, err := r.p.Create(ctx, spec); err != nil {
		t.Fatal(err)
	}
	r.d.plant("cirak-ws-"+string(wsB), string(wsB), bridg, "running")                                                 // ours, unknown to workspaces.json: an orphan
	r.d.plant("cirak-ws-ws_cccccccccccccccccccccccccc", "ws_cccccccccccccccccccccccccc", "another-bridge", "running") // another Bridge's
	r.d.plant("somebody-elses", "", "", "running")                                                                    // not ours at all
	got, err := r.p.List(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].ID != wsA || got[1].ID != wsB {
		t.Fatalf("list %+v", got)
	}
	if got[0].Orphaned || got[0].Status != workspace.StatusStopped {
		t.Errorf("the known workspace: %+v", got[0])
	}
	if !got[1].Orphaned || got[1].Status != workspace.StatusUnknown {
		t.Errorf("the orphan: %+v", got[1])
	}
	// the daemon was asked with the bridge label as a filter, and nothing was deleted or stopped
	var q string
	for _, x := range r.d.requests() {
		if x.Method == "GET" && strings.HasSuffix(x.Path, "/containers/json") {
			q = x.Query
		}
	}
	if !strings.Contains(q, "cirak.bridge%3Dbridge-1") && !strings.Contains(q, "cirak.bridge=bridge-1") {
		t.Fatalf("the list query has no bridge label filter: %q", q)
	}
	if r.d.count("DELETE", "") != 0 || r.d.count("POST", "/stop") != 0 || r.d.containers["cirak-ws-"+string(wsB)] == nil {
		t.Fatal("an orphan was touched")
	}
}

// What W2 does not build is refused with the closed reason, never half-done.
func TestWhatLaterSlicesBuildIsRefused(t *testing.T) {
	ctx := context.Background()
	r := newRig(t, nil)
	if _, err := r.p.Archive(ctx, wsA, nil); err == nil {
		t.Error("archive")
	}
	wantErr(t, r.p.Delete(ctx, wsA, workspace.Receipt{ID: wsA}), workspace.CodeForbidden, workspace.ReasonNotBuilt)
	_, err := r.p.OpenCode(ctx, wsA)
	wantErr(t, err, workspace.CodeForbidden, workspace.ReasonNotBuilt)
	_, err = r.p.ClaudeSpawner(wsA)
	wantErr(t, err, workspace.CodeForbidden, workspace.ReasonNotBuilt)
	wantErr(t, mustErr(r.p.Archive(ctx, wsA, nil)), workspace.CodeForbidden, workspace.ReasonNotBuilt)
	if r.p.Kind() != "docker" {
		t.Fatal(r.p.Kind())
	}
	if len(r.d.requests()) != 0 {
		t.Fatalf("the daemon was called: %v", r.d.requests())
	}
}

func mustErr(_ workspace.Receipt, err error) error { return err }

func TestEveryCallStopsOnAnEndedContext(t *testing.T) {
	r := newRig(t, nil)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := r.p.Create(ctx, spec); !errors.Is(err, context.Canceled) {
		t.Fatalf("create: %v", err)
	}
	if err := r.p.Start(ctx, wsA); !errors.Is(err, context.Canceled) {
		t.Fatalf("start: %v", err)
	}
	if _, err := r.p.List(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("list: %v", err)
	}
	if len(r.d.requests()) != 0 {
		t.Fatal("the daemon was called")
	}
}

func TestNewValidatesItsConfigurationAndTheSocketAtStart(t *testing.T) {
	d := newFakeDaemon(t)
	f := newFakeFS()
	f.files[filepath.Dir(d.Socket)] = FileInfo{Mode: os.ModeDir | 0o700, UID: 1005, GID: 1005}
	f.files[d.Socket] = FileInfo{Mode: os.ModeSocket | 0o660, UID: 0, GID: 0} // root-owned: refused at construction
	ts, _ := workspace.ParseTemplates([]byte(`{"formatVersion":1,"templates":{}}`))
	base := Config{Socket: d.Socket, BridgeID: bridg, StateDir: state, Group: "cirak-wsx", BridgeUID: 1000, BridgeGID: 1000, Templates: ts, Registry: workspace.NewRegistry(&memState{}), MaxWorkspaces: 8, FS: f}
	_, err := New(base)
	wantErr(t, err, workspace.CodeForbidden, workspace.ReasonDaemonSocket)
	f.files[d.Socket] = FileInfo{Mode: os.ModeSocket | 0o660, UID: 1005, GID: 2000}
	if _, err := New(base); err != nil {
		t.Fatalf("a good configuration: %v", err)
	}
	for name, mod := range map[string]func(*Config){
		"a bridge id with a space":  func(c *Config) { c.BridgeID = "a b" },
		"an empty bridge id":        func(c *Config) { c.BridgeID = "" },
		"a relative state dir":      func(c *Config) { c.StateDir = "ws" },
		"no registry":               func(c *Config) { c.Registry = nil },
		"no templates":              func(c *Config) { c.Templates = nil },
		"no file system":            func(c *Config) { c.FS = nil },
		"a zero workspace cap":      func(c *Config) { c.MaxWorkspaces = 0 },
		"a group name with a slash": func(c *Config) { c.Group = "a/b" },
		"the Bridge's own uid is 0": func(c *Config) { c.BridgeUID = 0 },
	} {
		c := base
		mod(&c)
		if _, err := New(c); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

// ---- guards ---------------------------------------------------------------------------------------------------------------------------------------------------------

// W2 never deletes (W6 does, with a receipt) and uses no Docker SDK: the package names no DELETE, no image pull, no exec, no volume and imports nothing of Docker.
func TestTheDockerPackageHasNoDeletePullExecOrSDK(t *testing.T) {
	files, _ := filepath.Glob("*.go")
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		b, _ := os.ReadFile(f)
		s := string(b)
		for _, bad := range []string{"MethodDelete", `"DELETE"`, "/images/create", "/exec", "/volumes", "/containers/prune", "/kill", "github.com/docker", "github.com/moby", "os/exec", "/var/run/docker.sock\", "} {
			if strings.Contains(s, bad) && !(f == "socket.go" && strings.HasPrefix(bad, "/var/run")) {
				t.Errorf("%s names %q", f, bad)
			}
		}
	}
}

func TestTheProviderIsAProvider(t *testing.T) {
	var _ workspace.Provider = (*Provider)(nil)
	_ = time.Second
}

// The ADR and CONTRACTS say what W2 built, what it did not, what the startup checks refuse and the questions it leaves open.
func TestADR038AsBuiltW2AndTheContractNameWhatIsBuiltAndWhatIsOpen(t *testing.T) {
	a, err := os.ReadFile("../../../docs/adr/ADR-038-workspace-providers.md")
	if err != nil {
		t.Fatal(err)
	}
	s := string(a)
	i := strings.Index(s, "**As built (W2, task #1160).**")
	if i < 0 {
		t.Fatal("ADR-038 lacks the W2 as-built note")
	}
	note := s[i:]
	if j := strings.Index(note, "\n## "); j >= 0 {
		note = note[:j]
	}
	for _, want := range []string{"fake daemon", "no Docker SDK", "`v1.41`", "never deletes", "no `DELETE`", "`CheckSocket`", "`name=rootless`", "never the Bridge's primary group", "2770", "`DiskBound`",
		"watermark", "H1", "refused while the OpenCode server runs as the Bridge's own uid", "state_dir", "inside the other", "not used by the Bridge yet", "orphan", "UNVERIFIED",
		"DESIGN-QUESTIONs", "`no-new-privileges`", "`SecretPath`", "`cirak.bridge`", "`disk_quota`", "Archive", "`provider_not_built`"} {
		if !strings.Contains(note, want) {
			t.Errorf("the W2 note lacks %q", want)
		}
	}
	c, err := os.ReadFile("../../../docs/CONTRACTS.md")
	if err != nil {
		t.Fatal(err)
	}
	k := strings.Index(string(c), "### ADR-038 W2: the Docker provider")
	if k < 0 {
		t.Fatal("CONTRACTS lacks the W2 section")
	}
	sec := string(c)[k:]
	if e := strings.Index(sec[3:], "\n### "); e >= 0 {
		sec = sec[:e+3]
	}
	for _, want := range []string{"fake daemon", "never deletes", "a root-owned socket", "the Bridge's own uid", "exactly the flags of section 7.3", "`List` matches only", "orphan", "UNVERIFIED"} {
		if !strings.Contains(sec, want) {
			t.Errorf("the CONTRACTS W2 section lacks %q", want)
		}
	}
}
