package workspace

import (
	"encoding/json"
	"os"
	"regexp"
	"strings"
	"testing"

	"github.com/nevzatcirak/cirak/internal/config"
	"github.com/nevzatcirak/cirak/internal/workspace/wsagent"
)

// The Docker live-check runbook (docs/runbooks/ADR-038-A1-docker-live-check.md, task #1434) is steps nobody has run, so a test can pin only that it is honest and that what it names
// exists on main: every template example parses with the real loader, every `cirak <word>` is a command, every workspace configuration key and environment name is in the schema, the
// fixed paths are the provider's, no secret-shaped string, every step is marked RUNNABLE or BLOCKED, every UNVERIFIED claim of ADR-038 A1 that this sitting can settle is named.

const dockerRunbook = "../../docs/runbooks/ADR-038-A1-docker-live-check.md"

func readRunbook(t *testing.T) string {
	t.Helper()
	b, err := os.ReadFile(dockerRunbook)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestDockerRunbookTemplateExamplesLoadWithTheRealLoader(t *testing.T) {
	rb := readRunbook(t)
	blocks := regexp.MustCompile("(?s)```json templates\n(.*?)```").FindAllStringSubmatch(rb, -1)
	if len(blocks) < 1 || !strings.Contains(blocks[0][1], `"dev"`) || !strings.Contains(blocks[0][1], `"untrusted"`) {
		t.Fatalf("want an example with the dev and the untrusted template, found %d blocks", len(blocks))
	}
	for i, m := range blocks {
		ts, err := ParseTemplates([]byte(m[1]))
		if err != nil {
			t.Errorf("template example %d does not load: %v", i+1, err)
			continue
		}
		if ts.FormatVersion() != 2 {
			t.Errorf("template example %d is format %d, want 2", i+1, ts.FormatVersion())
		}
	}
	// the refusal examples must really be refused
	for i, m := range regexp.MustCompile("(?s)```json refused\n(.*?)```").FindAllStringSubmatch(rb, -1) {
		if _, err := ParseTemplates([]byte(m[1])); err == nil {
			t.Errorf("refusal example %d loads, but the runbook says it is refused", i+1)
		}
	}
}

func TestDockerRunbookNamesOnlyRealCommandsKeysAndPaths(t *testing.T) {
	rb := readRunbook(t)
	real := map[string]bool{"config": true, "doctor": true, "serve": true, "status": true, "restart": true, "worker": true, "console": true, "workspace": true}
	for _, m := range regexp.MustCompile("(?m)(?:^|[`$( ;])cirak ([a-z][a-z-]*)").FindAllStringSubmatch(rb, -1) {
		if !real[m[1]] {
			t.Errorf("`cirak %s` is not a command the runbook may use", m[1])
		}
	}
	known := config.KnownEnvNames()
	for _, m := range regexp.MustCompile("`(workspace\\.[a-z_.]+)`").FindAllStringSubmatch(rb, -1) {
		if _, ok := config.Lookup(m[1]); !ok {
			t.Errorf("config key %s is not in the schema", m[1])
		}
	}
	for _, m := range regexp.MustCompile("CIRAK_WORKSPACE_[A-Z_]+").FindAllString(rb, -1) {
		if !known[m] {
			t.Errorf("environment name %s is not in the schema", m)
		}
	}
	for _, p := range []string{"/opt/cirak/bin/cirak-ws-run", "/opt/cirak/bin/claude", "/opt/cirak/bin/cirak-ws-agent", "/opt/cirak/bin/code-server"} {
		if !strings.Contains(rb, p) {
			t.Errorf("the runbook does not name the volume entrypoint %s", p)
		}
	}
}

func TestDockerRunbookIsHonestAndSafe(t *testing.T) {
	rb := readRunbook(t)
	for _, bad := range []string{"ghp_", "github_pat_", "sk-ant-", "BEGIN PRIVATE KEY", "gho_", "password="} {
		if strings.Contains(rb, bad) {
			t.Errorf("a secret-shaped string %q", bad)
		}
	}
	for _, want := range []string{"BLOCKED", "RUNNABLE", "UNVERIFIED", "docs/evidence/ADR038_W7_RUNBOOK.md", "the Docker provider is built (ADR-038 W2) but the Bridge does not use it yet"} {
		if !strings.Contains(rb, want) {
			t.Errorf("the runbook lacks %q", want)
		}
	}
	// every numbered step says whether it can be run on main
	steps := regexp.MustCompile(`(?m)^### (\d+\.\d+) `).FindAllStringSubmatchIndex(rb, -1)
	if len(steps) < 8 {
		t.Fatalf("only %d numbered steps", len(steps))
	}
	for i, s := range steps {
		end := len(rb)
		if i+1 < len(steps) {
			end = steps[i+1][0]
		}
		sec := rb[s[0]:end]
		if !strings.Contains(sec, "**RUNNABLE**") && !strings.Contains(sec, "**BLOCKED**") {
			t.Errorf("step %s is neither marked RUNNABLE nor BLOCKED", rb[s[2]:s[3]])
		}
		if !strings.Contains(sec, "Who:") {
			t.Errorf("step %s does not say who runs it", rb[s[2]:s[3]])
		}
		if !strings.Contains(sec, "Verdict line:") {
			t.Errorf("step %s has no verdict line", rb[s[2]:s[3]])
		}
	}
	// the end of the file: cleanup, and the table of UNVERIFIED claims
	for _, want := range []string{"## Cleanup", "## The UNVERIFIED claims this sitting settles"} {
		if !strings.Contains(rb, want) {
			t.Errorf("the runbook lacks the section %q", want)
		}
	}
}

func TestDockerRunbookListsEveryUnverifiedClaimASliceDependsOn(t *testing.T) {
	rb := readRunbook(t)
	tbl := rb[strings.Index(rb, "## The UNVERIFIED claims this sitting settles"):]
	for _, want := range []string{
		"Engine API build endpoint",              // T2
		"read-only volume in an arbitrary image", // VP1
		"`<app> --version`",                      // VP1 start probe
		"API v1.44",                              // W2, task #1755
		"rootless socket from a container",       // CC1
		"own PID namespace",                      // AG1
		"stripped path prefix",                   // CS1
		"--user-data-dir",                        // CS1
		"removing `<state_dir>/<id>`",            // W6
	} {
		if !strings.Contains(tbl, want) {
			t.Errorf("the UNVERIFIED table does not list %q", want)
		}
	}
}

// The agent's answer line in the runbook is the agent's own: the keys, their order and the compact form are those of wsagent.Answer.
func TestDockerRunbookAgentAnswerLineIsTheAgentsOwn(t *testing.T) {
	rb := readRunbook(t)
	b, err := json.Marshal(wsagent.Answer{V: wsagent.Version, Dir: "/work", Nonce: "0123456789abcdef0123456789abcdef", Verdict: wsagent.VerdictNone, At: "2026-12-20T10:00:00Z"})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(rb, "`"+string(b)+"`") {
		t.Errorf("the runbook does not show the agent's own answer line %s", b)
	}
}
