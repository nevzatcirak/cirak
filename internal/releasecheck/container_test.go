package releasecheck

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"testing"
)

// ADR-038 A1 CC1 (task #1394): the Cirak container image definition and its compose file are EXPERIMENTAL and NOT SUPPORTED, and not shipped: nothing builds, publishes or
// runs them. These tests only parse and lint the two files (no daemon, no build): the rootless socket is the only daemon access, nothing runs as root, no secret is in a
// file, the release binary is verified as `cirak upgrade` and install.sh verify it.

const (
	containerDir  = "deploy/cirak-container/"
	containerFile = containerDir + "Containerfile"
	composeFile   = containerDir + "compose.yaml"
	ignoreFile    = containerDir + ".dockerignore"
	containerDoc  = "docs/deploy/CIRAK_CONTAINER.md"
)

// ---- a parser for the plain YAML subset the compose file is written in -------------------------------------------------------------------------------------------
// Block maps and block lists of scalars only (a quoted or plain scalar, a key with no value). Flow style, anchors, tags, tabs, multi-line scalars and merge keys are refused,
// so the file stays something a lint can fully read. The result is every scalar by its path: services.cirak.volumes[0].

func parseComposeSubset(src string) (map[string]string, error) {
	out := map[string]string{}
	type frame struct {
		indent int
		path   string
	}
	stack := []frame{{-1, ""}}
	counters := map[string]int{}
	for n, raw := range strings.Split(src, "\n") {
		line := strings.TrimRight(raw, " \r")
		if strings.TrimSpace(line) == "" || strings.HasPrefix(strings.TrimSpace(line), "#") {
			continue
		}
		if strings.ContainsRune(line, '\t') {
			return nil, fmt.Errorf("line %d: a tab", n+1)
		}
		indent := len(line) - len(strings.TrimLeft(line, " "))
		text := strings.TrimSpace(line)
		for len(stack) > 1 && indent <= stack[len(stack)-1].indent {
			stack = stack[:len(stack)-1]
		}
		parent := stack[len(stack)-1].path
		if strings.HasPrefix(text, "- ") || text == "-" {
			item := strings.TrimSpace(strings.TrimPrefix(text, "-"))
			if strings.HasPrefix(item, "subnet: ") { // the one list-of-maps of the filtered file: a network's ipam config (DOCKER-3); read as parent[i].subnet
				i := counters[parent]
				counters[parent]++
				out[fmt.Sprintf("%s[%d].subnet", parent, i)] = unquote(strings.TrimSpace(strings.TrimPrefix(item, "subnet: ")))
				continue
			}
			if item == "" || strings.ContainsAny(item[:1], "[{&*!|>") || (strings.Contains(item, ": ") && !strings.HasPrefix(item, `"`)) {
				return nil, fmt.Errorf("line %d: a list item that is not a plain scalar: %q", n+1, text)
			}
			i := counters[parent]
			counters[parent]++
			out[fmt.Sprintf("%s[%d]", parent, i)] = unquote(item)
			continue
		}
		key, val, ok := strings.Cut(text, ":")
		if !ok || key == "" || strings.ContainsAny(key[:1], "[{&*!|>-?") || strings.HasPrefix(key, "<<") {
			return nil, fmt.Errorf("line %d: not a plain key: %q", n+1, text)
		}
		key = unquote(key)
		val = strings.TrimSpace(val)
		path := key
		if parent != "" {
			path = parent + "." + key
		}
		if val == "" {
			stack = append(stack, frame{indent, path})
			if _, dup := out[path]; dup {
				return nil, fmt.Errorf("line %d: duplicate key %s", n+1, path)
			}
			out[path] = ""
			continue
		}
		if strings.ContainsAny(val[:1], "[{&*!|>") {
			return nil, fmt.Errorf("line %d: flow, anchor or block scalar at %s", n+1, path)
		}
		if _, dup := out[path]; dup {
			return nil, fmt.Errorf("line %d: duplicate key %s", n+1, path)
		}
		out[path] = unquote(val)
	}
	return out, nil
}

func unquote(s string) string {
	if len(s) >= 2 && (s[0] == '"' && s[len(s)-1] == '"' || s[0] == '\'' && s[len(s)-1] == '\'') {
		return s[1 : len(s)-1]
	}
	return s
}

func compose(t *testing.T) map[string]string {
	t.Helper()
	m, err := parseComposeSubset(read(t, composeFile))
	if err != nil {
		t.Fatalf("%s: %v", composeFile, err)
	}
	return m
}

func under(m map[string]string, prefix string) []string {
	var out []string
	for k, v := range m {
		if strings.HasPrefix(k, prefix) {
			out = append(out, k+"="+v)
		}
	}
	sort.Strings(out)
	return out
}

func listValues(m map[string]string, path string) []string {
	var out []string
	for i := 0; ; i++ {
		v, ok := m[fmt.Sprintf("%s[%d]", path, i)]
		if !ok {
			return out
		}
		out = append(out, v)
	}
}

// ---- header and files ---------------------------------------------------------------------------------------------------------------------------------------

func TestTheContainerFilesExistAndSayTheyAreExperimentalNotSupported(t *testing.T) {
	for _, f := range []string{containerFile, composeFile} {
		src := read(t, f)
		head := strings.Join(strings.SplitN(src, "\n", 14)[:12], "\n")
		for _, want := range []string{"experimental, not supported", "UNVERIFIED", "ADR-038"} {
			if !strings.Contains(head, want) {
				t.Errorf("%s: the first lines lack %q:\n%s", f, want, head)
			}
		}
	}
	doc := read(t, containerDoc)
	for _, want := range []string{"experimental, not supported", "UNVERIFIED", "rootless", "does not ship", "/var/run/docker.sock"} {
		if !strings.Contains(doc, want) {
			t.Errorf("%s lacks %q", containerDoc, want)
		}
	}
}

func TestTheBuildContextIsEmptyByIgnoreFile(t *testing.T) {
	ign := strings.Fields(read(t, ignoreFile))
	if len(ign) == 0 || ign[0] != "*" {
		t.Errorf(".dockerignore must start by ignoring everything: %v", ign)
	}
	cf := read(t, containerFile)
	for _, l := range containerInstructions(cf) {
		if (l.op == "COPY" || l.op == "ADD") && !strings.Contains(l.args, "--from=") {
			t.Errorf("%s copies from the build context (%s %s): nothing of the context may enter the image", containerFile, l.op, l.args)
		}
		if l.op == "ADD" {
			t.Errorf("ADD is refused: %s", l.args)
		}
	}
}

