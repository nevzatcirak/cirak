package main

import (
	"context"
	"encoding/json"
	"errors"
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
// remove is the workspace removal (WS-DELETE-2, `cirak workspace delete`); nil refuses that operation.
// clear is the workspaces' cache clear (WS-CLEAN-2, `cirak workspace cache clear`); nil refuses that operation.
func openAdmin(env func(string) string, readOnly bool, runs admin.Releaser, claude admin.ClaudeReleaser, clear admin.WorkspaceCacheClearer, remove admin.WorkspaceRemover) (*admin.Server, error) {
	path := env("CIRAK_ADMIN_SOCKET")
	if path == "" {
		return nil, nil
	}
	if readOnly {
		log.Printf("CIRAK_ADMIN_SOCKET ignored: read-only ingress opens no admin socket")
		return nil, nil
	}
	if other := sharedSocket(env, "CIRAK_ADMIN_SOCKET"); other != "" { // FIX-2308 (review #2347 P3-1): the admin socket too; with the others' own checks every pair, the dashboard's included, is refused at the start
		return nil, errors.New("writer.admin_socket must not be another socket of the Bridge (" + other + "): every socket has its own path")
	}
	uid := os.Geteuid()
	ln, err := admin.Listen(path, uid)
	if err != nil {
		return nil, err
	}
	srv := &admin.Server{Runs: runs, UID: uid, Version: version.Version(), Workspaces: clear, Remover: remove}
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
running; --allow-missing-user-message does not apply to it). The socket defaults to $CIRAK_ADMIN_SOCKET, then writer.admin_socket of the loaded configuration (the file "cirak status" and "cirak doctor" read). Run as the
service user (sudo -u <service user>). --ticket must match [A-Za-z0-9._-]{1,64}.
Exit status: 0 released, 1 refused or unreachable, 2 usage error.
`

// resolveAdminSocket is the socket of release-guard (task #1276): the flag, then CIRAK_ADMIN_SOCKET, then writer.admin_socket of the loaded configuration, the same
// resolution `cirak status` and `cirak doctor` use. fromConfig returns the socket, the configuration file it read ("" when there is none) and a load error; nil means
// no configuration is consulted. When nothing resolves, tried says which sources were looked at.
func resolveAdminSocket(flagVal string, env func(string) string, fromConfig func() (string, string, error)) (sock, tried string) {
	if flagVal != "" {
		return flagVal, ""
	}
	if v := env("CIRAK_ADMIN_SOCKET"); v != "" {
		return v, ""
	}
	cfgDesc := "writer.admin_socket (no configuration is consulted)"
	if fromConfig != nil {
		s, path, err := fromConfig()
		switch {
		case err != nil:
			cfgDesc = "writer.admin_socket (the configuration could not be loaded: " + err.Error() + ")"
		case s != "":
			return s, ""
		case path != "":
			cfgDesc = "writer.admin_socket in " + path + " (not set there)"
		default:
			cfgDesc = "writer.admin_socket (no configuration file was found)"
		}
	}
	return "", "--socket (not given), CIRAK_ADMIN_SOCKET (not set), " + cfgDesc
}

// runAdmin is runAdminWith with no configuration consulted (the environment and the flag only).
func runAdmin(args []string, env func(string) string, stdout, stderr io.Writer) int {
	return runAdminWith(args, env, nil, stdout, stderr)
}

// runAdminWith is the "admin" client subcommand. It prints the JSON evidence.
func runAdminWith(args []string, env func(string) string, fromConfig func() (string, string, error), stdout, stderr io.Writer) int {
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
	socketFlag := fs.String("socket", "", "admin socket path (default: CIRAK_ADMIN_SOCKET, then writer.admin_socket of the configuration)")
	if err := fs.Parse(args[1:]); err != nil {
		return 2
	}
	if fs.NArg() != 0 || *session == "" || *executionID == "" {
		fmt.Fprint(stderr, adminUsage)
		return 2
	}
	socket, tried := resolveAdminSocket(*socketFlag, env, fromConfig)
	if socket == "" {
		fmt.Fprintf(stderr, "cirak admin: no admin socket: tried %s\n", tried)
		fmt.Fprint(stderr, adminUsage)
		return 2
	}
	if !admin.ValidTicket(*ticket) {
		fmt.Fprintln(stderr, "--ticket must match [A-Za-z0-9._-]{1,64}")
		return 2
	}
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	resp, err := admin.Call(ctx, socket, admin.Request{Op: admin.OpReleaseGuard, SessionID: *session, ExecutionID: *executionID, Ticket: *ticket, AllowMissingUserMessage: *allowMissing})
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

// InFlightRuns combines the bounded in-flight lists of both reporters, capped at the server bound.
func (s sumStatus) InFlightRuns() []execution.InFlightRun {
	var out []execution.InFlightRun
	for _, r := range s {
		if u, ok := r.(admin.InFlightRunReporter); ok {
			out = append(out, u.InFlightRuns()...)
			if len(out) >= execution.MaxInFlightListed {
				return out[:execution.MaxInFlightListed]
			}
		}
	}
	return out
}

// adminConfigSocket is the production fromConfig of release-guard: the effective configuration as `cirak status` loads it (flag-less, the usual discovery). It reads
// the socket path only.
func adminConfigSocket(env func(string) string) func() (string, string, error) {
	return func() (string, string, error) {
		l, err := loadEffective(serveFlags{}, env, uint32(os.Geteuid()), processHome)
		if err != nil {
			return "", "", err
		}
		return l.res.Get("CIRAK_ADMIN_SOCKET"), l.path, nil
	}
}
