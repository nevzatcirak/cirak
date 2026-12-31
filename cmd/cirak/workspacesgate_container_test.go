package main

import (
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// DOCKER-7 (task #2661, D201 on DQ-DOCKER-6-2): in a container the console's Start and Stop of a workspace must work. The same-user rule of ADR-040 3.1 is not weakened: its answer
// for a Bridge that runs as PID 1 of a container the image made (CIRAK_IN_CONTAINER=1) and in whose network namespace NOTHING listens at the OpenCode address, is "no harness listener
// here", which is a known answer and not an unknown one. Every other case keeps today's answer. Only the workspaces socket asks this gate; the extensions, profiles, workers and login
// sockets keep prodExtensionsGate as it was.

const bridgeUID = 65532

func contEnv(extra map[string]string) func(string) string {
	m := map[string]string{"CIRAK_IN_CONTAINER": "1"}
	for k, v := range extra {
		m[k] = v
	}
	return func(k string) string { return m[k] }
}

func TestInAContainerWhereNothingListensTheWorkspacesGateIsSure(t *testing.T) {
	none := netFor("", "")
	other := netFor(tcpLine(0, otherPort, "0A", bridgeUID), "")
	own := netFor(tcpLine(0, lo4, "0A", bridgeUID), "")
	foreign := netFor(tcpLine(0, lo4, "0A", 1002), "")
	private := netFor(tcpLine(0, "02001E0A:1000", "0A", 1002), "") // a listener on a private address of the container on the same port
	estab := netFor(tcpLine(0, lo4, "01", bridgeUID), "")          // an established connection is not a listener
	// FIX-2672 (D204, R2672-D P2-1): only "there is no such table" is "no IPv6". The kernel without IPv6 has no /proc/net/tcp6 (an error that IS fs.ErrNotExist, as os.Open gives it); any other
	// error, or a table over the cap, is a table that could not be read, and that is not silence.
	noTCP6 := func(name string) ([]byte, error) {
		if name == "tcp6" {
			return nil, &fs.PathError{Op: "open", Path: "/proc/net/tcp6", Err: fs.ErrNotExist}
		}
		return netFor("", "")(name)
	}
	deniedTCP6 := func(name string) ([]byte, error) {
		if name == "tcp6" {
			return nil, &fs.PathError{Op: "open", Path: "/proc/net/tcp6", Err: fs.ErrPermission}
		}
		return netFor("", "")(name)
	}
	big := tcpHeader + strings.Repeat("#"+strings.Repeat("x", 1023)+"\n", 2100) // a table over the cap with NO listener in it: only the cap can make it "not silence"
	bigWithOwn := big + tcpLine(0, lo6, "0A", bridgeUID)                        // the same, with a listener of the Bridge's own uid at the end
	hugeTCP6 := func(name string) ([]byte, error) {
		if name == "tcp6" {
			return []byte(big), nil
		}
		return netFor("", "")(name)
	}
	hugeOwn6 := func(name string) ([]byte, error) {
		if name == "tcp6" {
			return []byte(bigWithOwn), nil
		}
		return netFor("", "")(name)
	}
	hugeTCP := func(name string) ([]byte, error) {
		if name == "tcp" {
			return []byte(big), nil
		}
		return netFor("", "")(name)
	}
	unreadable := func(string) ([]byte, error) { return nil, errors.New("denied") }
	six := netFor("", tcpLine(0, lo6, "0A", 1002))                                                                                      // a listener on [::1]:4096
	badRow := netFor("   0: ZZZZ:1000 00000000:0000 0A 00000000:00000000 00:00000000 00000000  1002        0 1 1 0 100 0 0 10 0\n", "") // a listening row that cannot be read
	garbage := netFor("not a row\n   x: nonsense\n", "")
	cases := []struct {
		name string
		env  map[string]string
		pid  int
		read func(string) ([]byte, error)
		word string
	}{
		{"nothing listens, a container Bridge (pid 1)", nil, 1, none, extensionsGateOK},
		{"nothing listens on that port, only another port", nil, 1, other, extensionsGateOK},
		{"an established connection is no listener", nil, 1, estab, extensionsGateOK},
		{"no IPv6 table at all (the file does not exist)", nil, 1, noTCP6, extensionsGateOK},
		{"an IPv6 table that is denied is not silence", nil, 1, deniedTCP6, gateOwnerUnknown},
		{"an IPv6 table over the cap is not silence", nil, 1, hugeTCP6, gateOwnerUnknown},
		{"an IPv6 table over the cap, with the Bridge's own listener at its end, is not silence", nil, 1, hugeOwn6, gateOwnerUnknown},
		{"an IPv4 table over the cap is not silence", nil, 1, hugeTCP, gateOwnerUnknown},
		{"not a container (the image's word is missing)", map[string]string{"CIRAK_IN_CONTAINER": ""}, 1, none, gateOwnerUnknown},
		{"the word is not 1", map[string]string{"CIRAK_IN_CONTAINER": "yes"}, 1, none, gateOwnerUnknown},
		{"not pid 1 (a Bridge under an init, or a process of a host)", nil, 2, none, gateOwnerUnknown},
		{"the listener is the Bridge's own user", nil, 1, own, gateSameUser},
		{"the listener is another user", nil, 1, foreign, extensionsGateOK},
		{"a listener on the port on another address of the container", nil, 1, private, gateOwnerUnknown},
		{"the table cannot be read", nil, 1, unreadable, gateOwnerUnknown},
		{"a listener on the IPv6 loopback is not nothing", nil, 1, six, gateOwnerUnknown},
		{"a listening row that cannot be read", nil, 1, badRow, gateOwnerUnknown},
		{"rows that are not rows are not listeners", nil, 1, garbage, extensionsGateOK},
		{"an https address with its own port", map[string]string{"OPENCODE_URL": "https://127.0.0.1:8443"}, 1, own, extensionsGateOK},
		{"a non-loopback OpenCode address", map[string]string{"OPENCODE_URL": "http://opencode:4096"}, 1, none, gateOwnerUnknown},
		{"an OpenCode URL that is not a URL", map[string]string{"OPENCODE_URL": "::"}, 1, none, gateOwnerUnknown},
	}
	for _, c := range cases {
		word, detail := prodWorkspacesGate(contEnv(c.env), bridgeUID, c.read, func() int { return c.pid })()
		if word != c.word {
			t.Errorf("%s: %q (%s), want %q", c.name, word, detail, c.word)
		}
	}
	// the answer is asked each time: a listener that appears after the first answer changes the next one
	listening := false
	read := func(n string) ([]byte, error) {
		if listening {
			return own(n)
		}
		return none(n)
	}
	g := prodWorkspacesGate(contEnv(nil), bridgeUID, read, func() int { return 1 })
	if w, _ := g(); w != extensionsGateOK {
		t.Fatalf("before: %q", w)
	}
	listening = true
	if w, _ := g(); w != gateSameUser {
		t.Errorf("after a listener appeared: %q", w)
	}
}

// The other write sockets keep the gate they had: in a container they still refuse, so no socket but the workspaces' is opened by this slice.
func TestTheOtherWriteSocketsGatesAreUnchangedInAContainer(t *testing.T) {
	word, _ := prodExtensionsGate(contEnv(nil), bridgeUID, netFor("", ""))()
	if word != gateOwnerUnknown {
		t.Errorf("the extensions gate in a container with nothing listening: %q (it must stay unknown: the rule for that socket is not changed here)", word)
	}
}

// The check line and the service use the container gate: config check accepts the socket for a container Bridge and refuses it elsewhere, in plain words.
func TestConfigCheckAcceptsTheWorkspacesSocketOfAContainerBridge(t *testing.T) {
	saved := containerPID
	t.Cleanup(func() { containerPID = saved })
	containerPID = func() int { return 1 }
	env := func(extra map[string]string) func(string) string {
		m := map[string]string{"CIRAK_CONSOLE_WORKSPACES_SOCKET": "/run/x/w.sock", "CIRAK_WORKSPACE_PROVIDER": "docker", "CIRAK_IN_CONTAINER": "1"}
		for k, v := range extra {
			m[k] = v
		}
		return func(k string) string { return m[k] }
	}
	rep := &report{out: io.Discard}
	checkWorkspacesSocket(rep, env(nil), bridgeUID, netFor("", ""))
	if rep.refused != 0 {
		t.Errorf("a container Bridge with nothing listening was refused (%d)", rep.refused)
	}
	rep = &report{out: io.Discard}
	checkWorkspacesSocket(rep, env(map[string]string{"CIRAK_IN_CONTAINER": ""}), bridgeUID, netFor("", ""))
	if rep.refused == 0 {
		t.Error("a host Bridge with no listener seen was accepted")
	}
}

// The first start writes console.workspaces_socket with the workspace part (and only then), and the loader accepts the file for a container Bridge.
func TestTheFirstStartWritesTheWorkspacesSocketWithTheWorkspacePartAndTheLoaderAcceptsIt(t *testing.T) {
	saved := containerPID
	t.Cleanup(func() { containerPID = saved })
	containerPID = func() int { return 1 }
	c := newCI(t)
	tpl := filepath.Join(c.dir, "workspaces.json")
	if err := os.WriteFile(tpl, []byte(`{"formatVersion":2,"templates":{}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	// a socket of the filter that exists, so that the provider's own check passes in the test
	sock := filepath.Join(c.dir, "f.sock")
	if err := os.WriteFile(sock, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	ws := []string{"--with-workspaces", "--templates", tpl, "--state-dir", filepath.Join(c.dir, "ws"), "--artifact-dir", filepath.Join(c.dir, "art"), "--docker-host", "unix://" + sock, "--daemon-uid", "1005"}
	if code, _, e := c.run(consoleArgs(c, ws...)); code != 0 {
		t.Fatal(e)
	}
	con, _ := readCfg(t, c)["console"].(map[string]any)
	if con["workspaces_socket"] != filepath.Join(c.dir, "run", "workspaces.sock") {
		t.Errorf("with the workspace part the console gets the workspaces socket: %v", con)
	}
	for _, k := range []string{"socket", "projects_socket"} {
		if con["workspaces_socket"] == con[k] {
			t.Errorf("the workspaces socket is the %s", k)
		}
	}
	without := newCI(t)
	if code, _, e := without.run(consoleArgs(without)); code != 0 {
		t.Fatal(e)
	}
	if con, _ := readCfg(t, without)["console"].(map[string]any); con["workspaces_socket"] != nil {
		t.Errorf("a workspaces socket without the workspace part: %v", con)
	}
	home := t.TempDir()
	env := map[string]string{"CIRAK_CONFIG": filepath.Join(c.dir, "config.json"), "HOME": home, "XDG_STATE_HOME": filepath.Join(home, "state"), "PATH": os.Getenv("PATH"), "CIRAK_IN_CONTAINER": "1"}
	if _, out := configCheckWith(t, env); strings.Contains(out, "console.workspaces_socket: who runs the harness listener") {
		t.Errorf("config check still refuses the workspaces socket for a container Bridge:\n%s", out)
	}
}

// D11 of the review: a nil reader is not silence (it is guarded, and now pinned).
func TestANilTableReaderIsNeverSilence(t *testing.T) {
	if openCodeSilent("http://127.0.0.1:4096", nil) {
		t.Error("no reader at all was taken for silence")
	}
	if w, _ := prodWorkspacesGate(contEnv(nil), bridgeUID, nil, func() int { return 1 })(); w == extensionsGateOK {
		t.Error("the gate with no reader is OK")
	}
}
