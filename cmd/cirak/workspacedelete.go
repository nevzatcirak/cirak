package main

import (
	"bufio"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"strings"

	"github.com/nevzatcirak/cirak/internal/admin"
	"github.com/nevzatcirak/cirak/internal/workspace"
)

// WS-DELETE-2 (ADR-038 A14 slice 3): `cirak workspace delete <id> --ticket <ticket>` removes one workspace: it exports the work tree, archives the sessions and deletes the container and
// the workspace's directory. It asks the running Bridge through the service user's admin socket (operation workspace_remove), which asks the lifecycle manager's Remove. It reads no
// file of the workspace and contacts no daemon itself. The person is shown the closed text of A14 section 3 and types the workspace's ID again (or passes --yes); the Bridge checks the
// typed ID too.

// removeConfirmText is the closed text of A14 section 3: what is kept and what is lost. It names no path and nothing of the workspace.
const removeConfirmText = `This removes the workspace for good.
KEPT: an export in the artifact directory (a git bundle of every branch, the diff of the working tree, the untracked files, the session transcripts, and a manifest with their hashes).
      The project, its clone and its registry entry stay; the next session of the project makes a new workspace.
LOST: the container and its files; what is not pushed and not in the export: ignored files, stashes (a workspace with stashes is refused until they are applied or dropped), the reflog,
      local git configuration and hooks, caches and downloads (Go modules, npm, Maven, pip, installed toolchains), anything over the export's bound.
The sessions of the workspace are archived.
`

const workspaceDeleteUsage = `usage: cirak workspace delete <workspace id> --ticket <ticket> [--yes] [--socket <path>]

Removes one workspace: the work tree is exported (verified), the sessions are
archived and the container and the workspace's directory are deleted. A running
workspace is stopped first, under the evidence of a stop. It asks the running
Bridge through its private admin socket (ADR-020 b), so run it as the service
user (sudo -u <service user>). The socket defaults to $CIRAK_ADMIN_SOCKET, then
writer.admin_socket of the loaded configuration. --ticket must match
[A-Za-z0-9._-]{1,64}; it is written in the audit line. The command shows what
is kept and what is lost and asks for the workspace's ID again; --yes answers
that question for a script (the ID on the command line is then the answer).
Exit status: 0 removed, 1 refused, not confirmed or unreachable, 2 usage error.
`

// deleteSentences is what the command says of a refusal, by its closed word; any other word is said as it is.
var deleteSentences = map[string]string{
	workspace.ReasonBusy:                "The workspace is in use (a run, a held guard, an attached person) or is not stopped. Nothing was removed.",
	workspace.ReasonUnknown:             "The Bridge knows no workspace of that ID (or it is already removed).",
	workspace.ReasonStashes:             "The workspace has stashes. Apply or drop them, then try again; the export is kept for the next try.",
	workspace.ReasonExportOverBound:     "The export would be over artifact_max_bytes. Nothing was removed and the workspace is stopped.",
	workspace.ReasonExportOff:           "Removal is not wired on this Bridge (no export source, sessions or artifact directory).",
	workspace.ReasonDeleteOff:           "Removal is off: the operator has not turned workspace delete on (A14 section 4).",
	workspace.ReasonHostWorkspace:       "A workspace that is the host itself is never removed.",
	workspace.ReasonReceipt:             "The export has no receipt that the provider accepts. Nothing was removed.",
	workspace.ReasonExportUnverified:    "The export did not verify (hashes, sizes, modes, owner). Nothing was removed.",
	workspace.ReasonSessionsNotArchived: "A session of the workspace is not archived. Nothing was removed.",
	workspace.ReasonStorage:             "Something of the workspace could not be read or removed. The export, if it was made, is kept. Try again once.",
	workspace.ReasonOwnership:           "The folders of this workspace are not owned the way Cirak expects, so nothing was removed (docs/runbooks/ADR-038-A1-docker-live-check.md).",
	workspace.ReasonWrapperOld:          "The parts volume is older than this release and cannot export: rebuild it and pin it again (cirak workspace apps build).",
	workspace.ReasonExportFailed:        "The export of the workspace could not be made, so nothing was archived and nothing was removed. Try again; if it stays, the Bridge's log has the step.",
	workspace.ReasonExportRepository:    "The export could not be made: the repository of the workspace could not be read (its git failed). Nothing was removed. Try again; the Bridge's log has the step.",
	workspace.ReasonExportFiles:         "The export could not be made: the files of the workspace could not be read. Nothing was removed. Try again; the Bridge's log has the step.",
	workspace.ReasonExportTranscripts:   "The export could not be made: the transcripts of the workspace's sessions could not be read. Nothing was removed. Try again; the Bridge's log has the step.",
	workspace.ReasonExportWriting:       "The export could not be made: it could not be written. Nothing was removed. Try again; the Bridge's log has the step.",
	workspace.ReasonArchiveFailed:       "The sessions of the workspace could not be archived. The export is kept and nothing was removed. Try again.",
	workspace.ReasonRecordFailed:        "The record of the workspace could not be written. The export is kept and nothing was removed. Try again.",
	"workspace_unavailable":             "The Bridge could not remove it now; nothing was said about why. Try again later.",
}

