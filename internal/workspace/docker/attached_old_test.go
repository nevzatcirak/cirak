package docker

import (
	"context"
	"testing"

	"github.com/nevzatcirak/cirak/internal/workspace/docker/dockerfake"
)

// LIVE-23-D (task #2122), LIVE-6: a running container made by an earlier release was never stopped for idleness (33 h on a real host). Its agent is the one of THAT release's parts folder, and
// before HOTFIX-HOLDER (#1930) the agent's family was the whole bin/ directory, so the container's own main process (cirak-ws-run idle, the same uid) was "a claude": the workspace had one
// attached human for ever. The agent of such a container cannot be trusted, so the Bridge does not ask it; the exec listing, the Bridge's own runs and its guard still decide.
//
// The stand-in for that old agent here is the fake /proc with a process in the bin/ directory counted as a holder.

func TestTheAgentOfAContainerAnotherReleaseMadeIsNotTrustedForTheAttachedHumanSignal(t *testing.T) {
	ctx := context.Background()
	for _, tc := range []struct {
		name string
		old  bool
		want int
	}{
		{"this release's parts folder: the agent's holder counts", false, 1},
		{"an earlier release's parts folder: the agent is not asked", true, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newWorkRig(t, "work")
			r.setAgent("", agentProc{77: {AppsMount + "/bin/claude", "/tmp"}}) // what the old agent reports for the main process
			if tc.old {
				setMountSource(r, AppsMount, oldParts("rc22"))
			}
			before := len(r.holderBodies())
			n, ok, err := r.p.Attached(ctx, wsA)
			if n != tc.want || !ok || err != nil {
				t.Fatalf("Attached: %d %v %v, want %d reliable", n, ok, err, tc.want)
			}
			if asked := len(r.holderBodies()) - before; tc.old && asked != 0 {
				t.Errorf("the agent of an earlier release was asked %d time(s)", asked)
			}
		})
	}
}

// What the exec listing says still counts in such a container: a person's terminal keeps it up.
func TestAnEarlierReleasesContainerStillCountsAForeignExecAsAnAttachedHuman(t *testing.T) {
	r := newWorkRig(t, "work")
	setMountSource(r, AppsMount, oldParts("rc22"))
	r.d.Mu.Lock()
	r.d.Execs[execID(9)] = &dockerfake.Exec{Container: ContainerName(wsA), Running: true, Started: true}
	r.d.Mu.Unlock()
	if n, ok, err := r.p.Attached(context.Background(), wsA); n != 1 || !ok || err != nil {
		t.Fatalf("a terminal in an old container: %d %v %v", n, ok, err)
	}
}

// Only a container this Bridge made is judged by its parts folder: another's is left to the agent, as before.
func TestAContainerThatIsNotOursIsStillAskedEvenWithAnotherPartsFolder(t *testing.T) {
	r := newWorkRig(t, "work")
	r.setAgent("", agentProc{77: {AppsMount + "/bin/claude", "/tmp"}})
	setMountSource(r, AppsMount, oldParts("rc22"))
	r.d.Mu.Lock()
	r.container().Labels["cirak.bridge"] = "another-bridge"
	r.d.Mu.Unlock()
	if n, _, _ := r.p.Attached(context.Background(), wsA); n != 1 {
		t.Fatalf("a container that is not this Bridge's: %d, want the agent's 1", n)
	}
}

// A Bridge with no parts folder (AppsDir "") has nothing to compare a container's folder with, so it asks the agent as before (review #2147 P3-2: kills the mutant that drops that guard).
func TestABridgeWithNoPartsFolderStillAsksTheAgentOfAnyContainer(t *testing.T) {
	r := newWorkRig(t, "work")
	r.setAgent("", agentProc{77: {AppsMount + "/bin/claude", "/tmp"}})
	setMountSource(r, AppsMount, oldParts("rc22"))
	r.p.cfg.AppsDir = ""
	if n, _, _ := r.p.Attached(context.Background(), wsA); n != 1 {
		t.Fatalf("no parts folder configured: %d, want the agent's 1", n)
	}
}
