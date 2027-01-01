package releasecheck

import (
	"bytes"
	"crypto/sha256"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"
)

// MOVE-PLAN (#3149, D258): scripts/ops/move-check.sh reads what stands in the way of putting Cirak in Docker beside a Cirak that runs on the host, and changes nothing. These tests run it against a
// FAKE host: a temporary tree for the files it reads, and stubs for the commands it calls. Mutating tools are stubs that only write down that they were called; a run that calls one fails.

const secretWord = "TOPSECRETWORD"

type mc struct {
	t    *testing.T
	root string // the fake host
	bin  string // the stubs
	log  string
	data string
	args []string
	env  []string
}

func newMC(t *testing.T) *mc {
	t.Helper()
	root := t.TempDir()
	m := &mc{t: t, root: root, bin: filepath.Join(root, "bin"), log: filepath.Join(root, "calls.log"), data: filepath.Join(root, "var-lib-cirak-data")}
	for _, d := range []string{m.bin, filepath.Join(root, "tmpfiles.d"), filepath.Join(root, "home", ".config", "opencode")} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	// a clean host: plenty of memory and disk, ARM64 is the one difference that is a note, nothing listens on the console's port, no network of the subnet
	m.file("meminfo", "MemTotal:       16000000 kB\nMemAvailable:   12000000 kB\n")
	m.file("subuid", "alice:100000:65536\nbob:165536:65536\n")
	m.file("passwd", "root:x:0:0:root:/root:/bin/bash\nalice:x:1000:1000::/home/alice:/bin/bash\n")
	m.file("ss.out", "LISTEN 0 4096 0.0.0.0:22 0.0.0.0:*\nLISTEN 0 4096 0.0.0.0:443 0.0.0.0:*\nLISTEN 0 4096 0.0.0.0:80 0.0.0.0:*\n")
	m.file("route.out", "default via 192.168.1.1 dev eth0\n192.168.1.0/24 dev eth0 proto kernel scope link src 192.168.1.20\n172.17.0.0/16 dev docker0 proto kernel scope link src 172.17.0.1\n")
	m.file("addr.out", "2: eth0    inet 192.168.1.20/24 brd 192.168.1.255 scope global eth0\n3: docker0    inet 172.17.0.1/16 brd 172.17.255.255 scope global docker0\n")
	m.file("docker.version", "27.3.1\n")
	m.file("docker.nets", "172.17.0.0/16\n172.18.0.0/16\n")
	m.file("arch", "x86_64\n")
	m.file("df.root", "80000000\n") // KiB available: about 76 GiB
	m.file("df.data", "80000000\n")
	m.file("sysctl.out", "0\n")
	m.file(filepath.Join("home", ".config", "opencode", "auth.json"), `{"token":"`+secretWord+`"}`)
	m.stubs()
	m.args = []string{"--data", m.data}
	m.env = []string{"CIRAK_MOVE_CHECK_TEST=1", "CIRAK_MOVE_CHECK_PATH=" + m.bin, "CIRAK_MOVE_CHECK_MEMINFO=" + m.p("meminfo"), "CIRAK_MOVE_CHECK_SUBUID=" + m.p("subuid"),
		"CIRAK_MOVE_CHECK_TMPFILESD=" + m.p("tmpfiles.d"), "CIRAK_MOVE_CHECK_SOCKDIR=" + m.p("sock"), "CIRAK_MOVE_CHECK_PROFILE=" + m.p("usr.bin.rootlesskit"),
		"CIRAK_MOVE_CHECK_FAKE=" + root, "HOME=" + filepath.Join(root, "home")}
	return m
}

func (m *mc) p(name string) string { return filepath.Join(m.root, name) }

func (m *mc) file(name, content string) {
	m.t.Helper()
	p := m.p(name)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		m.t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		m.t.Fatal(err)
	}
}

func (m *mc) stub(name, body string) {
	m.t.Helper()
	if err := os.WriteFile(filepath.Join(m.bin, name), []byte("#!/bin/sh\necho \""+name+" $*\" >> \"$CIRAK_MOVE_CHECK_FAKE/calls.log\"\n"+body+"\n"), 0o755); err != nil {
		m.t.Fatal(err)
	}
}

