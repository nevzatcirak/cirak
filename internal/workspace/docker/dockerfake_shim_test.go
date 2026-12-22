package docker

import (
	"testing"

	"github.com/nevzatcirak/cirak/internal/workspace/docker/dockerfake"
)

// The fake Docker daemon lives in package dockerfake (WIRE-1c, task #1544) so that tests outside this package can use it; these names keep this package's tests as they were.
// The fake takes the provider's own constants as Paths and never has a copy of them.
type (
	fakeDaemon    = dockerfake.Daemon
	fakeContainer = dockerfake.Container
	fakeExec      = dockerfake.Exec
	req           = dockerfake.Request
	agentProc     = dockerfake.AgentProc
)

func strs(v any) []string { return dockerfake.Strs(v) }

func newFakeDaemon(t *testing.T) *fakeDaemon {
	t.Helper()
	return dockerfake.New(t, dockerfake.Paths{APIVersion: APIVersion, WrapperPath: WrapperPath, ClaudePath: ClaudePath, AgentPath: AgentPath, AppsMount: AppsMount})
}
