package docker

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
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
	proof       *FileInfo         // D256: what the host says of the file the container's user made to prove a stated uid map (nil: there is none)
	written     map[string][]byte // D133: what WriteFile was given, by path
	files       map[string]FileInfo
	free        uint64
	fstype      string
	options     []string
	chmods      []string
	setACLs     []string // every SetACL call, def lists marked with a trailing "/default"
	mkdirs      []string
	removed     []string // RemoveAll calls (W6)
	removeErr   error
	removeErrAt string           // when set, removeErr is the answer for this path only (FIX-2270: the recheck's scratch directory is removed before the agent's)
	lstatErr    map[string]error // a path whose Lstat fails with this error (W6: an error that is not "does not exist")
	setACLErr   map[string]error // a path whose SetACL fails with this error (the Claude seed's file shape)
	aclErr      error            // ACLSupported's answer
	tree        map[string]int64 // TreeBytes' answers by path (HOME-CACHE); a path not here is empty
	cleared     []string         // ClearDir calls
	clearErr    error
	clearOnce   bool  // WS-CLEAN: clearErr answers the first ClearDir only (the Bridge's own removal fails, the one after the cleaner works)
	removeOnce  bool  // WS-CLEAN: removeErr answers the first RemoveAll only
	noTree      bool  // the file system has no TreeBytes answer (an error): the cache check is then not made
	treeErr     error // TreeBytes' error WITH the sum so far (a directory it could not read)
}

// idDirInfo is `<state>/<id>` as PinDirs leaves it: the Bridge's, 0710, exactly the daemon's search entry.
func idDirInfo() FileInfo {
	return FileInfo{Mode: os.ModeDir | 0o710, UID: 1000, GID: 1000, Access: TraverseACL(1005)}
}

// stateDirInfo is the state directory as the operator makes it (the runbook's setfacl line): the Bridge's, 0710, exactly the daemon's search entry.
func stateDirInfo() FileInfo {
	return FileInfo{Mode: os.ModeDir | 0o710, UID: 1000, GID: 1000, Access: TraverseACL(1005)}
}

func newFakeFS() *fakeFS {
	f := &fakeFS{
		files: map[string]FileInfo{state: stateDirInfo()},
		free:  200 << 30, fstype: "xfs", options: []string{"rw", "prjquota"},
	}
	f.socket("/run/user/1005/docker.sock", 1005)
	return f
}

// socket puts a socket of that owner in the tree: its directory is the owner's (0700) and every ancestor is root's (0755), as on a host.
func (f *fakeFS) socket(path string, owner uint32) {
	f.files[path] = FileInfo{Mode: os.ModeSocket | 0o660, UID: owner, GID: owner, Access: SocketACL(1000)}
	dir := filepath.Dir(path)
	f.files[dir] = FileInfo{Mode: os.ModeDir | 0o710, UID: owner, GID: owner, Access: SocketDirACL(1000)}
	for d := filepath.Dir(dir); ; d = filepath.Dir(d) {
		f.files[d] = FileInfo{Mode: os.ModeDir | 0o755, UID: 0, GID: 0}
		if d == "/" {
			break
		}
	}
}
func (f *fakeFS) Lstat(p string) (FileInfo, error) {
	if strings.Contains(p, "/work/.cirak-uid-proof-") {
		if f.proof == nil {
			return FileInfo{}, os.ErrNotExist
		}
		return *f.proof, nil
	}
	if e, ok := f.lstatErr[p]; ok {
		return FileInfo{}, e
	}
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
func (f *fakeFS) WriteFile(p string, data []byte, _ os.FileMode) error {
	if f.written == nil {
		f.written = map[string][]byte{}
	}
	f.written[p] = append([]byte(nil), data...)
	return nil
}
func (f *fakeFS) CreateFile(p string, perm os.FileMode) error {
	if _, ok := f.files[p]; ok {
		return os.ErrExist
	}
	f.files[p] = FileInfo{Mode: perm, UID: 1000, GID: 1000}
	return nil
}
func (f *fakeFS) SetACL(p string, def bool, a ACL) error {
	if def {
		f.setACLs = append(f.setACLs, p+"/default")
	} else {
		f.setACLs = append(f.setACLs, p)
	}
	if err := f.setACLErr[p]; err != nil {
		return err
	}
	i, ok := f.files[p]
	if !ok { // a path the rigs wrote for real (the profile and seed writers): the Bridge's file, as a real write leaves it
		i = FileInfo{Mode: 0o600, UID: 1000, GID: 1000, Nlink: 1}
	}
	if def {
		i.Default = a
	} else {
		i.Access = a
		for _, e := range a { // the file system moves the mode's group bits to the mask
			if e.Tag == ACLMask {
				i.Mode = i.Mode&^0o070 | os.FileMode(e.Perm)<<3
			}
		}
	}
	f.files[p] = i
	return nil
}
func (f *fakeFS) ACLSupported(string) error { return f.aclErr }
func (f *fakeFS) TreeBytes(_ context.Context, p string, limit int64) (int64, error) {
	if f.noTree {
		return 0, errors.New("no")
	}
	return f.tree[p], f.treeErr
}
func (f *fakeFS) ClearDir(p string) error {
	f.cleared = append(f.cleared, p)
	err := f.clearErr
	if f.clearOnce {
		f.clearErr = nil
	}
	return err
}
func (f *fakeFS) RemoveAll(p string) error {
	f.removed = append(f.removed, p)
	if f.removeErr != nil && (f.removeErrAt == "" || f.removeErrAt == p) { // a removal that failed left the tree (WS-CLEAN: the cleaner then finds the directories it is to empty)
		err := f.removeErr
		if f.removeOnce {
			f.removeErr = nil
		}
		return err
	}
	for k := range f.files {
		if k == p || strings.HasPrefix(k, p+"/") {
			delete(f.files, k)
		}
	}
	return nil
}
func (f *fakeFS) Chmod(p string, m os.FileMode) error {
	f.chmods = append(f.chmods, p)
	i := f.files[p]
	i.Mode = i.Mode&os.ModeType | m&^os.ModeType | m&(os.ModeSetgid|os.ModeSetuid|os.ModeSticky)
	f.files[p] = i
	return nil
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
	b := BuildBody(goTemplate(t), wsA, bridg, state, "10001", secret, "")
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
		"Labels": map[string]any{"cirak.workspace": string(wsA), "cirak.bridge": bridg, LabelBody: strconv.Itoa(BodyRevision)},
		"Env":    anyStrs(CacheEnv()), // HOME-CACHE (D124): the closed list of the cache's environment and nothing else
		"HostConfig": map[string]any{
			"NetworkMode": "cirak-ws-" + string(wsA), "CapDrop": []any{"ALL"}, "ReadonlyRootfs": true, "Tmpfs": map[string]any{"/tmp": "rw,exec,nosuid,nodev,size=1g"},
			"PidsLimit": float64(1024), "Memory": float64(4096 << 20), "MemorySwap": float64(4096 << 20), "NanoCpus": float64(2e9), "RestartPolicy": map[string]any{"Name": "no"},
			"Mounts": []any{
				map[string]any{"Type": "bind", "Source": state + "/" + string(wsA) + "/work", "Target": "/work"},
				map[string]any{"Type": "bind", "Source": state + "/" + string(wsA) + "/claude", "Target": "/home/ws/.claude"},
				map[string]any{"Type": "bind", "Source": state + "/" + string(wsA) + "/claude/settings.json", "Target": "/home/ws/.claude/settings.json", "ReadOnly": true},
				map[string]any{"Type": "bind", "Source": state + "/" + string(wsA) + "/claude/gitconfig", "Target": "/home/ws/.claude/gitconfig", "ReadOnly": true}, // D133
				map[string]any{"Type": "bind", "Source": state + "/" + string(wsA) + "/cache", "Target": "/home/ws/.cache"},                                         // HOME-CACHE
				map[string]any{"Type": "bind", "Source": state + "/" + string(wsA) + "/opencode.password", "Target": "/run/secrets/opencode", "ReadOnly": true},
			},
		},
	}
	if g, w := mustJSON(got), mustJSON(want); g != w {
		t.Fatalf("body\n got %s\nwant %s", g, w)
	}
	// without a secret file (W3 makes it) there is no secret mount: five mounts (the cache and the git configuration are two), nothing else changes
	no := bodyJSON(t, "")
	if m := no["HostConfig"].(map[string]any)["Mounts"].([]any); len(m) != 5 {
		t.Fatalf("mounts without a secret: %d", len(m))
	}
}

