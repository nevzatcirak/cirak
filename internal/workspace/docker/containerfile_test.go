package docker

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// W7 (task #1693): the worker image's Containerfile (deploy/cirak-worker/Containerfile) is what a template's `image` can name. These pins keep what the provider and the wrapper need of it,
// and keep a secret, a login and a harness CLI out of it. They read the file; nothing is built.

func readContainerfile(t *testing.T) string {
	t.Helper()
	b, err := os.ReadFile("../../../deploy/cirak-worker/Containerfile")
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// instructions returns the Containerfile without comments, with a continued line joined to its instruction.
func instructions(src string) []string {
	var out []string
	cur := ""
	for _, l := range strings.Split(src, "\n") {
		t := strings.TrimSpace(l)
		if strings.HasPrefix(t, "#") || t == "" {
			continue
		}
		if strings.HasSuffix(t, "\\") {
			cur += strings.TrimSuffix(t, "\\") + " "
			continue
		}
		out = append(out, strings.TrimSpace(cur+t))
		cur = ""
	}
	return out
}

func TestTheWorkerImageIsPinnedNumericNonRootAndHasWhatTheWrapperExecs(t *testing.T) {
	src := readContainerfile(t)
	ins := instructions(src)
	all := strings.Join(ins, "\n")
	// the base is an argument that must be a digest, in both stages, and the build stops when it is not
	if !strings.Contains(all, "ARG BASE\nFROM ${BASE} AS go") || !strings.Contains(all, "\nFROM ${BASE}\nARG BASE") {
		t.Error("both stages must be built FROM ${BASE}")
	}
	if n := strings.Count(all, `printf '%s' "${BASE}" | grep -Eq '@sha256:[0-9a-f]{64}$' || { echo "BASE must be pinned by digest`); n != 2 {
		t.Errorf("both stages must refuse a BASE that is not name@sha256:<64 lower-case hex> before anything is installed: %d checks", n) // D P3-4, A P3-3 of #1706, #1705
	}
	if !strings.Contains(src, "stops the build before anything is installed") {
		t.Error("the header must say what the pin check does and when (after the base is pulled, before any package)")
	}
	// Go is verified against a checksum the builder gives, and never fetched at run time
	for _, want := range []string{`echo "${GO_SHA256}  /tmp/go.tgz" | sha256sum -c -`, "GOTOOLCHAIN=local", "--proto '=https' --tlsv1.2"} {
		if !strings.Contains(all, want) {
			t.Errorf("the Containerfile lacks %q", want)
		}
	}
	// the user is numeric, not root, and the provider's own rule accepts it
	var user string
	for _, l := range ins {
		if strings.HasPrefix(l, "USER ") {
			user = strings.TrimPrefix(l, "USER ")
		}
	}
	if !imageUser.MatchString(user) {
		t.Errorf("USER %q is not a numeric non-root user the provider accepts", user)
	}
	if !strings.Contains(all, "HOME=/home/ws") {
		t.Error("HOME is not /home/ws")
	}
	// what the wrapper execs: the packages that put /usr/bin/bwrap and /usr/bin/socat there, named by the wrapper's own main
	main, err := os.ReadFile("../../../cmd/cirak-ws-run/main.go")
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{`Bwrap: "/usr/bin/bwrap"`, `Socat: "/usr/bin/socat"`, `ProbeCmd: []string{"/bin/true"}`} {
		if !strings.Contains(string(main), p) {
			t.Errorf("the wrapper no longer says %s: the image's packages must be revisited", p)
		}
	}
	pk := regexp.MustCompile(`apt-get install -y --no-install-recommends ([^&]+?) &&`).FindAllStringSubmatch(all, -1)
	if len(pk) != 3 { // the go stage's, and the final stage's two (its own, then the usual tools: LIVE-5)
		t.Fatalf("expected three apt-get install lines, found %d", len(pk))
	}
	have := " " + pk[1][1] + " "
	for _, want := range []string{"bubblewrap", "socat", "git", "gh", "ripgrep", "jq", "ca-certificates", "gcc", "libc6-dev"} {
		if !strings.Contains(have, " "+want+" ") {
			t.Errorf("the image installs no %s (installed: %s)", want, have)
		}
	}
}

func TestTheWorkerImageHoldsNoSecretNoLoginAndNoHarnessCLI(t *testing.T) {
	src := readContainerfile(t)
	all := strings.ToLower(strings.Join(instructions(src), "\n"))
	for _, banned := range []string{
		"claude-code", "@anthropic-ai", "npm ", "nodejs", "opencode", "curl -fsSL https://claude", "install.sh",
		"git config", "credential", "token", "secret", "password", "api_key", "apikey", "gh auth", "ssh", "id_rsa", "netrc",
		"copy . ", "copy ./", "--privileged", "chmod 777", "chmod -r 777", "sudo", "setuid", "chmod u+s", "chmod +s",
	} {
		if strings.Contains(all, banned) {
			t.Errorf("the Containerfile contains %q", banned)
		}
	}
	// the one COPY is the verified Go toolchain of the first stage
	for _, l := range instructions(src) {
		if strings.HasPrefix(l, "COPY ") && l != "COPY --from=go /usr/local/go /usr/local/go" {
			t.Errorf("an unexpected COPY: %s", l)
		}
		if strings.HasPrefix(l, "ADD ") {
			t.Errorf("ADD is not allowed (it fetches and unpacks): %s", l)
		}
		if strings.HasPrefix(l, "ENV ") && regexp.MustCompile(`(?i)(key|token|secret|pass)`).MatchString(l) {
			t.Errorf("an ENV that looks like a secret: %s", l)
		}
	}
}

// LIVE-5 (task #2121, LIVE-23-C): the usual small tools an agent uses all day are in both worker images: curl, ps, pgrep, free, ss, lsof, unzip, jq, less, make, patch, file. They are Debian
// packages of the final stage, installed by a second apt-get line after the image's own, with a build check that the second line added no setuid or setgid file. These pins read the files.
var usualTools = []string{"curl", "procps", "iproute2", "lsof", "unzip", "jq", "less", "make", "patch", "file"}

var setIDFind = `find / -xdev -type f \( -perm -4000 -o -perm -2000 \)`

func TestBothWorkerImagesHaveTheUsualSmallToolsAndAddNoSetuidProgram(t *testing.T) {
	for _, path := range []string{"../../../deploy/cirak-worker/Containerfile", "../../../deploy/cirak-worker/Containerfile.polyglot"} {
		b, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		src := string(b)
		final := src[strings.LastIndex(src, "\nFROM ")+1:]
		all := strings.Join(instructions(final), "\n")
		run := regexp.MustCompile(`(?s)RUN printf.*?\n`).FindString(all)
		if run == "" {
			t.Fatalf("%s: no RUN of the final stage", path)
		}
		inst := regexp.MustCompile(`apt-get install -y --no-install-recommends ([^&]+?) &&`).FindAllStringSubmatch(run, -1)
		if len(inst) != 2 {
			t.Fatalf("%s: the final stage must install in two lines (the image's own, then the usual tools): %d", path, len(inst))
		}
		own, usual := " "+inst[0][1]+" ", " "+inst[1][1]+" "
		for _, p := range usualTools {
			if p == "jq" {
				if !strings.Contains(own, " jq ") {
					t.Errorf("%s: jq is not in the image", path)
				}
				continue
			}
			if !strings.Contains(usual, " "+p+" ") {
				t.Errorf("%s: the usual tools lack %s (installed: %s)", path, p, usual)
			}
			if strings.Contains(own, " "+p+" ") {
				t.Errorf("%s: %s is in the image's own line: the setuid check is for the usual tools alone", path, p)
			}
		}
		// the setuid check: the set of setuid and setgid files is taken between the two installs, again after the second, and the build stops when they differ
		i1, i2 := strings.Index(run, inst[0][0]), strings.Index(run, inst[1][0])
		before := strings.Index(run, setIDFind+" | sort > /tmp/setid.before")
		after := strings.Index(run, setIDFind+" | sort > /tmp/setid.after")
		cmp := strings.Index(run, "cmp -s /tmp/setid.before /tmp/setid.after")
		if !(i1 < before && before < i2 && i2 < after && after < cmp) || !strings.Contains(run, "exit 1") {
			t.Errorf("%s: the build does not compare the setuid and setgid files from before and after the usual tools (before %d, install %d, after %d, cmp %d)", path, before, i2, after, cmp)
		}
		if !strings.Contains(run, "rm -rf /var/lib/apt/lists/*") || strings.Index(run, "rm -rf /var/lib/apt/lists/*") < cmp {
			t.Errorf("%s: the package lists are not removed after the last install", path)
		}
		for _, bad := range []string{"chmod u+s", "chmod g+s", "chmod 4", "chmod 2", "wget", "| sh", "| bash"} {
			if strings.Contains(all, bad) {
				t.Errorf("%s: the final stage has %q", path, bad)
			}
		}
	}
}

// the build's own comparison, run for real on fake lists: equal lists pass, a list with one more file stops the build with a message that names it (fake trees and values only)
func TestTheSetidComparisonOfTheBuildStopsOnAnAddedFile(t *testing.T) {
	b, err := os.ReadFile("../../../deploy/cirak-worker/Containerfile")
	if err != nil {
		t.Fatal(err)
	}
	m := regexp.MustCompile(`(\{ cmp -s /tmp/setid\.before /tmp/setid\.after .*?exit 1; \}; \})`).FindStringSubmatch(strings.Join(instructions(string(b)), "\n"))
	if m == nil {
		t.Fatal("no comparison in the Containerfile")
	}
	dir := t.TempDir()
	cmp := strings.ReplaceAll(strings.ReplaceAll(m[1], "/tmp/setid.before", filepath.Join(dir, "before")), "/tmp/setid.after", filepath.Join(dir, "after"))
	write := func(name, s string) {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(s), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write("before", "/usr/bin/fake-su\n")
	write("after", "/usr/bin/fake-su\n")
	if out, err := exec.Command("sh", "-c", cmp).CombinedOutput(); err != nil {
		t.Fatalf("equal lists stopped the build: %v %s", err, out)
	}
	write("after", "/usr/bin/fake-su\n/usr/bin/fake-new\n")
	out, err := exec.Command("sh", "-c", cmp).CombinedOutput()
	if err == nil || !strings.Contains(string(out), "/usr/bin/fake-new") {
		t.Errorf("an added setuid file did not stop the build: %v %s", err, out)
	}
}
