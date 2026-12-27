//go:build linux

package main

import (
	"context"
	"strings"
	"testing"

	"github.com/nevzatcirak/cirak/internal/workspace/docker"
)

// LIVE-4 (task #2119, found in the maintainer's rc.23 live test: "the child of git survived the timeout"): PID 1 of a workspace's container must reap. A process that was double-forked
// (its parent is gone, so it belongs to PID 1) and is then killed by a signal must be GONE, never a zombie that nobody waits for. The test is the one a person would run by hand:
// start an orphan, kill it, look at /proc.
func TestRealDockerPID1OfAWorkspaceReapsAnOrphanThatIsKilled(t *testing.T) {
	r := newRealRig(t)
	if _, _, err := r.workDir(context.Background(), "proj"); err != nil {
		t.Fatalf("the workspace: %v", err)
	}
	name := docker.ContainerName(r.id())
	t.Logf("PID 1 of the container: %q", strings.ReplaceAll(strings.TrimSpace(dockerCLI(t, "", "exec", name, "cat", "/proc/1/cmdline")), "\x00", " "))
	const script = `(sleep 300 & echo $! > /tmp/orphan.pid); sleep 1; p=$(cat /tmp/orphan.pid); echo "orphan $p parent: $(cut -d' ' -f4 /proc/$p/stat)"; kill -9 $p; sleep 1; if [ -r /proc/$p/stat ]; then echo "present: $(cat /proc/$p/stat)"; else echo gone; fi`
	out := dockerCLI(t, "", "exec", name, "sh", "-c", script)
	t.Logf("what the orphan did:\n%s", out)
	if !strings.Contains(out, "orphan ") || !strings.Contains(out, "parent: 1\n") {
		t.Fatalf("the orphan was not adopted by PID 1 (the test does not test what it says): %s", out)
	}
	if strings.Contains(out, "present:") {
		t.Errorf("a killed orphan is still in /proc (a zombie nobody reaps): PID 1 of the container is not a reaper:\n%s", out)
	}
	if !strings.Contains(out, "gone") {
		t.Errorf("the orphan did not end gone: %s", out)
	}
}
