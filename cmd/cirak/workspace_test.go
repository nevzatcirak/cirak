package main

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nevzatcirak/cirak/internal/workspace/docker"
)

// ADR-038 W1: the workspace settings are checked at startup and by `cirak config check`, with the same function. Absent means the host provider and
// changes nothing; every other provider is refused until it is built (W2), after its keys, its templates file and its roots' templates are checked.

const wsTplFile = `{"formatVersion":1,"templates":{"go-worker":{"image":"registry.example/cirak-ws-go@sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef","harnesses":["opencode"],"cpus":2,"memory_mib":4096,"pids":1024,"disk_gib":20}}}`

func wsEnv(t *testing.T, tpl string, rootTemplate string, extra map[string]string) func(string) string {
	t.Helper()
	work := realDir(t)
	m := map[string]string{}
	if tpl != "" {
		p := filepath.Join(work, "templates.json")
		if err := os.WriteFile(p, []byte(tpl), 0o600); err != nil {
			t.Fatal(err)
		}
		m["CIRAK_WORKSPACE_TEMPLATES_FILE"] = p
	}
	if rootTemplate != "-" {
		root := filepath.Join(work, "root")
		if err := os.Mkdir(root, 0o755); err != nil {
			t.Fatal(err)
		}
		cfg := filepath.Join(work, "lifecycle.json")
		tk := ""
		if rootTemplate != "" {
			tk = `,"template":"` + rootTemplate + `"`
		}
		if err := os.WriteFile(cfg, []byte(`{"roots":[{"path":"`+root+`","modes":["archive"]`+tk+`}]}`), 0o600); err != nil {
			t.Fatal(err)
		}
		m["CIRAK_LIFECYCLE_CONFIG"] = cfg
		m["CIRAK_OVERLAY_DIR"] = filepath.Join(work, "ov")
	}
	for k, v := range extra {
		m[k] = v
	}
	return func(k string) string { return m[k] }
}

func TestWorkspaceStartupWithNothingSetIsTheHostProvider(t *testing.T) {
	s, err := workspaceStartup(func(string) string { return "" }, os.Geteuid())
	if err != nil || s.Provider != "host" {
		t.Fatalf("%+v %v", s, err)
	}
}

func TestWorkspaceStartupChecksATemplatesFileEvenWithTheHostProvider(t *testing.T) {
	if _, err := workspaceStartup(wsEnv(t, wsTplFile, "-", nil), os.Geteuid()); err != nil {
		t.Fatalf("a valid templates file: %v", err)
	}
	tag := strings.Replace(wsTplFile, "@sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef", ":latest", 1)
	_, err := workspaceStartup(wsEnv(t, tag, "-", nil), os.Geteuid())
	if err == nil || !strings.Contains(err.Error(), "workspace.templates_file") {
		t.Fatalf("a tag-only image: %v", err)
	}
	if _, err := workspaceStartup(wsEnv(t, `{"formatVersion":1,"templates":{},"x":1}`, "-", nil), os.Geteuid()); err == nil {
		t.Fatal("an unknown key was accepted")
	}
}

func TestWorkspaceStartupRefusesARootTemplateUnderTheHostProvider(t *testing.T) {
	env := wsEnv(t, wsTplFile, "go-worker", nil)
	_, err := workspaceStartup(env, os.Geteuid())
	if err == nil || !strings.Contains(err.Error(), "non-host") {
		t.Fatalf("a template on a host-provider root: %v", err)
	}
	if _, err := workspaceStartup(wsEnv(t, wsTplFile, "", nil), os.Geteuid()); err != nil {
		t.Fatalf("a root without a template: %v", err)
	}
}

