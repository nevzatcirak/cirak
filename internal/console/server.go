package console

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"github.com/nevzatcirak/cirak/internal/config"
	"github.com/nevzatcirak/cirak/internal/console/loginstate"
	"github.com/nevzatcirak/cirak/internal/passauth"
	"log/slog"
	"net"
	"net/http"
	"time"
)

// Server is the TLS listener around a Gate.
type Server struct {
	cfg  Config
	gate *Gate
	tls  *tls.Config
}

// Open validates the configuration (the start refusal), reads the secret file and the certificate, and builds the
// gate. It binds nothing: a bad configuration never gets as far as a listener.
func Open(cfg Config, serviceUID uint32) (*Server, error) {
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	secret, err := ReadGateSecret(cfg.GateSecretFile, serviceUID)
	if err != nil {
		return nil, err
	}
	cert, err := tls.LoadX509KeyPair(cfg.TLSCert, cfg.TLSKey)
	if err != nil {
		return nil, errors.New("console.tls_cert / console.tls_key: cannot load the certificate and key pair")
	}
	opts := Options{Hosts: cfg.Hosts, Secret: secret, Identity: cfg.Identities[0], SocketPath: cfg.Socket, ProjectsSocketPath: cfg.ProjectsSocket, ExtensionsSocketPath: cfg.ExtensionsSocket, WorkersSocketPath: cfg.WorkersSocket, ProfilesSocketPath: cfg.ProfilesSocket, WorkspacesSocketPath: cfg.WorkspacesSocket, LoginSocketPath: cfg.LoginSocket, SettingsSocketPath: cfg.SettingsSocket}
	if err := CheckWayIn(cfg, serviceUID); err != nil { // LOGIN-L2: the forward-auth path is never closed without a way in
		return nil, err
	}
	if (cfg.Login == "both" || cfg.Login == "oidc") && len(cfg.Providers) == 1 { // LOGIN-L1: the gate's own login through one provider, beside the forward-auth path (alone with login=oidc, LOGIN-L2)
		p := cfg.Providers[0]
		cs, err := ReadClientSecret(p.ClientSecretFile, serviceUID)
		if err != nil {
			return nil, err
		}
		opts.OIDC = oidcOptionsOf(cfg, p, cs)
		opts.OIDC.State = &LoginState{Store: &loginstate.Store{Path: cfg.LoginStateFile, Place: &serviceUID}, Provider: p, Mode: cfg.Login, Host: cfg.Hosts[0]}
	}
	if cfg.PasswordDir != "" { // FIRST-LOGIN (D188): the password sign-in; with no password the setup code is made now and printed once in the log
		pw, err := passauth.Open(passauth.Options{Dir: cfg.PasswordDir, Log: func(m string) { slog.Info("console password sign-in: " + m) }})
		if err != nil {
			return nil, err
		}
		if c := pw.StartCode(); c != "" && len(cfg.TrustedProxies) == 0 { // D191: the first start says what to do behind a proxy
			slog.Info("console password sign-in: if a reverse proxy sits in front of this console, set console.trusted_proxies (CIRAK_CONSOLE_TRUSTED_PROXIES) to its address before you open the page: " +
				"without it every visitor behind the proxy is counted as one address, so a person outside slows the owner's wrong tries with their own (the right setup code is never refused). With no proxy, ignore this line.")
		}
		opts.Password = pw
		opts.TrustedProxies = cfg.TrustedProxies
	}
	gate, err := NewGate(opts)
	if err != nil {
		return nil, err
	}
	return &Server{cfg: cfg, gate: gate, tls: &tls.Config{Certificates: []tls.Certificate{cert}, MinVersion: tls.VersionTLS12, NextProtos: []string{"h2", "http/1.1"}}}, nil
}

// Addr is the configured listen address.
func (s *Server) Addr() string { return s.cfg.Listen }

// Listen binds the configured address.
func (s *Server) Listen() (net.Listener, error) {
	ln, err := net.Listen("tcp", s.cfg.Listen)
	if err != nil {
		return nil, fmt.Errorf("console.listen %s: %w", s.cfg.Listen, err)
	}
	return ln, nil
}

// Serve serves TLS on ln until ctx ends, then closes the listener. TLS is the only mode: there is no plain listener.
func (s *Server) Serve(ctx context.Context, ln net.Listener) error {
	srv := &http.Server{
		Handler: s.gate, TLSConfig: s.tls, ReadHeaderTimeout: 10 * time.Second, ReadTimeout: 30 * time.Second,
		WriteTimeout: 60 * time.Second, IdleTimeout: 60 * time.Second, MaxHeaderBytes: 16 << 10,
	}
	stopped := make(chan struct{})
	go func() {
		select {
		case <-ctx.Done():
			shut, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			if srv.Shutdown(shut) != nil {
				_ = srv.Close()
			}
		case <-stopped:
		}
	}()
	err := srv.ServeTLS(ln, "", "")
	close(stopped)
	if errors.Is(err, http.ErrServerClosed) {
		return nil
	}
	return err
}

// oidcOptionsOf is the gate's login options for the one provider; the private-address rule is the key's and counts only for a provider of the operator's own key (FIX-2269).
func oidcOptionsOf(cfg Config, p config.ConsoleLoginProvider, secret []byte) *OIDCOptions {
	return &OIDCOptions{Issuer: p.Issuer, ClientID: p.ClientID, ClientSecret: secret, Identities: p.Identities, LoginHost: cfg.Hosts[0], AllowPrivate: cfg.AllowPrivate()}
}