// ---- the compose file -----------------------------------------------------------------------------------------------------------------------------------------

func TestComposeParsesInThePlainSubsetAndNamesOneService(t *testing.T) {
	m := compose(t)
	if _, ok := m["services.cirak"]; !ok {
		t.Fatalf("no services.cirak: %v", under(m, "services"))
	}
	svc := map[string]bool{}
	for k := range m {
		if rest, ok := strings.CutPrefix(k, "services."); ok {
			svc[strings.SplitN(rest, ".", 2)[0]] = true
		}
	}
	if len(svc) != 1 {
		t.Errorf("services %v: the experimental file defines exactly one", svc)
	}
	// the parser refuses what it cannot read (so a lint never passes on text it did not understand)
	for _, bad := range []string{"a: [1, 2]\n", "a:\n\t- b\n", "a: &x 1\n", "a: |\n  b\n", "a: 1\na: 2\n", "a:\n  - {b: 1}\n"} {
		if _, err := parseComposeSubset(bad); err == nil {
			t.Errorf("the subset parser accepted %q", bad)
		}
	}
}

// The rootless daemon's socket is the ONLY daemon access: never the rootful sockets, never a path that names a docker socket at all except the one variable.
func TestComposeNeverMountsTheRootfulDockerSocket(t *testing.T) {
	m := compose(t)
	vols := listValues(m, "services.cirak.volumes")
	if len(vols) == 0 {
		t.Fatal("no volumes")
	}
	rootful := regexp.MustCompile(`(^|[:/ ])(var/)?run/docker\.sock|docker\.sock|containerd\.sock|/run/podman|/var/lib/docker|\.docker/`)
	hostPaths := 0
	for _, v := range vols {
		src := volumeSource(v)
		if rootful.MatchString(v) {
			t.Errorf("a volume names a daemon socket or store: %q", v)
		}
		if strings.HasPrefix(src, "/") || strings.HasPrefix(src, ".") || strings.HasPrefix(src, "~") {
			t.Errorf("a literal host path is mounted: %q (a host path is only ever given through the one required variable)", v)
		}
		if strings.HasPrefix(src, "${") {
			hostPaths++
			if !strings.HasPrefix(src, "${CIRAK_WS_SOCKET_DIR:?") {
				t.Errorf("a host path other than the rootless socket directory: %q", v)
			}
		}
	}
	if hostPaths != 1 {
		t.Errorf("%d host-path volumes, want exactly the rootless socket directory", hostPaths)
	}
	for k, v := range m {
		if strings.Contains(v, "/var/run/docker.sock") || strings.Contains(v, "/run/docker.sock") {
			t.Errorf("%s names the rootful socket: %q", k, v)
		}
	}
	if got := m["services.cirak.environment[0]"]; !strings.HasPrefix(got, "CIRAK_WORKSPACE_DOCKER_HOST=unix:///run/cirak-ws/") {
		t.Errorf("the daemon address is not the mounted rootless socket directory: %q", got)
	}
}

func TestComposeNeverRunsAsRootOrWidensTheContainer(t *testing.T) {
	m := compose(t)
	u := m["services.cirak.user"]
	if !regexp.MustCompile(`^[1-9][0-9]*:[1-9][0-9]*$`).MatchString(u) {
		t.Errorf("user %q: a numeric non-root uid:gid is required", u)
	}
	for _, key := range []string{"privileged", "pid", "ipc", "network_mode", "cgroup", "userns_mode", "uts", "devices", "ports", "cap_add", "extra_hosts", "volumes_from", "sysctls", "security_opt_unconfined"} {
		for k := range m {
			if k == "services.cirak."+key || strings.HasPrefix(k, "services.cirak."+key+"[") || strings.HasPrefix(k, "services.cirak."+key+".") {
				t.Errorf("%s: the experimental file never sets %s", k, key)
			}
		}
	}
	if m["services.cirak.read_only"] != "true" {
		t.Error("the root filesystem must be read-only")
	}
	if got := strings.Join(listValues(m, "services.cirak.cap_drop"), ","); got != "ALL" {
		t.Errorf("cap_drop %q, want ALL", got)
	}
	if !contains(listValues(m, "services.cirak.security_opt"), "no-new-privileges:true") {
		t.Error("no-new-privileges is not set")
	}
	for _, s := range listValues(m, "services.cirak.security_opt") {
		if strings.Contains(s, "unconfined") || strings.Contains(s, "seccomp=") || strings.Contains(s, "apparmor=") {
			t.Errorf("security_opt %q widens the container", s)
		}
	}
	for _, g := range listValues(m, "services.cirak.group_add") {
		if g == "0" || g == "root" || !regexp.MustCompile(`^(\$\{CIRAK_WS_SOCKET_GID:\?[^}]*\}|[1-9][0-9]*)$`).MatchString(g) {
			t.Errorf("group_add %q: only a non-root group, given by the required variable", g)
		}
	}
	if !regexp.MustCompile(`^\$\{CIRAK_IMAGE:\?[^}]+\}$`).MatchString(m["services.cirak.image"]) {
		t.Errorf("image %q: it must be the required variable CIRAK_IMAGE (a digest the operator pins), never a literal tag", m["services.cirak.image"])
	}
}

func contains(l []string, v string) bool {
	for _, x := range l {
		if x == v {
			return true
		}
	}
	return false
}

