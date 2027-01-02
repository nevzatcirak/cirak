package releasecheck

import (
	"os"
	"os/exec"
	"regexp"
	"strings"
	"testing"
	"time"
)

const trialText = "docs/deploy/first-install-trial.yml.txt"

// DOCKER-5 (task #2635): the text of the CI job that tries the first install way from nothing. Workers do not add workflow files (D187); this text is what the desk adds, so what it may do is pinned here:
// it is started by a person, reads the repository, writes no package, signs nothing, uses no secret, pins every action by commit, never interpolates an input into a run block, and its last step fails on a
// blocked stage and on more than three commands by hand.
func TestTheFirstInstallTrialTextIsStartedByAPersonReadsOnlyAndPublishesNothing(t *testing.T) {
	src := read(t, trialText)
	lines := strings.Split(src, "\n")
	pin := regexp.MustCompile(`^\s*(- )?uses: [A-Za-z0-9._/-]+@[0-9a-f]{40}( #.*)?$`)
	uses := 0
	for _, l := range lines {
		if strings.Contains(l, "uses:") && !strings.HasPrefix(strings.TrimSpace(l), "#") {
			uses++
			if !pin.MatchString(l) {
				t.Errorf("an action is not pinned by a 40-hex commit: %q", l)
			}
		}
	}
	if uses != 2 {
		t.Errorf("%d actions found, want the checkout and the Go setup", uses)
	}
	i, j := strings.Index(src, "\non:\n"), strings.Index(src, "\npermissions:\n")
	if i < 0 || j < i {
		t.Fatal("no on: and permissions: blocks")
	}
	for _, bad := range []string{"push:", "pull_request", "release:", "schedule:", "workflow_run", "workflow_call", "repository_dispatch"} {
		if strings.Contains(src[i:j], bad) {
			t.Errorf("the trial also runs on %s", bad)
		}
	}
	if !strings.Contains(src[i:j], "workflow_dispatch:") {
		t.Error("the trial is not started by a person")
	}
	perm := src[j : j+strings.Index(src[j+1:], "\njobs:")+1]
	if strings.Count(perm, ": write") != 0 || !strings.Contains(perm, "contents: read") {
		t.Errorf("the trial's permissions are not read-only: %q", perm)
	}
	if strings.Contains(src, "id-token") || strings.Contains(src, "packages:") {
		t.Error("the trial may sign or publish a package")
	}
	for _, bad := range []string{"secrets.", "cosign sign", "ghcr.io", "docker login", "docker/login-action", "gh release", "git push", "actions/upload-artifact", "GITHUB_TOKEN"} {
		if strings.Contains(src, bad) {
			t.Errorf("the trial text holds %q", bad)
		}
	}
	if bad := interpolatedInRunBlocks(src); len(bad) != 0 {
		t.Errorf("an expression is interpolated into a run block (it reaches the shell only through env): %q", bad)
	}
}

// What the trial counts and decides: every stage writes a line, a blocked stage and more than three commands by hand fail the last step, and the registry that gives the image its digest lives and dies
// on the runner (127.0.0.1 only).
func TestTheFirstInstallTrialCountsTheHandStepsAndFailsOnABlockedStage(t *testing.T) {
	src := read(t, trialText)
	for _, want := range []string{
		`grep -q 'BLOCKED' "$TRIAL/stages"`, `if [ "$n" -gt 3 ] || [ "$u" -gt 3 ]`, `more than three commands by hand`, "if: always()", "docker rm -f trial-registry",
		`-p 127.0.0.1:5000:5000`, "sed -n '/^FROM \\${RUNTIME_IMAGE}/,$p' deploy/cirak-container/Containerfile", "ENV CIRAK_IN_CONTAINER=1",
		"Stage 8, the upgrade of the image with everything kept", `[ "$before" = "$after" ]`, "the README says three",
		// DOCKER-6 part 4: the whole way, by the README's commands
		"bash first-install.sh --yes", "curl the four files", "setup code", "/login/password", "onboard_repository", "create_session", "undo", `= 10 ]`, "X-Cirak-Console-Action: 1", "/workspaces/$id/$1", "DOCKER-7",
	} {
		if !strings.Contains(src, want) {
			t.Errorf("the trial text lacks %q", want)
		}
	}
	for _, stage := range []string{"1 image", "2 digest", "3 install", "4 sign-in", "5 project", "6 workspace", "7 console", "8 upgrade", "9 undo"} {
		if !strings.Contains(src, `"`+stage+":") {
			t.Errorf("no line of the stage %q", stage)
		}
	}
	// the trial's Containerfile is the real runtime stage: nothing of it is copied into the text
	if strings.Contains(src, "LABEL org.opencontainers") || strings.Contains(src, "USER 65532") {
		t.Error("the trial restates the Containerfile's runtime stage instead of using it")
	}
}

