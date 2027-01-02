package docker

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nevzatcirak/cirak/internal/workspace"
)

// TRIAL-FIX-9: "I may not look" and "it is a link" are two answers with two rule names, and the filter writes its refusals to its own log.

func TestAFolderTheFilterMayNotSearchIsUnseenAndNotALink(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root searches every folder")
	}
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "ws_a", "work"), 0o700); err != nil {
		t.Fatal(err)
	}
	f := &Filter{stateDir: root, rootDir: root, off: map[string]bool{}}
	src := filepath.Join(root, "ws_a", "work")
	m := map[string]any{"Type": "bind", "Source": src, "Target": "/work"}
	if why := f.mount(m, "ws_a"); why != "" {
		t.Fatalf("a folder the filter may search: %q", why)
	}
	if err := os.Chmod(filepath.Join(root, "ws_a"), 0); err != nil { // the filter's user has no search entry there
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(filepath.Join(root, "ws_a"), 0o700) })
	if why := f.mount(m, "ws_a"); why != "mount-unseen" {
		t.Errorf("a folder it may not search: %q, want mount-unseen", why)
	}
	f.off = map[string]bool{"mount-unseen": true}
	if why := f.mount(m, "ws_a"); why != "" {
		t.Errorf("with its rule off only mount-unseen lets it through: %q", why)
	}
}

func TestTheFilterWritesItsRefusalsToItsOwnLogWithoutIdsAndBoundedPerMinute(t *testing.T) {
	var mu sync.Mutex
	var lines []string
	now := time.Date(2027, 1, 1, 12, 0, 0, 0, time.UTC)
	f := &Filter{off: map[string]bool{}, now: func() time.Time { return now }, logf: func(format string, a ...any) {
		mu.Lock()
		lines = append(lines, fmt.Sprintf(format, a...))
		mu.Unlock()
	}}
	id := "ws_" + strings.Repeat("a", 26)
	f.note("POST /v1.44/containers/create", "mount-unseen")
	f.note("POST /v1.44/containers/"+strings.Repeat("a", 64)+"/start", "start-unseen")
	f.note("DELETE /v1.44/containers/cirak-ws-"+id, "name")
	f.note("GET /v1.44/info", "") // an admitted call writes nothing
	want := []string{
		"filter: refused POST /containers/create (rule mount-unseen)",
		"filter: refused POST /containers/{id}/start (rule start-unseen)",
		"filter: refused DELETE /containers/{id} (rule name)",
	}
	if strings.Join(lines, "\n") != strings.Join(want, "\n") {
		t.Errorf("the log:\n%s", strings.Join(lines, "\n"))
	}
	for _, l := range lines {
		if strings.Contains(l, id) || strings.Contains(l, strings.Repeat("a", 12)) {
			t.Errorf("an id in the log: %s", l)
		}
	}
	lines = nil
	for i := 0; i < 100; i++ {
		f.note("POST /v1.44/containers/create", "mount-unseen")
	}
	if len(lines) != filterLogMax-3+1 { // three lines are in this minute already, then one line that says the rest is not written
		t.Errorf("%d lines in the minute, want %d", len(lines), filterLogMax-3+1)
	}
	if !strings.Contains(lines[len(lines)-1], "more refusals in this minute are not written") {
		t.Errorf("the last line: %s", lines[len(lines)-1])
	}
	now = now.Add(61 * time.Second) // the next minute writes again
	lines = nil
	f.note("POST /v1.44/containers/create", "mount-link")
	if len(lines) != 1 || !strings.Contains(lines[0], "(rule mount-link)") {
		t.Errorf("the next minute: %v", lines)
	}
}

func TestRouteOfTakesOutEveryIdAndLeavesTheKindOfCall(t *testing.T) {
	for in, want := range map[string]string{
		"/v1.44/containers/create":                                            "/containers/create",
		"/v1.44/containers/" + strings.Repeat("0", 64) + "/json":              "/containers/{id}/json",
		"/v1.44/exec/" + strings.Repeat("f", 64) + "/start":                   "/exec/{id}/start",
		"/v1.44/containers/cirak-ws-ws_" + strings.Repeat("b", 26) + "/start": "/containers/{id}/start",
		"/v1.44/networks/cirak-ws-ws_" + strings.Repeat("b", 26):              "/networks/{id}",
		"/info": "/info",
	} {
		if got := RouteOf(in); got != want {
			t.Errorf("RouteOf(%q) = %q, want %q", in, got, want)
		}
	}
}