// stubs: the READ commands answer from the fake tree; every tool that would change something only writes down that it was called
func (m *mc) stubs() {
	m.stub("ss", `cat "$CIRAK_MOVE_CHECK_FAKE/ss.out"`)
	m.stub("ip", `case "$*" in *route*) cat "$CIRAK_MOVE_CHECK_FAKE/route.out" ;; *addr*) cat "$CIRAK_MOVE_CHECK_FAKE/addr.out" ;; esac`)
	m.stub("uname", `cat "$CIRAK_MOVE_CHECK_FAKE/arch"`)
	m.stub("getent", `grep "^$2:" "$CIRAK_MOVE_CHECK_FAKE/passwd" || exit 2`)
	m.stub("df", `for last; do :; done; if [ "$last" = / ]; then f=df.root; else f=df.data; fi; printf 'Filesystem 1024-blocks Used Available Capacity Mounted on\nfake 100000000 1 %s 1%% /\n' "$(cat "$CIRAK_MOVE_CHECK_FAKE/$f")"`)
	m.stub("sysctl", `[ -f "$CIRAK_MOVE_CHECK_FAKE/sysctl.out" ] && cat "$CIRAK_MOVE_CHECK_FAKE/sysctl.out" || exit 1`)
	m.stub("docker", `case "$1 $2" in
"version --format"|"version -f") cat "$CIRAK_MOVE_CHECK_FAKE/docker.version" ;;
"compose version") [ ! -f "$CIRAK_MOVE_CHECK_FAKE/docker.nocompose" ] || exit 1; echo "Docker Compose version v2.29.0" ;;
"network ls") echo abc; echo def ;;
"network inspect") cat "$CIRAK_MOVE_CHECK_FAKE/docker.nets" ;;
*) echo "docker: a verb that is not read-only: $*" >&2; exit 99 ;;
esac`)
	for _, n := range []string{"sudo", "setfacl", "systemctl", "loginctl", "useradd", "usermod", "apparmor_parser", "rm", "mv", "cp", "chmod", "chown", "mkdir", "tee", "touch", "install", "ln", "mktemp", "dd", "kill", "tar"} {
		m.stub(n, "exit 0")
	}
}

func (m *mc) run(extra ...string) (int, string) {
	m.t.Helper()
	before := m.tree()
	cmd := exec.Command("bash", append([]string{repoFile(m.t, "scripts/ops/move-check.sh")}, append(m.args, extra...)...)...)
	cmd.Env = append([]string{"PATH=" + os.Getenv("PATH")}, m.env...)
	cmd.Dir = m.root
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	err := cmd.Run()
	code := 0
	if ee, ok := err.(*exec.ExitError); ok {
		code = ee.ExitCode()
	} else if err != nil {
		m.t.Fatalf("run: %v", err)
	}
	if after := m.tree(); after != before {
		m.t.Errorf("the fake host changed while the script ran (it must only read):\nbefore %s\nafter  %s", before, after)
	}
	return code, out.String()
}

// tree is a hash of every file's path and content in the fake host, except the call log (the only thing that may change)
func (m *mc) tree() string {
	h := sha256.New()
	var names []string
	_ = filepath.WalkDir(m.root, func(p string, d fs.DirEntry, err error) error {
		if err != nil || p == m.log {
			return nil
		}
		names = append(names, p)
		return nil
	})
	sort.Strings(names)
	for _, p := range names {
		fmt.Fprintln(h, p)
		if b, err := os.ReadFile(p); err == nil {
			h.Write(b)
		}
	}
	return fmt.Sprintf("%x", h.Sum(nil))[:16]
}

func (m *mc) calls() string { b, _ := os.ReadFile(m.log); return string(b) }

func repoFile(t *testing.T, rel string) string {
	t.Helper()
	p, err := filepath.Abs(filepath.Join("..", "..", rel))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(p); err != nil {
		t.Fatalf("%s: %v", rel, err)
	}
	return p
}

func has(out, state, point string) bool {
	return regexp.MustCompile(`(?m)^` + state + `\s+` + point + `:`).MatchString(out)
}

