package main

import (
	"os"
	"regexp"
	"strings"
	"testing"

	"github.com/nevzatcirak/cirak/internal/config"
	"github.com/nevzatcirak/cirak/internal/workspace/docker"
)

// The W7 live-check runbook (docs/runbooks/ADR-038-W7-live-check.md, task #1451) is steps nobody has run yet, so a test can pin only that the page is honest
// and that what it names exists on main and says what the code says: the template example loads with the real loader, every `cirak <word>` is a
// subcommand of main.go, every workspace key and environment name is in the schema, every quoted line of Cirak's own output is in the source that
// prints it, the by-hand container carries the provider's flags and never a published port, a privileged flag or a daemon socket, every step is marked
// RUNNABLE or BLOCKED and says who runs it, its PASS, its verdict line and whether a console path should replace it (ADR-038 A2), and no secret appears.
// The template example is loaded by internal/workspace/runbook_w7_test.go: only the startup validation may import the workspace package from cmd/cirak.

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
		if m == "CIRAK_PROXY_ALLOW" { // the egress proxy container's own variable (set by the provider, EGRESS-CLAUDE review P1-1), not a Bridge setting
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
		{"workspace provider docker (every check passed; the Bridge builds the provider for Claude Code, OpenCode per workspace is refused until WIRE-2)", "workspace.go"},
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
	// the line the operator compares in 2.3 is the one `config check` prints for an accepted docker configuration
	if !strings.Contains(readSource(t, "workspace.go"), `rep.ok("`+quotes[0].text) {
		t.Error("the accepted docker configuration is no longer printed as ok  workspace provider docker ...")
	}
	if !strings.Contains(rb, "PASS: exit `0` and the line\n`ok       "+quotes[0].text+"`") {
		t.Errorf("step 2.3 does not expect exactly the ok line")
	}
	if !strings.Contains(rb, "`"+docker.APIVersion+"`") {
		t.Errorf("the runbook does not name the provider's pinned API version %s", docker.APIVersion)
	}
	// serve exits on a refused workspace configuration before any listener
	if !strings.Contains(readSource(t, "main.go"), "startWorkspaces(env, os.Geteuid(), prodWorkspaceDeps(), cfg.readOnly)\n\tif err != nil {\n\t\tlog.Fatal(err)") {
		t.Fatal("serve no longer exits on a refused workspace configuration: re-read section 0 of the runbook")
	}
	if !strings.Contains(rb, "Still never point the live Bridge at docker until 3.1 has a creating path") {
		t.Error("the runbook does not warn that the live Bridge has no creating path yet")
	}
}