func TestComposeHoldsNoSecretLiteral(t *testing.T) {
	m := compose(t)
	secretName := regexp.MustCompile(`(?i)(secret|token|password|passwd|credential|api[_-]?key|private[_-]?key|auth)`)
	for _, e := range listValues(m, "services.cirak.environment") {
		name, val, _ := strings.Cut(e, "=")
		if secretName.MatchString(name) && !strings.HasPrefix(val, "${") && !strings.HasPrefix(val, "/") && !strings.HasPrefix(name, "CIRAK_") {
			t.Errorf("environment %q looks like a secret value", name)
		}
		if secretName.MatchString(name) && val != "" && !strings.HasPrefix(val, "/") && !strings.HasPrefix(val, "${") {
			t.Errorf("environment %q holds a literal; a secret is only ever a file reference (a path)", name)
		}
	}
	src := read(t, composeFile) + read(t, containerFile)
	for _, pat := range []string{`ghp_[A-Za-z0-9]{20,}`, `github_pat_[A-Za-z0-9_]{20,}`, `sk-ant-[A-Za-z0-9_-]{10,}`, `sk-[A-Za-z0-9]{20,}`, `AKIA[0-9A-Z]{16}`, `-----BEGIN [A-Z ]*PRIVATE KEY`, `eyJ[A-Za-z0-9_-]{20,}\.`, `://[^/\s:@]+:[^/\s@]+@`, `(?i)bearer\s+[a-z0-9._-]{16,}`} {
		if regexp.MustCompile(pat).MatchString(src) {
			t.Errorf("a secret-shaped literal (%s) is in the container files", pat)
		}
	}
}

func TestComposeKeepsStateOnNamedVolumesAndConfigReadOnly(t *testing.T) {
	m := compose(t)
	vols := listValues(m, "services.cirak.volumes")
	var named []string
	for _, v := range vols {
		src := volumeSource(v)
		rest := strings.TrimPrefix(v[len(src):], ":")
		if !strings.HasPrefix(src, "${") {
			named = append(named, src)
			if _, declared := m["volumes."+src]; !declared {
				t.Errorf("volume %q is not declared at the top level", src)
			}
		}
		if strings.HasPrefix(rest, "/etc/cirak") && !strings.HasSuffix(rest, ":ro") {
			t.Errorf("the config volume is not read-only: %q", v)
		}
	}
	if len(named) != 2 {
		t.Errorf("named volumes %v: exactly the config and the state volume", named)
	}
	if !contains(listValues(m, "services.cirak.tmpfs"), "/tmp") {
		t.Error("a read-only root filesystem needs the /tmp tmpfs")
	}
}

// ---- the Containerfile -------------------------------------------------------------------------------------------------------------------------------------

type ctrLine struct {
	n        int
	op, args string
}

// containerInstructions reads instructions with their continuation lines joined; comments and blank lines are skipped.
func containerInstructions(src string) []ctrLine {
	var out []ctrLine
	var cur string
	start := 0
	for i, raw := range strings.Split(src, "\n") {
		l := strings.TrimRight(raw, " \r")
		if cur == "" && (strings.TrimSpace(l) == "" || strings.HasPrefix(strings.TrimSpace(l), "#")) {
			continue
		}
		if cur == "" {
			start = i + 1
		}
		if strings.HasSuffix(l, "\\") {
			cur += strings.TrimSuffix(l, "\\") + " "
			continue
		}
		cur += l
		op, args, _ := strings.Cut(strings.TrimSpace(cur), " ")
		out = append(out, ctrLine{start, strings.ToUpper(op), strings.TrimSpace(args)})
		cur = ""
	}
	return out
}

func TestContainerfileBasesAreDigestPinnedArguments(t *testing.T) {
	ins := containerInstructions(read(t, containerFile))
	froms := 0
	args := map[string]bool{}
	for _, l := range ins {
		switch l.op {
		case "ARG":
			name, def, hasDef := strings.Cut(l.args, "=")
			args[name] = true
			if (name == "FETCH_IMAGE" || name == "RUNTIME_IMAGE") && hasDef && def != "" {
				t.Errorf("line %d: %s has a default (%q): a base image is given by the operator as name@sha256:<digest>, never defaulted here", l.n, name, def)
			}
		case "FROM":
			froms++
			ref := strings.Fields(l.args)[0]
			if ref != "scratch" && !regexp.MustCompile(`^\$\{(FETCH_IMAGE|RUNTIME_IMAGE)\}$`).MatchString(ref) {
				t.Errorf("line %d: FROM %s: a base image is only ever the ARG FETCH_IMAGE or RUNTIME_IMAGE", l.n, ref)
			}
		}
	}
	if froms != 2 || !args["FETCH_IMAGE"] || !args["RUNTIME_IMAGE"] {
		t.Errorf("%d FROM lines and args %v: a fetch stage and a runtime stage, both given by ARG", froms, args)
	}
	src := read(t, containerFile)
	if !strings.Contains(src, "@sha256:") {
		t.Error("the file never says that the bases must be digest-pinned (a check that refuses a tag-only argument)")
	}
}

func TestContainerfileVerifiesTheReleaseBeforeUnpackingIt(t *testing.T) {
	src := read(t, containerFile)
	for _, want := range []string{
		"cosign verify-blob", "checksums.txt.sigstore.json", "--certificate-identity", ".github/workflows/release.yml@refs/tags/", "https://token.actions.githubusercontent.com",
		"sha256sum -c", "releases/download/",
	} {
		if !strings.Contains(src, want) {
			t.Errorf("the Containerfile lacks %q", want)
		}
	}
	cos, sum, tar := strings.Index(src, "cosign verify-blob"), strings.Index(src, "sha256sum -c"), strings.Index(src, "tar -x")
	if cos < 0 || sum < 0 || tar < 0 || cos > tar || sum > tar {
		t.Errorf("verification (cosign %d, sha256 %d) must come before the unpack (%d)", cos, sum, tar)
	}
	for _, bad := range []string{"| sh", "| bash", "|sh", "curl -k", "--insecure", "--no-check-certificate", "wget -O-", "latest/download", "--allow-unverified", "CIRAK_VERIFY=skip"} {
		if strings.Contains(src, bad) {
			t.Errorf("the Containerfile contains %q", bad)
		}
	}
	// the tag is an argument with no default, and the identity names that same tag
	if !regexp.MustCompile(`(?m)^ARG CIRAK_VERSION\s*$`).MatchString(src) || !strings.Contains(src, "@refs/tags/${CIRAK_VERSION}") {
		t.Error("the release tag must be a required ARG with no default, and the cosign identity must pin that tag")
	}
}

