package main

import (
	"bytes"
	"context"
	"github.com/nevzatcirak/cirak/internal/workspace"
	"github.com/nevzatcirak/cirak/internal/workspace/docker"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// DOCKER-1 (task #2418): `cirak docker-filter` is a command of its own: it needs absolute paths, makes its socket private, forwards the provider's calls and refuses the rest, and stops when
// its context ends. Run as a function (never as a bare binary on this host).
func TestDockerFilterCommandRefusesWhatIsNotAnAbsolutePathAndPrintsItsHelp(t *testing.T) {
	for _, args := range [][]string{{}, {"--listen", "f.sock", "--upstream", "/d.sock", "--state-dir", "/s"}, {"--listen", "/f.sock", "--upstream", "/d.sock"}, {"--listen", "/f.sock", "--upstream", "/d.sock", "--state-dir", "s"}, {"--listen", "/f.sock", "--upstream", "/d.sock", "--state-dir", "/s", "extra"}} {
		var out, errb bytes.Buffer
		if code := runDockerFilter(args, &out, &errb); code != 2 || !strings.Contains(errb.String(), "usage: cirak docker-filter") {
			t.Errorf("%v: code %d, stderr %q", args, code, errb.String())
		}
	}
	var out, errb bytes.Buffer
	if code := runDockerFilter([]string{"--help"}, &out, &errb); code != 0 || !strings.Contains(out.String(), "EXPERIMENTAL") {
		t.Errorf("help: %d %q", code, out.String())
	}
}

func TestDockerFilterCommandServesTheListSocketAndRefusesAKillAndStopsWithItsContext(t *testing.T) {
	dir := t.TempDir()
	up := filepath.Join(dir, "daemon.sock")
	ln, err := net.Listen("unix", up)
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("[]")) })}
	go func() { _ = srv.Serve(ln) }()
	defer srv.Close()
	listen := filepath.Join(dir, "filter.sock")
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan int, 1)
	var out, errb bytes.Buffer
	go func() {
		done <- runDockerFilterCtx(ctx, []string{"--listen", listen, "--upstream", up, "--state-dir", dir}, &out, &errb)
	}()
	for i := 0; i < 1000; i++ {
		if _, err := os.Stat(listen); err == nil {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	c := &http.Client{Transport: &http.Transport{DialContext: func(context.Context, string, string) (net.Conn, error) { return net.Dial("unix", listen) }}}
	get := func(method, path string) int {
		req, _ := http.NewRequest(method, "http://f"+path, nil)
		r, err := c.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		r.Body.Close()
		return r.StatusCode
	}
	if code := get("GET", "/v1.52/containers/json"); code != 200 {
		t.Errorf("a list answered %d", code)
	}
	if code := get("POST", "/v1.52/containers/abc/kill"); code != 403 {
		t.Errorf("a kill answered %d, want 403", code)
	}
	cancel()
	select {
	case code := <-done:
		if code != 0 {
			t.Errorf("the command ended with %d: %s", code, errb.String())
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the command did not stop with its context")
	}
}

// DOCKER-1 DF-2: `config check` names the row of ADR-038 A17 2.2 the person is in when the mode is filtered, and says nothing of it otherwise.
func TestConfigCheckNamesTheFilteredRowOnlyInTheFilteredMode(t *testing.T) {
	for mode, want := range map[string]bool{"filtered": true, "rootless": false, "": false} {
		var out bytes.Buffer
		dockerModeLine(&report{out: &out}, workspace.Settings{Provider: "docker", DockerMode: mode})
		if got := strings.Contains(out.String(), "row 1 of ADR-038 A17 2.2"); got != want {
			t.Errorf("mode %q: says the row %v, want %v (%q)", mode, got, want, out.String())
		}
	}
}

// DOCKER-1 DF-2: the startup check takes the mode into account: in filtered mode the daemon's uid is the filter's answer; in the plain mode the same socket is refused (no access list).
type filterFS struct {
	docker.FS
	sock string
}

func (f filterFS) Lstat(p string) (docker.FileInfo, error) {
	if p == f.sock {
		return docker.FileInfo{Mode: os.ModeSocket | 0o660, UID: 1007}, nil
	}
	return docker.FileInfo{Mode: os.ModeDir | 0o755}, nil // every ancestor is root's
}

func TestTheStartupCheckTakesTheDaemonsUIDFromTheConfigurationAndTheFilterOnlyConfirmsIt(t *testing.T) {
	sock := filepath.Join(t.TempDir(), "f.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"filter":true,"v":1,"rootless":true,"daemon_uid":1005}`))
	})}
	go func() { _ = srv.Serve(ln) }()
	defer srv.Close()
	d := workspaceDeps{fs: filterFS{FS: docker.OSFS(), sock: sock}, peer: func(net.Conn) (uint32, error) { return 1007, nil }}
	s := workspace.Settings{Provider: "docker", DockerHost: "unix://" + sock, DockerMode: workspace.DockerModeFiltered, DockerDaemonUID: 1005}
	if got, err := daemonOf(d, s, 1000); err != nil || got != 1005 {
		t.Fatalf("filtered: %d %v", got, err)
	}
	// D189: the filter says 1005; another configured uid is refused, and none at all too
	for _, u := range []uint32{1006, 0} {
		s2 := s
		s2.DockerDaemonUID = u
		if got, err := daemonOf(d, s2, 1000); err == nil {
			t.Errorf("configured uid %d accepted (%d)", u, got)
		}
	}
	s.DockerMode = workspace.DockerModeRootless
	if _, err := daemonOf(d, s, 1000); err == nil {
		t.Error("the plain mode accepted the filter's socket, which has no access list")
	}
}