// TRIAL-FIX-9: a 403 of the FILTER is a closed reason of its own ("could not reach the container daemon" is untrue there); a 403 of anything else is still the status only.
func TestTheFiltersOwn403IsItsOwnReasonAndAnyOtherIsStillOnlyAStatus(t *testing.T) {
	serve := func(body string) *Engine {
		sock := filepath.Join(t.TempDir(), "f.sock")
		ln, err := net.Listen("unix", sock)
		if err != nil {
			t.Fatal(err)
		}
		srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { http.Error(w, body, http.StatusForbidden) })}
		go func() { _ = srv.Serve(ln) }()
		t.Cleanup(func() { _ = srv.Close() })
		return NewEngine(sock, func(net.Conn) error { return nil })
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_, err := serve(`{"message":"refused by the filter"}`).InspectImage(ctx, "registry.example/ws@sha256:"+strings.Repeat("a", 64))
	var we *workspace.Error
	if !errors.As(err, &we) || we.Reason != workspace.ReasonFilterRefused {
		t.Errorf("the filter's refusal: %v", err)
	}
	if got := fail(err); !errors.As(got, &we) || we.Reason != workspace.ReasonFilterRefused {
		t.Errorf("fail() turned it into %v", got)
	}
	_, err = serve(`{"message":"permission denied"}`).InspectImage(ctx, "registry.example/ws@sha256:"+strings.Repeat("a", 64))
	if status(err) != http.StatusForbidden {
		t.Errorf("a 403 of the daemon: %v", err)
	}
}

// TRIAL-FIX-10 (P3-2, P3-3 of #3165): a bare workspace name is an id too, a route is one short line, and the start check's own word is written.
func TestRouteOfTakesAWorkspaceNameThatStandsAlone(t *testing.T) {
	id := "ws_" + strings.Repeat("b", 26)
	for in, want := range map[string]string{
		"/v1.44/networks/" + id:                             "/networks/{id}",
		"/v1.44/containers/" + id + "/json":                 "/containers/{id}/json",
		"/v1.44/volumes/cirak-x_" + strings.Repeat("c", 26): "/volumes/{id}",
	} {
		if got := RouteOf(in); got != want {
			t.Errorf("RouteOf(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestARouteInTheLogIsOneShortLine(t *testing.T) {
	got := RouteOf("/v1.44/containers/create\nfilter: forged line\r\x00" + strings.Repeat("x", 500))
	if strings.ContainsAny(got, "\n\r\x00") || len(got) > routeMax+3 {
		t.Errorf("%d bytes: %q", len(got), got)
	}
}

func TestAStartThatTheFilterMayNotLookAtIsRefusedAsStartUnseen(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root searches every folder")
	}
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "ws_a", "work"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(filepath.Join(root, "ws_a"), 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(filepath.Join(root, "ws_a"), 0o700) })
	sock := filepath.Join(t.TempDir(), "d.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	src := filepath.Join(root, "ws_a", "work")
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"Mounts":[{"Type":"bind","Source":"` + src + `"}]}`))
	})}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() { _ = srv.Close() })
	tr := &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "unix", sock)
	}}
	f := &Filter{stateDir: root, rootDir: root, off: map[string]bool{}}
	if w := f.startLinks(context.Background(), tr, "cirak-ws-x"); w != "start-unseen" {
		t.Errorf("a source the filter may not search: %q, want start-unseen", w)
	}
	_ = os.Chmod(filepath.Join(root, "ws_a"), 0o700)
	if w := f.startLinks(context.Background(), tr, "cirak-ws-x"); w != "" {
		t.Errorf("a source it may search: %q", w)
	}
}