func runWorkspaceDelete(args []string, d appsDeps) int {
	fs := flag.NewFlagSet("delete", flag.ContinueOnError)
	fs.SetOutput(d.stderr)
	fs.Usage = func() { fmt.Fprint(d.stderr, workspaceDeleteUsage) }
	ticket := fs.String("ticket", "", "ticket ID, [A-Za-z0-9._-]{1,64}")
	yes := fs.Bool("yes", false, "the ID on the command line is the confirmation")
	socketFlag := fs.String("socket", "", "admin socket path (default: CIRAK_ADMIN_SOCKET, then writer.admin_socket of the configuration)")
	rest := args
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
		fmt.Fprint(d.stderr, workspaceDeleteUsage)
		return 2
	}
	if !cliWorkspaceID.MatchString(id) {
		fmt.Fprintln(d.stderr, "the workspace must be its ID, ws_ and 26 letters or digits 2 to 7 (the console shows it)")
		fmt.Fprint(d.stderr, workspaceDeleteUsage)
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
		fmt.Fprintf(d.stderr, "cirak workspace delete: no admin socket: tried %s\n", tried)
		return 2
	}
	confirm := id
	if !*yes {
		fmt.Fprint(d.stdout, removeConfirmText)
		fmt.Fprintf(d.stdout, "Type the workspace ID (%s) to remove it: ", id)
		var line string
		if d.stdin != nil {
			line, _ = bufio.NewReader(io.LimitReader(d.stdin, 256)).ReadString('\n')
		}
		confirm = strings.TrimRight(line, "\r\n")
		fmt.Fprintln(d.stdout)
		if confirm != id {
			fmt.Fprintln(d.stderr, "not confirmed: the ID typed is not the workspace's. Nothing was removed.")
			return 1
		}
	}
	ctx := d.ctx
	if ctx == nil {
		ctx = context.Background()
	}
	ctx, cancel := context.WithTimeout(ctx, admin.WorkspaceRemoveTimeout+30e9)
	defer cancel()
	resp, err := admin.Call(ctx, socket, admin.Request{Op: admin.OpWorkspaceRemove, WorkspaceID: id, Ticket: *ticket, Confirm: confirm})
	if err != nil {
		fmt.Fprintln(d.stderr, err)
		return 1
	}
	out, _ := json.MarshalIndent(resp, "", "  ")
	fmt.Fprintln(d.stdout, string(out))
	if resp.Outcome != "removed" {
		sayDeleteRefusal(d.stderr, resp)
		return 1
	}
	return 0
}

func sayDeleteRefusal(w io.Writer, resp admin.Response) {
	word := "workspace_unavailable"
	if resp.Error != nil && wsReasonShape.MatchString(resp.Error.Message) {
		word = resp.Error.Message
	}
	if s, ok := deleteSentences[word]; ok {
		fmt.Fprintf(w, "refused (%s): %s\n", word, s)
		return
	}
	fmt.Fprintf(w, "refused (%s)\n", word)
}

// adminWorkspaceRemove is the admin socket's view of the lifecycle manager's Remove: a refusal becomes the closed code and reason the workspaces socket answers too
// (workspaceErrorAnswer), so that the admin package links no workspace code.
type adminWorkspaceRemove struct{ m workspaceActor }

func (a adminWorkspaceRemove) Remove(ctx context.Context, id string) error {
	if err := a.m.Remove(ctx, workspace.ID(id)); err != nil {
		_, code, reason := workspaceErrorAnswer(err)
		return &admin.ClearRefusal{Code: code, Reason: reason}
	}
	return nil
}

// AdminRemove is the admin socket's removal of a workspace, or nil (never a typed nil) without a runtime and its lifecycle manager.
func (r *workspaceRuntime) AdminRemove() admin.WorkspaceRemover {
	a := r.Actions()
	if a == nil {
		return nil
	}
	return adminWorkspaceRemove{a}
}
