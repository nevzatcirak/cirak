package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"log"
	"os"
	"time"

	"github.com/nevzatcirak/cirak/internal/admin"
	"github.com/nevzatcirak/cirak/internal/claudewire"
	"github.com/nevzatcirak/cirak/internal/execution"
	"github.com/nevzatcirak/cirak/internal/version"
)

// openAdmin opens the ADR-020 (b) admin socket in writer mode only, after
// writer ownership is acquired. It returns nil when CIRAK_ADMIN_SOCKET is
// unset or the ingress is read-only.
func openAdmin(env func(string) string, readOnly bool, runs admin.Releaser, claude admin.ClaudeReleaser) (*admin.Server, error) {
	path := env("CIRAK_ADMIN_SOCKET")
	if path == "" {
		return nil, nil
	}
	if readOnly {
		log.Printf("CIRAK_ADMIN_SOCKET ignored: read-only ingress opens no admin socket")
		return nil, nil
	}
	uid := os.Geteuid()
	ln, err := admin.Listen(path, uid)
	if err != nil {
		return nil, err
	}
	srv := &admin.Server{Runs: runs, UID: uid, Version: version.Version()}
	// The production manager reports the read-only in-flight count (ADR-029 S3), but it cannot see
	// Claude Code executions. With the Claude adapter enabled the answer is the sum with the adapter's own count when it reports one,
	// otherwise unknown (the guard fails closed) rather than a misleading zero (review #652 P2-3).
	if claude == nil {
		if st, ok := runs.(admin.StatusReporter); ok {
			srv.Status = st
		}
	} else if st, ok := runs.(admin.StatusReporter); ok {
		// R3-LIVE (#809 P2): an adapter that reports its own in-flight count is ADDED, so `status` and the restart guard have a real
		// number; one that cannot keeps the answer unknown (fail closed), never a zero
		if cs, ok := claude.(admin.StatusReporter); ok {
			srv.Status = sumStatus{st, cs}
		}
	}
	if claude != nil {
		srv.Claude = claude // nil otherwise: a claudecode: release is refused "not enabled"
	}
	go func() {
		if err := srv.Serve(ln); err != nil {
			log.Printf("admin socket stopped: %v", err)
		}
	}()
	return srv, nil
}

const adminUsage = `usage: cirak admin release-guard --session opencode:ses_<id>|claudecode:<uuid> --execution <execution_id> --ticket <ticket> [--allow-missing-user-message] [--socket <path>]

Releases the busy guard of one session through the writer's private admin
socket (ADR-020 b; for claudecode: sessions the Claude extension of ADR-021
slice 4, which has no native read and is refused while no Claude Code adapter is
running; --allow-missing-user-message does not apply to it). The socket defaults to $CIRAK_ADMIN_SOCKET. Run as the
service user (sudo -u <service user>). --ticket must match [A-Za-z0-9._-]{1,64}.
Exit status: 0 released, 1 refused or unreachable, 2 usage error.
`

// runAdmin is the "admin" client subcommand. It prints the JSON evidence.
func runAdmin(args []string, env func(string) string, stdout, stderr io.Writer) int {
	if len(args) == 0 || args[0] != "release-guard" {
		fmt.Fprint(stderr, adminUsage)
		return 2
	}
	fs := flag.NewFlagSet("release-guard", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.Usage = func() { fmt.Fprint(stderr, adminUsage) }
	session := fs.String("session", "", "global session ID (opencode:ses_… or claudecode:<uuid>)")
	executionID := fs.String("execution", "", "execution ID holding the guard")
	ticket := fs.String("ticket", "", "ticket ID, [A-Za-z0-9._-]{1,64}")
	allowMissing := fs.Bool("allow-missing-user-message", false, "release although the correlated user message is absent (audited)")
	socket := fs.String("socket", env("CIRAK_ADMIN_SOCKET"), "admin socket path")
	if err := fs.Parse(args[1:]); err != nil {
		return 2
	}
	if fs.NArg() != 0 || *session == "" || *executionID == "" || *socket == "" {
		fmt.Fprint(stderr, adminUsage)
		return 2
	}
	if !admin.ValidTicket(*ticket) {
		fmt.Fprintln(stderr, "--ticket must match [A-Za-z0-9._-]{1,64}")
		return 2
	}
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	resp, err := admin.Call(ctx, *socket, admin.Request{Op: admin.OpReleaseGuard, SessionID: *session, ExecutionID: *executionID, Ticket: *ticket, AllowMissingUserMessage: *allowMissing})
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	out, _ := json.MarshalIndent(resp, "", "  ")
	fmt.Fprintln(stdout, string(out))
	if resp.Outcome != "released" {
		return 1
	}
	return 0
}

// The production Claude adapter must report the unresolved-with-child-gone list, or sumStatus would answer nil on the real host
// (R836-FIX-1, #845 P2-1): a compile-time check.
var _ admin.UnresolvedReporter = (*claudewire.Harness)(nil)

// sumStatus adds the in-flight counts of the OpenCode manager and the Claude adapter.
type sumStatus [2]admin.StatusReporter

func (s sumStatus) InFlight() int { return s[0].InFlight() + s[1].InFlight() }

// UnresolvedExited is the Claude adapter's list (the OpenCode manager has none): the executions in flight with their child gone.
func (s sumStatus) UnresolvedExited() []execution.UnresolvedRun {
	if u, ok := s[1].(admin.UnresolvedReporter); ok {
		return u.UnresolvedExited()
	}
	return nil
}
