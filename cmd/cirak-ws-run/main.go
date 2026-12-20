// Command cirak-ws-run is the in-container wrapper of ADR-038 U4 (a): the Docker provider's Claude spawner execs it instead of `claude`. It is a static binary placed in
// the read-only volume of Cirak's parts at bin/cirak-ws-run (ADR-038 A1 VP1: the workspace sees it at /opt/cirak/bin/cirak-ws-run; the image provides nothing),
// built by the operator (CGO_ENABLED=0 go build ./cmd/cirak-ws-run). See internal/workspace/wsrun.
package main

import (
	"os"
	"time"

	"github.com/nevzatcirak/cirak/internal/adapters/claudecode"
	"github.com/nevzatcirak/cirak/internal/procfs"
	"github.com/nevzatcirak/cirak/internal/workspace/wsagent"
	"github.com/nevzatcirak/cirak/internal/workspace/wsrun"
)

// appsBin is the family directory of the Claude CLI on Cirak's read-only volume (ADR-038 A1 VP1: /opt/cirak/bin/claude).
const appsBin = "/opt/cirak/bin"

func main() {
	dir, err := os.Getwd()
	if err != nil {
		os.Exit(125)
	}
	os.Exit(wsrun.Run(os.Args[1:], wsrun.Options{
		Env: os.Environ(), Dir: dir, Stdin: os.Stdin, Stdout: os.Stdout, Stderr: os.Stderr, Subreaper: true,
		Bwrap: "/usr/bin/bwrap", Socat: "/usr/bin/socat", ProbeCmd: []string{"/bin/true"},
		// AG1 (D86 item 2 DQ1): the holder scan in the workspace, over the workspace's own /proc, as the workspace user, never environ.
		Agent: &wsagent.Agent{Scan: claudecode.HolderScan{FS: procfs.OSProcFS{}, UID: uint32(os.Getuid()), Families: []string{appsBin}}, Self: os.Getpid(), Now: time.Now},
	}))
}
