package releasecheck

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TRIAL-FIX-4 (#3106): five things the desk's trial found in a real first install, and the image of the egress proxy that the Bridge asked for after them.

const proxyImg = "ghcr.io/example/proxy@sha256:abcdefabcdefabcdefabcdefabcdefabcdefabcdefabcdefabcdefabcdefabcd"

func (f *fi) daemonUserLines() []string {
	var out []string
	for _, l := range strings.Split(f.calls(), "\n") {
		if strings.HasPrefix(l, "sudo -u cirakws ") {
			out = append(out, l)
		}
	}
	return out
}

// 1: a sudo that keeps the environment would hand the caller's XDG_CONFIG_HOME, HOME and DOCKER_CONFIG to the daemon's user
func TestTheDaemonsUserStartsFromACleanEnvironmentInTheRootDirectory(t *testing.T) {
	f := newFI(t)
	f.env = append(f.env, "XDG_CONFIG_HOME=/home/runner/.config", "DOCKER_CONFIG=/home/runner/.docker", "XDG_DATA_HOME=/home/runner/.local/share")
	if code, out := f.run("y\n", args()...); code != 0 {
		t.Fatalf("exit %d\n%s", code, out)
	}
	lines := f.daemonUserLines()
	if len(lines) == 0 {
		t.Fatal("no command ran for the daemon's user")
	}
	for _, l := range lines {
		if !strings.HasPrefix(l, "sudo -u cirakws env -i HOME=") || !strings.Contains(l, "XDG_RUNTIME_DIR=/run/user/") || !strings.Contains(l, "PATH=/usr/local/sbin:/usr/local/bin") {
			t.Errorf("not a clean start: %s", l)
		}
		for _, leak := range []string{"XDG_CONFIG_HOME", "DOCKER_CONFIG", "/home/runner", "XDG_DATA_HOME"} {
			if strings.Contains(l, leak) {
				t.Errorf("the caller's %s reached the daemon's user: %s", leak, l)
			}
		}
	}
	for _, l := range strings.Split(f.calls(), "\n") {
		if strings.HasPrefix(l, "sudo-cwd ") && l != "sudo-cwd /" {
			t.Errorf("a command for the daemon's user started in %q, not /", l)
		}
	}
}

// 2: /etc/environment is read for every user
func TestTheLinesOfEtcEnvironmentThatMoveTheDaemonsFilesAreSaidBeforeAnythingIsChanged(t *testing.T) {
	for name, c := range map[string]struct {
		content string
		stops   bool
	}{
		"a runner's lines": {"PATH=/usr/bin\nXDG_RUNTIME_DIR=/run/user/1001\nXDG_CONFIG_HOME=/home/runner/.config\n", true},
		"export":           {"export XDG_DATA_HOME=/home/x/.local/share\n", true},
		"harmless":         {"PATH=/usr/bin\nLANG=C\n", false},
		"a comment":        {"# XDG_CONFIG_HOME=/x\nMY_XDG_CONFIG_HOME=/y\n", false},
	} {
		f := newFI(t)
		ef := filepath.Join(t.TempDir(), "environment")
		if err := os.WriteFile(ef, []byte(c.content), 0o644); err != nil {
			t.Fatal(err)
		}
		f.env = append(f.env, "CIRAK_FIRST_INSTALL_ENVFILE="+ef)
		code, out := f.run("y\n", args()...)
		if c.stops {
			if code == 0 || !strings.Contains(out, ef+" sets") || !strings.Contains(out, "Remove those lines") || !strings.Contains(out, "Nothing was changed.") || !f.nothingRan() {
				t.Errorf("%s: exit %d, calls %q:\n%s", name, code, f.calls(), out)
			}
			continue
		}
		if code != 0 {
			t.Errorf("%s: exit %d\n%s", name, code, out)
		}
	}
}

// 3: the socket's group is the daemon user's own
func TestTheDaemonConfigurationGivesItsSocketToItsOwnGroup(t *testing.T) {
	for _, extra := range [][]string{nil, {"--insecure-registry", "127.0.0.1:5001"}} {
		f := newFI(t)
		if code, out := f.run("y\n", append(args(), extra...)...); code != 0 {
			t.Fatalf("exit %d\n%s", code, out)
		}
		b, err := os.ReadFile(filepath.Join(f.dir, "home-cirakws", ".config", "docker", "daemon.json"))
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(b), `"group":"root"`) || !strings.Contains(string(b), `"hosts":["unix://`) {
			t.Errorf("%v: daemon.json is %s", extra, b)
		}
	}
}