// docker: the keys, the templates file and the roots are checked first; a complete configuration that passes every check is accepted (WIRE-1a: the Bridge builds the
// provider; before it the last refusal was "does not use it yet").
func TestWorkspaceStartupAcceptsACompleteDockerConfigurationAfterEveryCheck(t *testing.T) {
	work := realDir(t)
	dockerKeys := map[string]string{
		"CIRAK_WORKSPACE_PROVIDER":           "docker",
		"CIRAK_WORKSPACE_STATE_DIR":          filepath.Join(work, "state"),
		"CIRAK_WORKSPACE_ARTIFACT_DIR":       filepath.Join(work, "art"),
		"CIRAK_WORKSPACE_DOCKER_HOST":        "unix:///run/user/1005/docker.sock",
		"CIRAK_WORKSPACE_EGRESS_PROXY_IMAGE": testEgressProxyImage,
	}
	deps := workspaceDeps{fs: goodSocketFS("/run/user/1005/docker.sock", 1005), procNet: netFor("", "")}
	s, err := workspaceStartupWith(wsEnv(t, wsTplFile, "go-worker", dockerKeys), os.Geteuid(), deps)
	if err != nil || s.Provider != "docker" {
		t.Fatalf("a complete docker configuration: %+v %v", s, err)
	}
	// an unknown template on a root is reported as that, before the provider is
	_, err = workspaceStartupWith(wsEnv(t, wsTplFile, "nope", dockerKeys), os.Geteuid(), deps)
	if err == nil || !strings.Contains(err.Error(), "not in the templates file") {
		t.Fatalf("an unknown template: %v", err)
	}
	// a missing key is reported as that
	bad := map[string]string{"CIRAK_WORKSPACE_PROVIDER": "docker"}
	if _, err := workspaceStartup(wsEnv(t, wsTplFile, "-", bad), os.Geteuid()); err == nil || !strings.Contains(err.Error(), "required") {
		t.Fatalf("docker without its keys: %v", err)
	}
}

func TestConfigCheckReportsTheWorkspaceSettings(t *testing.T) {
	var out strings.Builder
	rep := &report{out: &out}
	checkWorkspace(rep, wsEnv(t, wsTplFile, "-", nil), os.Geteuid())
	if rep.refused != 0 || !strings.Contains(out.String(), "workspace") {
		t.Fatalf("refused %d: %q", rep.refused, out.String())
	}
	out.Reset()
	rep = &report{out: &out}
	checkWorkspace(rep, wsEnv(t, wsTplFile, "-", map[string]string{"CIRAK_WORKSPACE_PROVIDER": "kubernetes"}), os.Geteuid())
	if rep.refused != 1 || !strings.Contains(out.String(), "required with workspace.provider kubernetes") { // K8S-6 opened it; alone it misses its keys
		t.Fatalf("kubernetes: refused %d: %q", rep.refused, out.String())
	}
}

// ---- ADR-038 W2: the docker checks of the startup validation ------------------------------------------------------------------------------------------------------
//
// A complete docker configuration is checked in this order: the keys, the templates file, the roots' templates, the daemon's socket (root-owned, the Bridge's own uid, a
// link, reachable by others: refused), the state directory against the overlay directory (the same directory, or one inside the other: refused, review #1146 P3-2) and
// the H1 check (a non-host provider is refused while the OpenCode server runs as the Bridge's own uid). What is left is that the Bridge does not use a docker provider yet.

type cmdFS struct {
	files  map[string]docker.FileInfo
	aclErr error // ACLSupported's answer
}

func (f cmdFS) Lstat(p string) (docker.FileInfo, error) {
	if i, ok := f.files[p]; ok {
		return i, nil
	}
	return docker.FileInfo{}, os.ErrNotExist
}
func (cmdFS) Mkdir(string, os.FileMode) error          { return errors.New("not used") }
func (cmdFS) CreateFile(string, os.FileMode) error     { return errors.New("not used") }
func (cmdFS) SetACL(string, bool, docker.ACL) error    { return errors.New("not used") }
func (f cmdFS) ACLSupported(string) error              { return f.aclErr }
func (cmdFS) Chmod(string, os.FileMode) error          { return errors.New("not used") }
func (cmdFS) FreeBytes(string) (uint64, error)         { return 0, errors.New("not used") }
func (cmdFS) RemoveAll(string) error                   { return errors.New("not used") }
func (cmdFS) Backing(string) (string, []string, error) { return "", nil, errors.New("not used") }

