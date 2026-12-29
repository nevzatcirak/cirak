package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// CLAUDE-LOGIN-3 (task #2468, ADR-038 A18 section 6 step 8): scripts/ops/claude-login-live.sh is the maintainer's live test L1. It runs as root, starts every container as the
// daemon's user on its own socket, and prints plain Turkish lines without a secret: never the sign-in link, the code, the status JSON or the credentials file. The stubs below
// stand in for docker, runuser, id and getent; the runuser stub calls the docker stub itself, so no real daemon is ever reached.

const liveScript = "../../scripts/ops/claude-login-live.sh"

const liveImage = "ghcr.io/example/ws@sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"

const liveDockerStub = `#!/bin/bash
a="$*"; printf '%s\n' "$a" >> "$STUB_DIR/docker.calls"
case "$a" in
  version*) echo 29.5.0 ;;
  "image inspect"*) ;;
  *"claude --version"*) echo "${STUB_CLAUDE_VERSION} (Claude Code)" ;;
  *" id -u") echo 1000 ;;
  "volume create"*|"volume inspect"*|"volume rm"*) ;;
  *"mkdir -p /v/claude && chown -R 1000:1000 /v && chmod 700 /v") ;;
  *"timeout 20 claude auth login"*) printf 'Open this link: https://claude.ai/oauth/authorize?code_challenge=SECRETXYZ123&state=SECRETSTATE\nPaste code here if prompted > '; exit 124 ;;
  *" test -e "*) [ "${STUB_CRED_LEFT:-no}" = yes ] ;;
  *"-it "*"claude auth login"*) ;;
  *"claude auth status"*) [ "${1:-}" = exec ] && exit 0; echo '{"loggedIn":true,"authMethod":"claude.ai","email":"SECRETMAIL@example.test","orgName":"SECRETORG","loginExpiresAt":"2027-01-20T10:00:00Z"}' ;;
  "run -d"*) echo 0123abcd ;;
  logs*) cat "$STUB_LOGS" ;;
  inspect*) echo "${STUB_RUNNING:-false}" ;;
  "rm -f"*) ;;
  *"opencode debug paths"*) echo "data /tmp/empty/.local/share/opencode" ;;
  *) echo "unexpected docker call: $a" >&2; exit 3 ;;
esac
`

const liveRunuserStub = `#!/bin/bash
printf '%s\n' "$*" >> "$STUB_DIR/runuser.calls"
[ "$1" = -u ] || exit 9
shift 2; [ "$1" = -- ] || exit 9; shift
while [ "$1" != docker ]; do shift; done; shift
exec "$STUB_DIR/bin/docker" "$@"
`

type liveHarness struct {
	t    *testing.T
	dir  string
	logs string
	env  []string
}

