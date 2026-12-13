package docker

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

// A fake Docker Engine API over a Unix socket: ADR-038 W2 is tested against it and nothing else (no live daemon; that is W7). It records every request so a test can say
// what the provider sent, in which order, and what it never sent (a DELETE, a start, an image pull).

type req struct {
	Method, Path, Query string
	Body                []byte
}

type fakeContainer struct {
	Name   string
	Labels map[string]string
	Image  string
	State  string // created, running, exited, dead
	Body   map[string]any
}

type fakeDaemon struct {
	t          *testing.T
	Socket     string
	mu         sync.Mutex
	reqs       []req
	containers map[string]*fakeContainer
	networks   map[string]map[string]any
	rootless   bool
	imageUser  string
	noImage    bool
	failAll    bool
	backingFS  string
	srv        *http.Server
}

func newFakeDaemon(t *testing.T) *fakeDaemon {
	t.Helper()
	dir, err := os.MkdirTemp("", "fd")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	d := &fakeDaemon{t: t, Socket: filepath.Join(dir, "d.sock"), containers: map[string]*fakeContainer{}, networks: map[string]map[string]any{}, rootless: true, imageUser: "10001", backingFS: "xfs"}
	ln, err := net.Listen("unix", d.Socket)
	if err != nil {
		t.Fatal(err)
	}
	d.srv = &http.Server{Handler: http.HandlerFunc(d.serve)}
	go func() { _ = d.srv.Serve(ln) }()
	t.Cleanup(func() { _ = d.srv.Shutdown(context.Background()) })
	return d
}

func (d *fakeDaemon) requests() []req {
	d.mu.Lock()
	defer d.mu.Unlock()
	return append([]req(nil), d.reqs...)
}

func (d *fakeDaemon) count(method, pathContains string) int {
	n := 0
	for _, r := range d.requests() {
		if r.Method == method && strings.Contains(r.Path, pathContains) {
			n++
		}
	}
	return n
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func (d *fakeDaemon) serve(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	d.mu.Lock()
	d.reqs = append(d.reqs, req{r.Method, r.URL.Path, r.URL.RawQuery, body})
	d.mu.Unlock()
	if d.failAll {
		writeJSON(w, 500, map[string]string{"message": "DAEMONSECRET: boom at /var/lib/docker/overlay2/xyz"})
		return
	}
	p := strings.TrimPrefix(r.URL.Path, "/"+APIVersion)
	d.mu.Lock()
	defer d.mu.Unlock()
	switch {
	case r.Method == http.MethodGet && p == "/info":
		sec := []string{"name=seccomp,profile=builtin"}
		if d.rootless {
			sec = append(sec, "name=rootless")
		}
		writeJSON(w, 200, map[string]any{"SecurityOptions": sec, "DriverStatus": [][]string{{"Backing Filesystem", d.backingFS}}})
	case r.Method == http.MethodGet && strings.HasPrefix(p, "/images/") && strings.HasSuffix(p, "/json"):
		if d.noImage {
			writeJSON(w, 404, map[string]string{"message": "No such image: SECRETREF"})
			return
		}
		writeJSON(w, 200, map[string]any{"Config": map[string]any{"User": d.imageUser}})
	case r.Method == http.MethodPost && p == "/networks/create":
		var b map[string]any
		_ = json.Unmarshal(body, &b)
		name, _ := b["Name"].(string)
		if _, dup := d.networks[name]; dup {
			writeJSON(w, 409, map[string]string{"message": "exists"})
			return
		}
		d.networks[name] = b
		writeJSON(w, 201, map[string]string{"Id": "net-" + name})
	case r.Method == http.MethodPost && p == "/containers/create":
		name := r.URL.Query().Get("name")
		if _, dup := d.containers[name]; dup {
			writeJSON(w, 409, map[string]string{"message": "name in use"})
			return
		}
		var b map[string]any
		_ = json.Unmarshal(body, &b)
		labels := map[string]string{}
		if l, ok := b["Labels"].(map[string]any); ok {
			for k, v := range l {
				labels[k], _ = v.(string)
			}
		}
		img, _ := b["Image"].(string)
		d.containers[name] = &fakeContainer{Name: name, Labels: labels, Image: img, State: "created", Body: b}
		writeJSON(w, 201, map[string]string{"Id": "c-" + name})
	case r.Method == http.MethodPost && strings.HasPrefix(p, "/containers/") && strings.HasSuffix(p, "/start"):
		c := d.containers[strings.TrimSuffix(strings.TrimPrefix(p, "/containers/"), "/start")]
		if c == nil {
			writeJSON(w, 404, map[string]string{"message": "no such container"})
			return
		}
		if c.State == "running" {
			w.WriteHeader(304)
			return
		}
		c.State = "running"
		w.WriteHeader(204)
	case r.Method == http.MethodPost && strings.HasPrefix(p, "/containers/") && strings.HasSuffix(p, "/stop"):
		c := d.containers[strings.TrimSuffix(strings.TrimPrefix(p, "/containers/"), "/stop")]
		if c == nil {
			writeJSON(w, 404, map[string]string{"message": "no such container"})
			return
		}
		if c.State != "running" {
			w.WriteHeader(304)
			return
		}
		c.State = "exited"
		w.WriteHeader(204)
	case r.Method == http.MethodGet && p == "/containers/json":
		var filters map[string][]string
		_ = json.Unmarshal([]byte(r.URL.Query().Get("filters")), &filters)
		var out []map[string]any
		for _, c := range d.containers {
			ok := true
			for _, l := range filters["label"] {
				k, v, _ := strings.Cut(l, "=")
				if c.Labels[k] != v {
					ok = false
				}
			}
			if ok {
				out = append(out, map[string]any{"Id": "c-" + c.Name, "Names": []string{"/" + c.Name}, "Labels": c.Labels, "State": c.State})
			}
		}
		writeJSON(w, 200, out)
	case r.Method == http.MethodGet && strings.HasPrefix(p, "/containers/") && strings.HasSuffix(p, "/json"):
		c := d.containers[strings.TrimSuffix(strings.TrimPrefix(p, "/containers/"), "/json")]
		if c == nil {
			writeJSON(w, 404, map[string]string{"message": "no such container"})
			return
		}
		writeJSON(w, 200, map[string]any{"Id": "c-" + c.Name, "Config": map[string]any{"Labels": c.Labels}, "State": map[string]any{"Status": c.State}})
	default:
		writeJSON(w, 405, map[string]string{"message": "not supported by the fake: " + r.Method + " " + url.PathEscape(p)})
	}
}

// plant puts a container the provider did not create (an orphan) into the daemon.
func (d *fakeDaemon) plant(name, workspace, bridge, state string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.containers[name] = &fakeContainer{Name: name, Labels: map[string]string{"cirak.workspace": workspace, "cirak.bridge": bridge}, State: state}
}

func (d *fakeDaemon) setState(name, state string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if c := d.containers[name]; c != nil {
		c.State = state
	}
}