// 4 (script side): the setup tool fails: the last lines of the daemon user's journal, without anything that looks like a secret
func TestWhenTheSetupToolFailsTheLastLinesOfTheJournalAreShownWithoutSecrets(t *testing.T) {
	f := newFI(t)
	if err := os.WriteFile(filepath.Join(f.bin, "journalctl"), []byte("#!/bin/sh\necho 'docker: failed to start: cannot create /home/runner'\necho 'Authorization: Bearer abc123'\necho 'password=hunter2'\necho 'registry token=xyz'\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	f.state("fail", "dockerd-rootless-setuptool.sh")
	code, out := f.run("y\n", args()...)
	if code == 0 || !strings.Contains(out, "the rootless tool failed") || !strings.Contains(out, "docker: failed to start") {
		t.Fatalf("exit %d:\n%s", code, out)
	}
	for _, secret := range []string{"abc123", "hunter2", "token=xyz"} {
		if strings.Contains(out, secret) {
			t.Errorf("the journal line with %q was shown:\n%s", secret, out)
		}
	}
	if !strings.Contains(f.calls(), "journalctl --no-pager -n 40 _UID=1005") {
		t.Errorf("the journal of the daemon's user was not asked:\n%s", f.calls())
	}
	if !strings.HasPrefix(lastLine(out), "first-install: STOPPED at the step: the rootless daemon") {
		t.Errorf("the last line is %q", lastLine(out))
	}
}

// 5: the state tree's access list: the group has nothing
func TestTheStateTreesGroupEntryIsMadeEmptyAsTheBridgeTakesNothingElse(t *testing.T) {
	f := newFI(t)
	if code, out := f.run("y\n", args()...); code != 0 {
		t.Fatalf("exit %d\n%s", code, out)
	}
	if !strings.Contains(f.calls(), "setfacl -m u:1005:x,u:65533:x,g::--- "+f.data) {
		t.Errorf("the access list line:\n%s", f.calls())
	}
	if strings.Contains(f.calls(), "setfacl -m u:1005:x,g::--- "+f.data) {
		t.Error("the old line, which leaves group::--x")
	}
	src := read(t, "deploy/cirak-container/compose.workspaces.yaml")
	if strings.Contains(src, "setfacl -m u:<that uid>:x ${CIRAK_DATA}") || !strings.Contains(src, "g::---") {
		t.Error("the compose file's head still carries the old setfacl line")
	}
}

// the egress proxy: every workspace has one, and the script asks for its image before it changes anything
func TestTheEgressProxyImageIsAskedForBeforeAnythingIsChangedAndReachesTheConfiguration(t *testing.T) {
	without := strings.Join(strings.Fields(strings.ReplaceAll(goodArgs, "--egress-proxy-image "+proxyImg, "")), " ")
	f := newFI(t)
	code, out := f.run("y\n", strings.Fields(without)...)
	if code == 0 || !strings.Contains(out, "give --egress-proxy-image") || !strings.Contains(out, "deploy/cirak-egress-proxy") || !strings.Contains(out, "api.anthropic.com") || !f.nothingRan() {
		t.Errorf("without the flag: exit %d, calls %q:\n%s", code, f.calls(), out)
	}
	g := newFI(t)
	bad := strings.ReplaceAll(goodArgs, proxyImg, "ghcr.io/example/proxy:latest")
	if code, out := g.run("y\n", strings.Fields(bad)...); code == 0 || !strings.Contains(out, "--egress-proxy-image must be pinned by digest") || !g.nothingRan() {
		t.Errorf("a tag: exit %d:\n%s", code, out)
	}
	h := newFI(t)
	if code, out := h.run("y\n", args()...); code != 0 {
		t.Fatalf("exit %d\n%s", code, out)
	}
	if env := read2(t, filepath.Join(h.dir, ".env")); !strings.Contains(env, "\nCIRAK_EGRESS_PROXY_IMAGE="+proxyImg+"\n") {
		t.Errorf(".env does not carry the image:\n%s", env)
	}
	// the template is for Claude Code (the proxy then allows its two hosts; with opencode and no egress list it would allow none)
	if tpl := read2(t, filepath.Join(h.dir, "workspaces.json")); !strings.Contains(tpl, `"harnesses":["claudecode"]`) || strings.Contains(tpl, "opencode") {
		t.Errorf("the template: %s", tpl)
	}
	// the compose file hands both to container-init
	c := read(t, "deploy/cirak-container/compose.workspaces.yaml")
	for _, want := range []string{"- --egress-proxy-image\n", "${CIRAK_EGRESS_PROXY_IMAGE:?", "- --default-template\n", "${CIRAK_DEFAULT_TEMPLATE:-default}"} {
		if !strings.Contains(c, want) {
			t.Errorf("compose.workspaces.yaml lacks %q", want)
		}
	}
	if !strings.Contains(read(t, "deploy/cirak-container/.env.example"), "# CIRAK_EGRESS_PROXY_IMAGE=") {
		t.Error(".env.example has no CIRAK_EGRESS_PROXY_IMAGE")
	}
	if !strings.Contains(read(t, "README.md"), "--egress-proxy-image") {
		t.Error("the README's command does not name the proxy image")
	}
}

// the upgrade does not ask for it: the configuration it keeps has it
func TestAnUpgradeNeedsNoProxyImage(t *testing.T) {
	f := firstInstalled(t)
	f.state("imageversion", "cirak v0.9.1\n")
	if code, out := f.run("y\n", "upgrade", "--image", newImage); code != 0 || strings.Contains(out, "egress-proxy-image") {
		t.Errorf("exit %d:\n%s", code, out)
	}
}

// the trial's text: the proxy image is built in stage 2b and handed to stage 3, and the runner's own XDG lines go before stage 3 (the desk copies the text into the workflow)
func TestTheTrialBuildsTheEgressProxyAndRemovesTheRunnersXDGLinesBeforeStageThree(t *testing.T) {
	src := read(t, trialText)
	s2b := stageRun(t, "Stage 2b")
	for _, want := range []string{"deploy/cirak-egress-proxy/Containerfile", `--build-arg "GO_IMAGE=$GO_IMAGE"`, "cirak-egress-proxy:one", `echo "EGRESS_IMAGE=$hostip:5001/cirak-egress-proxy@`} {
		if !strings.Contains(s2b, want) {
			t.Errorf("stage 2b lacks %q", want)
		}
	}
	if !strings.Contains(stageRun(t, "Stage 3"), `--egress-proxy-image "$EGRESS_IMAGE"`) {
		t.Error("stage 3 does not hand the proxy image to the script")
	}
	i, j, k := strings.Index(src, "- name: Make the runner like a fresh server"), strings.Index(src, "- name: Stage 3"), strings.Index(src, "- name: Stage 2b")
	if !(k < i && i < j) {
		t.Errorf("the runner is made like a fresh server at %d, between stage 2b (%d) and stage 3 (%d)?", i, k, j)
	}
	fresh := stageRun(t, "Make the runner like a fresh server")
	if !strings.Contains(fresh, "/etc/environment") || !strings.Contains(fresh, "XDG_(RUNTIME_DIR|CONFIG_HOME|DATA_HOME|STATE_HOME|CACHE_HOME)") {
		t.Errorf("the step does not remove the XDG lines:\n%s", fresh)
	}
	if !strings.Contains(src, "      go_image:\n") || !strings.Contains(src, `ok "$GO_IMAGE"`) {
		t.Error("the go image is not an input that is checked as a whole value")
	}
}