// The by-hand container carries the flags of the provider's create body (BuildBody) and nothing that body refuses.
func TestW7RunbookByHandContainerHasTheProvidersFlagsAndNoEscapeHatch(t *testing.T) {
	rb := readW7(t)
	body := readSource(t, "../../internal/workspace/docker/body.go")
	for _, f := range []string{`CapDrop: []string{"ALL"}`, `ReadonlyRootfs: true`, `"/tmp": WorkTmpfsOptions`, `RestartPolicy: restartPolicy{Name: "no"}`} {
		if !strings.Contains(body, f) {
			t.Fatalf("BuildBody no longer has %s: re-read the by-hand container of the runbook", f)
		}
	}
	runs := regexp.MustCompile(`docker run (?:[^\n]*\\\n)*[^\n]*`).FindAllString(rb, -1)
	if len(runs) < 1 {
		t.Fatalf("only %d docker run lines", len(runs))
	}
	control := 0
	for _, r := range runs {
		// one run is the egress probe's positive control (review #1460 P2-2): the same flags, on Docker's default bridge instead of the internal network
		network := "--network cirak-w7-"
		if strings.Contains(r, "--name cirak-w7-control ") {
			network = "--network bridge "
			control++
		}
		for _, want := range []string{"--cap-drop ALL", "--read-only", "--tmpfs /tmp:rw,exec,nosuid,nodev,size=1g", "--restart no", network} {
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
	if control != 1 {
		t.Errorf("want exactly one positive-control run for the egress probe, found %d", control)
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

// Review #1460 P3-1: the four steps A's mutants changed without a failing test (the daemon's socket, its restart, the egress probe's evidence, the
// image removal) are pinned here.
func TestW7RunbookDaemonSocketEgressAndCleanupArePinned(t *testing.T) {
	rb := readW7(t)
	steps := w7Steps(t, rb)
	const sock = "/run/cirak-ws-sock/docker.sock"
	if !strings.Contains(rb, "SOCK="+sock+" ") {
		t.Errorf("the page's SOCK is not %s", sock)
	}
	// 1.4: the user unit's override makes the daemon listen on the dedicated socket only, then the running daemon is restarted onto it (P2-1)
	d := steps["1.4"]
	if !strings.Contains(d, "ExecStart=/usr/bin/dockerd-rootless.sh --host unix://"+sock+`\n`) {
		t.Errorf("1.4's override does not put the daemon on unix://%s alone", sock)
	}
	if strings.Contains(d, "--host unix:///run/user") || strings.Count(d, "--host ") != 1 {
		t.Error("1.4's override names another socket or a second --host")
	}
	reload := strings.Index(d, "systemctl --user --machine=cirak-ws@.host daemon-reload --no-pager\n")
	restart := strings.Index(d, "systemctl --user --machine=cirak-ws@.host restart docker --no-pager\n")
	enable := strings.Index(d, "systemctl --user --machine=cirak-ws@.host enable docker --no-pager\n")
	if reload < 0 || restart < reload || enable < restart {
		t.Errorf("1.4 does not reload, then restart, then enable the daemon (positions %d %d %d)", reload, restart, enable)
	}
	if strings.Contains(d, "host enable --now docker") { // the prose may name it; the command may not
		t.Error("1.4 still relies on enable --now, which leaves a running daemon on its old socket")
	}
	// 4.2: the egress probe names the tool it ran, has no tool-less PASS, uses a plain IP (no DNS, no TLS) and has a positive control (P2-2)
	e := steps["4.2"]
	for _, want := range []string{"EGRESS='", "command -v nc", "command -v bash", "echo tool=none", "1.1.1.1", "CONNECTED", "cirak-w7-control", "tool=none` is not a PASS"} {
		if !strings.Contains(e, want) && !strings.Contains(steps["4.1"], want) {
			t.Errorf("the egress probe lacks %q", want)
		}
	}
	if strings.Contains(e, "|| echo blocked") {
		t.Error("the egress probe still prints blocked whenever its tool fails")
	}
	// Cleanup removes the image, measures the disk afterwards and lists what it leaves (P3-2)
	c := rb[strings.Index(rb, "## Cleanup"):strings.Index(rb, "## The terminal-free table")]
	for _, want := range []string{"ws docker image rm $IMG", "ws docker rm -f cirak-w7-control", "df -h / $SD", "ws docker system df", "Left in place on purpose"} {
		if !strings.Contains(c, want) {
			t.Errorf("the cleanup lacks %q", want)
		}
	}
	// the helpers set HOME (P3-4) and root does not read a file inside cirak's directory (P3-3)
	for _, want := range []string{"env HOME=/var/lib/cirak-ws DOCKER_HOST=unix://$SOCK", "env HOME=\"$BRHOME\""} {
		if !strings.Contains(rb, want) {
			t.Errorf("a helper lacks %q", want)
		}
	}
	if strings.Contains(rb, "< $S/") {
		t.Error("root still redirects a file inside cirak's directory")
	}
}

// Re-review #1468 (task #1473): the templates file is written by a here-document (a paste of a block cannot feed the next lines to cat), the egress PASS
// takes only the errors of a network with no route (a timeout is INCONCLUSIVE), the wget branch can print its error, and the cleanup's free-space PASS
// leaves the daemon's own data out.
func TestW7RunbookTemplatesHeredocAndEgressWordsArePinned(t *testing.T) {
	rb := readW7(t)
	steps := w7Steps(t, rb)
	s := steps["2.2"]
	// P2-1: the cat line is followed at once by the heredoc's body, which is the json example with the digest replaced by $IMG, closed by JSON alone on a line, then stat
	const catLine = "br sh -c \"umask 077; cat > $S/templates.json\" <<JSON\n"
	i := strings.Index(s, catLine)
	if i < 0 {
		t.Fatalf("2.2 does not write the templates file with %q", strings.TrimSpace(catLine))
	}
	rest := s[i+len(catLine):]
	end := strings.Index(rest, "\nJSON\n")
	if end < 0 {
		t.Fatal("2.2's heredoc is not closed by JSON on its own line")
	}
	body, after := rest[:end+1], rest[end+len("\nJSON\n"):]
	if !strings.HasPrefix(after, "stat -c '%a %U:%G %n' $SD $SD-artifacts $S/templates.json\n") {
		t.Error("the stat check does not follow the heredoc")
	}
	ex := regexp.MustCompile("(?s)```json templates\n(.*?)```").FindStringSubmatch(rb)
	if ex == nil {
		t.Fatal("no templates example")
	}
	const zero = "registry.example/w7@sha256:0000000000000000000000000000000000000000000000000000000000000000"
	if want := strings.ReplaceAll(ex[1], zero, "$IMG"); body != want {
		t.Errorf("the heredoc is not the example with the digest replaced by $IMG:\n%s\nwant:\n%s", body, want)
	}
	// the heredoc is unquoted so $IMG expands: nothing else in it may expand, and an unset IMG stops the step before the file is written
	if strings.Count(body, "$") != strings.Count(body, "$IMG") || strings.ContainsAny(body, "`\\") {
		t.Error("the unquoted heredoc holds another expansion")
	}
	if g := strings.Index(s, `: "${IMG:?set IMG as in 2.1}"`); g < 0 || g > i {
		t.Error("2.2 does not stop on an unset IMG before writing the file")
	}
	if strings.Contains(s, "Ctrl-D") {
		t.Error("2.2 still asks for a paste ended by Ctrl-D")
	}
	// P3-1: only the errors of a network with no route are PASS words; a timeout is INCONCLUSIVE
	e := steps["4.2"]
	if !strings.Contains(e, "the tool's error is `Network is unreachable` or `No route to host`") {
		t.Error("the egress PASS words are not exactly the no-route errors")
	}
	if !strings.Contains(e, "A timeout (`timed out`, `Connection timed out`) is INCONCLUSIVE") {
		t.Error("the egress row does not make a timeout INCONCLUSIVE")
	}
	// P3-2: wget prints its error, and BusyBox clients are named
	if strings.Contains(e, "wget -q") || !strings.Contains(e, "wget -T 5 -O /dev/null http://1.1.1.1/") {
		t.Error("the wget branch suppresses the error the PASS reads")
	}
	if !strings.Contains(e, "BusyBox `nc` and `wget`") {
		t.Error("the egress step does not warn about BusyBox clients")
	}
	// P3-3: the free-space PASS leaves the daemon's own data out
	c := rb[strings.Index(rb, "## Cleanup"):strings.Index(rb, "## The terminal-free table")]
	if !strings.Contains(c, "excluding the daemon's own data") {
		t.Error("the cleanup's free-space PASS counts the daemon's data it leaves in place")
	}
}
