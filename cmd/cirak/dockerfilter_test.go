package main

import (
	"bytes"
	"context"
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
