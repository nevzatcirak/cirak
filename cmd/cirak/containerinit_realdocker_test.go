//go:build linux

package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// DOCKER-3 (task #2488, ADR-038 A17 4.2): the first start against a REAL Docker: `cirak container-init` run by the numeric non-root user of the image, read-only root, no capability, with two
// empty named volumes. It shows what a fake cannot: who owns what a container wrote into a fresh volume, the modes, that the token is in no log, and that a second run changes nothing.
// What it does not show: the whole start of the Bridge (the runner's daemon is not rootless, so the filtered mode would refuse it, as it should) and the release image (no release is built here).
// Like every REAL-DOCKER test it runs only on a GitHub-hosted runner.
func TestRealDockerTheFirstStartInAContainerWritesWhatItShouldWithTheOwnersItShould(t *testing.T) {
	realDockerSocket(t)
	tmp := t.TempDir()
	goStatic(t, filepath.Join(tmp, "cirak"), "github.com/nevzatcirak/cirak/cmd/cirak")
	if err := os.WriteFile(filepath.Join(tmp, "Dockerfile"), []byte("FROM alpine:3.20\nCOPY cirak /usr/local/bin/cirak\nRUN chmod 0555 /usr/local/bin/cirak && mkdir -p /etc/cirak /var/lib/cirak && chown 65532:65532 /etc/cirak /var/lib/cirak\nUSER 65532:65532\nENTRYPOINT [\"/usr/local/bin/cirak\"]\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	const img, vcfg, vst = "cirak-rd-first-start:t", "cirak-rd-fs-config", "cirak-rd-fs-state"
	dockerQuiet("volume", "rm", "-f", vcfg, vst)
	t.Cleanup(func() { dockerQuiet("volume", "rm", "-f", vcfg, vst); dockerQuiet("rmi", "-f", img) })
	dockerCLI(t, "", "pull", "-q", "alpine:3.20") // before any run that reads its output: a pull prints progress lines of its own
	dockerCLI(t, "", "build", "-q", "-t", img, tmp)
	dockerCLI(t, "", "volume", "create", vcfg)
	dockerCLI(t, "", "volume", "create", vst)
	run := func() string {
		return dockerCLI(t, "", "run", "--rm", "--read-only", "--cap-drop", "ALL", "--security-opt", "no-new-privileges:true", "--user", "65532:65532", "-v", vcfg+":/etc/cirak", "-v", vst+":/var/lib/cirak", img,
			"container-init", "--config", "/etc/cirak/config.json", "--token-file", "/etc/cirak/token", "--tls-cert", "/etc/cirak/tls.crt", "--tls-key", "/etc/cirak/tls.key", "--lock-dir", "/var/lib/cirak/lock",
			"--listen", "10.30.0.2:8443", "--public-origin", "https://cirak.example.com", "--principal", "owner")
	}
	first := run()
	if !strings.Contains(first, "first start done") || !strings.Contains(first, "docker compose exec cirak cirak connect") {
		t.Errorf("the first run's log:\n%s", first)
	}
	// who owns what, as the daemon made it: a long listing in a throwaway container that sees the volume
	ls := dockerCLI(t, "", "run", "--rm", "-v", vcfg+":/etc/cirak:ro", "-v", vst+":/var/lib/cirak:ro", "alpine:3.20", "sh", "-c", "stat -c '%a %u %n' /etc/cirak/config.json /etc/cirak/token /etc/cirak/tls.crt /etc/cirak/tls.key /var/lib/cirak/lock /var/lib/cirak/roots")
	want := map[string]string{"/etc/cirak/config.json": "600 65532", "/etc/cirak/token": "600 65532", "/etc/cirak/tls.crt": "640 65532", "/etc/cirak/tls.key": "600 65532", "/var/lib/cirak/lock": "700 65532", "/var/lib/cirak/roots": "700 65532"}
	seen := 0
	for _, l := range strings.Split(strings.TrimSpace(ls), "\n") {
		f := strings.Fields(l)
		if len(f) != 3 || want[f[2]] == "" {
			continue // not a line of stat
		}
		seen++
		if want[f[2]] != f[0]+" "+f[1] {
			t.Errorf("a file of the first start: %q, want %q", l, want[f[2]])
		}
	}
	if seen != len(want) {
		t.Errorf("stat answered for %d of %d files:\n%s", seen, len(want), ls)
	}
	token := strings.TrimSpace(dockerCLI(t, "", "run", "--rm", "-v", vcfg+":/etc/cirak:ro", "alpine:3.20", "cat", "/etc/cirak/token"))
	if len(token) < 40 || strings.Contains(first, token) {
		t.Errorf("the token is %d bytes and is in the log: %v", len(token), strings.Contains(first, token))
	}
	if second := run(); !strings.Contains(second, "already") {
		t.Errorf("the second run's log:\n%s", second)
	}
	if again := strings.TrimSpace(dockerCLI(t, "", "run", "--rm", "-v", vcfg+":/etc/cirak:ro", "alpine:3.20", "cat", "/etc/cirak/token")); again != token {
		t.Error("the second run changed the token")
	}
}

// FIX-2491 (review #2502 P2-2): the first start is not proved by the files alone. Here the Bridge really STARTS from what `container-init` wrote, in a container on a network of its own with the
// private address the file names, read-only root, no capability, the numeric user, and answers: the pinned TLS handshake of `cirak container-health` (the same one the compose health check runs)
// succeeds, and the log has no refusal. The compose file's own environment for the `cirak` service is applied (the test reads it from the file). Like every REAL-DOCKER test it runs only on a GitHub-hosted runner.
func TestRealDockerTheBridgeStartsFromWhatTheFirstStartWroteAndAnswers(t *testing.T) {
	realDockerSocket(t)
	tmp := t.TempDir()
	goStatic(t, filepath.Join(tmp, "cirak"), "github.com/nevzatcirak/cirak/cmd/cirak")
	if err := os.WriteFile(filepath.Join(tmp, "Dockerfile"), []byte("FROM alpine:3.20\nCOPY cirak /usr/local/bin/cirak\nRUN chmod 0555 /usr/local/bin/cirak && mkdir -p /etc/cirak /var/lib/cirak && chown 65532:65532 /etc/cirak /var/lib/cirak\nENTRYPOINT [\"/usr/local/bin/cirak\"]\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	const img, vcfg, vst, net, name = "cirak-rd-first-start2:t", "cirak-rd-fs2-config", "cirak-rd-fs2-state", "cirak-rd-fs2-net", "cirak-rd-fs2"
	cleanup := func() {
		dockerQuiet("rm", "-f", name)
		dockerQuiet("volume", "rm", "-f", vcfg, vst)
		dockerQuiet("network", "rm", net)
		dockerQuiet("rmi", "-f", img)
	}
	cleanup()
	t.Cleanup(cleanup)
	dockerCLI(t, "", "pull", "-q", "alpine:3.20")
	dockerCLI(t, "", "build", "-q", "-t", img, tmp)
	dockerCLI(t, "", "volume", "create", vcfg)
	dockerCLI(t, "", "volume", "create", vst)
	dockerCLI(t, "", "network", "create", "--subnet", "10.30.0.0/24", net)
	common := []string{"--read-only", "--cap-drop", "ALL", "--security-opt", "no-new-privileges:true", "--user", "65532:65532", "-v", vcfg + ":/etc/cirak", "-v", vst + ":/var/lib/cirak"}
	dockerCLI(t, "", append(append([]string{"run", "--rm", "--network", "none"}, common...), img,
		"container-init", "--config", "/etc/cirak/config.json", "--token-file", "/etc/cirak/token", "--tls-cert", "/etc/cirak/tls.crt", "--tls-key", "/etc/cirak/tls.key", "--lock-dir", "/var/lib/cirak/lock",
		"--listen", "10.30.0.2:8443", "--public-origin", "https://cirak.example.com", "--principal", "owner")...)
	// the environment of the compose file's `cirak` service, as it is written there
	args := []string{"run", "-d", "--name", name, "--network", net, "--ip", "10.30.0.2", "--tmpfs", "/tmp", "-e", "HOME=/var/lib/cirak", "-e", "XDG_STATE_HOME=/var/lib/cirak/state", "-e", "CIRAK_CONFIG=/etc/cirak/config.json"}
	for k, v := range composeEnv(t, filepath.Join("..", "..", "deploy", "cirak-container", "compose.filtered.yaml"), "cirak") {
		if k != "CIRAK_CONFIG" && k != "HOME" && k != "XDG_STATE_HOME" {
			args = append(args, "-e", k+"="+v)
		}
	}
	args = append(args, "-v", vcfg+":/etc/cirak:ro", "-v", vst+":/var/lib/cirak", "--read-only", "--cap-drop", "ALL", "--security-opt", "no-new-privileges:true", "--user", "65532:65532", img, "serve")
	dockerCLI(t, "", args...)
	var last string
	ok := false
	for i := 0; i < 30 && !ok; i++ {
		out, err := exec.Command("docker", "exec", name, "/usr/local/bin/cirak", "container-health", "--addr", "10.30.0.2:8443", "--cert", "/etc/cirak/tls.crt").CombinedOutput()
		last, ok = string(out), err == nil
		if !ok {
			time.Sleep(time.Second)
		}
	}
	logs := dockerQuiet("logs", name)
	if !ok {
		t.Fatalf("the Bridge did not answer the pinned handshake in 30 seconds: %s\nstate: %s\nlog:\n%s", last, dockerQuiet("inspect", "--format", "{{.State.Status}} {{.State.ExitCode}}", name), logs)
	}
	if strings.Contains(logs, "REFUSED") || strings.Contains(logs, "refused") {
		t.Errorf("the log of the Bridge has a refusal:\n%s", logs)
	}
}

// FIX-2491 (review #2548 P2-1, task #2555): the mounts the compose files give the `cirak` service and the filter, applied to a REAL Docker. The state tree is mounted into `cirak` at its OWN
// absolute path, read-write, and into the filter at the same path, read-only: the user 65532 writes a workspace directory and a file in it at that path, and the filter's user (65533) sees the
// same file at the same path and cannot write. (The runner's daemon is not rootless, so a workspace itself is not started here; the shape of the access list of the tree is the person's to prepare
// and is not the question: the tree is mode 0755 here.) Like every REAL-DOCKER test it runs only on a GitHub-hosted runner.
func TestRealDockerTheComposeStateTreeIsMountedAtItsOwnPathForTheBridgeAndReadOnlyForTheFilter(t *testing.T) {
	realDockerSocket(t)
	data := t.TempDir() // an absolute host path: the same path on both sides
	if err := os.Chmod(data, 0o755); err != nil {
		t.Fatal(err)
	}
	dockerCLI(t, "", "pull", "-q", "alpine:3.20")
	// what the Bridge's user made in the tree is its own: emptied by root in a container, so that the test's temporary directory can be removed (it runs before that removal)
	t.Cleanup(func() {
		dockerQuiet("run", "--rm", "-v", data+":/d", "alpine:3.20", "sh", "-c", "rm -rf /d/* /d/.[!.]*")
	})
	dockerCLI(t, "", "run", "--rm", "-v", data+":/d", "alpine:3.20", "chown", "65532:65532", "/d")
	tpl := filepath.Join(t.TempDir(), "workspaces.json")
	if err := os.WriteFile(tpl, []byte(`{"formatVersion":2,"templates":{}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	subst := func(v string) string {
		v = strings.ReplaceAll(v, "${CIRAK_DATA:?set CIRAK_DATA to the absolute path of the state tree}", data)
		v = strings.ReplaceAll(v, "${CIRAK_DATA}", data)
		v = strings.ReplaceAll(v, "${CIRAK_WORKSPACES_FILE:?set CIRAK_WORKSPACES_FILE to the path of your workspaces templates file on the host}", tpl)
		return strings.ReplaceAll(v, "${CIRAK_DATA:?}", data)
	}
	binds := func(files []string, service string) []string { // only the host-path mounts (the named volumes are not the question here)
		var out []string
		for _, f := range files {
			for _, v := range composeList(t, filepath.Join("..", "..", "deploy", "cirak-container", f), service, "volumes") {
				if v = subst(v); strings.HasPrefix(v, "/") {
					out = append(out, v)
				}
			}
		}
		return out
	}
	bridge := binds([]string{"compose.filtered.yaml", "compose.workspaces.yaml"}, "cirak")
	filter := binds([]string{"compose.filtered.yaml"}, "docker-filter")
	if !slices.Contains(bridge, data+":"+data) || !slices.Contains(filter, data+":"+data+":ro") {
		t.Fatalf("the compose files do not mount the state tree at its own path (cirak %v, filter %v)", bridge, filter)
	}
	run := func(user string, mounts []string, script string) (string, error) {
		args := []string{"run", "--rm", "--read-only", "--cap-drop", "ALL", "--security-opt", "no-new-privileges:true", "--user", user}
		for _, m := range mounts {
			args = append(args, "-v", m)
		}
		out, err := exec.Command("docker", append(args, "alpine:3.20", "sh", "-c", script)...).CombinedOutput()
		return string(out), err
	}
	if out, err := run("65532:65532", bridge, "mkdir "+data+"/ws_x && echo hello > "+data+"/ws_x/f && test -r /etc/cirak-templates/workspaces.json"); err != nil {
		t.Fatalf("the Bridge cannot write its state tree at %s or read the templates: %v\n%s", data, err, out)
	}
	if out, err := run("65533:65533", filter, "test -f "+data+"/ws_x/f && ! touch "+data+"/y 2>/dev/null"); err != nil {
		t.Errorf("the filter does not see the Bridge's file at the same path, or can write it: %v\n%s", err, out)
	}
	// and without the override's mount the Bridge has no such path (the flaw of the review): the same write fails
	if out, err := run("65532:65532", binds([]string{"compose.filtered.yaml"}, "cirak"), "mkdir "+data+"/ws_y"); err == nil {
		t.Errorf("the base file alone lets the Bridge write the state tree path (it should not: it has no such mount)\n%s", out)
	}
}
