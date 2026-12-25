package workspace

import (
	"os"
	"strings"
	"testing"
)

// IDLE-MAIN (task #1840, D118): the records say what the code does about a workspace's main process, and the rebuild of the volume that it needs.
func TestTheRecordsSayThatTheProviderGivesTheContainerItsMainProcess(t *testing.T) {
	read := func(rel string) string {
		b, err := os.ReadFile("../../" + rel)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	for rel, want := range map[string][]string{
		"docs/adr/ADR-038-workspace-providers.md":               {"IDLE-MAIN", "cirak-ws-run idle", `"Entrypoint":[]`, "`container_exited`", "`wrapper_old`", "reaps every child reparented to it", "**best effort**", "does not name that case with a word of its own", "must be rebuilt and pinned again"},
		"docs/runbooks/ADR-038-W7-live-check.md":                {"IDLE-MAIN", "cirak-ws-run idle", "`wrapper_old`", "`container_exited`", "delete that workspace", "docker inspect cirak-ws-<id> --format", "needs no re-creation", "**best effort**", "the delete\ngates (stashes, export) apply"},
		"docs/runbooks/ADR-038-A1-docker-live-check.md":         {"IDLE-MAIN", "rebuilt and pinned again", ".Config.Entrypoint", "shows no `idle` for the old body"},
		"docs/adr/ADR-038-A6-workspace-pages-in-the-console.md": {"| `container_exited` |", "| `wrapper_old` |", "deleted and made again, because its container cannot be changed", "11 of them are rows of the table in 5.2"},
		"deploy/cirak-worker/Containerfile":                     {`CMD ["sleep", "infinity"]`},
	} {
		got := read(rel)
		for _, w := range want {
			if !strings.Contains(got, w) {
				t.Errorf("%s does not say %q", rel, w)
			}
		}
	}
}