// testEgressProxyImage is the egress proxy image of a complete docker configuration (D106: a template that calls a model needs it).
const testEgressProxyImage = "registry.example/cirak-egress-proxy@sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"

func dockerStartupEnv(t *testing.T, stateDir string, overlay string) (func(string) string, string) {
	t.Helper()
	work := realDir(t)
	sock := "/run/user/1005/docker.sock"
	keys := map[string]string{
		"CIRAK_WORKSPACE_PROVIDER":           "docker",
		"CIRAK_WORKSPACE_STATE_DIR":          stateDir,
		"CIRAK_WORKSPACE_ARTIFACT_DIR":       filepath.Join(work, "art"),
		"CIRAK_WORKSPACE_DOCKER_HOST":        "unix://" + sock,
		"CIRAK_WORKSPACE_EGRESS_PROXY_IMAGE": testEgressProxyImage,
	}
	if overlay != "" {
		keys["CIRAK_OVERLAY_DIR"] = overlay
	}
	base := wsEnv(t, wsTplFile, "go-worker", keys)
	return func(k string) string {
		if v, ok := keys[k]; ok {
			return v
		}
		return base(k)
	}, sock
}

func goodSocketFS(sock string, uid uint32) cmdFS {
	bridge := uint32(os.Geteuid()) // the Bridge's entry on the socket and its directory (W7-ACL, D103)
	return cmdFS{files: map[string]docker.FileInfo{
		sock:             {Mode: os.ModeSocket | 0o660, UID: uid, GID: 2000, Access: docker.SocketACL(bridge)},
		"/run/user/1005": {Mode: os.ModeDir | 0o710, UID: uid, GID: uid, Access: docker.SocketDirACL(bridge)},
		"/run/user":      {Mode: os.ModeDir | 0o755},
		"/run":           {Mode: os.ModeDir | 0o755},
		"/":              {Mode: os.ModeDir | 0o755},
	}}
}

func TestDockerStartupChecksTheSocketThenTheDirectoriesThenH1(t *testing.T) {
	uid := os.Geteuid()
	state := filepath.Join(realDir(t), "state")
	env, sock := dockerStartupEnv(t, state, filepath.Join(realDir(t), "overlay"))
	deps := func(fs cmdFS, procNet func(string) ([]byte, error)) workspaceDeps {
		return workspaceDeps{fs: fs, procNet: procNet}
	}
	none := netFor("", "")
	// a root-owned socket: refused, before anything else about the daemon
	_, err := workspaceStartupWith(env, uid, deps(goodSocketFS(sock, 0), none))
	if err == nil || !strings.Contains(err.Error(), "daemon_socket") {
		t.Fatalf("a root-owned socket: %v", err)
	}
	// the Bridge's own uid owning the socket: refused (an escape would land as the Bridge)
	_, err = workspaceStartupWith(env, uid, deps(goodSocketFS(sock, uint32(uid)), none))
	if err == nil || !strings.Contains(err.Error(), "daemon_socket") {
		t.Fatalf("a socket of the Bridge's own user: %v", err)
	}
	// a good socket and nothing seen of OpenCode: accepted
	if s, err := workspaceStartupWith(env, uid, deps(goodSocketFS(sock, 1005), none)); err != nil || s.Provider != "docker" {
		t.Fatalf("a good docker configuration: %+v %v", s, err)
	}
	// H1: the OpenCode server runs as the Bridge's own uid: a non-host provider is REFUSED, and says why
	bridgeUser := netFor(tcpLine(0, lo4, "0A", uint32(uid)), "")
	_, err = workspaceStartupWith(env, uid, deps(goodSocketFS(sock, 1005), bridgeUser))
	if err == nil || !strings.Contains(err.Error(), "runs as the Bridge's own user") || !strings.Contains(err.Error(), "H1") {
		t.Fatalf("H1: %v", err)
	}
	// another uid: the H1 check passes
	other := netFor(tcpLine(0, lo4, "0A", uint32(uid)+1), "")
	if s, err := workspaceStartupWith(env, uid, deps(goodSocketFS(sock, 1005), other)); err != nil || s.Provider != "docker" {
		t.Fatalf("a separate OpenCode user: %+v %v", s, err)
	}
}

