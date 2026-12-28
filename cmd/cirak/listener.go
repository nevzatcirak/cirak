package main

import (
	"errors"
	"fmt"
	"net"
	"syscall"
	"time"

	"github.com/nevzatcirak/cirak/internal/admin"
)

// bindBridge binds the MCP listener explicitly (ADR-032 S2, item 1), so the address the kernel returned is known before
// serving: a wildcard host or port 0 is reported as bound, never as the configured spelling. record is called only after a
// successful bind; a failed bind records nothing and never serves. The returned line is the one start-up log line.
func bindBridge(addr string, tls bool, record func(admin.Listener), now func() time.Time) (net.Listener, string, error) {
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return nil, "", err
	}
	bound := ln.Addr().String()
	if record != nil {
		record(admin.Listener{Bound: bound, TLS: tls, StartedAt: now().UTC().Format(time.RFC3339)})
	}
	return ln, fmt.Sprintf("Bridge listening on %s (bound %s, tls=%t)", addr, bound, tls), nil
}

// secondStartRefusal is the start's plain sentence for a TCP address that is taken (FIX-SECOND-SERVE, incident #2315): most often the same service is already
// running with this configuration. It is said before anything else was opened, so nothing was changed. Any other bind error is returned as it is.
func secondStartRefusal(what, addr string, err error) error {
	if !errors.Is(err, syscall.EADDRINUSE) {
		return err
	}
	return fmt.Errorf("refusing to start: %s is already running on %s (or another program listens there): see `cirak status`, stop it first with `cirak stop`; nothing was changed", what, addr)
}
