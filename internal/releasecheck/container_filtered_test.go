package releasecheck

import (
	"net"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// DOCKER-1 / DF-1 (task #2418, ADR-038 A17 sections 1 and 6): the shape of the compose file with the filter in front of the daemon's socket. Parsed and linted, never run: the one holder of
// the daemon's socket is `docker-filter`, with no network, a read-only root and no capability; `cirak` mounts only the filter's volume; nothing is published.
const composeFiltered = containerDir + "compose.filtered.yaml"

func filteredScalars(t *testing.T) (map[string]string, string) {
	t.Helper()
	src := read(t, composeFiltered)
	m, err := parseComposeSubset(src)
	if err != nil {
		t.Fatalf("%s: %v", composeFiltered, err)
	}
	return m, src
}

func pathsUnder(m map[string]string, prefix string) []string {
	var out []string
	for k, v := range m {
		if strings.HasPrefix(k, prefix) {
			out = append(out, v)
		}
	}
	return out
}

func TestTheFilteredComposeFileHasTheFilterAsTheOnlyHolderOfTheDaemonsSocket(t *testing.T) {
	m, src := filteredScalars(t)
	if !strings.Contains(src, "experimental, not supported, not shipped") {
		t.Error("the file does not say it is experimental, not supported and not shipped")
	}
	for k := range m {
		if strings.HasPrefix(k, "services.") {
			if name := strings.SplitN(strings.TrimPrefix(k, "services."), ".", 2)[0]; name != "docker-filter" && name != "cirak" && name != "cirak-init" && name != "cirak-console" {
				t.Errorf("a service nobody named: %s", name)
			}
		}
	}
	// the Bridge: no daemon socket at all, only the filter's volume
	for _, v := range pathsUnder(m, "services.cirak.volumes[") {
		if strings.Contains(v, "/run/cirak-ws") || strings.Contains(v, "CIRAK_WS_SOCKET_DIR") || strings.Contains(v, "docker.sock") {
			t.Errorf("cirak mounts the daemon's side: %s", v)
		}
	}
	found := false
	for _, v := range pathsUnder(m, "services.cirak.volumes[") {
		found = found || v == "cirak-filter-sock:/run/cirak-filter:ro"
	}
	if !found {
		t.Error("cirak does not mount the filter's volume read-only")
	}
	// FIX-2491 P1-3: the service sets no workspace variable of its own: the configuration the init writes is the one place of the workspace part, so the two cannot disagree (a mode with no provider
	// stops the Bridge at its start)
	for _, v := range pathsUnder(m, "services.cirak.environment[") {
		if strings.HasPrefix(v, "CIRAK_WORKSPACE_") {
			t.Errorf("the cirak service sets %q: the workspace part is the init's, in config.json", v)
		}
	}
	// the filter has its own uid (the Bridge's check refuses a socket of the Bridge's own user) and never the Bridge's
	if u := m["services.docker-filter.user"]; !strings.HasPrefix(u, "${CIRAK_FILTER_UID:?") || strings.Contains(u, "65532") {
		t.Errorf("the filter's user is %q: its own uid, never the Bridge's", u)
	}
	// the filter: the dedicated socket directory read-only, no network, closed
	ro := false
	for _, v := range pathsUnder(m, "services.docker-filter.volumes[") {
		if strings.Contains(v, "CIRAK_WS_SOCKET_DIR") {
			ro = strings.HasSuffix(v, ":/run/cirak-ws:ro")
		}
		if strings.Contains(v, "/var/run/docker.sock") || strings.HasPrefix(v, "/var/run") {
			t.Errorf("the filter mounts the rootful socket: %s", v)
		}
	}
	if !ro {
		t.Error("the filter does not mount the dedicated socket directory read-only")
	}
	for k, want := range map[string]string{
		"services.docker-filter.network_mode": "none", "services.docker-filter.read_only": "true", "services.docker-filter.cap_drop[0]": "ALL",
		"services.docker-filter.security_opt[0]": "no-new-privileges:true", "services.docker-filter.command[0]": "docker-filter",
		"services.cirak.read_only": "true", "services.cirak.cap_drop[0]": "ALL", "services.cirak.user": "65532:65532",
	} {
		if m[k] != want {
			t.Errorf("%s = %q, want %q", k, m[k], want)
		}
	}
	// the state: the same absolute path in both, read-only in the filter
	var stateFilter bool
	for _, v := range pathsUnder(m, "services.docker-filter.volumes[") {
		stateFilter = stateFilter || strings.HasSuffix(v, ":${CIRAK_DATA}:ro") && strings.Contains(v, "${CIRAK_DATA:?")
	}
	if !stateFilter {
		t.Error("the filter does not read the state tree at its own host path, read-only")
	}
	for _, bad := range []string{"0.0.0.0", "privileged", "network_mode: host", "pid: host"} {
		if strings.Contains(strings.ToLower(src), strings.ToLower(bad)) {
			t.Errorf("the file has %q", bad)
		}
	}
	// ports: only the console's one, bound to the loopback (the console service's own test says so); no other service publishes anything
	nPorts := 0
	for _, l := range strings.Split(src, "\n") {
		if strings.TrimSpace(l) == "ports:" {
			nPorts++
		}
	}
	if nPorts != 1 {
		t.Errorf("the file has %d ports: blocks, want the console's one", nPorts)
	}
	for _, l := range strings.Split(src, "\n") {
		if !strings.HasPrefix(strings.TrimSpace(l), "#") && strings.Contains(l, "docker.sock") && !strings.Contains(l, "/run/cirak-ws/docker.sock") && !strings.Contains(l, "/run/cirak-filter/docker.sock") {
			t.Errorf("a line names a docker.sock that is not the filter's or the dedicated directory's: %s", l)
		}
	}
}

// the file says what a person must know (DOCKER-3): the daemon must be rootless, ordinary Docker and Docker Desktop wait for volume mode, nothing is published, and where the settings are.
func TestTheFilteredComposeFileSaysWhatAPersonMustKnow(t *testing.T) {
	_, src := filteredScalars(t)
	for _, want := range []string{"ROOTLESS daemon only", "VOLUME MODE", "ordinary Docker", "Docker Desktop", "volume mode", "DF-1b", "No port is published", ".env.example", "no secret belongs in it"} {
		if !strings.Contains(src+read(t, containerDir+".env.example"), want) {
			t.Errorf("neither the compose file nor its settings example says %q", want)
		}
	}
}

// DOCKER-3: the first start is a one-shot service that alone may write the config volume; the Bridge reads it; the Bridge waits for the one-shot to finish; its health is the pinned handshake.
func TestTheFirstStartIsOneShotWritesAloneAndTheBridgeWaitsForIt(t *testing.T) {
	m, src := filteredScalars(t)
	if got := m["services.cirak-init.command[0]"]; got != "container-init" {
		t.Errorf("cirak-init runs %q", got)
	}
	if m["services.cirak-init.restart"] != "no" || m["services.cirak-init.user"] != "65532:65532" || m["services.cirak-init.read_only"] != "true" || m["services.cirak-init.cap_drop[0]"] != "ALL" {
		t.Error("cirak-init is not a closed one-shot run by the Bridge's user")
	}
	rw := func(svc string) bool {
		for _, v := range pathsUnder(m, "services."+svc+".volumes[") {
			if strings.HasPrefix(v, "cirak-config:/etc/cirak") {
				return !strings.HasSuffix(v, ":ro")
			}
		}
		return false
	}
	if !rw("cirak-init") || rw("cirak") || rw("docker-filter") {
		t.Errorf("the config volume is writable for: init %v, cirak %v, filter %v (only init)", rw("cirak-init"), rw("cirak"), rw("docker-filter"))
	}
	if m["services.cirak.depends_on.cirak-init.condition"] != "service_completed_successfully" || m["services.cirak.depends_on.docker-filter.condition"] != "service_started" {
		t.Error("cirak does not wait for the first start and the filter")
	}
	hc := strings.Join(func() (o []string) {
		for i := 0; ; i++ {
			v, ok := m["services.cirak.healthcheck.test["+strconv.Itoa(i)+"]"]
			if !ok {
				return
			}
			o = append(o, v)
		}
	}(), " ")
	if !strings.HasPrefix(hc, "CMD /usr/local/bin/cirak container-health --addr ") || !strings.Contains(hc, "--cert /etc/cirak-token/tls.crt") {
		t.Errorf("the health check is %q", hc)
	}
	// no token, key or password is an argument of anything: the first start gets them nowhere in the file
	for _, bad := range []string{"--token ", "--password", "TOKEN=", "SECRET"} {
		if strings.Contains(src, bad) {
			t.Errorf("the file has %q", bad)
		}
	}
}

// The settings example holds a line for every variable the compose file demands, no secret, one filter uid that is not the Bridge's, and an address plan that is consistent.
func TestTheSettingsExampleCoversTheComposeFileAndHoldsNoSecret(t *testing.T) {
	env := map[string]string{}
	for _, l := range strings.Split(read(t, containerDir+".env.example"), "\n") {
		l = strings.TrimSpace(l)
		if l == "" || strings.HasPrefix(l, "#") {
			continue
		}
		k, v, ok := strings.Cut(l, "=")
		if !ok || env[k] != "" {
			t.Fatalf("a line that is not NAME=value, or a name twice: %q", l)
		}
		env[k] = v
	}
	_, src := filteredScalars(t)
	for _, m := range regexp.MustCompile(`\$\{([A-Z_]+):\?`).FindAllStringSubmatch(src, -1) {
		if env[m[1]] == "" {
			t.Errorf("the compose file demands %s and the example has no line for it", m[1])
		}
	}
	secretName := regexp.MustCompile(`(?i)(secret|token|password|credential|api[_-]?key|private[_-]?key)`)
	for k, v := range env {
		if secretName.MatchString(k) {
			t.Errorf("%s: a secret has no place in the settings", k)
		}
		if regexp.MustCompile(`^[A-Za-z0-9+/_-]{32,}$`).MatchString(v) {
			t.Errorf("%s holds a long opaque value", k)
		}
	}
	if !regexp.MustCompile(`^[^@]+@sha256:0{64}$`).MatchString(env["CIRAK_IMAGE"]) {
		t.Errorf("CIRAK_IMAGE %q is not a digest-pinned placeholder of zeros", env["CIRAK_IMAGE"])
	}
	if env["CIRAK_FILTER_UID"] == "" || env["CIRAK_FILTER_UID"] == "65532" || !regexp.MustCompile(`^[1-9][0-9]*$`).MatchString(env["CIRAK_FILTER_UID"]) {
		t.Errorf("CIRAK_FILTER_UID %q: the filter's own non-root uid, never the Bridge's 65532", env["CIRAK_FILTER_UID"])
	}
	_, subnet, err := net.ParseCIDR(env["CIRAK_SUBNET"])
	host, _, herr := net.SplitHostPort(env["CIRAK_LISTEN"])
	ip := net.ParseIP(env["CIRAK_IP"])
	if err != nil || herr != nil || ip == nil || !subnet.Contains(ip) || host != env["CIRAK_IP"] || !ip.IsPrivate() {
		t.Errorf("the address plan is not consistent: subnet %q ip %q listen %q", env["CIRAK_SUBNET"], env["CIRAK_IP"], env["CIRAK_LISTEN"])
	}
	if !strings.HasPrefix(env["CIRAK_PUBLIC_ORIGIN"], "https://") || !filepath.IsAbs(env["CIRAK_DATA"]) {
		t.Error("origin is not https or the data path is not absolute")
	}
}

// The image has the two directories the first start and the filter need, with the owners the design says (the filter's own uid is not the Bridge's).
func TestTheContainerfileMakesTheConfigAndTheFilterDirectoriesWithTheirOwners(t *testing.T) {
	cf := read(t, containerFile)
	// TRIAL-FIX-5 (#3113): the folders are MADE with install -d (a COPY --chmod never changes the folder it copies to), each with its owner and mode; the real modes are read from a built image by
	// cmd/cirak's REAL-DOCKER test (TestRealDockerTheImageMakesItsFoldersWithTheModesTheBridgeNeeds)
	for _, want := range []string{"install -d -m 0755 -o 65532 -g 65532 /var/lib/cirak /etc/cirak /var/lib/cirak-console", "install -d -m 0700 -o 65532 -g 65532 /run/cirak-console /etc/cirak-token", "install -d -m 0750 -o 65533 -g 65533 /run/cirak-filter"} {
		if !strings.Contains(cf, want) {
			t.Errorf("the Containerfile lacks %q", want)
		}
	}
	for _, bad := range []string{"/skel", "--chmod=0700", "--chmod=0750"} {
		for _, l := range strings.Split(cf, "\n") {
			if strings.Contains(l, bad) && !strings.HasPrefix(strings.TrimSpace(l), "#") {
				t.Errorf("the Containerfile still copies a folder into place (%q): %s", bad, strings.TrimSpace(l))
			}
		}
	}
}

// DOCKER-1 DF-2 (task #2472): the docs name the key, the two modes and the identity request, and the record says what is built of A17 and what is not.
func TestTheDocsNameTheDockerModeAndWhatOfA17IsBuilt(t *testing.T) {
	norm := func(p string) string { return strings.Join(strings.Fields(read(t, p)), " ") }
	contracts := norm("docs/CONTRACTS.md")
	for _, want := range []string{"`workspace.docker.mode`", "`rootless` (the default:", "`filtered`", "`GET /_cirak/filter`", "the daemon's uid"} {
		if !strings.Contains(contracts, want) {
			t.Errorf("CONTRACTS.md does not say %q", want)
		}
	}
	doc := norm("docs/deploy/CIRAK_CONTAINER.md")
	for _, want := range []string{"CIRAK_WORKSPACE_DOCKER_MODE", "filtered", "DF-2", "DF-4"} {
		if !strings.Contains(doc, want) {
			t.Errorf("CIRAK_CONTAINER.md does not say %q", want)
		}
	}
	a17 := norm("docs/adr/ADR-038-A17-cirak-in-a-container-as-the-first-way-to-install.md")
	for _, want := range []string{"## 13. As built: DOCKER-1", "DF-1 is built", "DF-2 is built", "Not built: DF-1b", "the filter does not bound `Labels` or `Env`", "image registry", "every `.call` of the engine", "a helper may carry no limit", "the login helper may join the egress network of any workspace", "DQ-R2482-1", "whether the uid the filter sees is the host uid the access lists need is UNVERIFIED"} {
		if !strings.Contains(a17, want) {
			t.Errorf("ADR-038 A17 does not say %q", want)
		}
	}
}

// DOCKER-3 (task #2488): the docs say what a person downloads, how the first start goes and what a person with ordinary Docker or Docker Desktop must know.
func TestTheDocsSayHowTheFirstStartGoesAndWhatOrdinaryDockerMustKnow(t *testing.T) {
	norm := func(p string) string { return strings.Join(strings.Fields(read(t, p)), " ") }
	doc := norm("docs/deploy/CIRAK_CONTAINER.md")
	for _, want := range []string{"## The first start (DOCKER-3)", "compose.filtered.yaml", ".env.example", "`cirak container-init`", "`cirak container-health`", "never printed", "ordinary Docker", "Docker Desktop",
		"rootless", "volume mode", "docker compose exec cirak cirak connect", "The Bridge publishes no port", "cirak-console", "127.0.0.1:${CIRAK_CONSOLE_PORT:-443}", "the image's build and its publishing are not in this repository"} {
		if !strings.Contains(doc, want) {
			t.Errorf("CIRAK_CONTAINER.md does not say %q", want)
		}
	}
	a17 := norm("docs/adr/ADR-038-A17-cirak-in-a-container-as-the-first-way-to-install.md")
	for _, want := range []string{"**DOCKER-3 is partly built**", "**Not built:** the image's build and publishing", "the sign-in of the console", "a setup code"} {
		if !strings.Contains(a17, want) {
			t.Errorf("ADR-038 A17 does not say %q", want)
		}
	}
	contracts := norm("docs/CONTRACTS.md")
	for _, want := range []string{"`cirak container-init`", "`cirak container-health`", "token.expires", "never overwrites"} {
		if !strings.Contains(contracts, want) {
			t.Errorf("CONTRACTS.md does not say %q", want)
		}
	}
}

// DOCKER-1b (task #2501): the records say what volume mode is, what a broken Cirak can reach on a daemon that runs as root, and what the person is told; the CONTRACTS name the keys.
func TestTheRecordsSayWhatVolumeModeIsAndWhatABrokenCirakReaches(t *testing.T) {
	norm := func(p string) string { return strings.Join(strings.Fields(read(t, p)), " ") }
	a17 := norm("docs/adr/ADR-038-A17-cirak-in-a-container-as-the-first-way-to-install.md")
	for _, want := range []string{"**DOCKER-1b (volume mode) is partly built**", "What a broken Cirak can reach on a daemon that runs as root", "the filter admits no bind", "Docker Engine 26.0", "API v1.45",
		"every workspace's files", "VolumeDaemonUID", "a template's user is a uid from 65536"} {
		if !strings.Contains(a17, want) {
			t.Errorf("ADR-038 A17 does not say %q", want)
		}
	}
	c := norm("docs/CONTRACTS.md")
	for _, want := range []string{"`workspace.docker.state_volume` (`CIRAK_WORKSPACE_DOCKER_STATE_VOLUME`)", "`workspace.docker.apps_volume` (`CIRAK_WORKSPACE_DOCKER_APPS_VOLUME`)", "--state-volume", "`volume_mode`"} {
		if !strings.Contains(c, want) {
			t.Errorf("CONTRACTS.md does not say %q", want)
		}
	}
	doc := norm("docs/deploy/CIRAK_CONTAINER.md")
	for _, want := range []string{"## Ordinary Docker and Docker Desktop: volume mode", "Docker Engine 26", "No path of the host", "rootless daemon is the safer way"} {
		if !strings.Contains(doc, want) {
			t.Errorf("CIRAK_CONTAINER.md does not say %q", want)
		}
	}
}

// FIX-2491 (review #2502 P2-1, P3-1..4): the first start does not stop after seven days with no word: the compose file and the document say how the token is renewed, in the same command.
func TestTheFirstStartSaysHowTheTokenIsRenewed(t *testing.T) {
	const cmd = "docker compose run --rm --no-deps cirak-init token rotate --config /etc/cirak/config.json && docker compose restart cirak"
	for _, p := range []string{"deploy/cirak-container/compose.filtered.yaml", "docs/deploy/CIRAK_CONTAINER.md"} {
		raw := read(t, p)
		if !strings.Contains(strings.Join(strings.Fields(strings.ReplaceAll(raw, "\n# ", " ")), " "), cmd) {
			t.Errorf("%s does not give the command that renews the token: %s", p, cmd)
		}
	}
	const renew = "docker compose run --rm --no-deps cirak-init container-init --config /etc/cirak/config.json --renew-cert && docker compose restart cirak"
	for _, p := range []string{"deploy/cirak-container/compose.filtered.yaml", "docs/deploy/CIRAK_CONTAINER.md"} {
		if !strings.Contains(strings.Join(strings.Fields(strings.ReplaceAll(read(t, p), "\n# ", " ")), " "), renew) {
			t.Errorf("%s does not give the command that renews the certificate without the token: %s", p, renew)
		}
	}
	m, _ := filteredScalars(t)
	if got := m["services.cirak.restart"]; got != "unless-stopped" {
		t.Errorf("cirak restarts with %q: after a host restart the Bridge stays down", got)
	}
	if got := m["services.cirak-init.network_mode"]; got != "none" {
		t.Errorf("cirak-init network_mode is %q: it needs no network at all", got)
	}
}

// FIX-2530 (review #2534 P2-1, P2-2): the three texts a person reads before choosing say the same, and the record says how a planted link is kept from another workspace.
func TestTheTextsBeforeChoosingVolumeModeAgreeAndSayWhatALinkCannotDo(t *testing.T) {
	norm := func(p string) string {
		return strings.Join(strings.Fields(strings.ReplaceAll(read(t, p), "\n# ", " ")), " ")
	}
	doc, compose := norm("docs/deploy/CIRAK_CONTAINER.md"), norm("deploy/cirak-container/compose.filtered.yaml")
	for _, want := range []string{"the filter in front of it is the one wall and is root-equivalent if it has a bug", "never a path inside a directory an agent writes", "A rootless daemon is the safer way", "roken Cirak still holds every workspace's files"} {
		if !strings.Contains(doc, want) {
			t.Errorf("CIRAK_CONTAINER.md does not say %q", want)
		}
	}
	for _, want := range []string{"the filter is its one wall and is root-equivalent if it has a bug", "roken Cirak still holds every workspace's files", "the safer way"} {
		if !strings.Contains(compose, want) {
			t.Errorf("compose.filtered.yaml does not say %q", want)
		}
	}
	for _, stale := range []string{"until volume mode exists", "wait for volume mode", "wait for **volume mode**"} {
		if strings.Contains(doc, stale) || strings.Contains(compose, stale) {
			t.Errorf("a stale sentence is left: %q", stale)
		}
	}
	a17 := norm("docs/adr/ADR-038-A17-cirak-in-a-container-as-the-first-way-to-install.md")
	for _, want := range []string{"volume mode never mounts a path inside a directory an agent can write", "`cirak-ws-run clean agent <name>`", "`<id>/export-scratch`", "pinned-settings.json", "What it costs"} {
		if !strings.Contains(a17, want) {
			t.Errorf("ADR-038 A17 does not say %q", want)
		}
	}
}

// FIX-2491 (review #2548 P2-1): the workspace part of the compose deployment can work. The base file plus `compose.workspaces.yaml` are read as compose merges them (a list of volumes is
// appended, a command is replaced); every path the first start writes into the configuration for the workspaces lies under a volume the `cirak` service really mounts: the state tree
// at the SAME absolute path as the filter holds it (the daemon resolves a bind source on the host), writable for the Bridge and read-only for the filter, the artifact directory and the
// templates file likewise.
func TestTheWorkspacePartOfTheComposeDeploymentMountsEveryPathItNamesForTheBridge(t *testing.T) {
	const wsFile = containerDir + "compose.workspaces.yaml"
	base, _ := filteredScalars(t)
	over, err := parseComposeSubset(read(t, wsFile))
	if err != nil {
		t.Fatalf("%s: %v", wsFile, err)
	}
	// a required variable `${V:?message}` is the variable `${V}` for this comparison (the message may hold a colon)
	required := regexp.MustCompile(`\$\{([A-Z_]+):\?[^}]*\}`)
	norm := func(in []string) []string {
		out := make([]string, len(in))
		for i, v := range in {
			out[i] = required.ReplaceAllString(v, "${$1}")
		}
		return out
	}
	merged := func(prefix string) []string {
		return norm(append(pathsUnder(base, prefix), pathsUnder(over, prefix)...))
	}
	cmd := norm(pathsUnder(over, "services.cirak-init.command["))
	if len(cmd) == 0 {
		t.Fatalf("%s names no command for cirak-init", wsFile)
	}
	flag := func(name string) string {
		args := norm(orderedCommand(over, "services.cirak-init.command"))
		for i, a := range args {
			if a == name && i+1 < len(args) {
				return args[i+1]
			}
		}
		return ""
	}
	if !slices.Contains(cmd, "--with-workspaces") {
		t.Error("the override does not give the init the workspace part")
	}
	// the uid of the daemon is the operator's word and the init refuses to write the workspace part without it (D189): the override carries the flag with a value (review #2563 P3-1)
	if v := flag("--daemon-uid"); v == "" || !strings.Contains(v, "CIRAK_DAEMON_UID") {
		t.Errorf("the override gives the init no --daemon-uid from CIRAK_DAEMON_UID: %q", v)
	}
	mounts := merged("services.cirak.volumes[")
	under := func(path string, writable bool) bool {
		for _, v := range mounts {
			parts := strings.Split(v, ":")
			if len(parts) < 2 {
				continue
			}
			target, ro := parts[1], len(parts) > 2 && parts[len(parts)-1] == "ro"
			if (path == target || strings.HasPrefix(path, target+"/")) && !(writable && ro) {
				return true
			}
		}
		return false
	}
	for name, writable := range map[string]bool{"--state-dir": true, "--artifact-dir": true, "--templates": false, "--apps-dir": false} {
		v := flag(name)
		if v == "" {
			t.Errorf("the override gives the init no %s", name)
			continue
		}
		if !under(v, writable) {
			t.Errorf("%s %s is under no volume the cirak service mounts (writable=%v): the Bridge could not %s it", name, v, writable, map[bool]string{true: "write", false: "read"}[writable])
		}
	}
	// the state tree: the SAME absolute path in the cirak service (read-write) and in the filter (read-only)
	state := flag("--state-dir")
	if !slices.Contains(mounts, state+":"+state) {
		t.Errorf("cirak does not mount the state tree at its own path read-write (%s:%s): the daemon resolves a bind source on the host", state, state)
	}
	if !slices.Contains(norm(pathsUnder(base, "services.docker-filter.volumes[")), state+":"+state+":ro") {
		t.Errorf("the filter does not mount %s read-only at the same path", state)
	}
	if got := norm(orderedCommand(base, "services.docker-filter.command")); !slices.Contains(got, "--state-dir") || !slices.Contains(got, state) {
		t.Errorf("the filter's --state-dir is not %s: %v", state, got)
	}
	// DOCKER-8-2 (D240): the parts' directory is ONE path in four places: the init writes it, `cirak` mounts it read-only at its own path, the filter admits that path (and no mount of its own: it
	// compares the string), and it is outside the state tree, which the Bridge's own check demands
	apps := flag("--apps-dir")
	if apps != "${CIRAK_APPS}" {
		t.Errorf("the init's --apps-dir is %q: it is ${CIRAK_APPS}, a directory outside CIRAK_DATA", apps)
	}
	if !slices.Contains(mounts, apps+":"+apps+":ro") {
		t.Errorf("cirak does not mount the parts directory read-only at its own path (%s:%s:ro): %v", apps, apps, mounts)
	}
	fcmd := orderedCommand(base, "services.docker-filter.command")
	fi := slices.Index(fcmd, "--apps-dir")
	if fi < 0 || fi+1 >= len(fcmd) || fcmd[fi+1] != "${CIRAK_APPS:-}" {
		t.Errorf("the filter is not told the parts directory (--apps-dir ${CIRAK_APPS:-}, empty when there are none): %v", fcmd)
	}
	for _, v := range norm(pathsUnder(base, "services.docker-filter.volumes[")) {
		if strings.Contains(v, "CIRAK_APPS") {
			t.Errorf("the filter mounts the parts directory (%s): it compares the path and needs no mount", v)
		}
	}
}

// orderedCommand is the items of a command list in their order.
func orderedCommand(m map[string]string, prefix string) []string {
	var out []string
	for i := 0; ; i++ {
		v, ok := m[prefix+"["+strconv.Itoa(i)+"]"]
		if !ok {
			return out
		}
		out = append(out, v)
	}
}

// DOCKER-6 part 1 (task #2639): the console is a service of its own, with no reach to the daemon, published on the host's loopback only, with nothing a person has not been told about.
func TestTheConsoleServiceHasNoDaemonReachIsClosedAndIsPublishedOnTheLoopbackOnly(t *testing.T) {
	m, _ := filteredScalars(t)
	vols := pathsUnder(m, "services.cirak-console.volumes[")
	if len(vols) != 3 {
		t.Errorf("the console's volumes: %v", vols)
	}
	for _, v := range vols {
		if strings.Contains(v, "cirak-filter-sock") || strings.Contains(v, "docker.sock") || strings.Contains(v, "CIRAK_WS_SOCKET_DIR") || strings.Contains(v, "CIRAK_DATA") || strings.Contains(v, "cirak-state") {
			t.Errorf("the console mounts what is the Bridge's or the daemon's: %s", v)
		}
	}
	ro := false
	for _, v := range vols {
		ro = ro || v == "cirak-config:/etc/cirak:ro"
	}
	if !ro {
		t.Error("the console does not hold the configuration read-only")
	}
	ports := pathsUnder(m, "services.cirak-console.ports[")
	if len(ports) != 1 || !strings.HasPrefix(ports[0], "127.0.0.1:") || !strings.HasSuffix(ports[0], ":8444") {
		t.Errorf("the console's ports: %v (127.0.0.1 only)", ports)
	}
	for _, other := range []string{"cirak", "cirak-init", "docker-filter"} {
		if len(pathsUnder(m, "services."+other+".ports[")) != 0 {
			t.Errorf("%s publishes a port", other)
		}
	}
	if m["services.cirak-console.user"] != "65532:65532" || m["services.cirak-console.read_only"] != "true" {
		t.Errorf("the console's user or root: %q %q", m["services.cirak-console.user"], m["services.cirak-console.read_only"])
	}
	if caps := pathsUnder(m, "services.cirak-console.cap_drop["); len(caps) != 1 || caps[0] != "ALL" {
		t.Errorf("the console's capabilities: %v", caps)
	}
	if nn := pathsUnder(m, "services.cirak-console.security_opt["); len(nn) != 1 || nn[0] != "no-new-privileges:true" {
		t.Errorf("the console's security options: %v", nn)
	}
	// the Bridge and the console share the sockets' volume and nothing else of each other's
	sockets := false
	for _, v := range pathsUnder(m, "services.cirak.volumes[") {
		sockets = sockets || v == "cirak-console-run:/run/cirak-console"
	}
	if !sockets {
		t.Error("the Bridge does not mount the sockets' volume")
	}
}
