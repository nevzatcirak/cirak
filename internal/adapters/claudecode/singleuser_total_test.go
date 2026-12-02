package claudecode

import (
	"fmt"
	"strings"
	"testing"
)

// R755-REREVIEW-A2 P3-1: the per-string bound (120000 < MAX_ARG_STRLEN) is not the only kernel limit: argv plus environment in
// total have a floor of 32 pages (131072 bytes). The largest argv the builders accept, with the longest root, the longest
// transcript path and model, plus the child environment, must stay under that floor.
func TestSingleUserArgvAndEnvStayUnderTheKernelFloor(t *testing.T) {
	const floor = 32 * 4096
	home := "/" + strings.Repeat("h", 990) // about the longest home whose core deny entries (home + "/.config/anthropic") still pass validSettingsPath
	name := strings.Repeat("n", 200)       // the longest project directory name of a resolved transcript
	uuid := suUUID
	transcript := home + "/.claude/projects/" + name + "/" + uuid + ".jsonl"
	if !ValidTranscriptPath(transcript, home) {
		t.Fatalf("the longest transcript path is not valid: %d bytes", len(transcript))
	}
	var deny []string
	for n := 1; n <= maxSingleDeny; n++ {
		list := make([]string, n)
		for i := range list {
			list[i] = fmt.Sprintf("/srv/long/%04d/", i) + strings.Repeat("p", 130-len(fmt.Sprintf("/srv/long/%04d/", i)))
		}
		if _, err := SingleUserDenyEntries(home, list); err != nil {
			break
		}
		deny = list
	}
	if len(deny) == 0 {
		t.Fatal("no deny list was accepted")
	}
	argv, err := BuildArgv(ArgvConfig{UUID: uuid, Model: strings.Repeat("m", 64), MaxTurns: 1000, MaxBudgetUSD: "9999.9999", Root: "/" + strings.Repeat("r", 1023),
		Tools: []string{"Read", "Glob", "Grep"}, SingleUser: &SingleUser{Home: home, Transcript: transcript, Deny: deny}})
	if err != nil {
		t.Fatalf("the largest accepted argv does not build: %v", err)
	}
	env, err := ScrubEnv(nil, EnvConfig{Home: home, Lang: "C.UTF-8", SingleUser: true})
	if err != nil {
		t.Fatal(err)
	}
	total := 0
	for _, a := range argv {
		total += len(a) + 1
	}
	for _, e := range env {
		total += len(e) + 1
	}
	if total >= floor {
		t.Fatalf("argv plus environment = %d bytes, not under the kernel floor of %d", total, floor)
	}
	t.Logf("largest accepted argv + environment = %d bytes (floor %d)", total, floor)
}
