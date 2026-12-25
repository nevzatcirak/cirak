// Command cirak-ws-agent is the workspace agent of ADR-038 A1 (slice AG1, D86 item 2 DQ1). It is a static binary placed in the read-only volume of
// Cirak's parts at bin/cirak-ws-agent (the workspace sees it at /opt/cirak/bin/cirak-ws-agent when the template enables `apps.agent`; the image
// provides nothing), built by the operator (CGO_ENABLED=0 go build ./cmd/cirak-ws-agent). It answers the Bridge's holder question over the agent
// channel (`holders <dir> <nonce>`, Engine exec in Docker mode) with the shared single-writer scan over the workspace's own /proc, as the workspace
// user, never reading environ. See internal/workspace/wsagent.
package main

import (
	"os"
	"time"

	"github.com/nevzatcirak/cirak/internal/adapters/claudecode"
	"github.com/nevzatcirak/cirak/internal/procfs"
	"github.com/nevzatcirak/cirak/internal/workspace/wsagent"
)

// appsBin is the family directory of the Claude CLI on Cirak's read-only volume (ADR-038 A1 VP1: /opt/cirak/bin/claude).
const appsBin = "/opt/cirak/bin/claude" // TEMP (REAL-DOCKER): the family is the one file, as HOTFIX-HOLDER (1930) will make it; revert when that fix is on main

func main() {
	a := wsagent.Agent{Scan: claudecode.HolderScan{FS: procfs.OSProcFS{}, UID: uint32(os.Getuid()), Families: []string{appsBin}}, Self: os.Getpid(), Now: time.Now}
	os.Exit(wsagent.Main(os.Args[1:], os.Stdout, a))
}
