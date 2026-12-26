package dockerfake

import (
	"context"
	"testing"

	"github.com/nevzatcirak/cirak/internal/adapters/claudecode"
	"github.com/nevzatcirak/cirak/internal/workspace/wsagent"
)

// HOTFIX-HOLDER (#1930): the fake container's /proc for the real agent has what every real container has: the wrapper's idle main process (pid InitPid, cwd /), a relay, and the agent. A scan whose
// family is the whole bin/ directory finds a holder there (the fake that lacked them let that reach a host); the one-file family does not, and a stand-in at bin/claude is still found.
func TestTheFakeContainersProcHasTheMainProcessARelayAndTheAgent(t *testing.T) {
	const mount = "/opt/cirak"
	view := withContainerMain{inner: AgentProc{}, wrapper: mount + "/bin/cirak-ws-run", agent: mount + "/bin/cirak-ws-agent"}
	if e, err := view.Exe(InitPid); err != nil || e != mount+"/bin/cirak-ws-run" {
		t.Fatalf("the main process: %q %v", e, err)
	}
	if c, _ := view.Cwd(InitPid); c != "/" {
		t.Errorf("its cwd %q", c)
	}
	if cm, _ := view.Comm(InitPid); cm != "cirak-ws-run" {
		t.Errorf("its comm %q", cm)
	}
	scan := func(fams []string, v claudecode.ProcFS) []int {
		t.Helper()
		pids, err := (claudecode.HolderScan{FS: v, UID: 1000, Families: fams}).HolderPIDs(context.Background(), "/work", map[int]bool{mainAgentPid: true})
		if err != nil {
			t.Fatal(err)
		}
		return pids
	}
	if got := scan(wsagent.ClaudeFamily(mount), view); len(got) != 0 {
		t.Errorf("the one-file family finds %v in a container that has only its own parts", got)
	}
	if got := scan([]string{mount + "/bin"}, view); len(got) == 0 {
		t.Error("the directory family finds nothing: the fake no longer has the main process that made it wrong")
	}
	with := withContainerMain{inner: AgentProc{4242: {mount + "/bin/claude", "/work"}}, wrapper: view.wrapper, agent: view.agent}
	if got := scan(wsagent.ClaudeFamily(mount), with); len(got) != 1 || got[0] != 4242 {
		t.Errorf("a claude at bin/claude: %v", got)
	}
}