// FIX-2454-2: the runtime hands the provider the daemon's uid it already learned in filtered mode (so the filter is asked once), and nothing in the plain mode.
func TestTheRuntimeHandsTheProviderTheDaemonsUIDOnlyInFilteredMode(t *testing.T) {
	if got := filteredDaemonUID(workspace.Settings{DockerMode: workspace.DockerModeFiltered}, 1005); got != 1005 {
		t.Errorf("filtered: %d", got)
	}
	for _, mode := range []string{workspace.DockerModeRootless, ""} {
		if got := filteredDaemonUID(workspace.Settings{DockerMode: mode}, 1005); got != 0 {
			t.Errorf("mode %q: %d, want 0", mode, got)
		}
	}
}

// DOCKER-1b (task #2501): `cirak docker-filter --state-volume V [--apps-volume V]` is the filter of volume mode: no state directory, no bind; and its identity says so.
func TestDockerFilterCommandVolumeModeFlags(t *testing.T) {
	d := t.TempDir()
	ok := []string{"--listen", filepath.Join(d, "f.sock"), "--upstream", filepath.Join(d, "u.sock")}
	for name, c := range map[string]struct {
		extra []string
		want  int // exit code of the argument check: 2 is usage, anything else got past it
	}{
		"state volume alone":         {[]string{"--state-volume", "cirak-state"}, -1},
		"both volumes":               {[]string{"--state-volume", "cirak-state", "--apps-volume", "cirak-apps"}, -1},
		"no state dir and no volume": {nil, 2},
		"a volume and a state dir":   {[]string{"--state-volume", "cirak-state", "--state-dir", "/var/lib/x"}, 2},
		"a volume and an apps dir":   {[]string{"--state-volume", "cirak-state", "--apps-dir", "/opt/apps"}, 2},
		"a volume and no link check": {[]string{"--state-volume", "cirak-state", "--no-link-check"}, 2},
		"the apps volume alone":      {[]string{"--apps-volume", "cirak-apps"}, 2},
		"a name with a slash":        {[]string{"--state-volume", "a/b"}, 2},
		"the same volume twice":      {[]string{"--state-volume", "v", "--apps-volume", "v"}, 2},
		"a name with a space":        {[]string{"--state-volume", "a b"}, 2},
	} {
		var out, errb bytes.Buffer
		ctx, cancel := context.WithCancel(context.Background())
		cancel() // an argument that passes is served at once and stopped: it must not block
		code := runDockerFilterCtx(ctx, append(append([]string{}, ok...), c.extra...), &out, &errb)
		if (c.want == 2) != (code == 2) {
			t.Errorf("%s: exit %d (%s), want usage=%v", name, code, errb.String(), c.want == 2)
		}
	}
}

// DOCKER-1b (task #2501): the settings become the provider's volume mode, its uid map, the named daemon uid and the config check's words.
func TestVolumeModeOfTheSettings(t *testing.T) {
	plain := workspace.Settings{Provider: "docker", DockerMode: workspace.DockerModeFiltered, StateDir: "/var/lib/cirak/ws"}
	if volumeModeOf(plain) != nil {
		t.Error("the bind mode has a volume mode")
	}
	vol := plain
	vol.DockerStateVolume, vol.DockerAppsVolume, vol.AppsDir = "cirak-state", "cirak-apps", "/opt/apps"
	vm := volumeModeOf(vol)
	if vm == nil || vm.StateDir != "/var/lib/cirak/ws" || vm.StateVolume != "cirak-state" || vm.AppsDir != "/opt/apps" || vm.AppsVolume != "cirak-apps" {
		t.Fatalf("the volume mode: %+v", vm)
	}
	// the uid map is the identity one in volume mode (no remap on a root daemon), the daemon's own otherwise
	m, err := uidMapFor(workspaceDeps{}, vol, 1000)("/x", 0)
	if err != nil || len(m) != 2 || m[0].Inside != 1 || m[1].Inside != 1001 {
		t.Errorf("the volume uid map: %+v %v", m, err)
	}
	called := false
	d := workspaceDeps{uidMap: func(string, uint32) ([]docker.IDRange, error) { called = true; return nil, nil }}
	_, _ = uidMapFor(d, plain, 1000)("/x", 1005)
	if !called {
		t.Error("the bind mode did not use the daemon's own map")
	}
	// the daemon's uid learned once is handed to the provider only in the bind mode
	if got := filteredDaemonUID(vol, 1005); got != 0 {
		t.Errorf("volume mode hands on %d", got)
	}
}

