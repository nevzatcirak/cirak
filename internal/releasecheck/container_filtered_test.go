package releasecheck

import (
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
			if name := strings.SplitN(strings.TrimPrefix(k, "services."), ".", 2)[0]; name != "docker-filter" && name != "cirak" {
				t.Errorf("a third service: %s", name)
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
	if got := m["services.cirak.environment[0]"]; got != "CIRAK_WORKSPACE_DOCKER_HOST=unix:///run/cirak-filter/docker.sock" {
		t.Errorf("cirak's daemon host is %q", got)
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
		"services.docker-filter.security_opt[0]": "no-new-privileges:true", "services.docker-filter.user": "65532:65532", "services.docker-filter.command[0]": "docker-filter",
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
	for _, bad := range []string{"0.0.0.0", "privileged", "ports:", "network_mode: host", "pid: host"} {
		if strings.Contains(strings.ToLower(src), strings.ToLower(bad)) {
			t.Errorf("the file has %q", bad)
		}
	}
	for _, l := range strings.Split(src, "\n") {
		if !strings.HasPrefix(strings.TrimSpace(l), "#") && strings.Contains(l, "docker.sock") && !strings.Contains(l, "/run/cirak-ws/docker.sock") && !strings.Contains(l, "/run/cirak-filter/docker.sock") {
			t.Errorf("a line names a docker.sock that is not the filter's or the dedicated directory's: %s", l)
		}
	}
}

// the file must say why it does not work yet: the socket check of the Bridge refuses a filter that runs as the Bridge's own user (DF-2).
func TestTheFilteredComposeFileSaysItDoesNotYetPassTheSocketCheck(t *testing.T) {
	_, src := filteredScalars(t)
	for _, want := range []string{"NOT YET WORKING END TO END", "CheckSocket", "DF-2"} {
		if !strings.Contains(src, want) {
			t.Errorf("the file does not say %q", want)
		}
	}
}
