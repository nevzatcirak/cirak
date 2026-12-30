package releasecheck

import (
	"strings"
	"testing"
)

// FIX-DOCKER6 (task #2669, R-DOCKER6-D P2-1 and P3-2): the console is the part with a browser-facing form, so it must not hold what only the Bridge's connector needs: the bearer token. The token's file is
// in a volume of its own, mounted only into the first start (to write it) and the Bridge (to read it); no other service mounts that volume, and the volume is not the configuration volume the console reads.
// DQ-DOCKER6-KEY (not decided here): the console and the connector still share one TLS key.

func composeFilesOfTheFirstWay() []string {
	return []string{composeFiltered, "deploy/cirak-container/compose.workspaces.yaml"}
}

// mountOf returns the volume (named) that holds path in service svc, by the longest mount target that is a directory above it; "" when none of the service's mounts holds it.
func mountOf(m map[string]string, svc, path string) (name, mode string) {
	best := -1
	for _, v := range listValues(m, "services."+svc+".volumes") {
		parts := strings.Split(v, ":")
		if len(parts) < 2 {
			continue
		}
		target := parts[1]
		if strings.HasPrefix(path, strings.TrimSuffix(target, "/")+"/") && len(target) > best {
			best, name = len(target), parts[0]
			mode = ""
			if len(parts) > 2 {
				mode = parts[2]
			}
		}
	}
	return name, mode
}

func TestTheConsoleContainerCannotReadTheConnectorTokenAndOnlyTheBridgeAndTheFirstStartMountItsVolume(t *testing.T) {
	m, _ := filteredScalars(t)
	var token string
	for _, file := range composeFilesOfTheFirstWay() {
		fm, err := parseComposeSubset(read(t, file))
		if err != nil {
			t.Fatalf("%s: %v", file, err)
		}
		cmd := listValues(fm, "services.cirak-init.command")
		got := ""
		for i := 0; i+1 < len(cmd); i++ {
			if cmd[i] == "--token-file" {
				got = cmd[i+1]
			}
		}
		if got == "" {
			t.Fatalf("%s: the first start's command has no --token-file", file)
		}
		if token != "" && got != token {
			t.Errorf("the two compose files disagree on the token's path: %s and %s", token, got)
		}
		token = got
	}
	vol, _ := mountOf(m, "cirak-init", token)
	if vol == "" {
		t.Fatalf("no volume of cirak-init holds the token file %s", token)
	}
	cfg, _ := mountOf(m, "cirak-init", "/etc/cirak/config.json")
	if vol == cfg {
		t.Errorf("the token is in the configuration volume %q, which the console reads", vol)
	}
	for _, svc := range []string{"docker-filter", "cirak-console"} {
		for _, v := range listValues(m, "services."+svc+".volumes") {
			if strings.HasPrefix(v, vol+":") {
				t.Errorf("%s mounts the token's volume: %s", svc, v)
			}
		}
		if n, _ := mountOf(m, svc, token); n != "" {
			t.Errorf("%s holds a mount that covers the token's path %s (volume %q)", svc, token, n)
		}
	}
	// the Bridge reads it and never writes it (a rotation is the first start's command)
	if n, mode := mountOf(m, "cirak", token); n != vol || mode != "ro" {
		t.Errorf("the Bridge's mount of the token: volume %q mode %q, want %q ro", n, mode, vol)
	}
	// every service that mounts the volume is one of the two
	for svc := range services(m) {
		if svc == "cirak" || svc == "cirak-init" {
			continue
		}
		for _, v := range listValues(m, "services."+svc+".volumes") {
			if strings.HasPrefix(v, vol+":") {
				t.Errorf("%s mounts the token's volume", svc)
			}
		}
	}
}

func services(m map[string]string) map[string]bool {
	out := map[string]bool{}
	for k := range m {
		if strings.HasPrefix(k, "services.") {
			out[strings.SplitN(strings.TrimPrefix(k, "services."), ".", 2)[0]] = true
		}
	}
	return out
}

func TestNoServiceOfTheFirstWayAddsACapabilityOrIsPrivileged(t *testing.T) {
	for _, f := range composeFilesOfTheFirstWay() {
		src := read(t, f)
		for _, bad := range []string{"cap_add", "privileged:", "devices:", "pid: host", "ipc: host", "userns_mode", "sysctls:"} {
			for _, l := range strings.Split(src, "\n") {
				if !strings.HasPrefix(strings.TrimSpace(l), "#") && strings.Contains(l, bad) {
					t.Errorf("%s: a service has %q: %s", f, bad, strings.TrimSpace(l))
				}
			}
		}
	}
}