func TestContainerfileRunsAsANonRootUserWithNoSecretAndAReadOnlyFriendlyLayout(t *testing.T) {
	ins := containerInstructions(read(t, containerFile))
	lastUser, entry := "", ""
	secretName := regexp.MustCompile(`(?i)(secret|token|password|passwd|credential|api[_-]?key|private[_-]?key)`)
	for _, l := range ins {
		switch l.op {
		case "USER":
			lastUser = l.args
		case "ENTRYPOINT":
			entry = l.args
		case "ENV", "ARG":
			name, val, _ := strings.Cut(strings.Fields(l.args)[0], "=")
			if secretName.MatchString(name) {
				t.Errorf("line %d: %s %s: a secret has no place in an image or a build argument", l.n, l.op, name)
			}
			if l.op == "ENV" && val != "" && regexp.MustCompile(`^[A-Za-z0-9+/_-]{32,}$`).MatchString(val) {
				t.Errorf("line %d: ENV %s holds a long opaque value", l.n, name)
			}
		case "EXPOSE":
			t.Errorf("line %d: EXPOSE: the experimental container publishes no port", l.n)
		case "VOLUME":
			t.Errorf("line %d: VOLUME: volumes belong to the compose file", l.n)
		}
	}
	if !regexp.MustCompile(`^[1-9][0-9]*(:[1-9][0-9]*)?$`).MatchString(lastUser) {
		t.Errorf("the last USER is %q: a numeric non-root uid is required", lastUser)
	}
	if !strings.Contains(entry, "/usr/local/bin/cirak") {
		t.Errorf("ENTRYPOINT %q is not the cirak binary", entry)
	}
	if n, _ := strconv.Atoi(strings.SplitN(lastUser, ":", 2)[0]); n == 0 {
		t.Error("root")
	}
}

// ---- nothing ships ----------------------------------------------------------------------------------------------------------------------------------------

func TestNoWorkflowBuildsOrPublishesTheContainer(t *testing.T) {
	files, _ := filepath.Glob(filepath.Join(repoRoot(t), ".github/workflows/*.yml"))
	if len(files) < 5 {
		t.Fatalf("workflow files found: %v", files)
	}
	for _, full := range files {
		f := ".github/workflows/" + filepath.Base(full)
		src, err := tryRead(t, f)
		if err != nil {
			t.Fatal(err)
		}
		if f == trialWorkflow {
			continue // the one workflow that builds the image: TestTheTrialWorkflowBuildsForItsOwnRunnerOnly holds it
		}
		for _, bad := range []string{"cirak-container", "Containerfile", "docker push", "docker/build-push-action", "docker buildx", "ghcr.io/nevzatcirak"} {
			if strings.Contains(src, bad) {
				t.Errorf("%s mentions %q: the experimental container is not built or published by any workflow", f, bad)
			}
		}
	}
	if strings.Contains(read(t, ".goreleaser.yaml"), "dockers") || strings.Contains(read(t, ".goreleaser.yaml"), "docker_manifests") {
		t.Error(".goreleaser.yaml builds or publishes an image")
	}
}

// trialWorkflow is the one workflow that builds the container image: the first install trial (DOCKER-6, D187).
const trialWorkflow = ".github/workflows/first-install-trial.yml"

// The trial builds the image and gives it a digest from a registry that lives and dies on the runner. It is the reviewed text byte for byte, a person starts it, it may write nothing and
// has no secret, and nothing leaves the runner: every push names 127.0.0.1:5000.
func TestTheTrialWorkflowBuildsForItsOwnRunnerOnly(t *testing.T) {
	src := read(t, trialWorkflow)
	if src != read(t, trialText) {
		t.Errorf("%s is not %s byte for byte", trialWorkflow, trialText)
	}
	for _, p := range trialProblems(src) {
		t.Error(p)
	}
	for name, change := range map[string][2]string{
		"a push elsewhere":                      {"docker push -q 127.0.0.1:5000/cirak:one", "docker push -q ghcr.io/x/cirak:one"},
		"a push without its host":               {"docker push -q 127.0.0.1:5000/cirak:two", "docker push -q x/cirak:two"},
		"a worker push elsewhere":               {"docker push -q 127.0.0.1:5001/cirak-worker:one", "docker push -q registry.example.com/cirak-worker:one"},
		"an egress proxy push elsewhere":        {"docker push -q 127.0.0.1:5001/cirak-egress-proxy:one", "docker push -q registry.example.com/cirak-egress-proxy:one"},
		"a worker push to the runner's address": {"docker push -q 127.0.0.1:5001/cirak-worker:one", "docker push -q 10.0.0.1:5001/cirak-worker:one"},
		"a second trigger":                      {"  workflow_dispatch:\n", "  push:\n  workflow_dispatch:\n"},
		"a write right":                         {"  contents: read\n", "  contents: read\n  packages: write\n"},
		"a job's own rights":                    {"    timeout-minutes: 75\n", "    timeout-minutes: 75\n    permissions: write-all\n"},
		"a secret":                              {"RUNTIME_IMAGE: ${{ inputs.runtime_image }}", "RUNTIME_IMAGE: ${{ secrets.X }}"},
		"a sign-in":                             {"docker rm -f trial-registry", "docker login -u x"},
	} {
		bad := strings.Replace(src, change[0], change[1], 1)
		if bad == src {
			t.Errorf("%s: the text to change is not there", name)
		} else if len(trialProblems(bad)) == 0 {
			t.Errorf("%s is not seen", name)
		}
	}
}

// trialProblems says what in the trial's text could let something leave the runner.
func trialProblems(src string) []string {
	var out []string
	var triggers []string
	for _, l := range topBlock(src, "on:") {
		if strings.HasPrefix(l, "  ") && !strings.HasPrefix(l, "   ") {
			triggers = append(triggers, strings.TrimSpace(l))
		}
	}
	if len(triggers) != 1 || triggers[0] != "workflow_dispatch:" {
		out = append(out, fmt.Sprintf("the trial's triggers are %q, not workflow_dispatch alone", triggers))
	}
	if got := compact(topBlock(src, "permissions:")); got != "contents: read\n" || strings.Count(src, "permissions:") != 1 {
		out = append(out, fmt.Sprintf("the trial's rights are %q (one block, contents: read, is the rule)", got))
	}
	for _, bad := range []string{"secrets.", "github.token", "GITHUB_TOKEN", "docker login", "docker buildx", "build-push-action", "ghcr.io"} {
		if strings.Contains(src, bad) {
			out = append(out, fmt.Sprintf("the trial mentions %q", bad))
		}
	}
	for _, l := range strings.Split(src, "\n") {
		t := strings.TrimSpace(l)
		// every push goes through the runner's own loopback: the Bridge image to the first registry, the worker image (TRIAL-D244) to the second, which also listens on the runner's address for the rootless daemon
		if strings.Contains(l, "docker push") && !strings.HasPrefix(t, "docker push -q 127.0.0.1:5000/cirak:") && !strings.HasPrefix(t, "docker push -q 127.0.0.1:5001/cirak-worker:") && !strings.HasPrefix(t, "docker push -q 127.0.0.1:5001/cirak-egress-proxy:") { // TRIAL-FIX-6 (#3122): the egress proxy's image (TRIAL-FIX-4, #3106) goes to the same runner-local registry as the worker's
			out = append(out, fmt.Sprintf("the trial pushes elsewhere: %q", strings.TrimSpace(l)))
		}
	}
	return out
}

