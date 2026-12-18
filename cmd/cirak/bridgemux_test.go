package main

import (
	"context"
	"crypto/tls"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/nevzatcirak/cirak/internal/adapters/opencode"
	"github.com/nevzatcirak/cirak/internal/execution"
	"github.com/nevzatcirak/cirak/internal/security"
)

// Review #1230 (B) P1, task #1239: the production mux mounted only the exact pattern /mcp, so in both and oauth the new paths never reached Server.ServeHTTP (a plain mux 404,
// no boundary, and the 401 challenge named a metadata URL that 404ed). These tests build the mux with bridgeMux, the function main.go serves, over the real Server and the real
// boundary, behind TLS, and speak to it the way a client does.

const muxOrigin = "https://bridge.example"

func muxFixture(t *testing.T, mode security.AuthMode) *httptest.Server {
	t.Helper()
	client, err := opencode.New("http://127.0.0.1:1", "", "")
	if err != nil {
		t.Fatal(err)
	}
	runs := execution.NewWithTiming(&relayRunner{directory: t.TempDir()}, 30*time.Second, 50*time.Millisecond)
	t.Cleanup(runs.Close)
	pol, err := security.New([]string{t.TempDir()}, []string{"ses_a"})
	if err != nil {
		t.Fatal(err)
	}
	exp := time.Now().Add(time.Hour)
	rem, err := security.NewRemoteWithMode(muxOrigin, "operator", exp, 24*time.Hour, mode)
	if err != nil {
		t.Fatal(err)
	}
	token := ""
	if mode != security.ModeOAuth {
		token = strings.Repeat("t", 32)
	}
	srv := newMCPServer(client, runs, token, pol, rem, false, nil)
	ts := httptest.NewUnstartedServer(bridgeMux(srv, rem.Mode()))
	ts.TLS = &tls.Config{MinVersion: tls.VersionTLS12}
	ts.StartTLS()
	t.Cleanup(ts.Close)
	return ts
}

func muxGet(t *testing.T, ts *httptest.Server, method, path string) (int, http.Header, string) {
	t.Helper()
	req, err := http.NewRequestWithContext(context.Background(), method, ts.URL+path, nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Host = "bridge.example"
	resp, err := ts.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, resp.Header, string(b)
}

func TestTheProductionMuxServesTheMetadataDocumentsInBothAndOAuth(t *testing.T) {
	for _, mode := range []security.AuthMode{security.ModeBoth, security.ModeOAuth} {
		ts := muxFixture(t, mode)
		for path, want := range map[string]string{
			"/.well-known/oauth-protected-resource":   string(security.ProtectedResourceMetadata(muxOrigin)),
			"/.well-known/oauth-authorization-server": string(security.AuthorizationServerMetadata(muxOrigin)),
		} {
			code, h, body := muxGet(t, ts, http.MethodGet, path)
			if code != 200 || body != want || h.Get("Content-Type") != "application/json" || h.Get("Cache-Control") != "no-store" {
				t.Errorf("%s %s: %d %q cache=%q", mode, path, code, body, h.Get("Cache-Control"))
			}
		}
		// the 401 challenge names a URL that now answers
		code, h, _ := muxGet(t, ts, http.MethodPost, "/mcp")
		if code != 401 || !strings.Contains(h.Get("WWW-Authenticate"), `resource_metadata="`+muxOrigin+`/.well-known/oauth-protected-resource"`) {
			t.Errorf("%s: /mcp %d %q", mode, code, h.Get("WWW-Authenticate"))
		}
		// /authorize and /token are admitted and answer 404 from the Server (not built until S2/S3), with the boundary's headers
		for _, p := range []string{"/authorize", "/token"} {
			if code, h, _ := muxGet(t, ts, http.MethodGet, p); code != 404 || h.Get("Cache-Control") != "no-store" {
				t.Errorf("%s %s: %d cache=%q (a mux 404 has no boundary)", mode, p, code, h.Get("Cache-Control"))
			}
		}
	}
}

func TestTheProductionMuxRunsTheBoundaryOnEveryPathInBothAndOAuth(t *testing.T) {
	for _, mode := range []security.AuthMode{security.ModeBoth, security.ModeOAuth} {
		ts := muxFixture(t, mode)
		for _, p := range []string{"/other", "/mcp/x", "/.well-known/oauth-protected-resource/mcp", "/.well-known/other", "/authorize/x"} {
			if code, h, _ := muxGet(t, ts, http.MethodGet, p); code != 400 || h.Get("Cache-Control") != "no-store" {
				t.Errorf("%s %s: %d, want the boundary's 400", mode, p, code)
			}
		}
		if code, _, _ := muxGet(t, ts, http.MethodGet, "/.well-known/oauth-protected-resource?x=1"); code != 400 {
			t.Errorf("%s: a query on a document: %d", mode, code)
		}
	}
}

func TestTheProductionMuxInBearerModeIsTodaysMux(t *testing.T) {
	ts := muxFixture(t, security.ModeBearer)
	for _, p := range []string{"/.well-known/oauth-protected-resource", "/.well-known/oauth-authorization-server", "/authorize", "/token", "/other"} {
		code, h, body := muxGet(t, ts, http.MethodGet, p)
		if code != 404 || body != "404 page not found\n" || h.Get("Cache-Control") != "" {
			t.Errorf("bearer %s: %d %q cache=%q, want the mux's own 404 as today", p, code, body, h.Get("Cache-Control"))
		}
	}
	code, h, _ := muxGet(t, ts, http.MethodPost, "/mcp")
	if code != 401 || h.Get("WWW-Authenticate") != `Bearer realm="cirak"` {
		t.Errorf("bearer /mcp: %d %q", code, h.Get("WWW-Authenticate"))
	}
}

// Local mode has no Remote: its mux is today's, and a nil Remote reports the bearer mode.
func TestTheLocalMuxServesOnlyMCP(t *testing.T) {
	var rem *security.Remote
	if rem.Mode() != security.ModeBearer {
		t.Fatalf("a nil Remote reports %q", rem.Mode())
	}
	ts := httptest.NewServer(bridgeMux(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte("mcp")) }), rem.Mode()))
	t.Cleanup(ts.Close)
	for p, want := range map[string]int{"/mcp": 200, "/other": 404, "/authorize": 404, "/.well-known/oauth-protected-resource": 404} {
		resp, err := http.Get(ts.URL + p)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != want {
			t.Errorf("local %s: %d, want %d", p, resp.StatusCode, want)
		}
	}
}

// main.go must serve the mux bridgeMux builds: the P1 was a mux built inline, which no test saw.
func TestMainServesTheBridgeMux(t *testing.T) {
	b, err := os.ReadFile("main.go")
	if err != nil {
		t.Fatal(err)
	}
	src := string(b)
	if !strings.Contains(src, "newMCPHTTPServer(cfg.addr, bridgeMux(mcpServer, cfg.remote.Mode()))") {
		t.Error("main.go does not serve bridgeMux(mcpServer, cfg.remote.Mode())")
	}
	if strings.Contains(src, `mux.Handle("/mcp"`) || strings.Contains(src, "http.NewServeMux()") {
		t.Error("main.go builds a mux of its own again")
	}
}