func TestDockerStartupRefusesAStateDirectoryThatIsTheOverlayOrNestedWithIt(t *testing.T) {
	uid := os.Geteuid()
	base := realDir(t)
	for name, c := range map[string]struct{ state, overlay string }{
		"the same directory":           {filepath.Join(base, "x"), filepath.Join(base, "x")},
		"the state inside the overlay": {filepath.Join(base, "ov", "ws"), filepath.Join(base, "ov")},
		"the overlay inside the state": {filepath.Join(base, "ws"), filepath.Join(base, "ws", "ov")},
	} {
		env, sock := dockerStartupEnv(t, c.state, c.overlay)
		_, err := workspaceStartupWith(env, uid, workspaceDeps{fs: goodSocketFS(sock, 1005), procNet: netFor("", "")})
		if err == nil || !strings.Contains(err.Error(), "workspace.state_dir") || !strings.Contains(err.Error(), "overlay") {
			t.Errorf("%s: %v", name, err)
		}
	}
	// two different siblings are fine
	env, sock := dockerStartupEnv(t, filepath.Join(base, "a"), filepath.Join(base, "b"))
	if _, err := workspaceStartupWith(env, uid, workspaceDeps{fs: goodSocketFS(sock, 1005), procNet: netFor("", "")}); err != nil {
		t.Errorf("siblings: %v", err)
	}
}

// The host provider reads none of this: no socket is looked at, no /proc table is read, no directory is compared.
func TestHostStartupDoesNotTouchTheDockerChecks(t *testing.T) {
	touched := false
	deps := workspaceDeps{fs: cmdFS{}, procNet: func(string) ([]byte, error) { touched = true; return nil, errors.New("no") }}
	if _, err := workspaceStartupWith(func(string) string { return "" }, os.Geteuid(), deps); err != nil {
		t.Fatal(err)
	}
	if touched {
		t.Fatal("the host provider read a /proc table")
	}
}

// Review #1162 F6: two spellings of one directory are one directory. The comparison resolves the links of the path that exists (and keeps the rest), so a state directory that
// is a link to the overlay directory, or lies below such a link, is refused.
func TestDockerStartupResolvesLinksBeforeComparingTheStateAndOverlayDirectories(t *testing.T) {
	uid := os.Geteuid()
	base := realDir(t)
	ov := filepath.Join(base, "overlay")
	if err := os.Mkdir(ov, 0o700); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(base, "link")
	if err := os.Symlink(ov, link); err != nil {
		t.Fatal(err)
	}
	other := filepath.Join(base, "other")
	if err := os.Mkdir(other, 0o700); err != nil {
		t.Fatal(err)
	}
	otherLink := filepath.Join(base, "otherlink")
	if err := os.Symlink(other, otherLink); err != nil {
		t.Fatal(err)
	}
	for name, c := range map[string]struct{ state, overlay string }{
		"the state directory is a link to the overlay":         {link, ov},
		"the state directory lies below a link to the overlay": {filepath.Join(link, "ws"), ov},
		"the overlay is a link to the state directory":         {ov, link},
		"the overlay lies below a link to the state directory": {ov, filepath.Join(link, "x")},
		"both are links to the same directory":                 {link, filepath.Join(base, "link")},
	} {
		env, sock := dockerStartupEnv(t, c.state, c.overlay)
		_, err := workspaceStartupWith(env, uid, workspaceDeps{fs: goodSocketFS(sock, 1005), procNet: netFor("", "")})
		if err == nil || !strings.Contains(err.Error(), "workspace.state_dir") || !strings.Contains(err.Error(), "overlay") {
			t.Errorf("%s: %v", name, err)
		}
	}
	// two directories that only look alike through links are two directories
	env, sock := dockerStartupEnv(t, otherLink, ov)
	if _, err := workspaceStartupWith(env, uid, workspaceDeps{fs: goodSocketFS(sock, 1005), procNet: netFor("", "")}); err != nil {
		t.Errorf("a link to a different directory: %v", err)
	}
}