func TestTheADRRecordsCC1AsBuiltWithItsQuestions(t *testing.T) {
	s := read(t, "docs/adr/ADR-038-A1-deployment-and-toolchain.md")
	i := strings.Index(s, "## As built: CC1")
	if i < 0 {
		t.Fatal("ADR-038 A1 has no 'As built: CC1' section")
	}
	for _, want := range []string{"experimental, not supported", "UNVERIFIED", "does not ship", "DESIGN-QUESTION", "group_add", "read-only", "FETCH_IMAGE"} {
		if !strings.Contains(s[i:], want) {
			t.Errorf("As built: CC1 lacks %q", want)
		}
	}
}

// tryRead is read without the failure: a workflow that does not exist has nothing to check.
func tryRead(t *testing.T, rel string) (string, error) {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(repoRoot(t), rel))
	return string(b), err
}

// volumeSource is the source of a short-syntax volume: a "${VAR:?message}" expansion whole, else the text before the first colon.
func volumeSource(v string) string {
	if strings.HasPrefix(v, "${") {
		if i := strings.Index(v, "}"); i >= 0 {
			return v[:i+1]
		}
	}
	src, _, _ := strings.Cut(v, ":")
	return src
}

// ---- review #1406 (task #1411) ------------------------------------------------------------------------------------------------------------------------------

// P2-1: the only host path is a DEDICATED, socket-only directory, mounted read-only; the rootless default directory ($XDG_RUNTIME_DIR, /run/user/<uid>) also holds the user
// D-Bus, rootlesskit's API and rootless containerd's sockets, so it is never the source, in the volume or in any text that tells the operator what to set.
func TestComposeMountsOnlyADedicatedSocketDirectoryReadOnly(t *testing.T) {
	m := compose(t)
	var sock string
	for _, v := range listValues(m, "services.cirak.volumes") {
		if strings.HasPrefix(v, "${CIRAK_WS_SOCKET_DIR:?") {
			sock = v
		}
		if strings.Contains(v, "/run/user/") || strings.Contains(v, "XDG_RUNTIME_DIR") || strings.Contains(v, "/run/user") {
			t.Errorf("a volume names the rootless runtime directory: %q", v)
		}
	}
	if sock == "" {
		t.Fatal("no socket directory volume")
	}
	if !strings.HasSuffix(sock, ":/run/cirak-ws:ro") {
		t.Errorf("the socket directory is not mounted read-only: %q", sock)
	}
	if !strings.Contains(sock, "dedicated") || !strings.Contains(sock, "only the socket") {
		t.Errorf("the required-variable message does not say the directory is dedicated and holds only the socket: %q", sock)
	}
	for _, f := range []string{composeFile, containerDoc} {
		src := read(t, f)
		for _, want := range []string{"dedicated", "only the socket", "XDG_RUNTIME_DIR", "/run/user/"} {
			if !strings.Contains(src, want) {
				t.Errorf("%s lacks %q (the rootless runtime directory must be named, and forbidden)", f, want)
			}
		}
	}
	doc := read(t, containerDoc)
	for _, want := range []string{"--host unix:///run/cirak-ws-sock/docker.sock", "0750", "never", "the directory holds only the socket", "read-only"} {
		if !strings.Contains(doc, want) {
			t.Errorf("%s lacks %q", containerDoc, want)
		}
	}
}

// P3-4: the mounted directory is the directory of the socket the Bridge is told to use.
func TestComposeSocketTargetEqualsTheDockerHostDirectory(t *testing.T) {
	m := compose(t)
	var host string
	for _, e := range listValues(m, "services.cirak.environment") {
		if v, ok := strings.CutPrefix(e, "CIRAK_WORKSPACE_DOCKER_HOST=unix://"); ok {
			host = v
		}
	}
	if host == "" {
		t.Fatal("no CIRAK_WORKSPACE_DOCKER_HOST")
	}
	var target string
	for _, v := range listValues(m, "services.cirak.volumes") {
		if strings.HasPrefix(v, "${CIRAK_WS_SOCKET_DIR:?") {
			rest := strings.TrimPrefix(v[len(volumeSource(v)):], ":")
			target, _, _ = strings.Cut(rest, ":")
		}
	}
	dir := host[:strings.LastIndex(host, "/")]
	if target == "" || dir != target {
		t.Errorf("the socket is at %q but the mounted directory is %q", host, target)
	}
	if host == "/var/run/docker.sock" || host == "/run/docker.sock" {
		t.Error("the rootful socket")
	}
}

// P3-1: BOTH bases are refused unless pinned by digest; the compose image is "an image you pinned".
func TestContainerfileRefusesATagOnlyRuntimeImageToo(t *testing.T) {
	src := read(t, containerFile)
	for _, want := range []string{`ok "${FETCH_IMAGE}" ||`, `ok "${RUNTIME_IMAGE}" ||`, "RUNTIME_IMAGE must be pinned by digest"} {
		if !strings.Contains(src, want) {
			t.Errorf("the Containerfile lacks %q", want)
		}
	}
	// the argument is declared again in the stage that runs the check (an ARG before FROM is not visible inside a stage)
	if strings.Count(src, "ARG RUNTIME_IMAGE") < 2 {
		t.Error("RUNTIME_IMAGE is not re-declared inside the stage that checks it")
	}
	img := compose(t)["services.cirak.image"]
	if !strings.Contains(img, "an image you pinned by digest") {
		t.Errorf("the CIRAK_IMAGE message: %q", img)
	}
}