func newLiveHarness(t *testing.T) *liveHarness {
	t.Helper()
	if _, err := exec.LookPath("bash"); err != nil {
		t.Skip("bash not found")
	}
	dir := t.TempDir()
	bin := filepath.Join(dir, "bin")
	if err := os.Mkdir(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	stubs := map[string]string{
		"docker":  liveDockerStub,
		"runuser": liveRunuserStub,
		"id":      "#!/bin/bash\necho \"${STUB_UID:-0}\"\n",
		"getent":  "#!/bin/bash\n[ \"$2\" = cirak-ws ] && echo 'cirak-ws:x:990:990::/var/lib/cirak-ws:/usr/sbin/nologin'\n",
	}
	for n, s := range stubs {
		if err := os.WriteFile(filepath.Join(bin, n), []byte(s), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	h := &liveHarness{t: t, dir: dir, logs: filepath.Join(dir, "logs")}
	h.env = []string{"LL_PATH=" + bin + ":/usr/bin:/bin", "STUB_DIR=" + dir, "STUB_LOGS=" + h.logs, "IMAGE=" + liveImage, "STUB_CLAUDE_VERSION=2.1.320",
		"SOCK=/run/test-ws-sock/docker.sock"}
	return h
}

func (h *liveHarness) run(stdin string, extra []string, args ...string) (string, error) {
	h.t.Helper()
	cmd := exec.Command("bash", append([]string{liveScript}, args...)...)
	cmd.Env = append(append([]string{"PATH=/usr/bin:/bin"}, h.env...), extra...)
	cmd.Stdin = strings.NewReader(stdin)
	b, err := cmd.CombinedOutput()
	return string(b), err
}

func (h *liveHarness) calls(name string) string {
	b, _ := os.ReadFile(filepath.Join(h.dir, name+".calls"))
	return string(b)
}

func TestClaudeLoginLiveRefusesWithoutRootOrAPinnedImage(t *testing.T) {
	h := newLiveHarness(t)
	if out, err := h.run("", []string{"STUB_UID=1000"}, "check"); err == nil || !strings.Contains(out, "DUR    root olarak çalıştırın") {
		t.Errorf("not root: err=%v\n%s", err, out)
	}
	if out, err := h.run("", []string{"IMAGE=ghcr.io/example/ws:latest"}, "check"); err == nil || !strings.Contains(out, "digest ile sabitlenmemiş") {
		t.Errorf("a tag, not a digest: err=%v\n%s", err, out)
	}
	if out, err := h.run("", []string{"STUB_CLAUDE_VERSION=2.1.300"}, "check"); err == nil || !strings.Contains(out, "en az 2.1.318 gerekli") {
		t.Errorf("claude older than loginExpiresAt: err=%v\n%s", err, out)
	}
	if out, err := h.run("", nil, "check"); err != nil || !strings.Contains(out, "tamam  imajdaki claude 2.1.320 (en az 2.1.318)") {
		t.Errorf("a good check: err=%v\n%s", err, out)
	}
	if out, err := h.run("", nil, "nope"); err == nil || !strings.Contains(out, "bilinmeyen komut") {
		t.Errorf("an unknown command: err=%v\n%s", err, out)
	}
}

func TestClaudeLoginLiveSignInSaysWhatItSawAndNoSecret(t *testing.T) {
	h := newLiveHarness(t)
	out, err := h.run("", nil, "signin")
	if err != nil {
		t.Fatalf("signin: %v\n%s", err, out)
	}
	for _, w := range []string{"bağlantı yazdı: evet", "kod istemi yazdı: evet", "çıkış kodu: 124", "tamam  yarım kalan giriş dosya bırakmadı",
		"claude auth status çıkış kodu: 0", "authMethod: claude.ai", "loginExpiresAt: var (2027-01-20)", "tamam  test volume'u hazır: cirak-login-l1test"} {
		if !strings.Contains(out, w) {
			t.Errorf("signin does not say %q\n%s", w, out)
		}
	}
	for _, bad := range []string{"SECRET", "https://", "code_challenge", "email", "orgName"} {
		if strings.Contains(out, bad) {
			t.Errorf("signin printed %q\n%s", bad, out)
		}
	}
	d := h.calls("docker")
	if strings.Contains(d, "--console") || !strings.Contains(d, "-v cirak-login-l1test:/home/ws/.cirak-login -e CLAUDE_CONFIG_DIR=/home/ws/.cirak-login/claude -it "+liveImage+" claude auth login") {
		t.Errorf("the sign-in with a terminal is not the plain claude auth login on the volume:\n%s", d)
	}
	for _, l := range strings.Split(strings.TrimSpace(h.calls("runuser")), "\n") {
		if !strings.HasPrefix(l, "-u cirak-ws -- env -i HOME=/var/lib/cirak-ws PATH=/usr/bin:/bin DOCKER_HOST=unix:///run/test-ws-sock/docker.sock docker ") {
			t.Errorf("a docker call not made by the daemon's user on its socket: %q", l)
		}
	}
	if n := strings.Count(h.calls("runuser"), "\n"); n != strings.Count(d, "\n") || n == 0 {
		t.Errorf("docker was called %d times outside runuser", strings.Count(d, "\n")-n)
	}
	out, _ = h.run("", []string{"STUB_CRED_LEFT=yes"}, "signin")
	if !strings.Contains(out, "uyarı  yarım kalan giriş bir dosya bıraktı") {
		t.Errorf("a file left by a cancelled sign-in is not said:\n%s", out)
	}
}

func TestClaudeLoginLiveStatusGivesTheVerdict(t *testing.T) {
	h := newLiveHarness(t)
	good := "2026-12-30T10:00:00 exit=0 inode=11 mtime=1\n2026-12-30T10:01:00 exit=0 inode=11 mtime=1\n2026-12-30T10:02:00 exit=0 inode=12 mtime=2\nbitti\n"
	bad := "2026-12-30T10:00:00 exit=0 inode=11 mtime=1\n2026-12-30T10:01:00 exit=0 inode=12 mtime=2\n2026-12-30T10:02:00 exit=1 inode=12 mtime=2\n2026-12-30T10:03:00 exit=1 inode=12 mtime=2\n"
	for _, tc := range []struct {
		logs, running string
		want          []string
	}{
		{good, "false", []string{"cirak-l1-a: çağrı 3, başarısız 0, çalışıyor: hayır", "SONUÇ: GEÇTİ"}},
		{good, "true", []string{"çalışıyor: evet", "SONUÇ: SÜRÜYOR"}},
		{bad, "false", []string{"başarısız 2", "ilk başarısız dakika ve çevresi:", "    2026-12-30T10:02:00 exit=1 inode=12 mtime=2", "    2026-12-30T10:01:00 exit=0 inode=12 mtime=2", "SONUÇ: KALDI", "DQ-L-5"}},
	} {
		if err := os.WriteFile(h.logs, []byte(tc.logs), 0o600); err != nil {
			t.Fatal(err)
		}
		out, err := h.run("", []string{"STUB_RUNNING=" + tc.running}, "status")
		if err != nil {
			t.Fatalf("status: %v\n%s", err, out)
		}
		for _, w := range tc.want {
			if !strings.Contains(out, w) {
				t.Errorf("status (running=%s) does not say %q\n%s", tc.running, w, out)
			}
		}
	}
}

func TestClaudeLoginLiveRunAndCleanKeepTheVolumeUnlessItsNameIsTyped(t *testing.T) {
	h := newLiveHarness(t)
	if out, err := h.run("", nil, "run", "0"); err == nil || !strings.Contains(out, "saat 1 ile 999 arasında") {
		t.Errorf("zero hours: err=%v\n%s", err, out)
	}
	out, err := h.run("", nil, "run", "2")
	if err != nil || !strings.Contains(out, "tamam  cirak-l1-b başladı (2 saat, dakikada bir çağrı)") {
		t.Fatalf("run: %v\n%s", err, out)
	}
	d := h.calls("docker")
	if !strings.Contains(d, "stat -c 'inode=%i mtime=%Y' /home/ws/.cirak-login/claude/.credentials.json") || strings.Contains(d, "cat ") {
		t.Errorf("the loop does not note the inode and time only:\n%s", d)
	}
	out, _ = h.run("\n", nil, "clean")
	if !strings.Contains(out, "cirak-login-l1test korundu") || strings.Contains(h.calls("docker"), "volume rm") {
		t.Errorf("the volume went without its name typed:\n%s", out)
	}
	out, _ = h.run("cirak-login-l1test\n", nil, "clean")
	if !strings.Contains(out, "tamam  cirak-login-l1test silindi") || !strings.Contains(h.calls("docker"), "volume rm cirak-login-l1test") {
		t.Errorf("the typed name did not remove the volume:\n%s", out)
	}
	out, err = h.run("", nil, "paths")
	if err != nil || !strings.Contains(out, "data /tmp/empty/.local/share/opencode") || !strings.Contains(h.calls("docker"), "--network none -e HOME=/tmp/empty") {
		t.Errorf("paths: %v\n%s", err, out)
	}
}

func TestClaudeLoginLiveScriptNeverPrintsWhatItReads(t *testing.T) {
	b, err := os.ReadFile(liveScript)
	if err != nil {
		t.Fatal(err)
	}
	s := string(b)
	for _, bad := range []string{"--console", `say "$out`, `say "$js`, `echo "$out`, `echo "$js`, "cat $CRED", "/var/run/docker.sock", "set -x"} {
		if strings.Contains(s, bad) {
			t.Errorf("the script holds %q", bad)
		}
	}
	if out, err := exec.Command("bash", "-n", liveScript).CombinedOutput(); err != nil {
		t.Errorf("bash -n: %v %s", err, out)
	}
}
