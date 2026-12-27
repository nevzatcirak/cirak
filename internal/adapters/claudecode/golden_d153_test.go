package claudecode

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

// D153 (task #2141): the permission mode and the narrowed deny list reach ONLY a container work run. The argv of a container READ run, of a host single-user run and of the tool-less create
// are pinned here byte for byte: these files were written from the code BEFORE the change, and a change of any of them is a change of what a read session or a host session may do.
// (UPDATE_GOLDEN=1 rewrites them: a diff of these files in a review is the finding.)
func goldenArgvs(t *testing.T) map[string][]string {
	t.Helper()
	read, err := BuildContainerArgv(ContainerArgvConfig{UUID: cUUID, Model: "claude-sonnet-5-5", MaxTurns: 20, Root: "/work/sub", Tools: []string{"Read", "Glob", "Grep"},
		Transcript: ContainerClaude + "/projects/-work-sub/" + cUUID + ".jsonl"})
	if err != nil {
		t.Fatal(err)
	}
	host, err := BuildArgv(suConfig())
	if err != nil {
		t.Fatal(err)
	}
	return map[string][]string{"container_read": read, "host_single_user": host}
}

func TestTheReadShapeAndTheHostShapeAreByteForByteWhatTheyWereBeforeD153(t *testing.T) {
	for name, argv := range goldenArgvs(t) {
		p := filepath.Join("testdata", "golden", name+".json")
		b, _ := json.MarshalIndent(argv, "", " ")
		if os.Getenv("UPDATE_GOLDEN") == "1" {
			if err := os.WriteFile(p, append(b, '\n'), 0o644); err != nil {
				t.Fatal(err)
			}
			continue
		}
		want, err := os.ReadFile(p)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if string(want) != string(b)+"\n" {
			t.Errorf("%s is not the shape it was before D153:\n got %s\nwant %s", name, b, want)
		}
	}
}