func anyStrs(in []string) []any {
	out := make([]any, len(in))
	for i, s := range in {
		out[i] = s
	}
	return out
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
			`"Devices"`, `"DeviceCgroupRules"`, `"CapAdd"`, `"Binds"`, `"Sysctls"`, `"SecurityOpt"`, `"Cgroup"`, `"Links"`, `"VolumesFrom"`, `docker.sock`, `/var/run`, `"Volumes"`, `"Cmd"`, `"Entrypoint"`,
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
	b := BuildBody(big, wsA, bridg, state, "10001", "", "")
	hc := mustJSON(b)
	for _, want := range []string{`"PidsLimit":4096`, `"NanoCpus":8000000000`, `"Memory":34359738368`, `"MemorySwap":34359738368`} {
		if !strings.Contains(hc, want) {
			t.Errorf("the body lacks %s: %s", want, hc)
		}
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
	mu      sync.Mutex // the provider's starts run at once in some tests (FIX-2022): the map is not touched by two of them together
	recs    map[workspace.ID]workspace.Record
	err     error
	putHook func(workspace.Record) // called before a Put is stored, outside the lock (a test holds a start at the point where its record becomes running)
}

func (m *memState) Records(context.Context) ([]workspace.Record, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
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
	if h := m.putHook; h != nil {
		h(r)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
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
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.err != nil {
		return m.err
	}
	delete(m.recs, id)
	return nil
}

type rig struct {
	d           *fakeDaemon
	fs          *fakeFS
	st          *memState
	p           *Provider
	refusedWant int64
}

func newRig(t *testing.T, mod func(*Config)) *rig {
	t.Helper()
	d := newFakeDaemon(t)
	d.ImageStays = true // these fixtures have no Cirak part and no OpenCode: the image's own command is what stays up (IDLE-MAIN: a Debian image's would not)
	f := newFakeFS()
	f.socket(d.Socket, 1005)
	ts, err := workspace.ParseTemplates([]byte(`{"formatVersion":1,"templates":{"go-worker":{"image":"` + image + `","harnesses":["opencode"],"cpus":2,"memory_mib":4096,"pids":1024,"disk_gib":20}}}`))
	if err != nil {
		t.Fatal(err)
	}
	st := &memState{}
	cfg := Config{
		UIDMap: testUIDMap, Socket: d.Socket, BridgeID: bridg, StateDir: state, BridgeUID: 1000, Templates: ts, Registry: workspace.NewRegistry(st),
		CheckRoot: func(_ context.Context, r string) error {
			if r == "/srv/work/proj" {
				return nil
			}
			return errors.New("no")
		},
		MaxWorkspaces: 8, FS: f, Peer: func(net.Conn) (uint32, error) { return 1005, nil },
	}
	if mod != nil {
		mod(&cfg)
	}
	p, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	r := &rig{d: d, fs: f, st: st, p: p}
	// F1: a provider never even ASKS for a call that is not allowed, so the engine refused none (a test that provokes refusals says how many)
	t.Cleanup(func() {
		if got := p.RefusedCalls(); got != r.refusedWant {
			t.Errorf("the allowlist refused %d calls, want %d: the provider asked for a call it must not make", got, r.refusedWant)
		}
	})
	return r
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
	for _, q := range r.d.Requests() {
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
	if r.d.Count("POST", "/start") != 0 || r.d.Count("DELETE", "") != 0 || r.d.Count("POST", "/images/create") != 0 {
		t.Fatalf("a start, a delete or a pull was sent: %v", r.d.Requests())
	}
	net := r.d.Networks["cirak-ws-"+string(wsA)]
	_, dup := net["CheckDuplicate"] // deprecated by v1.44: a daemon of Docker 25 and later refuses a duplicate name whatever it says (task #1755)
	if net == nil || net["Internal"] != true || dup {
		t.Fatalf("the network %v: it must be internal", net)
	}
	c := r.d.Containers["cirak-ws-"+string(wsA)]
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
	n := len(r.d.Requests())
	again, err := r.p.Create(ctx, spec)
	if err != nil || again != first {
		t.Fatalf("a second create: %+v %v", again, err)
	}
	if len(r.d.Requests()) != n {
		t.Fatalf("an idempotent create called the daemon again: %d requests more", len(r.d.Requests())-n)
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
		if len(r.d.Requests()) != 0 || len(r.st.recs) != 0 {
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
	r.d.Rootless = false
	_, err := r.p.Create(ctx, spec)
	wantErr(t, err, workspace.CodeForbidden, workspace.ReasonDaemonNotRootless)
	if r.d.Count("POST", "/containers/create") != 0 || r.d.Count("POST", "/networks/create") != 0 || len(r.st.recs) != 0 {
		t.Fatal("a rootful daemon was used")
	}
	// the Bridge never pulls: a missing image is a closed reason, and no pull is sent
	m := newRig(t, nil)
	m.d.NoImage = true
	_, err = m.p.Create(ctx, spec)
	wantErr(t, err, workspace.CodeUpstream, workspace.ReasonImage)
	if m.d.Count("POST", "/images/create") != 0 || m.d.Count("POST", "/containers/create") != 0 {
		t.Fatal("a pull or a create was sent for a missing image")
	}
	if strings.Contains(err.Error(), "SECRETREF") {
		t.Fatalf("the daemon's text leaked: %v", err)
	}
	// an image that would run as root, or as no declared user, or as a name, is refused
	for _, u := range []string{"", "0", "root", "0:0", "1000:0x", "ws", "-1"} {
		x := newRig(t, nil)
		x.d.ImageUser = u
		_, err := x.p.Create(ctx, spec)
		wantErr(t, err, workspace.CodeUpstream, workspace.ReasonImageRoot)
		if x.d.Count("POST", "/containers/create") != 0 {
			t.Errorf("user %q: a container was created", u)
		}
	}
	// a numeric uid, with or without a group, is the user of the container
	y := newRig(t, nil)
	y.d.ImageUser = "10001:10001"
	if _, err := y.p.Create(ctx, spec); err != nil {
		t.Fatal(err)
	}
	if got := y.d.Containers["cirak-ws-"+string(wsA)].Body["User"]; got != "10001:10001" {
		t.Fatalf("user %v", got)
	}
}

func TestADaemonThatFailsGivesAClosedReasonAndNeverItsText(t *testing.T) {
	r := newRig(t, nil)
	r.d.FailAll = true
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
	if r.d.Count("POST", "/containers/create") != 0 || r.d.Count("POST", "/networks/create") != 0 {
		t.Fatal("a container or network was made without a readable state file")
	}
	// before the daemon is touched, and before the host is: no request at all, and no directory made
	if len(r.d.Requests()) != 0 || len(r.fs.mkdirs) != 0 {
		t.Fatalf("a corrupt state file did not stop the create at once: %d requests, %d directories", len(r.d.Requests()), len(r.fs.mkdirs))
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
	if r.d.Containers["cirak-ws-"+string(wsB)] != nil {
		t.Fatal("a container was created past the cap")
	}
	w := newRig(t, nil)
	w.fs.fstype, w.fs.options, w.fs.free = "ext4", []string{"rw"}, 30<<30 // 20 GiB template: needs 40 GiB free
	_, err = w.p.Create(ctx, spec)
	wantErr(t, err, workspace.CodeUpstream, workspace.ReasonQuota)
	if w.d.Count("POST", "/containers/create") != 0 || len(w.st.recs) != 0 {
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
	if r.d.Count("DELETE", "") != 0 {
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
	if len(r.d.Requests()) != 0 {
		t.Fatalf("the daemon was called for an unknown ID: %v", r.d.Requests())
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
		r.d.SetState(name, state)
		if got, err := r.p.Status(ctx, wsA); err != nil || got != want {
			t.Errorf("container %s: %s %v, want %s", state, got, err, want)
		}
	}
	delete(r.d.Containers, name)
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
	r.d.Plant("cirak-ws-"+string(wsB), string(wsB), bridg, "running")                                                 // ours, unknown to workspaces.json: an orphan
	r.d.Plant("cirak-ws-ws_cccccccccccccccccccccccccc", "ws_cccccccccccccccccccccccccc", "another-bridge", "running") // another Bridge's
	r.d.Plant("somebody-elses", "", "", "running")                                                                    // not ours at all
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
	for _, x := range r.d.Requests() {
		if x.Method == "GET" && strings.HasSuffix(x.Path, "/containers/json") {
			q = x.Query
		}
	}
	if !strings.Contains(q, "cirak.bridge%3Dbridge-1") && !strings.Contains(q, "cirak.bridge=bridge-1") {
		t.Fatalf("the list query has no bridge label filter: %q", q)
	}
	if r.d.Count("DELETE", "") != 0 || r.d.Count("POST", "/stop") != 0 || r.d.Containers["cirak-ws-"+string(wsB)] == nil {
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
	wantErr(t, r.p.Delete(ctx, wsA, workspace.Receipt{ID: wsA}), workspace.CodeForbidden, workspace.ReasonDeleteOff) // W6: delete is built and off unless the operator turned it on
	_, err := r.p.OpenCode(ctx, wsA)
	wantErr(t, err, workspace.CodeForbidden, workspace.ReasonOpenCodeNotWired)
	// W4 builds the spawner: for a workspace the registry does not know it is refused (TestTheSpawnerIsRefusedWithoutARunCap: and without a run cap)
	_, err = r.p.ClaudeSpawner(wsA)
	wantErr(t, err, workspace.CodeForbidden, workspace.ReasonUnknown)
	wantErr(t, mustErr(r.p.Archive(ctx, wsA, nil)), workspace.CodeForbidden, workspace.ReasonNotBuilt)
	if r.p.Kind() != "docker" {
		t.Fatal(r.p.Kind())
	}
	if len(r.d.Requests()) != 0 {
		t.Fatalf("the daemon was called: %v", r.d.Requests())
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
	if len(r.d.Requests()) != 0 {
		t.Fatal("the daemon was called")
	}
}

func TestNewValidatesItsConfigurationAndTheSocketAtStart(t *testing.T) {
	d := newFakeDaemon(t)
	f := newFakeFS()
	f.socket(d.Socket, 1005)
	f.files[d.Socket] = FileInfo{Mode: os.ModeSocket | 0o660, UID: 0, GID: 0} // root-owned: refused at construction
	ts, _ := workspace.ParseTemplates([]byte(`{"formatVersion":1,"templates":{}}`))
	base := Config{Socket: d.Socket, BridgeID: bridg, StateDir: state, BridgeUID: 1000, Templates: ts, Registry: workspace.NewRegistry(&memState{}), MaxWorkspaces: 8, FS: f}
	_, err := New(base)
	wantErr(t, err, workspace.CodeForbidden, workspace.ReasonDaemonSocket)
	f.socket(d.Socket, 1005)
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
		// W4 (ADR-038 U4): exec exists in engine.go alone, as exactly its three calls (create, start, inspect); nothing resizes or kills one
		if f == "filter.go" { // DOCKER-1: the filter names the calls it ADMITS (exec, a DELETE); it sends none of its own but two reads: the inspect of a container's mounts at start and GET /info for its identity answer (DF-2)
			if strings.Count(s, "http.NewRequest") != 2 || !strings.Contains(s, `"http://daemon/containers/"+name+"/json", nil`) || !strings.Contains(s, `"http://daemon/info", nil`) {
				t.Errorf("filter.go sends calls of its own beyond the inspect at start and the identity answer's GET /info")
			}
		}
		if f != "engine.go" && f != "filter.go" && strings.Contains(s, "/exec") {
			t.Errorf("%s names an exec call", f)
		}
		if f == "engine.go" && (strings.Count(s, `"/exec/"`) != 2 || strings.Count(s, `"/exec"`) != 1 || strings.Contains(s, "/resize")) {
			t.Errorf("engine.go names exec calls other than its three")
		}
		// W6: removal exists in engine.go alone, as exactly its two calls (a workspace's container, a workspace's network), never forced and never with a volume
		if f != "engine.go" && f != "filter.go" && (strings.Contains(s, "MethodDelete") || strings.Contains(s, `"DELETE"`)) {
			t.Errorf("%s names a DELETE", f)
		}
		if f == "engine.go" && (strings.Count(s, "http.MethodDelete") != 2 || regexp.MustCompile(`force=|\bforce\b|v=1|"v"`).MatchString(strings.ReplaceAll(s, "enforces", ""))) {
			t.Errorf("engine.go names DELETE calls other than its two, or a force or a volume")
		}
		for _, bad := range []string{"/images/create", "/volumes", "/containers/prune", "/kill", "github.com/docker", "github.com/moby", "os/exec", "/var/run/docker.sock\", "} {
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
	for _, want := range []string{"fake daemon", "no Docker SDK", "`v1.44`", "never deletes", "no `DELETE`", "`CheckSocket`", "`name=rootless`", "never the Bridge's primary group", "2770", "`DiskBound`",
		"watermark", "H1", "refused while the OpenCode server runs as the Bridge's own uid", "state_dir", "inside the other", "not used by the Bridge yet", "orphan", "UNVERIFIED",
		"DESIGN-QUESTIONs", "`no-new-privileges`", "`SecretPath`", "`cirak.bridge`", "`disk_quota`", "Archive", "`provider_not_built`",
		// review #1162 (task #1163)
		"allowlist", "`SO_PEERCRED`", "every new connection", "any ancestor", "`SecretInside`", "by its (sanitized) name", "links of the existing part"} {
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
	for _, want := range []string{"fake daemon", "never deletes", "a root-owned socket", "the Bridge's own uid", "exactly the flags of section 7.3", "`List` matches only", "orphan", "UNVERIFIED",
		"allowlist", "every new connection", "any ancestor", "inside `<state_dir>/<id>/`", "by its name"} {
		if !strings.Contains(sec, want) {
			t.Errorf("the CONTRACTS W2 section lacks %q", want)
		}
	}
}

// ================================================================================================================================================================
// Review #1162 (the security review of W2): F1 to F5.
// ================================================================================================================================================================

// ---- F1: the engine sends only what section 7 needs ------------------------------------------------------------------------------------------------------------

func TestTheAllowlistIsExactlyTheCallsOfSection7(t *testing.T) {
	ok := []struct{ m, p string }{
		{"GET", "/info"}, {"GET", "/images/registry.example/cirak-ws-go@sha256:" + strings.Repeat("a", 64) + "/json"}, {"GET", "/images/localhost:5000/a/b@sha256:" + strings.Repeat("0", 64) + "/json"},
		{"POST", "/networks/create"}, {"POST", "/containers/create"},
		{"POST", "/containers/cirak-ws-" + string(wsA) + "/start"}, {"POST", "/containers/cirak-ws-" + string(wsA) + "/stop"},
		{"GET", "/containers/json"}, {"GET", "/containers/cirak-ws-" + string(wsA) + "/json"}, {"GET", "/networks/cirak-ws-" + string(wsA)},
		// W6: the two removals, a workspace's own container (harness or proxy) and network (workspace or egress), nothing else
		{"DELETE", "/containers/cirak-ws-" + string(wsA)}, {"DELETE", "/containers/cirak-px-" + string(wsA)}, {"DELETE", "/networks/cirak-ws-" + string(wsA)}, {"DELETE", "/networks/cirak-eg-" + string(wsA)},
		// WS-CLEAN: the cleaner's start, stop, inspect and remove
		{"POST", "/containers/cirak-clean-" + string(wsA) + "/start"}, {"POST", "/containers/cirak-clean-" + string(wsA) + "/stop"}, {"GET", "/containers/cirak-clean-" + string(wsA) + "/json"},
		{"DELETE", "/containers/cirak-clean-" + string(wsA)},
		// WS-UPGRADE slice 2: the harness container's three names: inspect and remove of the transitional two, and the rename between the three
		{"GET", "/containers/cirak-ws-" + string(wsA) + "-new/json"}, {"GET", "/containers/cirak-ws-" + string(wsA) + "-old/json"},
		{"DELETE", "/containers/cirak-ws-" + string(wsA) + "-new"}, {"DELETE", "/containers/cirak-ws-" + string(wsA) + "-old"},
		{"POST", "/containers/cirak-ws-" + string(wsA) + "/rename"}, {"POST", "/containers/cirak-ws-" + string(wsA) + "-new/rename"}, {"POST", "/containers/cirak-ws-" + string(wsA) + "-old/rename"},
		// LIMITS-2: the update (its body and query are bound in the engine's call) and the one-shot stats of the harness container
		{"POST", "/containers/cirak-ws-" + string(wsA) + "/update"}, {"GET", "/containers/cirak-ws-" + string(wsA) + "/stats"},
	}
	for _, c := range ok {
		if !allowed(c.m, c.p) {
			t.Errorf("%s %s is a call of section 7 and was refused", c.m, c.p)
		}
	}
	bad := []struct{ m, p string }{
		{"POST", "/networks/prune"}, {"POST", "/images/prune"}, {"POST", "/containers/prune"}, {"POST", "/build/prune"}, {"POST", "/volumes/prune"}, {"POST", "/system/prune"},
		{"DELETE", "/networks/cirak-px-" + string(wsA)}, {"DELETE", "/containers/cirak-eg-" + string(wsA)}, {"DELETE", "/networks/cirak-ws-" + string(wsA) + "/"}, {"DELETE", "/containers/cirak-ws-" + string(wsA) + "/json"}, {"DELETE", "/containers/x"}, {"DELETE", "/networks/x"}, {"DELETE", "/images/x"}, {"DELETE", "/volumes/x"}, {"delete", "/containers/cirak-ws-" + string(wsA)}, {"DELETE", "/info"},
		{"POST", "/containers/cirak-ws-" + string(wsA) + "/kill"}, {"POST", "/containers/cirak-ws-" + string(wsA) + "/restart"},
		// LIMITS-2: the update and the stats are the harness container's own, under its own name only
		{"POST", "/containers/cirak-px-" + string(wsA) + "/update"}, {"POST", "/containers/cirak-clean-" + string(wsA) + "/update"}, {"POST", "/containers/cirak-ws-" + string(wsA) + "-new/update"},
		{"POST", "/containers/cirak-ws-" + string(wsA) + "-old/update"}, {"POST", "/containers/other/update"}, {"GET", "/containers/cirak-ws-" + string(wsA) + "/update"}, {"PUT", "/containers/cirak-ws-" + string(wsA) + "/update"},
		{"POST", "/containers/cirak-ws-" + string(wsA) + "/update/"}, {"GET", "/containers/cirak-px-" + string(wsA) + "/stats"}, {"GET", "/containers/cirak-clean-" + string(wsA) + "/stats"},
		{"GET", "/containers/cirak-ws-" + string(wsA) + "-new/stats"}, {"POST", "/containers/cirak-ws-" + string(wsA) + "/stats"}, {"GET", "/containers/cirak-cn-" + string(wsA) + "/stats"},
		{"POST", "/containers/other-name/exec"}, {"PUT", "/containers/cirak-ws-" + string(wsA) + "/archive"},
		{"POST", "/images/create"}, {"POST", "/build"}, {"POST", "/exec/abc/start"}, {"GET", "/volumes"}, {"POST", "/networks/cirak-ws-" + string(wsA) + "/connect"},
		{"GET", "/info/../containers/json"}, {"GET", "/images/../../info/json"}, {"GET", "/images/x%2e%2e/json"}, {"POST", "/containers/create/../x/start"}, {"GET", "/containers/json?all=1"}, {"GET", "/info#x"},
		{"get", "/info"}, {"Get", "/info"}, {"POST", "/info"}, {"GET", "/networks/create"}, {"GET", "/networks/other-name"}, {"POST", "/containers/other/start"},
		{"POST", "/containers/cirak-ws-ws_x/start"}, {"POST", "/containers/cirak-ws-" + string(wsA) + "/start/"}, {"POST", "/containers/cirak-ws-WS_ABCDEFGHIJKLMNOPQRSTUVWXYZ/start"},
		{"GET", ""}, {"", "/info"}, {"GET", "info"}, {"GET", "/images//json"}, {"GET", "/images/ /json"},
		// a dot segment inside what the image pattern would take, and the right path with the wrong method
		{"GET", "/images/a/../../info/json"}, {"GET", "/images/registry.example/../cirak-ws-go@sha256:" + strings.Repeat("a", 64) + "/json"},
		{"POST", "/containers/cirak-ws-" + string(wsA) + "/json"}, {"GET", "/containers/cirak-ws-" + string(wsA) + "/start"}, {"GET", "/containers/cirak-ws-" + string(wsA) + "/stop"},
		{"POST", "/images/registry.example/x@sha256:" + strings.Repeat("a", 64) + "/json"}, {"POST", "/networks/cirak-ws-" + string(wsA)}, {"POST", "/containers/json"}, {"POST", "/info"},
		// WS-CLEAN: never an exec, a kill, a log, an archive or a top in a cleaner; no cleaner network
		{"POST", "/containers/cirak-clean-" + string(wsA) + "/exec"}, {"POST", "/containers/cirak-clean-" + string(wsA) + "/kill"}, {"GET", "/containers/cirak-clean-" + string(wsA) + "/logs"},
		{"PUT", "/containers/cirak-clean-" + string(wsA) + "/archive"}, {"GET", "/containers/cirak-clean-" + string(wsA) + "/top"}, {"DELETE", "/networks/cirak-clean-" + string(wsA)},
		{"POST", "/containers/cirak-clean-ws_x/start"},
		// WS-UPGRADE slice 2: the transitional names are never started, stopped, run in or killed; no rename of a proxy or a cleaner; no other suffix
		{"POST", "/containers/cirak-ws-" + string(wsA) + "-new/start"}, {"POST", "/containers/cirak-ws-" + string(wsA) + "-old/stop"}, {"POST", "/containers/cirak-ws-" + string(wsA) + "-new/exec"},
		{"POST", "/containers/cirak-ws-" + string(wsA) + "-new/kill"}, {"GET", "/containers/cirak-ws-" + string(wsA) + "-new/top"}, {"GET", "/containers/cirak-ws-" + string(wsA) + "-x/json"},
		{"DELETE", "/containers/cirak-ws-" + string(wsA) + "-x"}, {"POST", "/containers/cirak-px-" + string(wsA) + "/rename"}, {"POST", "/containers/cirak-clean-" + string(wsA) + "/rename"},
		{"POST", "/containers/cirak-ws-" + string(wsA) + "-new-new/rename"}, {"GET", "/containers/cirak-px-" + string(wsA) + "-old/json"}, {"DELETE", "/containers/cirak-px-" + string(wsA) + "-old"},
	}
	for _, c := range bad {
		if allowed(c.m, c.p) {
			t.Errorf("%s %s is not a call of section 7 and was allowed", c.m, c.p)
		}
	}
}

// Calls made through the engine that are not allowlisted never leave: nothing reaches the daemon, and each is counted (a provider that asks for one fails its own test at the end).
func TestACallOffTheAllowlistIsRefusedBeforeAnythingIsSent(t *testing.T) {
	r := newRig(t, nil)
	ctx := context.Background()
	n := int64(0)
	for _, c := range []struct{ m, p string }{
		{"POST", "/networks/pr" + "une"}, {"DEL" + "ETE", "/images/x"}, {"POST", "/containers/cirak-ws-" + string(wsA) + "/kill"}, {"PUT", "/containers/x/archive"}, {"GET", "/volumes"},
	} {
		n++
		if err := r.p.eng.call(ctx, c.m, c.p, nil, nil, nil); err == nil {
			t.Errorf("%s %s was sent", c.m, c.p)
		}
	}
	if len(r.d.Requests()) != 0 {
		t.Fatalf("a refused call reached the daemon: %v", r.d.Requests())
	}
	if got := r.p.RefusedCalls(); got != n {
		t.Fatalf("refused %d, want %d", got, n)
	}
	r.refusedWant = n
}

// The error paths of Create: a failure at each step leaves a `failed` record, deletes nothing and prunes nothing (the leftover network and container are reported by List).
func TestCreateFailingAtEachStepDeletesAndPrunesNothing(t *testing.T) {
	for _, step := range []string{"POST /containers/create", "POST /networks/create", "GET /images/" + image + "/json"} {
		r := newRig(t, nil)
		r.d.FailOn = step
		_, err := r.p.Create(context.Background(), spec)
		wantErr(t, err, workspace.CodeUpstream, workspace.ReasonUnavailable)
		if strings.Contains(err.Error(), "DAEMONSECRET") {
			t.Errorf("%s: the daemon's text leaked", step)
		}
		if r.d.Count("DELETE", "") != 0 || r.d.Count("POST", "prune") != 0 || r.d.Count("POST", "/kill") != 0 {
			t.Errorf("%s: a delete, a prune or a kill was sent: %v", step, r.d.Requests())
		}
	}
	// after the record exists, the failure is written down
	r := newRig(t, nil)
	r.d.FailOn = "POST /containers/create"
	_, _ = r.p.Create(context.Background(), spec)
	if rec := r.st.recs[wsA]; rec.Status != workspace.StatusFailed {
		t.Fatalf("record %+v", rec)
	}
}

// ---- F2: the socket is the same socket at every connection --------------------------------------------------------------------------------------------------------

func TestEveryNewConnectionHasThePeerOfTheSocketsOwner(t *testing.T) {
	ctx := context.Background()
	for name, peer := range map[string]func(net.Conn) (uint32, error){
		"root (a rootful daemon behind the path)":      func(net.Conn) (uint32, error) { return 0, nil },
		"the Bridge's own uid":                         func(net.Conn) (uint32, error) { return 1000, nil },
		"another user than the socket's owner":         func(net.Conn) (uint32, error) { return 1006, nil },
		"a peer that cannot be read":                   func(net.Conn) (uint32, error) { return 0, errors.New("no creds") },
		"a read error that comes with the owner's uid": func(net.Conn) (uint32, error) { return 1005, errors.New("half-read credentials") },
	} {
		r := newRig(t, func(c *Config) { c.Peer = peer })
		_, err := r.p.Create(ctx, spec)
		wantErr(t, err, workspace.CodeForbidden, workspace.ReasonDaemonSocket)
		if len(r.d.Requests()) != 0 {
			t.Errorf("%s: a request was sent over a connection whose peer is wrong", name)
		}
		if len(r.st.recs) != 0 || len(r.fs.mkdirs) != 0 {
			t.Errorf("%s: a record or a directory was made", name)
		}
	}
	// the check is made at EVERY new connection, not once: the daemon behind the path changes after the first request
	n := 0
	r := newRig(t, func(c *Config) {
		c.Peer = func(net.Conn) (uint32, error) {
			n++
			if n > 1 {
				return 0, nil // the socket now leads to a rootful daemon
			}
			return 1005, nil
		}
	})
	if _, err := r.p.Create(ctx, spec); err == nil {
		t.Fatal("a create went through a connection that changed owner")
	}
	if n < 2 {
		t.Fatalf("the peer was read %d time(s): it must be read at every new connection", n)
	}
}

func TestTheSocketsAncestorsAreTheOwnersOrRootsAndNobodyElseCanWriteThem(t *testing.T) {
	const sock = "/run/user/1005/docker.sock"
	for name, mod := range map[string]func(*fakeFS){
		"a group-writable parent of another group":   func(f *fakeFS) { f.files["/run/user/1005"] = FileInfo{Mode: os.ModeDir | 0o770, UID: 1005, GID: 3000} },
		"a parent owned by a third user":             func(f *fakeFS) { f.files["/run/user/1005"] = FileInfo{Mode: os.ModeDir | 0o700, UID: 4242, GID: 4242} },
		"a root-owned 0775 parent":                   func(f *fakeFS) { f.files["/run/user/1005"] = FileInfo{Mode: os.ModeDir | 0o775, UID: 0, GID: 0} },
		"a world-writable grandparent":               func(f *fakeFS) { f.files["/run/user"] = FileInfo{Mode: os.ModeDir | 0o757, UID: 0, GID: 0} },
		"a group-writable grandparent":               func(f *fakeFS) { f.files["/run/user"] = FileInfo{Mode: os.ModeDir | 0o775, UID: 0, GID: 3000} },
		"a grandparent that is a link":               func(f *fakeFS) { f.files["/run/user"] = FileInfo{Mode: os.ModeSymlink | 0o777, UID: 0, GID: 0} },
		"a grandparent owned by a third user":        func(f *fakeFS) { f.files["/run"] = FileInfo{Mode: os.ModeDir | 0o755, UID: 4242, GID: 4242} },
		"a grandparent owned by the Bridge":          func(f *fakeFS) { f.files["/run"] = FileInfo{Mode: os.ModeDir | 0o755, UID: 1000, GID: 1000} },
		"a sticky world-writable ancestor like /tmp": func(f *fakeFS) { f.files["/run"] = FileInfo{Mode: os.ModeDir | os.ModeSticky | 0o777, UID: 0, GID: 0} },
		"an ancestor that cannot be read":            func(f *fakeFS) { delete(f.files, "/run") },
	} {
		f := newFakeFS()
		mod(f)
		wantErr(t, CheckSocket(f, sock, 1000), workspace.CodeForbidden, workspace.ReasonDaemonSocket)
		_ = name
	}
	// what is fine: a root-owned parent that nobody else can write, and the owner's own chain
	f := newFakeFS()
	f.files["/run/user/1005"] = FileInfo{Mode: os.ModeDir | 0o710, UID: 0, GID: 0, Access: SocketDirACL(1000)}
	if err := CheckSocket(f, sock, 1000); err != nil {
		t.Fatalf("a root-owned parent with the Bridge's entry: %v", err)
	}
	g := newFakeFS()
	g.socket("/home/cirak-ws/.docker/run/docker.sock", 1005)
	g.files["/home/cirak-ws"] = FileInfo{Mode: os.ModeDir | 0o750, UID: 1005, GID: 1005}
	if err := CheckSocket(g, "/home/cirak-ws/.docker/run/docker.sock", 1000); err != nil {
		t.Fatalf("the owner's own chain: %v", err)
	}
}

// ---- F3: the secret is inside the workspace's own directory ------------------------------------------------------------------------------------------------------

func TestASecretMountSourceMustBeInsideTheWorkspaceDirectory(t *testing.T) {
	ctx := context.Background()
	inside := state + "/" + string(wsA) + "/opencode.password"
	for name, src := range map[string]string{
		"another file":                   "/etc/shadow",
		"another workspace's directory":  state + "/" + string(wsB) + "/opencode.password",
		"a dot-dot out of the directory": state + "/" + string(wsA) + "/../" + string(wsB) + "/opencode.password",
		"the state directory itself":     state,
		"the workspace directory itself": state + "/" + string(wsA),
		"a relative path":                "opencode.password",
		"the Docker socket":              "/var/run/docker.sock",
		"an unclean path inside":         state + "/" + string(wsA) + "//opencode.password",
		"inside the cache (HOME-CACHE)":  state + "/" + string(wsA) + "/cache/opencode.password", // a container writes there: a link planted in it could make the daemon bind another file
	} {
		r := newRig(t, func(c *Config) { c.SecretPath = func(workspace.ID) (string, bool) { return src, true } })
		_, err := r.p.Create(ctx, spec)
		wantErr(t, err, workspace.CodeForbidden, workspace.ReasonOwnership)
		if r.d.Count("POST", "/containers/create") != 0 || r.d.Count("POST", "/networks/create") != 0 {
			t.Errorf("%s: a container or network was made", name)
		}
	}
	r := newRig(t, func(c *Config) { c.SecretPath = func(workspace.ID) (string, bool) { return inside, true } })
	if _, err := r.p.Create(ctx, spec); err != nil {
		t.Fatalf("a secret inside the directory: %v", err)
	}
	mounts := r.d.Containers["cirak-ws-"+string(wsA)].Body["HostConfig"].(map[string]any)["Mounts"].([]any)
	if len(mounts) != 6 {
		t.Fatalf("mounts %d", len(mounts))
	}
}

// ---- F4: a network that already has the name is ours, and internal ------------------------------------------------------------------------------------------------

func TestAnExistingNetworkIsUsedOnlyWhenItIsInternalAndThisBridgesOwn(t *testing.T) {
	ctx := context.Background()
	name := "cirak-ws-" + string(wsA)
	ours := map[string]string{"cirak.workspace": string(wsA), "cirak.bridge": bridg}
	r := newRig(t, nil)
	r.d.PlantNetwork(name, true, ours)
	if _, err := r.p.Create(ctx, spec); err != nil {
		t.Fatalf("a leftover network of ours: %v", err)
	}
	if r.d.Count("GET", "/networks/") != 1 {
		t.Fatalf("the existing network was not inspected: %v", r.d.Requests())
	}
	for what, c := range map[string]struct {
		internal bool
		labels   map[string]string
	}{
		"not internal":             {false, ours},
		"another Bridge's":         {true, map[string]string{"cirak.workspace": string(wsA), "cirak.bridge": "another-bridge"}},
		"another workspace's":      {true, map[string]string{"cirak.workspace": string(wsB), "cirak.bridge": bridg}},
		"without labels":           {true, nil},
		"not internal and foreign": {false, nil},
	} {
		x := newRig(t, nil)
		x.d.PlantNetwork(name, c.internal, c.labels)
		_, err := x.p.Create(ctx, spec)
		wantErr(t, err, workspace.CodeForbidden, workspace.ReasonOwnership)
		if x.d.Count("POST", "/containers/create") != 0 || x.d.Count("DELETE", "") != 0 {
			t.Errorf("%s: a container was made or something was deleted", what)
		}
	}
}

// ---- F5: a container of this Bridge with an unusable workspace label is still reported ---------------------------------------------------------------------------

func TestAContainerWithThisBridgesLabelAndABadWorkspaceLabelIsAnOrphanByName(t *testing.T) {
	ctx := context.Background()
	r := newRig(t, nil)
	if _, err := r.p.Create(ctx, spec); err != nil {
		t.Fatal(err)
	}
	r.d.Plant("weird-label", "ws_x", bridg, "running")
	r.d.Plant("no-workspace-label", "", bridg, "exited")
	r.d.Plant("bad name \n with controls", "", bridg, "running")
	got, err := r.p.List(ctx)
	if err != nil {
		t.Fatal(err)
	}
	byID := map[workspace.ID]workspace.Workspace{}
	for _, w := range got {
		byID[w.ID] = w
	}
	for _, n := range []workspace.ID{"weird-label", "no-workspace-label"} {
		w, ok := byID[n]
		if !ok || !w.Orphaned || w.Status != workspace.StatusUnknown || w.Kind != "docker" {
			t.Errorf("%s: %+v (%v)", n, w, ok)
		}
	}
	// a name with control characters is shown with them replaced, never raw
	for id := range byID {
		for _, c := range string(id) {
			if c < 0x20 || c == 0x7f {
				t.Errorf("an orphan's name carries a control character: %q", id)
			}
		}
	}
	if len(got) != 4 {
		t.Fatalf("list %+v", got)
	}
	if r.d.Count("DELETE", "") != 0 || r.d.Count("POST", "/stop") != 0 {
		t.Fatal("an orphan was touched")
	}
}

// WS-DELETE (task #1973): a deleted workspace is a tombstone, not a workspace. A Create for the same ID (a person removed the workspace of a root and asks for one again) makes a new
// workspace over it: the record is replaced (no old receipt, no old status), a different spec is not a conflict with a workspace that is gone, and the tombstone took no slot.
func TestCreateOverATombstoneMakesAFreshWorkspace(t *testing.T) {
	r := newRig(t, nil)
	ctx := context.Background()
	if _, err := r.p.Create(ctx, spec); err != nil {
		t.Fatal(err)
	}
	rec := r.st.recs[wsA]
	rec.Status, rec.Receipt = workspace.StatusDeleted, "20261226T100000Z:"+strings.Repeat("a", 64)
	r.st.recs[wsA] = rec
	delete(r.d.Containers, "cirak-ws-"+string(wsA))
	delete(r.d.Networks, "cirak-ws-"+string(wsA))
	other := spec
	other.Worker = "w9" // not the tombstone's spec: nothing is in conflict with a workspace that is gone
	ws, err := r.p.Create(ctx, other)
	if err != nil {
		t.Fatalf("a create over a tombstone: %v", err)
	}
	if ws.Status != workspace.StatusStopped || ws.Worker != "w9" {
		t.Fatalf("workspace %+v", ws)
	}
	if got := r.st.recs[wsA]; got.Status != workspace.StatusStopped || got.Receipt != "" || got.Worker != "w9" {
		t.Fatalf("the record is not fresh: %+v", got)
	}
	if r.d.Containers["cirak-ws-"+string(wsA)] == nil {
		t.Fatal("no container was made")
	}
}

// WS-DELETE (review #1983, found while fixing P2-1): the daemon's List reported a record that has no container as `failed`, whatever the record said, so a tombstone (a deleted
// workspace: its compute is gone by definition) looked like a live failed workspace to the ensurer, and a dormant one (its compute was removed on purpose) like a failed one. A
// tombstone is reported deleted, a dormant record dormant; a stopped record whose container vanished is still failed.
func TestListReportsATombstoneAsDeletedADormantOneAsDormantAndALostContainerAsFailed(t *testing.T) {
	ctx := context.Background()
	r := newRig(t, nil)
	if _, err := r.p.Create(ctx, spec); err != nil {
		t.Fatal(err)
	}
	delete(r.d.Containers, "cirak-ws-"+string(wsA))
	for _, c := range []struct{ rec, want workspace.Status }{
		{workspace.StatusDeleted, workspace.StatusDeleted},
		{workspace.StatusDormant, workspace.StatusDormant},
		{workspace.StatusStopped, workspace.StatusFailed},
		{workspace.StatusRunning, workspace.StatusFailed},
	} {
		rec := r.st.recs[wsA]
		rec.Status = c.rec
		r.st.recs[wsA] = rec
		got, err := r.p.List(ctx)
		if err != nil || len(got) != 1 || got[0].Status != c.want {
			t.Errorf("a %s record with no container: %+v %v, want %s", c.rec, got, err, c.want)
		}
	}
}

// review #1983 P3-2: the provider says whether its delete is configured, so the removal can ask before it stops or exports anything.
func TestTheProviderSaysWhetherItsDeleteIsConfigured(t *testing.T) {
	if r := newRig(t, nil); r.p.DeleteEnabled() {
		t.Error("a provider with no delete configuration says it can delete")
	}
	r := newRig(t, func(c *Config) { c.Delete = &DeleteConfig{ArtifactDir: "/var/lib/cirak/artifacts"} })
	if !r.p.DeleteEnabled() {
		t.Error("a provider with a delete configuration says it cannot delete")
	}
}

// WS-UPGRADE slice 2: a rename carries exactly one query, `name`, and it is one of the same workspace's three names that is not the name the container already has.
func TestARenameNamesOnlyAnotherOfTheSameWorkspacesThreeNames(t *testing.T) {
	main, other := "cirak-ws-"+string(wsA), "cirak-ws-"+string(wsB)
	ok := []struct{ from, to string }{{main, main + "-old"}, {main + "-new", main}, {main + "-old", main}, {main, main + "-new"}}
	for _, c := range ok {
		if !renameQueryOK("/containers/"+c.from+"/rename", url.Values{"name": {c.to}}) {
			t.Errorf("%s to %s was refused", c.from, c.to)
		}
	}
	bad := []struct {
		from string
		q    url.Values
	}{
		{main, url.Values{"name": {main}}}, {main + "-new", url.Values{"name": {main + "-new"}}}, {main, url.Values{"name": {other}}}, {main, url.Values{"name": {other + "-old"}}},
		{main, url.Values{"name": {"cirak-px-" + string(wsA)}}}, {main, url.Values{"name": {"x"}}}, {main, url.Values{"name": {""}}}, {main, url.Values{"name": {main + "-old", main + "-new"}}},
		{main, url.Values{"name": {main + "-old"}, "force": {"1"}}}, {main, nil}, {main, url.Values{"newname": {main + "-old"}}}, {main + "-old", url.Values{"name": {main + "-old-old"}}},
	}
	for _, c := range bad {
		if renameQueryOK("/containers/"+c.from+"/rename", c.q) {
			t.Errorf("%s with %v was allowed", c.from, c.q)
		}
	}
}