// The container page names the trial's text and says it is unverified and what blocks it (DOCKER-5).
func TestTheContainerPageNamesTheFirstInstallTrialAndWhatBlocksIt(t *testing.T) {
	doc := read(t, "docs/deploy/CIRAK_CONTAINER.md")
	i := strings.Index(doc, "## The trial of the first install way (DOCKER-5, DOCKER-6)")
	if i < 0 {
		t.Fatal("the container page has no section on the trial")
	}
	sec := doc[i:]
	for _, want := range []string{"docs/deploy/first-install-trial.yml.txt", "UNVERIFIED", "fails above three commands", "No release has the first start's commands", "no digest", "Closed by DOCKER-6", "the console's setup code", "first-install.sh", "Git in the image"} {
		if !strings.Contains(sec, want) {
			t.Errorf("the trial's section lacks %q", want)
		}
	}
}

// DOCKER-6 part 4: the trial goes the way the README goes: it never writes the rootless daemon's steps itself (the script does them), and it counts the install and the upgrade apart.
func TestTheTrialRunsTheScriptAndNotItsStepsAndCountsInstallAndUpgradeApart(t *testing.T) {
	src := read(t, trialText)
	for _, notThere := range []string{"dockerd-rootless-setuptool.sh install", "useradd", "setfacl", "apparmor_restrict", "loginctl enable-linger", "daemon.json"} {
		if strings.Contains(src, notThere) {
			t.Errorf("the trial does the script's step itself (%q): it must run the script, as the README says", notThere)
		}
	}
	for _, want := range []string{`>> "$TRIAL/hand-install"`, `>> "$TRIAL/hand-upgrade"`, "bash first-install.sh --yes --dir", "undo", "! getent passwd cirakws"} {
		if !strings.Contains(src, want) {
			t.Errorf("the trial lacks %q", want)
		}
	}
	// the README and the trial name the same commands: one download of the four files, then the script
	readme := read(t, "README.md")
	for _, f := range []string{"compose.filtered.yaml", "compose.workspaces.yaml", ".env.example", "first-install.sh"} {
		if !strings.Contains(src, f) || !strings.Contains(readme, f) {
			t.Errorf("%s is not in both the README and the trial", f)
		}
	}
}

// FIX-DOCKER6 (R-DOCKER6-D on #2649, P3-2 and P3-3): the inputs are checked as a whole value (a name that starts with a dash or holds a quote, or a second line, is refused), the checkout never keeps
// the token, and the trial reads the connector token where the compose files now keep it.
func inputsStepOf(t *testing.T) string {
	t.Helper()
	src := read(t, trialText)
	i := strings.Index(src, "      - name: Check the inputs")
	j := strings.Index(src, "      - uses: actions/checkout")
	if i < 0 || j < i {
		t.Fatal("no input check step")
	}
	step := src[i:j]
	k := strings.Index(step, "        run: |\n")
	body := step[k+len("        run: |\n"):]
	var out []string
	for _, l := range strings.Split(body, "\n") {
		out = append(out, strings.TrimPrefix(l, "          "))
	}
	return strings.Join(out, "\n")
}