// P3-2: the lines that harden the download are pinned (each used to survive a mutant that removed it).
func TestContainerfilePinsTheDownloadHardeningLines(t *testing.T) {
	src := read(t, containerFile)
	for _, want := range []string{"curl --proto '=https' --tlsv1.2 -fsSLO", `test "$(wc -l < want.txt)" = 1`, "test ! -L cirak", "test -f cirak"} {
		if !strings.Contains(src, want) {
			t.Errorf("the Containerfile lacks %q", want)
		}
	}
}

// P3-3: a named volume on a path absent from the image is created root-owned, so the state directory is created in the image for the numeric user.
func TestContainerfileCreatesTheStateDirectoryForTheNumericUser(t *testing.T) {
	var user, stateRun string
	for _, l := range containerInstructions(read(t, containerFile)) {
		switch l.op {
		case "USER":
			user = l.args
		case "RUN": // TRIAL-FIX-5 (#3113): the folders are made by `install -d -m -o -g`, not copied (a COPY --chmod never changes the folder it copies to)
			if strings.Contains(l.args, "/var/lib/cirak") {
				stateRun = l.args
			}
		}
	}
	if user == "" || stateRun == "" {
		t.Fatalf("user %q, state folders %q", user, stateRun)
	}
	if !strings.Contains(stateRun, "install -d -m 0755 -o 65532 -g 65532 /var/lib/cirak ") || user != "65532:65532" {
		t.Errorf("the state directory is not created owned by the user %s: RUN %s", user, stateRun)
	}
	if doc := read(t, containerDoc); !strings.Contains(doc, "/var/lib/cirak") || !strings.Contains(doc, "owned by 65532") {
		t.Errorf("the doc does not say who owns the state volume's directory")
	}
}

// P2-1 (d), P3-3: the new UNVERIFIED points are named where an operator reads them.
func TestTheContainerDocNamesTheNewUnverifiedPoints(t *testing.T) {
	doc := read(t, containerDoc)
	for _, want := range []string{"holds only the socket", "read-only bind mount", "pre-created state directory"} {
		if !strings.Contains(doc, want) {
			t.Errorf("%s: the UNVERIFIED list lacks %q", containerDoc, want)
		}
	}
	adr := read(t, "docs/adr/ADR-038-A1-deployment-and-toolchain.md")
	i := strings.Index(adr, "Review fixes of #1406")
	if i < 0 {
		t.Fatal("ADR-038 A1 has no 'Review fixes of #1406' paragraph")
	}
	for _, want := range []string{"dedicated", "XDG_RUNTIME_DIR", "read-only", "RUNTIME_IMAGE", "owned", "UNVERIFIED"} {
		if !strings.Contains(adr[i:], want) {
			t.Errorf("the ADR paragraph lacks %q", want)
		}
	}
}

// DOCKER-4 (task #2569, D180, D187): the TEXT of the image workflow the desk adds. Nothing here runs it; the test reads the text and refuses what the task forbids: an action not pinned by
// commit, a trigger other than a person's `workflow_dispatch`, a write right beyond the package (and the OIDC token that signs it), a build of the binary (the Containerfile downloads and
// verifies a release), one architecture only, a secret other than the token, an unchecked input, an image not signed by its digest.
func TestTheImageWorkflowTextIsPinnedByCommitStartedByAPersonAndWritesOnlyThePackage(t *testing.T) {
	const p = "docs/deploy/image-workflow.yml.txt"
	src := read(t, p)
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
	if uses < 6 {
		t.Errorf("only %d actions found: the text is not the one described", uses)
	}
	// the trigger: workflow_dispatch and nothing else
	on := src[strings.Index(src, "\non:\n"):strings.Index(src, "\npermissions:\n")]
	for _, bad := range []string{"push:", "pull_request", "release:", "schedule:", "workflow_run", "workflow_call", "repository_dispatch"} {
		if strings.Contains(on, bad) {
			t.Errorf("the workflow also runs on %s", bad)
		}
	}
	if !strings.Contains(on, "workflow_dispatch:") {
		t.Error("the workflow is not started by hand")
	}
	// permissions: read at the top; the one job writes the package and signs, nothing else
	if !strings.Contains(src, "\npermissions:\n  contents: read\n\njobs:") {
		t.Error("the top-level permissions are not exactly contents: read")
	}
	job := src[strings.Index(src, "    permissions:\n"):strings.Index(src, "    steps:\n")]
	got := map[string]string{}
	for _, l := range strings.Split(job, "\n")[1:] {
		if kv := strings.SplitN(strings.TrimSpace(l), ": ", 2); len(kv) == 2 && !strings.HasPrefix(kv[0], "#") {
			got[kv[0]] = kv[1]
		}
	}
	want := map[string]string{"contents": "read", "packages": "write", "id-token": "write"}
	if len(got) != len(want) {
		t.Errorf("the job's permissions are %v, want exactly %v", got, want)
	}
	for k, v := range want {
		if got[k] != v {
			t.Errorf("permission %s is %q, want %q", k, got[k], v)
		}
	}
	// no build of the binary, no other secret, both architectures, signed by digest, inputs checked, the tag is what is checked out
	for _, bad := range []string{"go build", "goreleaser", "setup-go", "make ", "go test", "secrets.RELEASE", "secrets.PAT", "release.yml", "channels.yml"} {
		if strings.Contains(src, bad) {
			t.Errorf("the workflow text has %q", bad)
		}
	}
	for _, m := range regexp.MustCompile(`secrets\.([A-Z_]+)`).FindAllStringSubmatch(src, -1) {
		if m[1] != "GITHUB_TOKEN" {
			t.Errorf("a secret other than the token: %s", m[1])
		}
	}
	for _, want := range []string{"platforms: linux/amd64,linux/arm64", "cosign sign --yes \"ghcr.io/nevzatcirak/cirak@${DIGEST}\"", "ref: refs/tags/${{ inputs.version }}", "persist-credentials: false",
		"file: deploy/cirak-container/Containerfile", "FETCH_IMAGE=${{ inputs.fetch_image }}", "ok \"$FETCH_IMAGE\" ||", "ok \"$RUNTIME_IMAGE\" ||", "v[0-9]*.[0-9]*.[0-9]*"} {
		if !strings.Contains(src, want) {
			t.Errorf("the workflow text lacks %q", want)
		}
	}
	// the inputs reach the shell only through env: (never interpolated into a script): every line of every run block is looked at (FIX-2576, R2576-C P2-1)
	for _, l := range interpolatedInRunBlocks(src) {
		t.Errorf("an input or an event value is interpolated into a script: %q", l)
	}
	if strings.Contains(src, "pull_request_target") {
		t.Error("pull_request_target")
	}
}

