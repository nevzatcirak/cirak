//go:build linux

package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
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
	ls := dockerCLI(t, "", "run", "--rm", "-v", vcfg+":/etc/cirak:ro", "-v", vst+":/var/lib/cirak:ro", "alpine:3.20", "sh", "-c", "stat -c '%a %u %n' /etc/cirak/config.json /etc/cirak/token /etc/cirak/tls.crt /etc/cirak/tls.key /var/lib/cirak/lock")
	want := map[string]string{"/etc/cirak/config.json": "640 65532", "/etc/cirak/token": "600 65532", "/etc/cirak/tls.crt": "640 65532", "/etc/cirak/tls.key": "600 65532", "/var/lib/cirak/lock": "700 65532"}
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
