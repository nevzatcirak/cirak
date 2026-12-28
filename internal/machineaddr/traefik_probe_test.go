//go:build unix

package machineaddr

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// ADR-042-NODES (task #2283), item 2: the read-only probe script for the maintainer's server. It runs here against a stub `docker` (the DOCKER variable names it), so no daemon is touched.
// The stub answers only the three read-only questions the script may ask, and ANYTHING ELSE (an inspect without a --format, which would print labels and environment) gets a canary.

const probeCanary = "SECRET-CANARY-LABEL-traefik.tcp.routers.x.rule=HostSNI(`nodes.secret.example`) TOKEN=abcd1234"

type probeRun struct {
	out   string
	code  int
	calls []string
}

func runProbe(t *testing.T, env map[string]string, args ...string) probeRun {
	t.Helper()
	dir := t.TempDir()
	calls := filepath.Join(dir, "calls")
	stub := filepath.Join(dir, "docker")
	body := `#!/bin/sh
printf '%s\n' "$*" >> "` + calls + `"
case "$1" in
info) printf '%s\n' "$STUB_INFO" ;;
service)
	case "$2" in
	inspect)
		case "$*" in
		*ContainerSpec.Image*) printf '%s\n' "$STUB_IMAGE" ;;
		*PublishMode*) printf '%s' "$STUB_PORTS" ;;
		*) echo "` + probeCanary + `" ;;
		esac ;;
	logs)
		# what Docker does: every line of service logs starts with the task id and the node, unless --raw is given (STUB_NORAW: an old Docker that has no --raw)
		case "$*" in
		*--raw*) if [ -n "$STUB_NORAW" ]; then echo "unknown flag: --raw" >&2; exit 125; fi; printf '%s' "$STUB_LOGS" ;;
		*) printf '%s' "$STUB_LOGS" | sed 's/^/traefik.1.abcdefghijklmnopqrstuvwxy@node-1    | /' ;;
		esac ;;
	*) echo "` + probeCanary + `" ;;
	esac ;;
*) echo "` + probeCanary + `" ;;
esac
`
	if err := os.WriteFile(stub, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("sh", append([]string{"../../scripts/probe-traefik-real-address.sh"}, args...)...)
	cmd.Env = append(os.Environ(), "DOCKER="+stub, "STUB_INFO=active true", "STUB_IMAGE=traefik:v3.8.3", "STUB_PORTS=443 host tcp\n80 host tcp\n", "STUB_LOGS=")
	for k, v := range env {
		cmd.Env = append(cmd.Env, k+"="+v)
	}
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	err := cmd.Run()
	code := 0
	if ee, ok := err.(*exec.ExitError); ok {
		code = ee.ExitCode()
	} else if err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(calls)
	return probeRun{out: out.String(), code: code, calls: strings.Split(strings.TrimSpace(string(b)), "\n")}
}

const jsonLog = `{"ClientHost":"203.0.113.5","RequestHost":"web.example","DownstreamStatus":200}
{"ClientHost":"198.51.100.9","RequestHost":"web.example","DownstreamStatus":200}
{"ClientHost":"10.0.0.2","RequestHost":"web.example","DownstreamStatus":200}
`

func TestTheProbeSaysYesForAHostPortAndPublicAddressesInTheLog(t *testing.T) {
	r := runProbe(t, map[string]string{"STUB_LOGS": jsonLog})
	if r.code != 0 || !strings.HasSuffix(strings.TrimSpace(r.out), "answer: yes") {
		t.Fatalf("%d\n%s", r.code, r.out)
	}
	for _, w := range []string{"version: 3.8.3", "the version of the cited pages", "port 443: published in mode host", "3 lines with a client address, 2 outside", "1 inside"} {
		if !strings.Contains(r.out, w) {
			t.Errorf("the probe does not say %q:\n%s", w, r.out)
		}
	}
}

func TestTheProbeSaysNoForAPortBehindTheRoutingMesh(t *testing.T) {
	r := runProbe(t, map[string]string{"STUB_PORTS": "443 ingress tcp\n", "STUB_LOGS": jsonLog})
	if r.code != 1 || !strings.Contains(r.out, "published in mode ingress") || !strings.HasSuffix(strings.TrimSpace(r.out), "answer: no") {
		t.Fatalf("%d\n%s", r.code, r.out)
	}
	// even with public addresses in the log, ingress mode is no: the log alone cannot make a mesh port yes
	if r.code == 0 {
		t.Fatal("ingress mode answered yes")
	}
}

func TestTheProbeIsUnknownWhenTheLogHoldsOnlyPrivateAddressesOrNoneOrThePortIsNotThere(t *testing.T) {
	cases := map[string]map[string]string{
		"only private addresses": {"STUB_LOGS": "{\"ClientHost\":\"10.0.0.2\"}\n{\"ClientHost\":\"172.18.0.1\"}\n192.168.1.4 - - [x] \"GET / HTTP/1.1\" 200\n{\"ClientHost\":\"100.64.5.5\"}\n{\"ClientHost\":\"169.254.1.1\"}\n{\"ClientHost\":\"127.0.0.1\"}\n{\"ClientHost\":\"172.31.255.1\"}\n"},
		"no log lines":           {"STUB_LOGS": ""},
		"the port is not there":  {"STUB_PORTS": "8443 host tcp\n", "STUB_LOGS": jsonLog},
		"ipv6 private":           {"STUB_LOGS": "{\"ClientHost\":\"fd00::5\"}\n{\"ClientHost\":\"::1\"}\n{\"ClientHost\":\"fe80::1\"}\n"},
	}
	for name, env := range cases {
		r := runProbe(t, env)
		if r.code != 2 || !strings.HasSuffix(strings.TrimSpace(r.out), "answer: unknown") {
			t.Errorf("%s: %d\n%s", name, r.code, r.out)
		}
	}
}

func TestTheEdgesOfThePrivateRangesAreJudgedRight(t *testing.T) {
	for _, pub := range []string{"172.32.0.1", "172.15.255.255", "100.63.255.255", "100.128.0.1", "192.169.0.1", "11.0.0.1", "126.255.255.255"} {
		if r := runProbe(t, map[string]string{"STUB_LOGS": "{\"ClientHost\":\"" + pub + "\"}\n"}); r.code != 0 {
			t.Errorf("%s is a public address: %d\n%s", pub, r.code, r.out)
		}
	}
	for _, priv := range []string{"172.16.0.1", "172.31.255.255", "100.64.0.1", "100.127.255.255", "192.168.0.1", "10.255.255.255", "127.0.0.1", "169.254.0.1", "0.0.0.1", "224.0.0.1"} {
		if r := runProbe(t, map[string]string{"STUB_LOGS": "{\"ClientHost\":\"" + priv + "\"}\n"}); r.code == 0 {
			t.Errorf("%s is not a public address but the probe said yes:\n%s", priv, r.out)
		}
	}
}

func TestTheProbeReadsCommonLogLinesAndIPv6AndTheLogFileOption(t *testing.T) {
	log := "203.0.113.7 - - [28/Dec/2026:10:00:00 +0000] \"GET / HTTP/2.0\" 200 5 \"-\" \"-\" 1 \"web@file\" \"http://x\" 3ms\n"
	if r := runProbe(t, map[string]string{"STUB_LOGS": log}); r.code != 0 {
		t.Errorf("common log format: %d\n%s", r.code, r.out)
	}
	if r := runProbe(t, map[string]string{"STUB_LOGS": "{\"ClientHost\":\"2001:db8::1\"}\n"}); r.code != 0 {
		t.Errorf("a public IPv6 address: %d\n%s", r.code, r.out)
	}
	f := filepath.Join(t.TempDir(), "access.log")
	if err := os.WriteFile(f, []byte(jsonLog), 0o600); err != nil {
		t.Fatal(err)
	}
	r := runProbe(t, nil, "--access-log", f, "--lines", "2")
	if r.code != 0 || !strings.Contains(r.out, "2 lines with a client address") {
		t.Errorf("the log file option reads the last 2 lines only: %d\n%s", r.code, r.out)
	}
	for _, c := range r.calls {
		if strings.HasPrefix(c, "service logs") {
			t.Errorf("a log file was named and docker logs were read as well: %s", c)
		}
	}
}

func TestTheProbeReportsAnotherVersionWithoutJudgingItAndAnImageWithoutOne(t *testing.T) {
	r := runProbe(t, map[string]string{"STUB_IMAGE": "traefik:v3.7.23", "STUB_LOGS": jsonLog})
	if !strings.Contains(r.out, "version: 3.7.23") || !strings.Contains(r.out, "not the version of the cited pages") || r.code != 0 {
		t.Errorf("%d\n%s", r.code, r.out)
	}
	for _, img := range []string{"traefik:latest", "traefik@sha256:1b619d8d1a5b81c0669c88bb131d09e8fbf578f5105e6d4bc516121ef7db0a09", "registry.example:5000/traefik"} {
		r = runProbe(t, map[string]string{"STUB_IMAGE": img, "STUB_LOGS": jsonLog})
		if !strings.Contains(r.out, "version: unknown") {
			t.Errorf("%s: %s", img, r.out)
		}
	}
	r = runProbe(t, map[string]string{"STUB_IMAGE": "traefik:v3.8.3@sha256:1b619d8d1a5b81c0669c88bb131d09e8fbf578f5105e6d4bc516121ef7db0a09", "STUB_LOGS": jsonLog})
	if !strings.Contains(r.out, "version: 3.8.3") {
		t.Errorf("a tag with a digest: %s", r.out)
	}
}

func TestTheProbeIsUnknownWithoutADockerOrAManagerOrTheService(t *testing.T) {
	for name, env := range map[string]map[string]string{"not a manager": {"STUB_INFO": "active false"}, "no swarm": {"STUB_INFO": "inactive false"}, "no service": {"STUB_IMAGE": ""}} {
		if r := runProbe(t, env); r.code != 2 || !strings.HasSuffix(strings.TrimSpace(r.out), "answer: unknown") {
			t.Errorf("%s: %d\n%s", name, r.code, r.out)
		}
	}
	cmd := exec.Command("sh", "../../scripts/probe-traefik-real-address.sh")
	cmd.Env = append(os.Environ(), "DOCKER=/nonexistent/docker")
	out, err := cmd.CombinedOutput()
	if ee, ok := err.(*exec.ExitError); !ok || ee.ExitCode() != 2 || !strings.Contains(string(out), "no docker command") {
		t.Errorf("no docker: %v %s", err, out)
	}
}

func TestTheProbeRefusesBadArgumentsAndPrintsNoSecretNoLabelNoRouterNoAddress(t *testing.T) {
	for _, args := range [][]string{{"--port", "0"}, {"--port", "70000"}, {"--port", "4x"}, {"--service", "a b"}, {"--service", "$(id)"}, {"--lines", "0"}, {"--lines", "9999"}, {"--bogus"}, {"--service"}} {
		if r := runProbe(t, nil, args...); r.code != 2 || !strings.Contains(r.out, "answer: unknown") || strings.Join(r.calls, "") != "" {
			t.Errorf("%v: %d %s calls=%v", args, r.code, r.out, r.calls)
		}
	}
	r := runProbe(t, map[string]string{"STUB_LOGS": jsonLog})
	for _, bad := range []string{"SECRET-CANARY", "TOKEN", "HostSNI", "traefik.tcp", "203.0.113.5", "198.51.100.9", "10.0.0.2", "web.example", "nodes.secret"} {
		if strings.Contains(r.out, bad) {
			t.Errorf("the probe printed %q:\n%s", bad, r.out)
		}
	}
	// only the three read-only questions are asked, each with a --format that selects fields
	for _, c := range r.calls {
		switch {
		case strings.HasPrefix(c, "info --format "):
		case strings.HasPrefix(c, "service inspect traefik --format "):
		case strings.HasPrefix(c, "service logs --raw --tail "), strings.HasPrefix(c, "service logs --tail "):
		default:
			t.Errorf("the probe ran `docker %s`", c)
		}
	}
}

// FIX-2284 (review #2288 P2-1): `docker service logs` puts the task id and the node before every line (`traefik.1.<id>@<node>    | 203.0.113.9 - - ...`), so the first word of a line is never the
// address. The probe asks for the raw lines, and where Docker has no --raw it takes the prefix off itself; a line that merely holds a `|` later on is left alone.
func TestTheProbeReadsTheLinesOfDockerServiceLogsWhateverTheirTaskPrefix(t *testing.T) {
	clf := "203.0.113.9 - - [28/Dec/2026:10:00:00 +0000] \"GET / HTTP/2.0\" 200 5 \"-\" \"-\" 1 \"web@file\" \"http://x\" 3ms\n198.51.100.4 - - [28/Dec/2026:10:00:01 +0000] \"GET /a|b HTTP/2.0\" 200 5 \"-\" \"Bot | v2\" 2 \"web@file\" \"http://x\" 1ms\n"
	for name, env := range map[string]map[string]string{
		"common log format, --raw":                  {"STUB_LOGS": clf},
		"common log format, a Docker without --raw": {"STUB_LOGS": clf, "STUB_NORAW": "1"},
		"json, --raw":                               {"STUB_LOGS": jsonLog},
		"json, a Docker without --raw":              {"STUB_LOGS": jsonLog, "STUB_NORAW": "1"},
	} {
		r := runProbe(t, env)
		if r.code != 0 || !strings.Contains(r.out, "lines with a client address") || strings.Contains(r.out, "access log: unknown") {
			t.Errorf("%s: %d\n%s", name, r.code, r.out)
		}
	}
	r := runProbe(t, map[string]string{"STUB_LOGS": clf, "STUB_NORAW": "1"})
	if !strings.Contains(r.out, "2 lines with a client address, 2 outside") { // the `|` inside a request line did not make a line vanish or change its address
		t.Errorf("the prefix was stripped wrongly:\n%s", r.out)
	}
	asked := strings.Join(r.calls, "\n")
	if !strings.Contains(asked, "service logs --raw --tail ") {
		t.Errorf("--raw was not asked first:\n%s", asked)
	}
	// where --raw works the logs are read ONCE; a Docker without it is asked a second time, without
	if n := strings.Count(strings.Join(runProbe(t, map[string]string{"STUB_LOGS": clf}).calls, "\n"), "service logs"); n != 1 {
		t.Errorf("the logs were read %d times where --raw works", n)
	}
	if n := strings.Count(asked, "service logs"); n != 2 {
		t.Errorf("a Docker without --raw: %d reads, want the --raw try and the plain one", n)
	}
	// private addresses behind the prefix are still private: the prefix does not turn them into anything else
	if r := runProbe(t, map[string]string{"STUB_LOGS": "10.0.0.2 - - [x] \"GET / HTTP/1.1\" 200\n172.18.0.1 - - [x] \"GET / HTTP/1.1\" 200\n"}); r.code != 2 {
		t.Errorf("private addresses behind the prefix: %d\n%s", r.code, r.out)
	}
}

// FIX-2284 (review #2288 P3-1): only MAJOR.MINOR[.PATCH] of the image tag is printed, never the rest of a tag (a build id, a branch name).
func TestTheProbePrintsOnlyTheNumbersOfTheVersionTag(t *testing.T) {
	for img, want := range map[string]string{"traefik:v3.8.3-secret-build-4711": "version: 3.8.3 ", "traefik:3.8-rc-internal-branch": "version: 3.8 ", "traefik:v3.7.23": "version: 3.7.23 ", "traefik:v3.8.3_x": "version: 3.8.3 "} {
		r := runProbe(t, map[string]string{"STUB_IMAGE": img, "STUB_LOGS": jsonLog})
		if !strings.Contains(r.out, want) || strings.Contains(r.out, "secret") || strings.Contains(r.out, "internal") || strings.Contains(r.out, "build") || strings.Contains(r.out, "_x") {
			t.Errorf("%s:\n%s", img, r.out)
		}
	}
}
