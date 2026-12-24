package dashboard

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"sync"
	"sync/atomic"
	"time"
)

// Server is a running dashboard listener.
type Server struct {
	ln      net.Listener
	srv     *http.Server
	closing atomic.Bool

	mu      sync.Mutex
	cleanup []func()
}

// AtShutdown registers f to run once when Shutdown has stopped the listener (the
// Bridge uses it to put the original process logger back).
func (s *Server) AtShutdown(f func()) {
	s.mu.Lock()
	s.cleanup = append(s.cleanup, f)
	s.mu.Unlock()
}

// Open starts the dashboard if cfg enables it and returns nil, nil otherwise
// (disabled by default: no listener, no port, no socket). It validates the
// transport before binding anything: a unix socket must sit in a directory that
// uid owns with mode exactly 0700; a TCP address must be a loopback IP literal.
// uid is the service user that must own the socket directory.
func Open(cfg Config, src Source, uid int) (*Server, error) {
	return OpenWithOptions(cfg, src, uid, Options{})
}

// OpenWithOptions is Open with the optional parts of the handler (the audit feed).
func OpenWithOptions(cfg Config, src Source, uid int, opts Options) (*Server, error) {
	if !cfg.Enabled() {
		return nil, nil
	}
	if cfg.Socket != "" && cfg.Addr != "" {
		return nil, fmt.Errorf("set only one of CIRAK_DASHBOARD_SOCKET and CIRAK_DASHBOARD_ADDR")
	}
	var (
		ln    net.Listener
		hosts []string
		err   error
	)
	if cfg.Socket != "" {
		if ln, err = listenUnix(cfg.Socket, uid); err != nil {
			return nil, err
		}
	} else {
		if err = ValidateAddr(cfg.Addr); err != nil {
			return nil, err
		}
		if ln, err = net.Listen("tcp", cfg.Addr); err != nil {
			return nil, fmt.Errorf("listen on CIRAK_DASHBOARD_ADDR: %w", err)
		}
		// Defence in depth: the bound address must still be loopback.
		if ta, ok := ln.Addr().(*net.TCPAddr); !ok || !ta.IP.IsLoopback() || ta.IP.IsUnspecified() {
			_ = ln.Close()
			return nil, fmt.Errorf("CIRAK_DASHBOARD_ADDR bound a non-loopback address %s", ln.Addr())
		}
		hosts = DefaultHosts
	}
	if opts.Label == "" {
		opts.Label = cfg.Label
	}
	opts.CodeToStarter = cfg.Socket != "" // by construction: the TCP listener never draws a device code, whatever its caller sends or asks for (FIX-CN5-2)
	s := &Server{ln: ln, srv: &http.Server{
		Handler:           NewHandlerOptions(src, hosts, opts),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       15 * time.Second,
		WriteTimeout:      30 * time.Second,
		IdleTimeout:       60 * time.Second,
		MaxHeaderBytes:    16 << 10,
	}}
	go func() {
		// A Serve error caused by our own Shutdown (the listener closed under it)
		// is expected and not logged.
		if err := s.srv.Serve(ln); serveErrorIsLogged(err, s.closing.Load()) {
			log.Printf("dashboard stopped: %v", err)
		}
	}()
	return s, nil
}

// serveErrorIsLogged reports whether an error returned by http.Server.Serve is a real failure to log: not nil, not
// http.ErrServerClosed, and not the closed-listener error our own Shutdown causes (cleanup sweep C, #198 P3-2:
// extracted so that the filter has a test).
func serveErrorIsLogged(err error, closing bool) bool {
	return err != nil && err != http.ErrServerClosed && !(closing && errors.Is(err, net.ErrClosed))
}

// Addr returns the listener address.
func (s *Server) Addr() net.Addr { return s.ln.Addr() }

// Shutdown stops accepting and waits for in-flight requests until ctx ends. It
// closes the listener itself, first, so the listener is closed when Shutdown
// returns even if it runs before the Serve goroutine has handed the listener to
// the http.Server (review #194 P2-1; http.Server.Shutdown can only close a
// listener it already tracks). A unix socket file is removed by the close. It
// is safe to call more than once.
func (s *Server) Shutdown(ctx context.Context) error {
	s.closing.Store(true)
	// Both steps are always attempted and their errors are joined (cleanup sweep C, #199 P3-3 / #198 P3-5): a
	// failed listener close (a unix socket that cannot be unlinked) must not leave the http.Server running and
	// in-flight requests undrained.
	var errs []error
	if err := s.ln.Close(); err != nil && !errors.Is(err, net.ErrClosed) {
		errs = append(errs, err)
	}
	// http.Server.Shutdown closes the listeners it tracks too and reports the
	// error of closing the one we already closed: that is expected, not a failure.
	if err := s.srv.Shutdown(ctx); err != nil && !errors.Is(err, net.ErrClosed) {
		errs = append(errs, err)
	}
	s.mu.Lock()
	cleanup := s.cleanup
	s.cleanup = nil
	s.mu.Unlock()
	for _, f := range cleanup {
		f()
	}
	return errors.Join(errs...)
}