// DOCKER-4 (task #2569): the image says it is a container, so that `cirak upgrade` inside it says what to do instead; it carries its version and source as labels; and it names the text of
// the workflow that publishes it.
func TestTheContainerfileSaysItIsAContainerAndLabelsTheImageAndNamesTheWorkflowText(t *testing.T) {
	cf := read(t, containerFile)
	runtime := cf[strings.LastIndex(cf, "FROM ${RUNTIME_IMAGE}"):]
	for _, want := range []string{"ARG CIRAK_VERSION", "ENV CIRAK_IN_CONTAINER=1", "org.opencontainers.image.version=\"${CIRAK_VERSION}\"", "org.opencontainers.image.source=\"https://github.com/nevzatcirak/cirak\"", "USER 65532:65532"} {
		if !strings.Contains(runtime, want) {
			t.Errorf("the runtime stage lacks %q", want)
		}
	}
	if !strings.Contains(strings.Join(strings.Split(cf, "\n")[:6], "\n"), "docs/deploy/image-workflow.yml.txt") {
		t.Error("the Containerfile's head does not name the workflow text")
	}
}

// DOCKER-4 (task #2569): the words a person reads before the first image exists: the README's section says it is experimental and that nothing is published, gives three steps with the
// compose file and the settings example, and sends the person to the page that says what it is and how to upgrade; the page says that `cirak upgrade` in a container changes nothing, what
// stays in the volumes, the way back, and to keep a copy.
func TestTheReadmeAndTheContainerPageSayWhatTheDockerWayIsAndHowToUpgradeIt(t *testing.T) {
	readme := read(t, "README.md")
	i := strings.Index(readme, "## Install with Docker (experimental)")
	if i < 0 {
		t.Fatal("the README has no Docker section")
	}
	sec := readme[i : i+strings.Index(readme[i+3:], "\n## ")+3]
	for _, want := range []string{"experimental", "no image is published yet", "compose.filtered.yaml", ".env.example", "docker compose -f compose.filtered.yaml up -d", "docs/deploy/CIRAK_CONTAINER.md", "upgrade", "one-time setup code", "https://localhost"} {
		if !strings.Contains(sec, want) {
			t.Errorf("the README's Docker section lacks %q", want)
		}
	}
	first := sec[strings.Index(sec, "```sh"):]
	first = first[:strings.Index(first[5:], "```")+5] // the first block only: the way with workspaces has its own
	if n := strings.Count(first, "\n") - 1; n != 3 {
		t.Errorf("the README's block has %d command lines, want 3 (the steps are three)", n)
	}
	doc := strings.Join(strings.Fields(read(t, containerDoc)), " ")
	for _, want := range []string{"## Upgrading a Cirak in Docker, and the way back", "`cirak upgrade` inside the container does not replace the binary", "CIRAK_IN_CONTAINER=1", "What stays:", "The way back:", "keep a copy of both volumes", "pinned by digest", "docker compose pull && docker compose up -d"} {
		if !strings.Contains(doc, want) {
			t.Errorf("CIRAK_CONTAINER.md lacks %q", want)
		}
	}
	a17 := strings.Join(strings.Fields(read(t, "docs/adr/ADR-038-A17-cirak-in-a-container-as-the-first-way-to-install.md")), " ")
	for _, want := range []string{"**DOCKER-4 (task #2569)", "DQ-DOCKER-4-1", "DQ-DOCKER-4-2", "DQ-DOCKER-4-3", "docs/deploy/image-workflow.yml.txt"} {
		if !strings.Contains(a17, want) {
			t.Errorf("ADR-038 A17 lacks %q", want)
		}
	}
}

// FIX-2576 (review R2576-C P2-1): the rule "an input reaches the shell only through env:" looks at EVERY line of every `run:` block, not at the `run:` line alone. C's survivor: an
// `echo ${{ inputs.version }}` inside a `run: |` block passed the old rule. A block scalar (`|`, `>`, with or without `-` or `+`) is the lines after its key that are indented deeper than the key.
func TestAnInputInterpolatedIntoAnyLineOfARunBlockIsRefused(t *testing.T) {
	good := "    steps:\n      - name: a\n        env:\n          V: ${{ inputs.version }}\n        run: |\n          set -eu\n          echo \"$V\"\n      - uses: x/y@" + strings.Repeat("a", 40) + "\n"
	if bad := interpolatedInRunBlocks(good); len(bad) != 0 {
		t.Fatalf("a script that reads its inputs from env was refused: %v", bad)
	}
	for name, src := range map[string]string{
		"C's survivor: a line of a literal block":     "    steps:\n      - run: |\n          set -eu\n          echo ${{ inputs.version }}\n          case x in *) ;; esac\n",
		"the first line of a literal block":           "      - name: a\n        run: |\n          echo ${{ inputs.fetch_image }}\n",
		"a folded block":                              "      - name: a\n        run: >\n          echo ${{ inputs.runtime_image }}\n",
		"a block that keeps its newline (|+)":         "      - name: a\n        run: |+\n          echo ${{ github.event.inputs.version }}\n",
		"a block that strips it (|-)":                 "      - name: a\n        run: |-\n          true\n          echo ${{ inputs.version }}\n",
		"the run line itself":                         "      - name: a\n        run: echo ${{ inputs.version }}\n",
		"a dash and run on one line":                  "      - run: echo ${{ inputs.version }}\n",
		"github.event on a later line":                "      - name: a\n        run: |\n          set -eu\n          x=${{ github.event.head_commit.message }}\n",
		"the input spelled without spaces":            "      - run: |\n          echo ${{inputs.version}}\n",
		"the last line of the file, no final newline": "      - run: |\n          echo ${{ inputs.version }}",
	} {
		if bad := interpolatedInRunBlocks(src); len(bad) == 0 {
			t.Errorf("%s: not refused", name)
		}
	}
	// a line that follows the block at the key's own indentation is not part of it
	after := "      - name: a\n        run: |\n          echo ok\n        with:\n          x: ${{ inputs.version }}\n"
	if bad := interpolatedInRunBlocks(after); len(bad) != 0 {
		t.Errorf("a `with:` value after the block was taken for the block: %v", bad)
	}
	// the workflow text of the repository passes, and every `run:` of it was looked at
	src := read(t, "docs/deploy/image-workflow.yml.txt")
	if bad := interpolatedInRunBlocks(src); len(bad) != 0 {
		t.Errorf("the image workflow text interpolates an input into a script: %v", bad)
	}
	if n := strings.Count(src, "run: |"); n < 2 {
		t.Errorf("the text has %d run blocks: the scan has nothing to look at", n)
	}
}

