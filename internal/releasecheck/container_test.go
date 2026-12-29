package releasecheck

import (
	"fmt"
	"os"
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
	for _, want := range []string{`case "${FETCH_IMAGE}" in *@sha256:*)`, `case "${RUNTIME_IMAGE}" in *@sha256:*)`, "RUNTIME_IMAGE must be pinned by digest"} {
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
	var user, stateCopy string
	for _, l := range containerInstructions(read(t, containerFile)) {
		switch l.op {
		case "USER":
			user = l.args
		case "COPY":
			if strings.Contains(l.args, "/var/lib/cirak") {
				stateCopy = l.args
			}
		}
	}
	if user == "" || stateCopy == "" {
		t.Fatalf("user %q, state copy %q", user, stateCopy)
	}
	if !strings.Contains(stateCopy, "--chown="+user) || !strings.Contains(stateCopy, "--from=fetch") {
		t.Errorf("the state directory is not created owned by the user %s: COPY %s", user, stateCopy)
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
		"file: deploy/cirak-container/Containerfile", "FETCH_IMAGE=${{ inputs.fetch_image }}", "case \"$FETCH_IMAGE\" in *@sha256:*)", "case \"$RUNTIME_IMAGE\" in *@sha256:*)", "v[0-9]*.[0-9]*.[0-9]*"} {
		if !strings.Contains(src, want) {
			t.Errorf("the workflow text lacks %q", want)
		}
	}
	// the inputs reach the shell only through env: (never interpolated into a script)
	for _, l := range lines {
		if strings.Contains(l, "${{ inputs.") && strings.Contains(l, "run:") {
			t.Errorf("an input is interpolated into a script: %q", l)
		}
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
	for _, want := range []string{"experimental", "no image is published yet", "compose.filtered.yaml", ".env.example", "docker compose -f compose.filtered.yaml up -d", "docs/deploy/CIRAK_CONTAINER.md", "upgrade", "sign-in page"} {
		if !strings.Contains(sec, want) {
			t.Errorf("the README's Docker section lacks %q", want)
		}
	}
	if n := strings.Count(sec[strings.Index(sec, "```sh"):strings.LastIndex(sec, "```")], "\n") - 1; n != 3 {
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