func TestTheMoveCheckScriptExistsAndPassesTheShellsSyntaxCheck(t *testing.T) {
	p := repoFile(t, "scripts/ops/move-check.sh")
	if out, err := exec.Command("bash", "-n", p).CombinedOutput(); err != nil {
		t.Fatalf("bash -n: %v\n%s", err, out)
	}
	b, _ := os.ReadFile(p)
	if !strings.HasPrefix(string(b), "#!/usr/bin/env bash") {
		t.Error("no bash shebang")
	}
}

var points = []string{"socket-dir", "tmpfiles", "ports", "names", "subids", "apparmor", "memory", "disk", "network", "arch", "tools"}

func TestACleanHostFitsEveryPointAndNothingIsChanged(t *testing.T) {
	m := newMC(t)
	code, out := m.run()
	if code != 0 {
		t.Fatalf("exit %d:\n%s", code, out)
	}
	for _, p := range points {
		if !has(out, "fits", p) {
			t.Errorf("point %s does not say fits:\n%s", p, out)
		}
	}
	if !strings.Contains(out, "0 blocked") || strings.Contains(out, "BLOCKED") {
		t.Errorf("the summary:\n%s", out)
	}
	// only read commands ran: no tool that changes anything, and docker only by read verbs
	for _, l := range strings.Split(m.calls(), "\n") {
		f := strings.Fields(l)
		if len(f) == 0 {
			continue
		}
		switch f[0] {
		case "ss", "ip", "uname", "getent", "df", "sysctl":
		case "docker":
			if len(f) < 3 || !(f[1] == "version" || f[1] == "network" && (f[2] == "ls" || f[2] == "inspect") || f[1] == "compose" && f[2] == "version") {
				t.Errorf("docker was called with a verb that may change something: %q", l)
			}
		default:
			t.Errorf("a command that may change something was called: %q", l)
		}
	}
}

func TestEachCollisionIsBlockedByItsPointAndTheExitSaysSo(t *testing.T) {
	for _, c := range []struct {
		name, point string
		prepare     func(m *mc)
	}{
		{"a daemon's socket is in the socket directory", "socket-dir", func(m *mc) {
			_ = os.MkdirAll(m.p("sock"), 0o755)
			m.file("sock/docker.sock", "") // a regular file stands for the socket: the script looks for the name
			m.env = append(m.env, "CIRAK_MOVE_CHECK_SOCKTEST=file")
		}},
		{"another tmpfiles entry names the socket directory", "tmpfiles", func(m *mc) {
			m.file("tmpfiles.d/cirak-ws-sock.conf", "d "+m.p("sock")+" 0700 olduser olduser -\n")
		}},
		{"the console's port is taken", "ports", func(m *mc) {
			m.file("ss.out", "LISTEN 0 4096 127.0.0.1:8444 0.0.0.0:*\n")
		}},
		{"the console's port is taken on every address", "ports", func(m *mc) {
			m.file("ss.out", "LISTEN 0 4096 *:8444 *:*\n")
		}},
		{"the daemon user is a system account", "names", func(m *mc) {
			m.file("passwd", "root:x:0:0:root:/root:/bin/bash\ncirakws:x:110:110::/var/lib/cirakws:/bin/false\n")
		}},
		{"the state tree has something in it", "names", func(m *mc) {
			m.file("var-lib-cirak-data/keep", "x")
		}},
		{"the parts directory has something in it", "names", func(m *mc) {
			m.file("var-lib-cirak-data-parts/apps/keep", "x")
		}},
		{"no room for one more range of subordinate ids", "subids", func(m *mc) {
			m.file("subuid", "alice:4294901760:65536\n")
		}},
		{"too little memory", "memory", func(m *mc) {
			m.file("meminfo", "MemTotal:       4000000 kB\nMemAvailable:   1000000 kB\n")
		}},
		{"too little disk where the state tree goes", "disk", func(m *mc) { m.file("df.data", "1000000\n") }},
		{"too little disk on the root", "disk", func(m *mc) { m.file("df.root", "1000000\n") }},
		{"a docker network holds the subnet", "network", func(m *mc) { m.file("docker.nets", "172.17.0.0/16\n10.30.0.0/16\n") }},
		{"a wider docker network (a Swarm's) holds the subnet", "network", func(m *mc) { m.file("docker.nets", "10.0.0.0/8\n") }},
		{"a docker network inside the subnet", "network", func(m *mc) { m.file("docker.nets", "10.30.0.128/25\n") }},
		{"a route holds the subnet", "network", func(m *mc) { m.file("route.out", "10.30.0.0/24 dev br0 proto kernel scope link src 10.30.0.1\n") }},
		{"an address of the host is inside the subnet", "network", func(m *mc) { m.file("addr.out", "5: br0    inet 10.30.0.9/24 brd 10.30.0.255 scope global br0\n") }},
		{"the docker engine is older than 26", "tools", func(m *mc) { m.file("docker.version", "25.0.5\n") }},
		{"there is no docker compose", "tools", func(m *mc) { m.file("docker.nocompose", "x") }},
		{"there is no sudo", "tools", func(m *mc) { _ = os.Remove(filepath.Join(m.bin, "sudo")) }},
		{"there is no setfacl", "tools", func(m *mc) { _ = os.Remove(filepath.Join(m.bin, "setfacl")) }},
	} {
		m := newMC(t)
		c.prepare(m)
		code, out := m.run()
		if code != 1 || !has(out, "BLOCKED", c.point) {
			t.Errorf("%s: exit %d, want 1 with %s BLOCKED:\n%s", c.name, code, c.point, out)
		}
		for _, p := range points {
			if p != c.point && has(out, "BLOCKED", p) {
				t.Errorf("%s: %s is blocked too:\n%s", c.name, p, out)
			}
		}
	}
}

