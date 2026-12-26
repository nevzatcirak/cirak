package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"regexp"

	"github.com/nevzatcirak/cirak/internal/admin"
	"github.com/nevzatcirak/cirak/internal/workspace"
)

// WS-CLEAN-2 (ADR-038 A12 section 4): `cirak workspace cache clear <id> --ticket <ticket>` empties the download cache of one STOPPED workspace. It asks the running Bridge through
// the service user's admin socket (operation workspace_cache_clear), which asks the lifecycle manager's ClearCache: the workspace's lock, the transition's attempt and outcome lines,
// the provider's clear (and its cleaner as the workspace's own uid). It reads no file of the workspace and contacts no daemon itself.

const cacheClearUsage = `usage: cirak workspace cache clear <workspace id> --ticket <ticket> [--socket <path>]

Empties the download cache of one stopped workspace (Go modules, npm, Maven,
pip: what its tools downloaded; nothing else of it is touched; its next run
downloads again). It asks the running Bridge through its private admin socket
(ADR-020 b), so run it as the service user (sudo -u <service user>). The socket
defaults to $CIRAK_ADMIN_SOCKET, then writer.admin_socket of the loaded
configuration. --ticket must match [A-Za-z0-9._-]{1,64}; it is written in the
audit line. A running workspace is refused (workspace_busy): stop it first.
Exit status: 0 cleared, 1 refused or unreachable, 2 usage error.
`

var cliWorkspaceID = regexp.MustCompile(`^ws_[a-z2-7]{26}$`)

// clearSentences is what the command says of a refusal, by its closed word; any other word is said as it is.
var clearSentences = map[string]string{
	workspace.ReasonBusy:          "Stop the workspace first: only a stopped workspace's downloads are cleared.",
	workspace.ReasonUnknown:       "The Bridge knows no workspace of that ID.",
	workspace.ReasonStorage:       "Something in the cache could not be removed; the rest was. Try again once; if it stays, follow docs/runbooks/ADR-038-A12-clear-a-workspace-cache.md.",
	workspace.ReasonWrapperOld:    "The parts volume is older than this release and cannot clear a cache: rebuild it and pin it again (cirak workspace apps build).",
	workspace.ReasonOwnership:     "The folders of this workspace are not owned the way Cirak expects, so nothing was removed (docs/runbooks/ADR-038-A1-docker-live-check.md).",
	workspace.ReasonHostWorkspace: "A workspace that is the host itself has no download cache of the Bridge's.",
	"workspace_unavailable":       "The Bridge could not clear it now; nothing was said about why. Try again later.",
}

func runCacheClear(args []string, d appsDeps) int {
	if len(args) == 0 || args[0] != "clear" {
		fmt.Fprint(d.stderr, cacheClearUsage)
		return 2
	}
	fs := flag.NewFlagSet("cache clear", flag.ContinueOnError)
	fs.SetOutput(d.stderr)
	fs.Usage = func() { fmt.Fprint(d.stderr, cacheClearUsage) }
	ticket := fs.String("ticket", "", "ticket ID, [A-Za-z0-9._-]{1,64}")
	socketFlag := fs.String("socket", "", "admin socket path (default: CIRAK_ADMIN_SOCKET, then writer.admin_socket of the configuration)")
	// the workspace comes first, the flags after it (or before it): both orders are read, nothing else is
	rest := args[1:]
	var id string
	if len(rest) > 0 && len(rest[0]) > 0 && rest[0][0] != '-' {
		id, rest = rest[0], rest[1:]
	}
	if err := fs.Parse(rest); err != nil {
		return 2
	}
	if id == "" && fs.NArg() == 1 {
		id = fs.Arg(0)
	} else if fs.NArg() != 0 {
		fmt.Fprint(d.stderr, cacheClearUsage)
		return 2
	}
	if !cliWorkspaceID.MatchString(id) {
		fmt.Fprintln(d.stderr, "the workspace must be its ID, ws_ and 26 letters or digits 2 to 7 (the console shows it)")
		fmt.Fprint(d.stderr, cacheClearUsage)
		return 2
	}
	if !admin.ValidTicket(*ticket) {
		fmt.Fprintln(d.stderr, "--ticket must match [A-Za-z0-9._-]{1,64}")
		return 2
	}
	env := d.env
	if env == nil {
		env = func(string) string { return "" }
	}
	socket, tried := resolveAdminSocket(*socketFlag, env, d.adminConfig)
	if socket == "" {
		fmt.Fprintf(d.stderr, "cirak workspace cache clear: no admin socket: tried %s\n", tried)
		return 2
	}
	ctx := d.ctx
	if ctx == nil {
		ctx = context.Background()
	}
	ctx, cancel := context.WithTimeout(ctx, admin.WorkspaceClearTimeout+30e9)
	defer cancel()
	resp, err := admin.Call(ctx, socket, admin.Request{Op: admin.OpWorkspaceCacheClear, WorkspaceID: id, Ticket: *ticket})
	if err != nil {
		fmt.Fprintln(d.stderr, err)
		return 1
	}
	out, _ := json.MarshalIndent(resp, "", "  ")
	fmt.Fprintln(d.stdout, string(out))
	if resp.Outcome != "cleared" {
		sayClearRefusal(d.stderr, resp)
		return 1
	}
	return 0
}

func sayClearRefusal(w io.Writer, resp admin.Response) {
	word := "workspace_unavailable"
	if resp.Error != nil && wsReasonShape.MatchString(resp.Error.Message) {
		word = resp.Error.Message
	}
	if s, ok := clearSentences[word]; ok {
		fmt.Fprintf(w, "refused (%s): %s\n", word, s)
		return
	}
	fmt.Fprintf(w, "refused (%s)\n", word)
}

// adminWorkspaceClear is the admin socket's view of the lifecycle manager's ClearCache: a refusal becomes the closed code and reason the workspaces socket answers too
// (workspaceErrorAnswer), so that the admin package links no workspace code.
type adminWorkspaceClear struct{ m workspaceActor }

func (a adminWorkspaceClear) ClearCache(ctx context.Context, id string) error {
	if err := a.m.ClearCache(ctx, workspace.ID(id)); err != nil {
		_, code, reason := workspaceErrorAnswer(err)
		return &admin.ClearRefusal{Code: code, Reason: reason}
	}
	return nil
}

// AdminClear is the admin socket's clear of a workspace's cache, or nil (never a typed nil) without a runtime and its lifecycle manager.
func (r *workspaceRuntime) AdminClear() admin.WorkspaceCacheClearer {
	a := r.Actions()
	if a == nil {
		return nil
	}
	return adminWorkspaceClear{a}
}
