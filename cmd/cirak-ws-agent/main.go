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

// appsMount is where the volume of Cirak's parts is mounted in a workspace (ADR-038 A1 VP1); the family of the scan is the one file appsMount/bin/claude, never the directory:
// bin/ also holds cirak-ws-run, the container's own main process (HOTFIX-HOLDER, #1930).
const appsMount = "/opt/cirak"

// envAppsMount lets a test point the agent at a stand-in volume. The Bridge's exec body has an empty environment, so nothing inside a workspace can set it for the Bridge's question.
const envAppsMount = "CIRAK_WS_AGENT_APPS_MOUNT"

func families(getenv func(string) string) []string {
	if m := getenv(envAppsMount); m != "" {
		return wsagent.ClaudeFamily(m)
	}
	return wsagent.ClaudeFamily(appsMount)
}

func main() {
	a := wsagent.Agent{Scan: claudecode.HolderScan{FS: procfs.OSProcFS{}, UID: uint32(os.Getuid()), Families: families(os.Getenv)}, Self: os.Getpid(), Now: time.Now}
	os.Exit(wsagent.Main(os.Args[1:], os.Stdout, a))
}
