package main

import (
	"crypto/tls"
	"net/http"
	"time"

	"github.com/nevzatcirak/cirak/internal/security"
)

// The timeouts of the one HTTP server that mounts /mcp (ADR-034 S1). They are named constants of one constructor because the wait_execution cap
// (execution.MaxWait, 25 s) is serviceable only while the write deadline stays above the cap plus a margin: Go starts the write deadline when the request
// header has been read, so the body read and the wait share it, and a response written after it is dropped. A test reads this constructor and refuses a
// WriteTimeout below MaxWait plus 5 s; main builds the server through it and nowhere else.
const (
	mcpReadHeaderTimeout = 5 * time.Second
	mcpReadTimeout       = 15 * time.Second
	mcpWriteTimeout      = 30 * time.Second
	mcpIdleTimeout       = 60 * time.Second
)

// newMCPHTTPServer builds the Bridge's MCP http.Server.
func newMCPHTTPServer(addr string, h http.Handler) *http.Server {
	return &http.Server{Addr: addr, Handler: h, ReadHeaderTimeout: mcpReadHeaderTimeout, ReadTimeout: mcpReadTimeout, WriteTimeout: mcpWriteTimeout,
		IdleTimeout: mcpIdleTimeout, MaxHeaderBytes: 16 << 10, TLSConfig: &tls.Config{MinVersion: tls.VersionTLS12}}
}

// bridgeMux is the one mux main serves (review #1230 P1). In bearer mode, and in local mode where there is no Remote and Mode() reads bearer, it is today's mux: the exact pattern
// /mcp and nothing else, byte for byte. In both and oauth the Server owns the whole path space: ADR-039 section 5.1's boundary runs on every request and decides which of the five
// paths is admitted (anything else is its 400), so the documents, /authorize and /token reach it. Mounting "/" is only safe because Server.ServeHTTP hands a non-/mcp path to
// the OAuth dispatcher in those two modes alone.
func bridgeMux(h http.Handler, mode security.AuthMode) http.Handler {
	mux := http.NewServeMux()
	if mode == security.ModeBearer {
		mux.Handle("/mcp", h)
	} else {
		mux.Handle("/", h)
	}
	return mux
}
