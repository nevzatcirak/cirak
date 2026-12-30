//go:build linux

package main

import (
	"net/http"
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

// DOCKER-4 (task #2569, ADR-038 A17 4.1): the image of the first install way is BUILT here, from the Containerfile as it stands, against a release that exists, and nothing is published (no
// push but to a throwaway registry on 127.0.0.1, which is where the two bases get the digests the Containerfile insists on). The release is downloaded and VERIFIED inside the build exactly as
// it is for a published image: the sha256 of the archive against checksums.txt, and the cosign bundle against the identity of the release workflow for that tag. Then the image is looked at:
// the numeric non-root user, the entrypoint and command, the labels, the variable that makes `cirak upgrade` say what to do instead, no secret in its environment, and the verified binary
// answers. A base that is not pinned by digest must stop the build (the second half). Like every REAL-DOCKER test it runs only on a GitHub-hosted runner.
func TestRealDockerTheImageIsBuiltFromAReleaseVerifiedAndNothingIsPublished(t *testing.T) {
	realDockerSocket(t)
	const reg, rel = "127.0.0.1:5001", "v0.1.0-rc.27" // a published, signed release (the test needs one that exists; it is not a claim about which is current)
	dockerQuiet("rm", "-f", "cirak-rd-image-registry")
	dockerCLI(t, "", "run", "-d", "--name", "cirak-rd-image-registry", "-p", reg+":5000", "registry:2")
	t.Cleanup(func() { dockerQuiet("rm", "-f", "cirak-rd-image-registry") })
	for i := 0; i < 60; i++ {
		if r, err := http.Get("http://" + reg + "/v2/"); err == nil {
			_ = r.Body.Close()
			break
		}
		time.Sleep(500 * time.Millisecond)
	}
	tmp := t.TempDir()
	fetchDir := filepath.Join(tmp, "fetch")
	if err := os.Mkdir(fetchDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(fetchDir, "Dockerfile"), []byte("FROM alpine:3.20\nRUN apk add --no-cache curl tar grep coreutils\n"+cosignInstall), 0o644); err != nil {
		t.Fatal(err)
	}
	push := func(ref string) string {
		out := dockerCLI(t, "", "push", ref)
		m := digestLine.FindStringSubmatch(out)
		if m == nil {
			t.Fatalf("no digest in the push of %s:\n%s", ref, out)
		}
		t.Cleanup(func() { dockerQuiet("rmi", "-f", ref) })
		return ref[:strings.LastIndex(ref, ":")] + "@" + m[1]
	}
	dockerCLI(t, "", "pull", "-q", "alpine:3.20")
	dockerCLI(t, "", "build", "-q", "-t", reg+"/cirak-fetch:t", fetchDir)
	fetch := push(reg + "/cirak-fetch:t")
	dockerCLI(t, "", "tag", "alpine:3.20", reg+"/cirak-runtime:t")
	runtime := push(reg + "/cirak-runtime:t")
	const img = "cirak-rd-image:t"
	t.Cleanup(func() { dockerQuiet("rmi", "-f", img) })
	ctx := filepath.Join("..", "..", "deploy", "cirak-container")
	dockerCLI(t, "", "build", "--progress=plain", "-f", filepath.Join(ctx, "Containerfile"), "--build-arg", "FETCH_IMAGE="+fetch, "--build-arg", "RUNTIME_IMAGE="+runtime, "--build-arg", "CIRAK_VERSION="+rel, "-t", img, ctx)
	insp := dockerCLI(t, "", "inspect", "--format", "{{.Config.User}}|{{json .Config.Entrypoint}}|{{json .Config.Cmd}}|{{index .Config.Labels \"org.opencontainers.image.version\"}}|{{index .Config.Labels \"org.opencontainers.image.source\"}}|{{json .Config.Env}}", img)
	f := strings.SplitN(strings.TrimSpace(insp), "|", 6)
	if len(f) != 6 || f[0] != "65532:65532" || f[1] != `["/usr/local/bin/cirak"]` || f[2] != `["serve"]` || f[3] != rel || f[4] != "https://github.com/nevzatcirak/cirak" || !strings.Contains(f[5], "CIRAK_IN_CONTAINER=1") {
		t.Errorf("the image's configuration: %q", insp)
	}
	for _, secret := range []string{"TOKEN", "PASSWORD", "SECRET", "KEY"} {
		if len(f) == 6 && strings.Contains(strings.ToUpper(strings.ReplaceAll(f[5], "PATH=", "")), secret) {
			t.Errorf("the environment of the image mentions %s: %s", secret, f[5])
		}
	}
	if out := dockerCLI(t, "", "run", "--rm", "--read-only", "--cap-drop", "ALL", img, "version"); strings.TrimSpace(out) == "" || !strings.Contains(out, "0.1.0") {
		t.Errorf("the verified binary did not answer its version: %q", out)
	}
	// DOCKER-6: the image has git (the Bridge clones in its own container), with the helper that clones over https, and it runs closed
	if out := dockerCLI(t, "", "run", "--rm", "--read-only", "--cap-drop", "ALL", "--user", "65532:65532", "--entrypoint", "git", img, "--version"); !strings.HasPrefix(strings.TrimSpace(out), "git version ") {
		t.Errorf("git in the image: %q", out)
	}
	dockerCLI(t, "", "run", "--rm", "--entrypoint", "/bin/sh", img, "-c", "test -x /usr/libexec/git-core/git-remote-https") // exit 0 or the test stops
	// a base that is not pinned by digest stops the build before anything is downloaded
	cmd := exec.Command("docker", "build", "-q", "-f", filepath.Join(ctx, "Containerfile"), "--build-arg", "FETCH_IMAGE=alpine:3.20", "--build-arg", "RUNTIME_IMAGE="+runtime, "--build-arg", "CIRAK_VERSION="+rel, "-t", "cirak-rd-image-bad:t", ctx)
	if out, err := cmd.CombinedOutput(); err == nil || !strings.Contains(string(out), "pinned by digest") {
		dockerQuiet("rmi", "-f", "cirak-rd-image-bad:t")
		t.Errorf("a base pinned by a tag was accepted (%v):\n%s", err, out)
	}
}

// DOCKER-4 (task #2569, ADR-038 A17 4.1): the README's Docker section, TRIED as written. The three command lines are taken out of the README itself and run in an empty directory, with two
// substitutions only: the address they download from (the repository's own files instead of GitHub) and, because the second line opens an editor, the person's EDITOR, which here fills in the
// values only a person knows (the image, the address, the name). The image is the one this tree builds (the release image is not published), pushed to a throwaway registry on 127.0.0.1
// for its digest. The test then waits for Cirak to be healthy (the pinned TLS handshake of `container-health`) and checks the first start's log. Like every REAL-DOCKER test it runs
// only on a GitHub-hosted runner.
func TestRealDockerTheReadmesDockerStepsStartCirakAsWritten(t *testing.T) {
	realDockerSocket(t)
	const reg, project = "127.0.0.1:5002", "cirak-rd-readme"
	root, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(filepath.Join(root, "README.md"))
	if err != nil {
		t.Fatal(err)
	}
	sec := string(raw)
	sec = sec[strings.Index(sec, "## Install with Docker (experimental)"):]
	sec = sec[strings.Index(sec, "```sh\n")+len("```sh\n"):]
	sec = sec[:strings.Index(sec, "```")]
	var lines []string
	for _, l := range strings.Split(strings.TrimSpace(sec), "\n") {
		if strings.TrimSpace(l) != "" {
			lines = append(lines, l)
		}
	}
	if len(lines) != 3 {
		t.Fatalf("the README's block has %d lines, want 3:\n%s", len(lines), sec)
	}
	// the image of this tree, by digest
	tmp := t.TempDir()
	goStatic(t, filepath.Join(tmp, "cirak"), "github.com/nevzatcirak/cirak/cmd/cirak")
	df := "FROM alpine:3.20\nCOPY cirak /usr/local/bin/cirak\nRUN chmod 0555 /usr/local/bin/cirak && mkdir -p /etc/cirak /etc/cirak-token /var/lib/cirak /run/cirak-filter /run/cirak-console /var/lib/cirak-console && chown 65532:65532 /etc/cirak /etc/cirak-token /var/lib/cirak /run/cirak-console /var/lib/cirak-console && chmod 0700 /run/cirak-console /etc/cirak-token && chown 65533:65533 /run/cirak-filter && chmod 0750 /run/cirak-filter\nUSER 65532:65532\nENV CIRAK_IN_CONTAINER=1\nENTRYPOINT [\"/usr/local/bin/cirak\"]\nCMD [\"serve\"]\n"
	if err := os.WriteFile(filepath.Join(tmp, "Dockerfile"), []byte(df), 0o644); err != nil {
		t.Fatal(err)
	}
	dockerQuiet("rm", "-f", "cirak-rd-readme-registry")
	dockerCLI(t, "", "run", "-d", "--name", "cirak-rd-readme-registry", "-p", reg+":5000", "registry:2")
	t.Cleanup(func() { dockerQuiet("rm", "-f", "cirak-rd-readme-registry") })
	for i := 0; i < 60; i++ {
		if r, err := http.Get("http://" + reg + "/v2/"); err == nil {
			_ = r.Body.Close()
			break
		}
		time.Sleep(500 * time.Millisecond)
	}
	dockerCLI(t, "", "pull", "-q", "alpine:3.20")
	ref := reg + "/cirak-readme:t"
	dockerCLI(t, "", "build", "-q", "-t", ref, tmp)
	m := digestLine.FindStringSubmatch(dockerCLI(t, "", "push", ref))
	if m == nil {
		t.Fatal("no digest in the push")
	}
	t.Cleanup(func() { dockerQuiet("rmi", "-f", ref) })
	image := reg + "/cirak-readme@" + m[1]

	// what a person types into the editor
	work, data, sock := t.TempDir(), t.TempDir(), t.TempDir()
	for _, d := range []string{data, sock} {
		_ = os.Chmod(d, 0o755)
	}
	editor := filepath.Join(work, "editor.sh")
	script := "#!/bin/sh\nset -eu\nf=\"$1\"\nsed -i -e 's|^CIRAK_IMAGE=.*|CIRAK_IMAGE=" + image + "|' -e 's|^CIRAK_DATA=.*|CIRAK_DATA=" + data + "|' -e 's|^CIRAK_WS_SOCKET_DIR=.*|CIRAK_WS_SOCKET_DIR=" + sock +
		"|' -e 's|^CIRAK_SUBNET=.*|CIRAK_SUBNET=10.31.0.0/24|' -e 's|^CIRAK_IP=.*|CIRAK_IP=10.31.0.2|' -e 's|^CIRAK_LISTEN=.*|CIRAK_LISTEN=10.31.0.2:8443|' -e 's|^CIRAK_CONSOLE_IP=.*|CIRAK_CONSOLE_IP=10.31.0.3|' -e 's|^CIRAK_CONSOLE_PORT=.*|CIRAK_CONSOLE_PORT=18444|' -e 's|^CIRAK_REMOTE_ALLOW=.*|CIRAK_REMOTE_ALLOW=nevzatcirak|' \"$f\"\n"
	if err := os.WriteFile(editor, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	env := append(os.Environ(), "EDITOR="+editor, "COMPOSE_PROJECT_NAME="+project)
	sandbox := filepath.Join(work, "cirak")
	if err := os.Mkdir(sandbox, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		c := exec.Command("docker", "compose", "-f", "compose.filtered.yaml", "down", "-v", "--remove-orphans")
		c.Dir, c.Env = sandbox, env
		_, _ = c.CombinedOutput()
	})
	for i, l := range lines {
		l = strings.ReplaceAll(l, "https://raw.githubusercontent.com/nevzatcirak/cirak/main/", "file://"+root+"/")
		c := exec.Command("sh", "-c", l)
		c.Dir, c.Env = sandbox, env
		if out, err := c.CombinedOutput(); err != nil {
			t.Fatalf("line %d of the README's block failed: %q\n%v\n%s", i+1, l, err, out)
		}
	}
	healthy := false
	var last string
	for i := 0; i < 40 && !healthy; i++ {
		out, _ := exec.Command("docker", "inspect", "--format", "{{.State.Status}} {{if .State.Health}}{{.State.Health.Status}}{{end}}", project+"-cirak-1").CombinedOutput()
		last = strings.TrimSpace(string(out))
		healthy = last == "running healthy"
		if !healthy {
			time.Sleep(3 * time.Second)
		}
	}
	logs := func(svc string) string {
		c := exec.Command("docker", "compose", "-f", "compose.filtered.yaml", "logs", "--no-color", svc)
		c.Dir, c.Env = sandbox, env
		o, _ := c.CombinedOutput()
		return string(o)
	}
	if !healthy {
		t.Fatalf("Cirak is not healthy after the README's steps (%s)\ncirak:\n%s\ncirak-init:\n%s\ndocker-filter:\n%s", last, logs("cirak"), logs("cirak-init"), logs("docker-filter"))
	}
	if il := logs("cirak-init"); !strings.Contains(il, "first start done") || !strings.Contains(il, "docker compose exec cirak cirak connect") {
		t.Errorf("the first start's log does not say what the README says it does:\n%s", il)
	}
	// DOCKER-6: the console is up beside the Bridge, on the loopback, and prints its one-time setup code in its own log
	var cl string
	for i := 0; i < 20; i++ {
		if cl = logs("cirak-console"); strings.Contains(cl, "setup code: ") && strings.Contains(cl, "console gate listening") {
			break
		}
		time.Sleep(3 * time.Second)
	}
	if !strings.Contains(cl, "setup code: ") || !strings.Contains(cl, "console gate listening") {
		t.Errorf("the console did not start after the README's steps:\n%s", cl)
	}
	if pc := exec.Command("docker", "compose", "-f", "compose.filtered.yaml", "port", "cirak-console", "8444"); true {
		pc.Dir, pc.Env = sandbox, env
		if out, err := pc.CombinedOutput(); err != nil || !strings.HasPrefix(strings.TrimSpace(string(out)), "127.0.0.1:") {
			t.Errorf("the console is not published on 127.0.0.1 only: %v %q", err, out)
		}
	}
}

// cosignInstall adds cosign 3 to the fetch image, by version and by sha256 (Alpine's own cosign is older and cannot read the release's bundle: "bundle does not contain cert for verification").
// The fetch image of a real publication must have a cosign of 3 or later too: the workflow text and the Containerfile say so.
const cosignInstall = "RUN set -eu; case \"$(uname -m)\" in x86_64) f=cosign-linux-amd64; h=51c91de4d1a42872db0067b48518175e8cb08f6c1d53c21bdc8cb1c552f53afe;; aarch64) f=cosign-linux-arm64; h=c84ae4e7cf6e53144927a255cc74f160d737d916332d2e78eec681ec33b90977;; *) exit 1;; esac; " +
	"curl --proto '=https' --tlsv1.2 -fsSL -o /usr/local/bin/cosign https://github.com/sigstore/cosign/releases/download/v3.1.7/$f; echo \"$h  /usr/local/bin/cosign\" | sha256sum -c -; chmod 0755 /usr/local/bin/cosign\n"
