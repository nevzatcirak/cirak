package main

import (
	"strings"
	"testing"

	"github.com/nevzatcirak/cirak/internal/workspace"
	"github.com/nevzatcirak/cirak/internal/workspace/docker"
)

// WS-UPGRADE slice 2: the audit line of a re-made container is closed: five keys, the transition "remake", the workspace and one of the provider's outcomes, nothing else.
func TestTheAuditLineOfAReMadeContainerIsClosed(t *testing.T) {
	for _, o := range []string{docker.RemakeMade, docker.RemakeForward, docker.RemakeBack, docker.RemakeStrayGone} {
		f := remakeFields("ws_abcdefghijklmnopqrstuvwxyz", o)
		if len(f) != 5 || f["transition"] != "remake" || f["outcome"] != o || f["workspace_id"] != "ws_abcdefghijklmnopqrstuvwxyz" || f["tool"] != "workspace_transition" {
			t.Errorf("%s: %v", o, f)
		}
		for k, v := range f {
			if strings.ContainsAny(v, "/ \n") {
				t.Errorf("%s: %s=%q is not a closed word", o, k, v)
			}
		}
	}
	var _ func(workspace.ID, string) = remakeAudit(nil)
	remakeAudit(nil)("ws_abcdefghijklmnopqrstuvwxyz", docker.RemakeMade) // no writer: no panic
}