// #1668 P3-1 (task #1694): an approved root that is the state directory, contains it or lies inside it would let host sessions see the workspace trees (the per-call check only
// fences what is under the state directory); the docker startup refuses the overlap. A sibling root is fine.
func TestDockerStartupRefusesAnApprovedRootThatOverlapsTheStateDirectory(t *testing.T) {
	uid := os.Geteuid()
	base := realDir(t)
	state := filepath.Join(base, "srv", "ws")
	for name, root := range map[string]string{
		"the state directory itself": state,
		"a root that contains it":    filepath.Join(base, "srv"),
		"a root inside it":           filepath.Join(state, "x"),
	} {
		env, sock := dockerStartupEnv(t, state, filepath.Join(base, "ov"))
		withRoots := func(k string) string {
			if k == "CIRAK_ALLOWED_ROOTS" {
				return filepath.Join(base, "other") + string(os.PathListSeparator) + root
			}
			return env(k)
		}
		_, err := workspaceStartupWith(withRoots, uid, workspaceDeps{fs: goodSocketFS(sock, 1005), procNet: netFor("", "")})
		if err == nil || !strings.Contains(err.Error(), "workspace.state_dir") || !strings.Contains(err.Error(), "CIRAK_ALLOWED_ROOTS") {
			t.Errorf("%s: %v", name, err)
		}
	}
	// a sibling is fine on both arms of the overlap: a root whose name starts with the state directory's (srv/wsx) and one whose name the state directory's starts with (srv/w,
	// #1710 P3-1: the boundary slash of the root-contains-state arm)
	for _, sib := range []string{filepath.Join(base, "srv", "wsx"), filepath.Join(base, "srv", "w")} {
		env, sock := dockerStartupEnv(t, state, filepath.Join(base, "ov"))
		sibling := func(k string) string {
			if k == "CIRAK_ALLOWED_ROOTS" {
				return sib
			}
			return env(k)
		}
		if _, err := workspaceStartupWith(sibling, uid, workspaceDeps{fs: goodSocketFS(sock, 1005), procNet: netFor("", "")}); err != nil {
			t.Errorf("a sibling root %s: %v", sib, err)
		}
	}
}

// D106: a docker start with a template that calls a model and no egress proxy image is refused, in words that say what to set; with the image it starts.
func TestAStartWithoutTheEgressProxyImageIsRefusedClearlyAndWithItIsAccepted(t *testing.T) {
	env, _, sock := wireEnv(t, map[string]string{"CIRAK_WORKSPACE_EGRESS_PROXY_IMAGE": ""})
	deps := workspaceDeps{fs: goodSocketFS(sock, 1005), procNet: netFor("", "")}
	_, _, err := workspaceStartupFull(env, os.Geteuid(), deps)
	if err == nil || !strings.Contains(err.Error(), "workspace.egress_proxy_image is required") || !strings.Contains(err.Error(), "template go-worker") {
		t.Fatalf("without the image: %v", err)
	}
	env, _, sock = wireEnv(t, nil)
	if _, _, err := workspaceStartupFull(env, os.Geteuid(), workspaceDeps{fs: goodSocketFS(sock, 1005), procNet: netFor("", "")}); err != nil {
		t.Fatalf("with the image: %v", err)
	}
}