func TestTheInputsOfTheTrialAreCheckedAsAWholeValue(t *testing.T) {
	script := inputsStepOf(t)
	hex := strings.Repeat("a", 64)
	good := map[string]string{"RUNTIME_IMAGE": "alpine@sha256:" + hex, "REGISTRY_IMAGE": "registry@sha256:" + hex, "WORKER_BASE": "debian@sha256:" + hex, "GO_VERSION": "go1.27.5", "GO_SHA256": hex, "GO_IMAGE": "golang@sha256:" + hex, "PARTS_RELEASE": "v0.1.0-rc.30", "PROJECT_REMOTE": "octocat/hello-world"}
	run := func(over map[string]string) error {
		cmd := exec.Command("bash", "-c", script)
		cmd.Env = []string{"PATH=" + os.Getenv("PATH")}
		for k, v := range good {
			if o, ok := over[k]; ok {
				v = o
			}
			cmd.Env = append(cmd.Env, k+"="+v)
		}
		return cmd.Run()
	}
	if err := run(nil); err != nil {
		t.Fatalf("the good inputs were refused: %v", err)
	}
	for name, over := range map[string]map[string]string{
		"an image that starts with a dash":     {"RUNTIME_IMAGE": "--privileged@sha256:" + hex},
		"an image with a quote":                {"WORKER_BASE": `a"b@sha256:` + hex},
		"a worker base that is a tag":          {"WORKER_BASE": "debian:trixie-slim"},
		"a go version of a branch":             {"GO_VERSION": "master"},
		"a go version with a command":          {"GO_VERSION": "go1.27.5;rm"},
		"a go version of two lines":            {"GO_VERSION": "go1.27.5\ngo1.27.6"},
		"a go sum that is short":               {"GO_SHA256": "abc"},
		"a go image that is a tag":             {"GO_IMAGE": "golang:1.27"},
		"a go image of two lines":              {"GO_IMAGE": "golang@sha256:" + hex + "\n--privileged"},
		"a go sum in upper case":               {"GO_SHA256": strings.ToUpper(hex)},
		"a go sum of two lines":                {"GO_SHA256": hex + "\n" + hex},
		"an image of two lines":                {"REGISTRY_IMAGE": "x@sha256:" + hex + "\nalpine@sha256:" + hex},
		"an image with a trailing second line": {"RUNTIME_IMAGE": "alpine@sha256:" + hex + "\n--privileged"},
		"a parts release that is a branch":     {"PARTS_RELEASE": "main"},
		"a parts release with a command":       {"PARTS_RELEASE": "v0.1.0;rm"},
		"a parts release of two lines":         {"PARTS_RELEASE": "v0.1.0\nv0.1.1"},
		"a parts release with no patch":        {"PARTS_RELEASE": "v0.1"},
		"a remote with a quote on one line":    {"PROJECT_REMOTE": "acme/x\"\nacme/ok"},
		"a remote of two good lines":           {"PROJECT_REMOTE": "acme/one\nacme/two"},
		"a remote with an upper-case org":      {"PROJECT_REMOTE": "Acme/x"},
		"a remote that starts with a dash":     {"PROJECT_REMOTE": "-acme/x"},
	} {
		if err := run(over); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestTheCheckoutNeverKeepsTheToken(t *testing.T) {
	src := read(t, trialText)
	if n := strings.Count(src, "persist-credentials: false"); n != 1 {
		t.Errorf("persist-credentials: false appears %d times, want once (the checkout)", n)
	}
	i := strings.Index(src, "uses: actions/checkout@")
	if i < 0 || !strings.Contains(src[i:i+300], "persist-credentials: false") {
		t.Error("the checkout does not say persist-credentials: false")
	}
}

func TestTheTrialReadsTheTokenWhereTheComposeFilesKeepIt(t *testing.T) {
	src := read(t, trialText)
	if strings.Contains(src, "/etc/cirak/token") || !strings.Contains(src, "/etc/cirak-token/token") {
		t.Error("the trial reads the connector token from the configuration volume's path")
	}
	if strings.Contains(src, "skel") { // TRIAL-FIX-5: the Containerfile makes its folders itself; the trial's `fetch` stage is only the binary
		t.Error("the trial still carries an image skeleton of folders")
	}
}

// FIX-2672 (D204): the console and the Bridge have a certificate each. The trial pins the console (localhost, port 443: its gate takes a Host with no port) with the console's and the connector's endpoint (10.30.0.2:8443) with the Bridge's, and
// never reads the old shared path.
func TestTheTrialPinsTheConsoleAndTheBridgeEachByItsOwnCertificate(t *testing.T) {
	src := read(t, trialText)
	if strings.Contains(src, "/etc/cirak/tls.crt") {
		t.Error("the trial reads the old shared certificate path /etc/cirak/tls.crt")
	}
	for _, want := range []string{`"$(c ps -q cirak-console)":/etc/cirak/console-tls.crt`, `"$(c ps -q cirak)":/etc/cirak-token/tls.crt`, `--cacert "$TRIAL/console-tls.crt" --resolve localhost:443:127.0.0.1`, `openssl x509 -in "$TRIAL/bridge-tls.crt" -pubkey`} {
		if !strings.Contains(src, want) {
			t.Errorf("the trial lacks %q", want)
		}
	}
	for _, l := range strings.Split(src, "\n") {
		if strings.Contains(l, "localhost:443") && strings.Contains(l, "--cacert") && !strings.Contains(l, "console-tls.crt") {
			t.Errorf("the console is pinned with another certificate: %s", l)
		}
		if strings.Contains(l, "openssl x509") && !strings.Contains(l, "bridge-tls.crt") {
			t.Errorf("the Bridge is pinned with another certificate: %s", l)
		}
	}
}

// TRIAL-D244 (D244 (4)): the worker image is built in the run and given a digest by a second registry; the rootless daemon reaches it through the script's own flag (the trial never edits the daemon's file itself,
// which TestTheTrialRunsTheScriptAndNotItsStepsAndCountsInstallAndUpgradeApart forbids); the upgrade stage is the script's `upgrade` with the release of the parts from the input, and it counts ONE command.
func TestTheTrialBuildsTheWorkerImageAndUpgradesWithTheScript(t *testing.T) {
	src := read(t, trialText)
	for _, want := range []string{
		"deploy/cirak-worker/Containerfile", `--build-arg "BASE=$WORKER_BASE"`, `--build-arg "GO_VERSION=$GO_VERSION"`, `--build-arg "GO_SHA256=$GO_SHA256"`, "-p 0.0.0.0:5001:5000", "docker rm -f trial-registry trial-registry-ws",
		`--workspace-image "$WORKER_IMAGE" --insecure-registry "$TRIAL_REGISTRY" --parts-release "$PARTS_RELEASE"`,
		`first-install.sh --yes --dir "$TRIAL/way" upgrade --image "$two" --parts-release "$PARTS_RELEASE"`,
		`printf '%s\n' "bash first-install.sh upgrade --image NEW@sha256:..." >> "$TRIAL/hand-upgrade"`, // exactly one line is the person's whole upgrade
		`grep -q '^CIRAK_APPS=.*/apps-v' .env`, `grep -v -e '"apps_dir"' -e '"command": ".*/apps.*/bin/claude"'`,
	} {
		if !strings.Contains(src, want) {
			t.Errorf("the trial text lacks %q", want)
		}
	}
	// no typed workspace image any more, and no hand edit of .env or of the compose pull in the upgrade
	for _, gone := range []string{"workspace_image", "WORKSPACE_IMAGE", `"edit CIRAK_IMAGE in .env"`, `sed -i "s#^CIRAK_IMAGE=`} {
		if strings.Contains(src, gone) {
			t.Errorf("the trial text still has %q", gone)
		}
	}
	// the upgrade stage is counted as one command the person types
	i := strings.Index(src, "      - name: Stage 8")
	j := strings.Index(src, "      - name: Stage 9")
	if i < 0 || j < i || strings.Count(src[i:j], `>> "$TRIAL/hand-upgrade"`) != 1 {
		t.Error("the upgrade stage does not count exactly one command by hand")
	}
}

// OC-C1b (P2-2 of #3206): stage 10 (c) counts the relays left in the workspace so that the counting shell is never in its own count (the pattern is written [c]irak-ws-run, which its own command line does not
// match), and says plainly when the image has no pgrep. The line itself is tried below in a shell with no relay (0) and with a stand-in (1); the old line counted itself (1 with no relay).
func TestTheTrialsRelayCountDoesNotCountItself(t *testing.T) {
	src := read(t, trialText)
	for _, want := range []string{`pgrep -f "[c]irak-ws-run relay"`, "command -v pgrep", "NOPGREP", "the worker image has no pgrep"} {
		if !strings.Contains(src, want) {
			t.Errorf("the trial text lacks %q", want)
		}
	}
	if strings.Contains(src, `pgrep -f "cirak-ws-run relay"`) {
		t.Error("the counting shell counts itself again")
	}
	if strings.Contains(src, `"10 opencode road:`) == false || !strings.Contains(src, "for st in 1 2 3 4 5 6 7 8 9 10; do") {
		t.Error("stage 10 is not among the stages the verdict names")
	}
	if _, err := exec.LookPath("pgrep"); err != nil {
		t.Skip("no pgrep here")
	}
	count := `sh -c 'command -v pgrep >/dev/null 2>&1 || { echo NOPGREP; exit 0; }; pgrep -f "[c]irak-ws-run relay" | wc -l' | tr -d ' '`
	run := func(script string) string {
		out, err := exec.Command("bash", "-c", script).Output()
		if err != nil {
			t.Fatalf("%v", err)
		}
		return strings.TrimSpace(string(out))
	}
	if got := run(count); got != "0" {
		t.Errorf("with no relay the count is %q, want 0", got)
	}
	// the stand-in: a sleep whose own name is a relay's (started by Go, so no shell line of ours holds the words)
	sleep, err := exec.LookPath("sleep")
	if err != nil {
		t.Skip("no sleep here")
	}
	st := &exec.Cmd{Path: sleep, Args: []string{"cirak-ws-run relay 4096", "5"}}
	if err := st.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Process.Kill(); _ = st.Wait() }()
	time.Sleep(300 * time.Millisecond)
	if got := run(count); got != "1" {
		t.Errorf("with a stand-in the count is %q, want 1", got)
	}
}
