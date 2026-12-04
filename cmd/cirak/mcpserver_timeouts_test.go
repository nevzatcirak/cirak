package main

import (
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/nevzatcirak/cirak/internal/execution"
)

// ADR-034 S1 (B P2-1, C P3-1): the cap of wait_execution (25 s) is serviceable only while the production server's WriteTimeout stays above the cap plus
// a margin. The timeouts are named constants of one constructor, and these tests (never skipped) read what that constructor builds.
func TestMCPServerWriteTimeoutLeavesTheWaitCapItsMargin(t *testing.T) {
	srv := newMCPHTTPServer("127.0.0.1:0", http.NewServeMux())
	const margin = 5 * time.Second
	if srv.WriteTimeout < execution.MaxWait+margin {
		t.Fatalf("WriteTimeout = %v, want at least MaxWait (%v) + %v: a 25 s wait would have its response dropped", srv.WriteTimeout, execution.MaxWait, margin)
	}
	if srv.WriteTimeout != mcpWriteTimeout || srv.ReadTimeout != mcpReadTimeout || srv.ReadHeaderTimeout != mcpReadHeaderTimeout || srv.IdleTimeout != mcpIdleTimeout {
		t.Fatalf("the server does not use the named constants: %v/%v/%v/%v", srv.ReadHeaderTimeout, srv.ReadTimeout, srv.WriteTimeout, srv.IdleTimeout)
	}
	if srv.MaxHeaderBytes != 16<<10 || srv.TLSConfig == nil || srv.TLSConfig.MinVersion == 0 {
		t.Fatalf("header bound or TLS minimum lost: %d %+v", srv.MaxHeaderBytes, srv.TLSConfig)
	}
	// the body is read inside the same write deadline, so the read bound must not exceed it
	if srv.ReadTimeout >= srv.WriteTimeout {
		t.Fatalf("ReadTimeout %v is not below WriteTimeout %v", srv.ReadTimeout, srv.WriteTimeout)
	}
}

// main builds the server only through the constructor: no inline http.Server literal (or WriteTimeout literal) is left to drift from the tested one.
func TestMainBuildsTheMCPServerThroughTheConstructor(t *testing.T) {
	raw, err := os.ReadFile("main.go")
	if err != nil {
		t.Fatal(err)
	}
	src := string(raw)
	if !strings.Contains(src, "newMCPHTTPServer(") {
		t.Fatal("main.go does not build the server through newMCPHTTPServer")
	}
	for _, banned := range []string{"http.Server{", "WriteTimeout:"} {
		if strings.Contains(src, banned) {
			t.Errorf("main.go still carries %q: the server timeouts must live in the tested constructor", banned)
		}
	}
}
