package main

import (
	"errors"
	"fmt"
	"io"

	"github.com/nevzatcirak/cirak/internal/projects"
	"github.com/nevzatcirak/cirak/internal/publish"
)

// `cirak publish forget <project> <workspace> <agent>` (PUB-3, ADR-022 A3 section 14): the host command that does what the console's "Forget this branch" does. The Bridge stops calling the branch
// cirak/<workspace>/<agent> its own (the entry leaves the project's record of publications); the branch on GitHub is not touched. It reads only the registry directory of the configuration, calls nothing
// and shows no token. It is another process than the Bridge and cannot share the Bridge's lock on the project: run it when nothing is being published.
const publishUsage = `usage: cirak publish forget <project> <workspace> <agent>

Forget one published branch (the one of this workspace and agent): the Bridge stops calling it its own, so a later publication may use that name again. The branch on GitHub is NOT touched; delete it at GitHub yourself
if you mean to publish under that name again, or the Bridge refuses the name. Run this when nothing is being published.
`

func runPublish(args []string, env func(string) string, stdout, stderr io.Writer) int {
	if len(args) == 1 && (args[0] == "--help" || args[0] == "-h" || args[0] == "help") {
		fmt.Fprint(stdout, publishUsage)
		return 0
	}
	if len(args) != 4 || args[0] != "forget" {
		fmt.Fprint(stderr, publishUsage)
		return 2
	}
	dir := env(projects.EnvRegistryDir)
	if dir == "" {
		fmt.Fprintf(stderr, "publish forget: %s is not set (projects.registry_dir): there is no record to change\n", projects.EnvRegistryDir)
		return 1
	}
	n, err := publish.ForgetRecord(dir, args[1], args[2], args[3])
	switch {
	case errors.Is(err, publish.ErrBusy):
		fmt.Fprintln(stderr, "publish forget: a publication of this project is running here; try again when it has ended")
		return 1
	case err != nil:
		fmt.Fprintln(stderr, "publish forget: refused: the project, workspace or agent name is not one the publisher uses, or the record could not be changed")
		return 1
	case n == 0:
		fmt.Fprintf(stderr, "publish forget: the Bridge has no record of workspace %s, agent %s in %s; nothing was changed\n", args[2], args[3], args[1])
		return 1
	}
	fmt.Fprintf(stdout, "forgot workspace %s, agent %s in %s (%d record%s). The branch on GitHub is not touched: delete it there yourself if you mean to publish under that name again.\n", args[2], args[3], args[1], n, map[bool]string{true: "", false: "s"}[n == 1])
	return 0
}