func TestAnExistingSocketDirectoryWithoutASocketIsANoteAndTheSameDirectoryIsNamedByOwner(t *testing.T) {
	m := newMC(t)
	if err := os.MkdirAll(m.p("sock"), 0o750); err != nil {
		t.Fatal(err)
	}
	code, out := m.run()
	if code != 0 || !has(out, "note", "socket-dir") {
		t.Errorf("a left-over directory is a note, not a block: exit %d\n%s", code, out)
	}
}

func TestArm64IsANoteThatNamesWhatWasNeverSeenThereAndX86IsNot(t *testing.T) {
	m := newMC(t)
	m.file("arch", "aarch64\n")
	code, out := m.run()
	if code != 0 || !has(out, "note", "arch") || !strings.Contains(out, "ARM64") || !strings.Contains(out, "never been seen") {
		t.Errorf("arm64: exit %d\n%s", code, out)
	}
	m2 := newMC(t)
	_, out = m2.run()
	if !has(out, "fits", "arch") {
		t.Errorf("x86: %s", out)
	}
}

func TestTheAppArmorProfileIsANoteWhenItIsMissingAndTheHostRestrictsAndFitsWhenItIsThere(t *testing.T) {
	m := newMC(t)
	m.file("sysctl.out", "1\n")
	code, out := m.run()
	if code != 0 || !has(out, "note", "apparmor") {
		t.Errorf("restricted, no profile: exit %d\n%s", code, out)
	}
	m.file("usr.bin.rootlesskit", "# profile")
	_, out = m.run()
	if !has(out, "fits", "apparmor") || !strings.Contains(out, "the old set") {
		t.Errorf("a profile is there:\n%s", out)
	}
	m2 := newMC(t)
	m2.file("sysctl.out", "0\n")
	_, out = m2.run()
	if !has(out, "fits", "apparmor") {
		t.Errorf("not restricted: %s", out)
	}
}

func TestNoSecretAndNoFileContentIsPrinted(t *testing.T) {
	m := newMC(t)
	m.file("tmpfiles.d/other.conf", "d "+m.p("sock")+" 0700 "+secretWord+"user "+secretWord+"group -\n# "+secretWord+"\n")
	m.file("subuid", secretWord+"user:100000:65536\n")
	m.file("docker.nets", "172.17.0.0/16\n")
	m.file("passwd", "root:x:0:0:root:/root:/bin/bash\n"+secretWord+"user:x:1000:1000::/home/x:/bin/bash\n")
	m.file("var-lib-cirak-data/"+secretWord+".txt", secretWord)
	_, out := m.run()
	if strings.Contains(out, secretWord) {
		t.Errorf("a secret or a file's content reached the output:\n%s", out)
	}
	for _, f := range []string{"auth.json"} {
		if strings.Contains(m.calls(), f) {
			t.Errorf("the script went for %s", f)
		}
	}
}

