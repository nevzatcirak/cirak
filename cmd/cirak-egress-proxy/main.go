// Command cirak-egress-proxy is the egress proxy of one workspace (ADR-038 7.4, D106): it reads the allow list from its environment (CIRAK_PROXY_ALLOW, the names comma-separated;
// not a secret, and a file the Bridge wrote could not be read by this uid, EGRESS-CLAUDE review P1-1) and serves HTTP CONNECT to those exact names on port 3128, nothing else. It has no other input, no state and no flag that widens it.
package main

import (
	"log"
	"net/http"
	"os"
	"time"

	"github.com/nevzatcirak/cirak/internal/workspace/egressproxy"
)

const (
	allowEnv = "CIRAK_PROXY_ALLOW"
	// passwordEnv (D195 (3)) is the workspace's credential at its own proxy, set by the kubernetes provider from the workspace's Secret; unset (Docker) asks for none.
	passwordEnv = "CIRAK_PROXY_PASSWORD"
	listen      = ":3128"
)

func main() {
	raw := os.Getenv(allowEnv)
	if raw == "" {
		log.Fatalf("cirak-egress-proxy: %s is empty", allowEnv)
	}
	allow, err := egressproxy.ParseAllowEnv(raw)
	if err != nil {
		log.Fatalf("cirak-egress-proxy: %v", err)
	}
	h, err := egressproxy.New(egressproxy.Config{Allow: allow, Password: os.Getenv(passwordEnv), OnRefused: func(reason string) { log.Printf("refused: %s", reason) }})
	if err != nil {
		log.Fatalf("cirak-egress-proxy: %v", err)
	}
	srv := &http.Server{Addr: listen, Handler: h, ReadHeaderTimeout: 10 * time.Second, MaxHeaderBytes: 8 << 10, IdleTimeout: 30 * time.Second}
	log.Printf("cirak-egress-proxy: %d names, listening on %s", len(allow), listen)
	log.Fatal(srv.ListenAndServe())
}
