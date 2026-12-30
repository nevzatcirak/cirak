package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"regexp"
	"syscall"

	"github.com/nevzatcirak/cirak/internal/workspace/docker"
)

// DOCKER-1 / DF-1 (task #2418, ADR-038 A17 section 2.3): `cirak docker-filter`, the one process that holds the Docker daemon's socket when Cirak runs in a container. It reads no
// configuration and no environment: its two sockets and the state directory are flags, so the container that runs it needs nothing of Cirak's but this command line. EXPERIMENTAL.

const dockerFilterUsage = `usage: cirak docker-filter --listen SOCKET --upstream SOCKET (--state-dir DIR [--apps-dir DIR] [--no-link-check] | --state-volume NAME [--apps-volume NAME]) [--socket-gid GID]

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
	stateVolume := fs.String("state-volume", "", "volume mode (a daemon that runs as root): the one named volume that holds the state tree; admits mounts of it with a path inside it, and no bind at all")
	appsVolume := fs.String("apps-volume", "", "volume mode: the named volume that holds Cirak's parts, admitted read-only and whole")
	socketGID := fs.Int("socket-gid", -1, "give the socket to this group (mode 0660) so the Bridge, which is in it, can use it; the filter must be a member; default: its own user only")
	noLink := fs.Bool("no-link-check", false, "do not look at the files (for a filter that cannot see the state tree: the record says what that costs)")
	if len(args) > 0 && (args[0] == "help" || args[0] == "-h" || args[0] == "--help") {
		fmt.Fprint(stdout, dockerFilterUsage)
		return 0
	}
	if err := fs.Parse(args); err != nil {
		return 2
	}
	volume := *stateVolume != "" || *appsVolume != ""
	switch {
	case fs.NArg() != 0 || *listen == "" || *upstream == "" || !filepath.IsAbs(*listen) || !filepath.IsAbs(*upstream):
		fmt.Fprint(stderr, dockerFilterUsage)
		return 2
	case volume && (*stateVolume == "" || *stateDir != "" || *appsDir != "" || *noLink || !volumeNameShape.MatchString(*stateVolume) || *appsVolume != "" && (!volumeNameShape.MatchString(*appsVolume) || *appsVolume == *stateVolume)):
		fmt.Fprint(stderr, dockerFilterUsage)
		return 2
	case !volume && (*stateDir == "" || !filepath.IsAbs(*stateDir)):
		fmt.Fprint(stderr, dockerFilterUsage)
		return 2
	}
	var f *docker.Filter
	if volume {
		f = docker.NewVolumeFilter(*stateVolume, *appsVolume)
	} else {
		root := *stateDir
		if *noLink {
			root = ""
		}
		f = docker.NewFilter(*stateDir, *appsDir, root)
	}
	ctx, stop := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := docker.ServeFilter(ctx, *listen, *upstream, f, *socketGID); err != nil {
		fmt.Fprintln(stderr, "docker-filter:", err)
		return 1
	}
	return 0
}

// volumeNameShape is a Docker volume name (the same shape as workspace.docker.state_volume).
var volumeNameShape = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,63}$`)