func TestTheStartupCheckTakesARootDaemonOnlyInVolumeModeAndNamesItsUID(t *testing.T) {
	sock := filepath.Join(t.TempDir(), "f.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"filter":true,"v":1,"rootless":false,"daemon_uid":0,"volume_mode":true}`))
	})}
	go func() { _ = srv.Serve(ln) }()
	defer srv.Close()
	d := workspaceDeps{fs: filterFS{FS: docker.OSFS(), sock: sock}, peer: func(net.Conn) (uint32, error) { return 1007, nil }}
	s := workspace.Settings{Provider: "docker", DockerHost: "unix://" + sock, DockerMode: workspace.DockerModeFiltered, DockerStateVolume: "cirak-state"}
	if got, err := daemonOf(d, s, 1000); err != nil || got != docker.VolumeDaemonUID {
		t.Errorf("volume mode, a root daemon: %d %v", got, err)
	}
	s.DockerStateVolume = ""
	if _, err := daemonOf(d, s, 1000); err == nil {
		t.Error("the bind mode took a root daemon (and a filter in volume mode)")
	}
}

func TestConfigCheckSaysWhatVolumeModeIs(t *testing.T) {
	var out bytes.Buffer
	dockerModeLine(&report{out: &out}, workspace.Settings{Provider: "docker", DockerMode: workspace.DockerModeFiltered, DockerStateVolume: "cirak-state"})
	for _, want := range []string{"volume mode", "cirak-state", "EXPERIMENTAL", "No path of the host is bound", "reaches only", "one wall", "cannot reach another's through a link", "safer way"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("the line lacks %q: %q", want, out.String())
		}
	}
}

// TRIAL-FIX-9: the filter's uid (the owner of its socket) is what the state folders' search entry names, in the filtered bind mode only.
func TestTheFilterUIDIsTheOwnerOfItsSocketInTheFilteredBindModeOnly(t *testing.T) {
	sock := filepath.Join(t.TempDir(), "f.sock")
	d := workspaceDeps{fs: filterFS{FS: docker.OSFS(), sock: sock}, peer: func(net.Conn) (uint32, error) { return 1007, nil }}
	s := workspace.Settings{Provider: "docker", DockerHost: "unix://" + sock, DockerMode: workspace.DockerModeFiltered, DockerDaemonUID: 1005}
	if got := filterUIDOf(d, s, 1000); got != 1007 {
		t.Errorf("filtered bind mode: %d, want 1007", got)
	}
	v := s
	v.DockerStateVolume = "cirak-state"
	r := s
	r.DockerMode = workspace.DockerModeRootless
	for name, x := range map[string]workspace.Settings{"volume mode": v, "the rootless mode": r} {
		if got := filterUIDOf(d, x, 1000); got != 0 {
			t.Errorf("%s: %d, want 0 (nothing else looks at the tree)", name, got)
		}
	}
	bad := workspace.Settings{Provider: "docker", DockerHost: "unix://" + filepath.Join(t.TempDir(), "none.sock"), DockerMode: workspace.DockerModeFiltered, DockerDaemonUID: 1005}
	if got := filterUIDOf(d, bad, 1000); got != 0 {
		t.Errorf("a socket that is not there: %d", got)
	}
}

// the runtime hands the filter's uid to the provider that pins the folders, and to the overlay store's check of the state directory (a pin on the text: the runtime needs a daemon to run)
func TestTheRuntimeGivesTheFiltersUIDToTheProviderAndTheStateDirectoryCheck(t *testing.T) {
	b, err := os.ReadFile("workspaceruntime.go")
	if err != nil {
		t.Fatal(err)
	}
	src := string(b)
	for _, want := range []string{"filterUID := filterUIDOf(d, s, uint32(uid))", "pinnedStateDirCheck(daemon, filterUID)", "FilterUID: filterUID,"} {
		if !strings.Contains(src, want) {
			t.Errorf("workspaceruntime.go lacks %q", want)
		}
	}
}
