package main

import (
	"testing"

	"github.com/nevzatcirak/cirak/internal/workspace/docker"
)

// AG1 and HOTFIX-HOLDER (#1930): the agent's family is the ONE FILE of the Claude CLI on the volume (D93 item 3), at the path where the Docker provider puts it (VP1). It is never the
// directory bin/, which holds cirak-ws-run, the container's own main process.
func TestTheAgentsFamilyIsTheVolumesClaudeFileAndNotItsDirectory(t *testing.T) {
	got := families(func(string) string { return "" })
	if len(got) != 1 || got[0] != docker.ClaudePath {
		t.Fatalf("the agent's families are %q, want only %q", got, docker.ClaudePath)
	}
	if appsMount != docker.AppsMount {
		t.Fatalf("appsMount %q is not the volume's mount %q", appsMount, docker.AppsMount)
	}
	if got := families(func(k string) string {
		if k == envAppsMount {
			return "/x/vol/"
		}
		return ""
	}); len(got) != 1 || got[0] != "/x/vol/bin/claude" {
		t.Fatalf("a test volume's family: %q", got)
	}
}
