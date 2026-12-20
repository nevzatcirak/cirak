package main

import (
	"os"
	"regexp"
	"strings"
	"testing"

	"github.com/nevzatcirak/cirak/internal/config"
	"github.com/nevzatcirak/cirak/internal/workspace"
	"github.com/nevzatcirak/cirak/internal/workspace/docker"
)

// The W7 live-check runbook (docs/runbooks/ADR-038-W7-live-check.md, task #1451) is steps nobody has run yet, so a test can pin only that the page is honest
// and that what it names exists on main and says what the code says: the template example loads with the real loader, every `cirak <word>` is a
// subcommand of main.go, every workspace key and environment name is in the schema, every quoted line of Cirak's own output is in the source that
// prints it, the by-hand container carries the provider's flags and never a published port, a privileged flag or a daemon socket, every step is marked
// RUNNABLE or BLOCKED and says who runs it, its PASS, its verdict line and whether a console path should replace it (ADR-038 A2), and no secret appears.

const w7Runbook = "../../docs/runbooks/ADR-038-W7-live-check.md"

func readW7(t *testing.T) string {
	t.Helper()
	b, err := os.ReadFile(w7Runbook)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func readSource(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// w7Steps returns each numbered step ("### <n>.<m> ...") with its text up to the next step or section.
func w7Steps(t *testing.T, rb string) map[string]string {
	t.Helper()
	heads := regexp.MustCompile(`(?m)^(###|##) `).FindAllStringIndex(rb, -1)
	out := map[string]string{}
	for i, h := range heads {
		end := len(rb)
		if i+1 < len(heads) {
			end = heads[i+1][0]
		}
		if m := regexp.MustCompile(`^### (\d+\.\d+) `).FindStringSubmatch(rb[h[0]:end]); m != nil {
			out[m[1]] = rb[h[0]:end]
		}
	}
	return out
}

func TestW7RunbookTemplateLoadsWithTheRealLoader(t *testing.T) {
	rb := readW7(t)
	blocks := regexp.MustCompile("(?s)```json templates\n(.*?)```").FindAllStringSubmatch(rb, -1)
	if len(blocks) != 1 {
		t.Fatalf("want exactly one templates example, found %d", len(blocks))
	}
	ts, err := workspace.ParseTemplates([]byte(blocks[0][1]))
	if err != nil {
		t.Fatalf("the templates example does not load: %v", err)
	}
	if ts.FormatVersion() != 2 {
		t.Errorf("the templates example is format %d, want 2", ts.FormatVersion())
	}
	for _, name := range []string{"w7-claude", "w7-opencode"} {
		if _, ok := ts.Lookup(name); !ok {
			t.Errorf("the templates example has no template %q", name)
		}
	}
	// the example's image placeholder is the only thing the operator replaces: it must be the all-zero digest, never a real-looking one
	if !strings.Contains(blocks[0][1], "@sha256:0000000000000000000000000000000000000000000000000000000000000000") {
		t.Error("the templates example does not use the all-zero digest placeholder")
	}
}

func TestW7RunbookNamesOnlyRealCommandsKeysAndEnvNames(t *testing.T) {
	rb := readW7(t)
	src := readSource(t, "main.go")
	sub := map[string]bool{}
	for _, m := range regexp.MustCompile(`os\.Args\[1\] == "([a-z-]+)"`).FindAllStringSubmatch(src, -1) {
		sub[m[1]] = true
	}
	for _, m := range regexp.MustCompile(`case ((?:"[a-z]+", )*"[a-z]+"):`).FindAllStringSubmatch(src, -1) {
		for _, w := range regexp.MustCompile(`"([a-z]+)"`).FindAllStringSubmatch(m[1], -1) {
			sub[w[1]] = true
		}
	}
	if !sub["config"] || !sub["doctor"] || !sub["status"] {
		t.Fatalf("could not read the subcommands from main.go: %v", sub)
	}
	uses := regexp.MustCompile("(?m)(?:^|[`$( ;])cirak ([a-z][a-z-]*)").FindAllStringSubmatch(rb, -1)
	if len(uses) < 3 {
		t.Fatalf("only %d cirak commands found", len(uses))
	}
	for _, m := range uses {
		if !sub[m[1]] {
			t.Errorf("`cirak %s` is not a subcommand of cmd/cirak/main.go", m[1])
		}
	}
	// the flags the page passes exist in the usage text of their command
	for flag, file := range map[string]string{"--from-unit": "configcheck.go", "--config": "configcheck.go"} {
		if strings.Contains(rb, "cirak config check") && !strings.Contains(readSource(t, file), flag) {
			t.Errorf("flag %s is not in %s", flag, file)
		}
	}
	if strings.Contains(rb, "cirak doctor --from-unit") && !strings.Contains(readSource(t, "doctor.go"), "--from-unit") {
		t.Error("cirak doctor has no --from-unit")
	}
	keys := regexp.MustCompile("`(workspace\\.[a-z_.]+)`").FindAllStringSubmatch(rb, -1)
	if len(keys) < 5 {
		t.Fatalf("only %d workspace keys found", len(keys))
	}
	for _, m := range keys {
		if _, ok := config.Lookup(m[1]); !ok {
			t.Errorf("config key %s is not in the schema", m[1])
		}
	}
	known := config.KnownEnvNames()
	for _, ix := range regexp.MustCompile(`CIRAK_[A-Z_]+`).FindAllStringIndex(rb, -1) {
		m := rb[ix[0]:ix[1]]
		if strings.HasPrefix(rb[ix[1]:], ".md") { // a document's name (docs/deploy/CIRAK_CONTAINER.md), not an environment name
			continue
		}
		if !known[m] {
			t.Errorf("environment name %s is not in the schema", m)
		}
	}
}

// Every line of Cirak's own output that the page quotes is in the source that prints it, so a changed message fails here, not at the sitting.
func TestW7RunbookQuotesCiraksOwnOutput(t *testing.T) {
	rb := readW7(t)
	quotes := []struct{ text, file string }{
		{"the Docker provider is built (ADR-038 W2) but the Bridge does not use it yet: OpenCode per workspace is W3 and Claude W4", "workspace.go"},
		{"is refused while the OpenCode server runs as the Bridge's own user", "workspace.go"},
		{"workspace.state_dir must be a directory of its own", "workspace.go"},
		{"workspace.templates_file: ", "workspace.go"},
		{"workspace.docker.host: ", "workspace.go"},
		{"REFUSED  %s", "configcheck.go"},
		{"not the Bridge's own user", "opencodeuser.go"},
		{"name=rootless", "../../internal/workspace/docker/provider.go"},
		{"daemon_socket", "../../internal/workspace/workspace.go"},
	}
	for _, q := range quotes {
		probe := strings.TrimSuffix(q.text, "%s")
		if !strings.Contains(rb, strings.TrimSuffix(strings.ReplaceAll(probe, "%s", ""), " ")) {
			t.Errorf("the runbook does not quote %q", q.text)
		}
		if !strings.Contains(readSource(t, q.file), q.text) {
			t.Errorf("%q is no longer in %s: the runbook quotes a line the code does not print", q.text, q.file)
		}
	}
	// the line the operator compares in 2.3 is the whole refusal as config check prints it: "REFUSED  " + "workspace: " + the error of workspaceStartupWith
	full := "`REFUSED  workspace: workspace.provider docker: " + quotes[0].text + "`"
	if !strings.Contains(readSource(t, "workspace.go"), `rep.refuse("workspace: %v", err)`) || !strings.Contains(readSource(t, "workspace.go"), `"workspace.provider " + s.Provider + ": `+quotes[0].text) {
		t.Error("the wiring stop is no longer printed as REFUSED  workspace: workspace.provider docker: ...")
	}
	if !strings.Contains(rb, "PASS: exit `2` and the line\n"+full) {
		t.Errorf("step 2.3 does not expect exactly %s", full)
	}
	if !strings.Contains(rb, "`"+docker.APIVersion+"`") {
		t.Errorf("the runbook does not name the provider's pinned API version %s", docker.APIVersion)
	}
	// serve exits on a Docker configuration before any listener: the page must say the live unit never gets it
	if !strings.Contains(readSource(t, "main.go"), "workspaceStartup(env, os.Geteuid()); err != nil {\n\t\tlog.Fatal(err)") {
		t.Fatal("serve no longer exits on a refused workspace configuration: re-read section 0 of the runbook")
	}
	if !strings.Contains(rb, "never set `workspace.provider` to `docker` in the live Bridge's configuration") {
		t.Error("the runbook does not warn that the live Bridge would not start with workspace.provider docker")
	}
}

// The by-hand container carries the flags of the provider's create body (BuildBody) and nothing that body refuses.
func TestW7RunbookByHandContainerHasTheProvidersFlagsAndNoEscapeHatch(t *testing.T) {
	rb := readW7(t)
	body := readSource(t, "../../internal/workspace/docker/body.go")
	for _, f := range []string{`CapDrop: []string{"ALL"}`, `ReadonlyRootfs: true`, `"/tmp": "size=1g"`, `RestartPolicy: restartPolicy{Name: "no"}`} {
		if !strings.Contains(body, f) {
			t.Fatalf("BuildBody no longer has %s: re-read the by-hand container of the runbook", f)
		}
	}
	runs := regexp.MustCompile(`docker run (?:[^\n]*\\\n)*[^\n]*`).FindAllString(rb, -1)
	if len(runs) < 1 {
		t.Fatalf("only %d docker run lines", len(runs))
	}
	for _, r := range runs {
		for _, want := range []string{"--cap-drop ALL", "--read-only", "--tmpfs /tmp:size=1g", "--restart no", "--network cirak-w7-"} {
			if !strings.Contains(r, want) {
				t.Errorf("a docker run lacks %q: %s", want, r)
			}
		}
		for _, bad := range []string{"--privileged", " -p ", "--publish", "docker.sock", "--pid=", "--pid ", "--userns", "--net=host", "--network host", "--cap-add", "--device", "/run/user"} {
			if strings.Contains(r, bad) {
				t.Errorf("a docker run carries %q, which the provider's body never does: %s", bad, r)
			}
		}
	}
	if !strings.Contains(rb, "docker network create --internal") {
		t.Error("the probe network is not internal, as the provider's is")
	}
}

func TestW7RunbookStepsAreMarkedAndSafe(t *testing.T) {
	rb := readW7(t)
	for _, bad := range []string{"ghp_", "github_pat_", "sk-ant-", "BEGIN PRIVATE KEY", "gho_", "password=", "auth.json", "/proc/1/environ"} {
		if strings.Contains(rb, bad) {
			t.Errorf("the runbook carries %q", bad)
		}
	}
	steps := w7Steps(t, rb)
	if len(steps) < 12 {
		t.Fatalf("only %d numbered steps", len(steps))
	}
	a2 := rb[strings.Index(rb, "## The terminal-free table (input for ADR-038 A2)"):]
	for id, sec := range steps {
		blocked := strings.Contains(sec, "**BLOCKED**")
		if !strings.Contains(sec, "**RUNNABLE**") && !blocked {
			t.Errorf("step %s is neither RUNNABLE nor BLOCKED", id)
		}
		for _, want := range []string{"Who:", "PASS:", "Console:", "Verdict line:"} {
			if !strings.Contains(sec, want) {
				t.Errorf("step %s lacks %q", id, want)
			}
		}
		if !regexp.MustCompile(`(?m)^\| ` + regexp.QuoteMeta(id) + ` \|`).MatchString(a2) {
			t.Errorf("step %s is not in the terminal-free table", id)
		}
	}
	for _, want := range []string{"## The terminal-free table (input for ADR-038 A2)", "## Cleanup", "## DESIGN-QUESTIONs", "docs/evidence/ADR038_EVIDENCE_<date>.md", "UNVERIFIED"} {
		if !strings.Contains(rb, want) {
			t.Errorf("the runbook lacks %q", want)
		}
	}
}
