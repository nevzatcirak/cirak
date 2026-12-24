package imagebuild

import (
	"archive/tar"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// A fake Docker Engine over a Unix socket: ADR-038 A1 T2 is tested against it and nothing else (no live daemon, no network, no registry). It records every request and
// the tar it was sent, so a test can say what the daemon was shown and what it was never asked.

type call struct {
	Method, Path, Query string
	Header              http.Header
	Body                []byte
}

type fakeBuild struct {
	t       *testing.T
	Socket  string
	mu      sync.Mutex
	calls   []call
	images  map[string]int64 // image id -> size
	nextID  int
	srv     *http.Server
	failAt  string // "error": answer a build error line; "status": answer 500; "noaux", "twoaux", "badid", "hang", "big" (output over any limit), "text" (error with secret text)
	wrongID bool   // the inspect answers another Id
	size    int64  // the size the inspect reports for a new image
}

func newFakeBuild(t *testing.T) *fakeBuild {
	t.Helper()
	dir, err := os.MkdirTemp("", "ib")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	f := &fakeBuild{t: t, Socket: filepath.Join(dir, "d.sock"), images: map[string]int64{}, size: 1000}
	ln, err := net.Listen("unix", f.Socket)
	if err != nil {
		t.Fatal(err)
	}
	f.srv = &http.Server{Handler: http.HandlerFunc(f.serve)}
	go func() { _ = f.srv.Serve(ln) }()
	t.Cleanup(func() { _ = f.srv.Close() })
	return f
}

func (f *fakeBuild) dial(ctx context.Context) (net.Conn, error) {
	return (&net.Dialer{Timeout: 5 * time.Second}).DialContext(ctx, "unix", f.Socket)
}

func (f *fakeBuild) serve(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(io.LimitReader(r.Body, 64<<20))
	path := strings.TrimPrefix(r.URL.Path, "/v1.44") // the client's API version prefix
	f.mu.Lock()
	f.calls = append(f.calls, call{r.Method, path, r.URL.RawQuery, r.Header.Clone(), body})
	mode := f.failAt
	f.mu.Unlock()
	switch {
	case r.Method == "POST" && path == "/build":
		f.build(w, mode)
	case r.Method == "GET" && strings.HasPrefix(path, "/images/") && strings.HasSuffix(path, "/json"):
		id := strings.TrimSuffix(strings.TrimPrefix(path, "/images/"), "/json")
		f.mu.Lock()
		size, ok := f.images[id]
		wrong := f.wrongID
		f.mu.Unlock()
		if !ok {
			http.Error(w, `{"message":"no such image SECRET-TEXT"}`, 404)
			return
		}
		if wrong {
			id = "sha256:" + strings.Repeat("e", 64)
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"Id": id, "Size": size})
	default:
		http.Error(w, `{"message":"not found"}`, 404)
	}
}

func (f *fakeBuild) build(w http.ResponseWriter, mode string) {
	f.mu.Lock()
	f.nextID++
	id := fmt.Sprintf("sha256:%064x", f.nextID)
	size := f.size
	f.mu.Unlock()
	enc := json.NewEncoder(w)
	switch mode {
	case "status":
		http.Error(w, `{"message":"boom SECRET-TEXT"}`, 500)
		return
	case "hang":
		time.Sleep(5 * time.Second)
		return
	case "error":
		_ = enc.Encode(map[string]any{"stream": "Step 1/2 : FROM x\n"})
		_ = enc.Encode(map[string]any{"error": "the step failed", "errorDetail": map[string]any{"message": "the step failed"}})
		return
	case "text":
		_ = enc.Encode(map[string]any{"error": "token ghp_SECRET-TEXT leaked", "errorDetail": map[string]any{"message": "SECRET-TEXT"}})
		return
	case "big":
		for i := 0; i < 400; i++ {
			_ = enc.Encode(map[string]any{"stream": strings.Repeat("x", 1000) + "\n"})
		}
	case "noaux":
		_ = enc.Encode(map[string]any{"stream": "Successfully built\n"})
		return
	case "twoaux":
		_ = enc.Encode(map[string]any{"aux": map[string]any{"ID": id}})
		_ = enc.Encode(map[string]any{"aux": map[string]any{"ID": "sha256:" + strings.Repeat("d", 64)}})
		return
	case "badid":
		_ = enc.Encode(map[string]any{"aux": map[string]any{"ID": "sha256:SHORT"}})
		return
	}
	f.mu.Lock()
	f.images[id] = size
	f.mu.Unlock()
	_ = enc.Encode(map[string]any{"stream": "Step 1/1 : FROM scratch\n"})
	_ = enc.Encode(map[string]any{"aux": map[string]any{"ID": id}})
	_ = enc.Encode(map[string]any{"stream": "Successfully built\n"})
}

func (f *fakeBuild) count(method, path string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for _, c := range f.calls {
		if c.Method == method && c.Path == path {
			n++
		}
	}
	return n
}

func (f *fakeBuild) all() []call {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]call(nil), f.calls...)
}

func (f *fakeBuild) lastBuild() (call, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for i := len(f.calls) - 1; i >= 0; i-- {
		if f.calls[i].Method == "POST" && f.calls[i].Path == "/build" {
			return f.calls[i], true
		}
	}
	return call{}, false
}

// untar lists the entries of a tar body (name -> content).
func untar(t *testing.T, b []byte) map[string]string {
	t.Helper()
	out := map[string]string{}
	tr := tar.NewReader(bytes.NewReader(b))
	for {
		h, err := tr.Next()
		if err == io.EOF {
			return out
		}
		if err != nil {
			t.Fatalf("the body is not a tar: %v", err)
		}
		data, _ := io.ReadAll(tr)
		out[h.Name] = string(data)
	}
}

// shortDir is a private 0700 directory under a short TMPDIR (the socket paths stay under 108 bytes).
func shortDir(t *testing.T) string {
	t.Helper()
	d, err := os.MkdirTemp("", "ibw")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(d, 0o700); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(d) })
	return d
}

func write(t *testing.T, root, rel, data string, mode os.FileMode) {
	t.Helper()
	p := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(data), mode); err != nil {
		t.Fatal(err)
	}
}

var fixedTime = time.Unix(1_000_000_000, 0)

func tarHeaders(t *testing.T, b []byte) []*tar.Header {
	t.Helper()
	var out []*tar.Header
	tr := tar.NewReader(bytes.NewReader(b))
	for {
		h, err := tr.Next()
		if err == io.EOF {
			return out
		}
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, h)
	}
}
