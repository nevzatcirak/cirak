package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"

	"github.com/nevzatcirak/cirak/internal/workspace/docker"
)

// DOCKER-1 / DF-1 (task #2418, ADR-038 A17 section 2.3): `cirak docker-filter`, the one process that holds the Docker daemon's socket when Cirak runs in a container. It reads no
// configuration and no environment: its two sockets and the state directory are flags, so the container that runs it needs nothing of Cirak's but this command line. EXPERIMENTAL.

const dockerFilterUsage = `usage: cirak docker-filter --listen SOCKET --upstream SOCKET --state-dir DIR [--apps-dir DIR] [--socket-gid GID] [--no-link-check]

EXPERIMENTAL (ADR-038 A17). Listens on SOCKET (made 0600 for this process's user) and forwards to the daemon's socket only the calls the Bridge's Docker provider makes, with the closed
shapes of its bodies and every bind source under --state-dir, looked at again when a container starts. It holds the daemon's socket and nothing else of Cirak's.
`

func runDockerFilter(args []string, stdout, stderr io.Writer) int {
	return runDockerFilterCtx(context.Background(), args, stdout, stderr)
}

func runDockerFilterCtx(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("docker-filter", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.Usage = func() { fmt.Fprint(stderr, dockerFilterUsage) }
	listen := fs.String("listen", "", "the socket this filter makes for the Bridge")
	upstream := fs.String("upstream", "", "the daemon's own socket")
	stateDir := fs.String("state-dir", "", "the state directory every bind source must be under (an absolute path, the same one the daemon sees)")
	appsDir := fs.String("apps-dir", "", "the read-only parts directory the provider may also mount (optional)")
	socketGID := fs.Int("socket-gid", -1, "give the socket to this group (mode 0660) so the Bridge, which is in it, can use it; the filter must be a member; default: its own user only")
	noLink := fs.Bool("no-link-check", false, "do not look at the files (for a filter that cannot see the state tree: the record says what that costs)")
	if len(args) > 0 && (args[0] == "help" || args[0] == "-h" || args[0] == "--help") {
		fmt.Fprint(stdout, dockerFilterUsage)
		return 0
	}
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if fs.NArg() != 0 || *listen == "" || *upstream == "" || *stateDir == "" || !filepath.IsAbs(*stateDir) || !filepath.IsAbs(*listen) || !filepath.IsAbs(*upstream) {
		fmt.Fprint(stderr, dockerFilterUsage)
		return 2
	}
	root := *stateDir
	if *noLink {
		root = ""
	}
	ctx, stop := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := docker.ServeFilter(ctx, *listen, *upstream, docker.NewFilter(*stateDir, *appsDir, root), *socketGID); err != nil {
		fmt.Fprintln(stderr, "docker-filter:", err)
		return 1
	}
	return 0
}
