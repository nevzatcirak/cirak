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