func TestItRefusesToRunAsRootAndRefusesWhatItDoesNotUnderstand(t *testing.T) {
	m := newMC(t)
	m.env = append(m.env, "CIRAK_MOVE_CHECK_UID=0")
	if code, out := m.run(); code != 2 || !strings.Contains(out, "not as root") {
		t.Errorf("root: exit %d\n%s", code, out)
	}
	for _, a := range [][]string{{"--nope"}, {"--subnet", "10.30.0.0"}, {"--subnet", "10.30.0.0/99"}, {"--subnet", "10.30.0.0/31"}, {"--subnet", "10.30.0.0/7"}, {"--subnet", "10.30.0.300/24"}, {"--subnet", "300.30.0.0/24"}, {"--subnet", "$(id)/24"}, {"--console-port", "0"}, {"--console-port", "80a"},
		{"--data", "relative/path"}, {"--data", "/a b"}, {"--daemon-user", "Bad User"}, {"--min-mem-mib", "x"}} {
		m := newMC(t)
		if code, out := m.run(a...); code != 2 {
			t.Errorf("%v: exit %d\n%s", a, code, out)
		}
	}
}

func TestTheSubnetIsTheOneTheComposeFileUsesByDefault(t *testing.T) {
	m := newMC(t)
	_, out := m.run()
	if !strings.Contains(out, "10.30.0.0/24") {
		t.Errorf("the default subnet is not named:\n%s", out)
	}
	ex, err := os.ReadFile(repoFile(t, "deploy/cirak-container/.env.example"))
	if err != nil || !strings.Contains(string(ex), "CIRAK_SUBNET=10.30.0.0/24") || !strings.Contains(string(ex), "CIRAK_CONSOLE_PORT=8444") {
		t.Errorf(".env.example no longer has the defaults this script checks: %v", err)
	}
}

// the plan: docs/deploy/MOVE_TO_DOCKER.md. The repository is public: no address of a host, no name of a host
func TestThePlanHasItsPartsNamesAWayBackAfterEveryStepAndNoHostAddress(t *testing.T) {
	b, err := os.ReadFile(repoFile(t, "docs/deploy/MOVE_TO_DOCKER.md"))
	if err != nil {
		t.Fatal(err)
	}
	s := string(b)
	last := -1
	for _, h := range []string{"## What collides", "## The order, and the way back after every step", "## What comes along", "## The workers", "## What this does not do", "## Not known"} {
		i := strings.Index(s, h)
		if i < 0 || i < last {
			t.Errorf("heading %q missing or out of order", h)
		}
		last = i
	}
	steps := regexp.MustCompile(`(?m)^### Step \d+`).FindAllString(s, -1)
	backs := regexp.MustCompile(`(?m)^\*\*Way back:\*\* `).FindAllString(s, -1)
	if len(steps) < 6 || len(steps) != len(backs) {
		t.Errorf("%d steps and %d ways back: every step has one", len(steps), len(backs))
	}
	for _, need := range []string{"move-check.sh", "first-install.sh", "/run/cirak-ws-sock", "443", "ARM64", "never deleted"} {
		if !strings.Contains(s, need) {
			t.Errorf("the plan does not mention %q", need)
		}
	}
	for _, ip := range regexp.MustCompile(`\b\d{1,3}\.\d{1,3}\.\d{1,3}\.\d{1,3}\b`).FindAllString(s, -1) {
		if !strings.HasPrefix(ip, "10.30.0.") && ip != "127.0.0.1" && ip != "0.0.0.0" {
			t.Errorf("an address of a host in a public document: %s", ip)
		}
	}
	if regexp.MustCompile(`[A-Za-z0-9._-]+@[A-Za-z0-9-]+\.[A-Za-z]{2,}`).MatchString(s) || regexp.MustCompile(`https?://`).MatchString(strings.ReplaceAll(strings.ReplaceAll(s, "https://docs.docker.com", ""), "https://github.com/nevzatcirak/cirak", "")) {
		t.Error("an e-mail address or a link that is not the repository's or Docker's")
	}
}