// interpolatedInRunBlocks returns the lines of the `run:` scripts of a workflow text that interpolate an input or an event value (`${{ inputs.x }}`, `${{ github.event.x }}`, with or without
// spaces inside the braces). A `run:` is a one-line script (the rest of its line) or a block scalar (`|` or `>`, with or without `-` or `+`): the lines after the key that are indented
// deeper than the key, up to the first line that is not (a blank line stays inside). Such a value belongs in an `env:` of the step, where the shell reads it as a variable.
func interpolatedInRunBlocks(src string) []string {
	hit := regexp.MustCompile(`\$\{\{\s*(inputs|github\.event)\.`)
	key := regexp.MustCompile(`^(\s*)(?:- )?run:\s*(.*)$`)
	block := regexp.MustCompile(`^[|>][-+]?\s*(#.*)?$`)
	var out []string
	lines := strings.Split(src, "\n")
	for i := 0; i < len(lines); i++ {
		m := key.FindStringSubmatch(lines[i])
		if m == nil {
			continue
		}
		indent := len(m[1])
		if strings.HasPrefix(strings.TrimLeft(lines[i], " "), "- ") {
			indent += 2 // `- run:`: the key sits two columns right of the dash
		}
		if !block.MatchString(strings.TrimSpace(m[2])) { // a one-line script
			if hit.MatchString(m[2]) {
				out = append(out, lines[i])
			}
			continue
		}
		for j := i + 1; j < len(lines); j++ {
			l := lines[j]
			if strings.TrimSpace(l) != "" && len(l)-len(strings.TrimLeft(l, " ")) <= indent {
				break // back at the key's own level or above: the block is over
			}
			if hit.MatchString(l) {
				out = append(out, l)
			}
			i = j
		}
	}
	return out
}

// FIX-2576 (review R2576-C P3-2): an image input is exactly `name@sha256:<64 lowercase hex>`: no newline (a second line would become a second build argument), no space, no short digest, no
// 65th hex digit, no second `@`. The same function stands in the workflow text and in the Containerfile; this test takes it out of each file and RUNS it with /bin/sh on hostile values.
func TestTheImageInputCheckIsExactInTheWorkflowTextAndInTheContainerfile(t *testing.T) {
	hex64 := strings.Repeat("a", 64)
	ok := map[string]bool{
		"ghcr.io/x/y@sha256:" + hex64:                true,
		"127.0.0.1:5001/cirak-fetch@sha256:" + hex64: true,
		"x@sha256:" + hex64 + "\n":                   false, // a trailing newline (a second line of build arguments could follow it)
		"x@sha256:" + hex64 + "\nFOO=bar":            false,
		"x@sha256:" + hex64[:63]:                     false, // a short digest
		"x@sha256:" + hex64 + "a":                    false, // a 65th digit
		"x@sha256:" + strings.Repeat("A", 64):        false, // uppercase
		"x@sha256:" + strings.Repeat("g", 64):        false,
		"x y@sha256:" + hex64:                        false, // a space
		"x@y@sha256:" + hex64:                        false, // a second @
		"@sha256:" + hex64:                           false, // no name
		"x:tag":                                      false,
		"x@sha256:":                                  false,
		"":                                           false,
		"x\t@sha256:" + hex64:                        false,
	}
	for file, from := range map[string]string{"docs/deploy/image-workflow.yml.txt": "workflow text", containerFile: "Containerfile"} {
		src := read(t, file)
		m := regexp.MustCompile(`ok\(\) \{[^\n]*; \}`).FindString(src)
		if m == "" {
			t.Errorf("the %s has no ok() check of an image reference", from)
			continue
		}
		for v, want := range ok {
			c := exec.Command("/bin/sh", "-c", m+`; ok "$1"`, "sh", v)
			err := c.Run()
			if (err == nil) != want {
				t.Errorf("the %s: %q accepted=%v, want %v", from, v, err == nil, want)
			}
		}
		if !strings.Contains(src, `ok "${FETCH_IMAGE}"`) && !strings.Contains(src, `ok "$FETCH_IMAGE"`) || !strings.Contains(src, `ok "${RUNTIME_IMAGE}"`) && !strings.Contains(src, `ok "$RUNTIME_IMAGE"`) {
			t.Errorf("the %s does not apply the check to both images", from)
		}
	}
}

// FIX-2576 (DQ-C2576-1, P3-3): the three texts say the first image must be of a tag cut after DOCKER-4 has merged, and the record names the question left to the maintainer.
func TestTheTextsSayTheFirstImageIsOfATagCutAfterDocker4AndTheTagQuestionIsNamed(t *testing.T) {
	norm := func(p string) string {
		return strings.Join(strings.Fields(strings.ReplaceAll(read(t, p), "\n# ", " ")), " ")
	}
	for p, want := range map[string]string{
		"docs/deploy/image-workflow.yml.txt": "the first image must be of a tag cut AFTER DOCKER-4 has merged",
		containerDoc:                         "The first image is of a tag cut after the change that made it (DOCKER-4) has merged",
		"docs/adr/ADR-038-A17-cirak-in-a-container-as-the-first-way-to-install.md": "the first image must be of a tag cut after DOCKER-4 has merged",
	} {
		if !strings.Contains(norm(p), want) {
			t.Errorf("%s does not say %q", p, want)
		}
	}
	a17 := norm("docs/adr/ADR-038-A17-cirak-in-a-container-as-the-first-way-to-install.md")
	for _, want := range []string{"DQ-C2576-2", "overwrites the tag", "No file here decides it"} {
		if !strings.Contains(a17, want) {
			t.Errorf("ADR-038 A17 lacks %q", want)
		}
	}
}
