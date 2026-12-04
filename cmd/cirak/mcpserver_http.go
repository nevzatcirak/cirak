package main

import (
	"crypto/tls"
	"net/http"
	"time"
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
