package main

import (
	"bytes"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// ADR-040 3.1 "Same-user reach", D87 item 1 (3): the extensions socket is refused while the harness listener runs as the socket's owner, and when who runs it cannot
// be determined (fail closed). One reader of the kernel tables serves the doctor's warning and this rule (opencodeuser.go). Fake tables only.

const ownerBridge = 1000

func TestExtensionsOwnerGate(t *testing.T) {
	cases := []struct {
		name, url string
		tcp, tcp6 string
		bridge    int
		word      string
	}{
		{"the listener runs as the Bridge's uid", "http://127.0.0.1:4096", tcpLine(0, lo4, "0A", ownerBridge), "", ownerBridge, gateSameUser},
		{"the listener runs as another uid", "http://127.0.0.1:4096", tcpLine(0, lo4, "0A", 1002), "", ownerBridge, ""},
		{"a wildcard listener as the Bridge's uid", "http://127.0.0.1:4096", tcpLine(0, any4, "0A", ownerBridge), "", ownerBridge, gateSameUser},
		{"an IPv6 listener as the Bridge's uid", "http://[::1]:4096", "", tcpLine(0, lo6, "0A", ownerBridge), ownerBridge, gateSameUser},
		{"two listeners, one the Bridge's", "http://127.0.0.1:4096", tcpLine(0, lo4, "0A", 1002) + tcpLine(1, lo4, "0A", ownerBridge), "", ownerBridge, gateSameUser},
		{"two listeners, neither the Bridge's", "http://127.0.0.1:4096", tcpLine(0, lo4, "0A", 1002) + tcpLine(1, any4, "0A", 1003), "", ownerBridge, ""},
		{"root as the Bridge's uid", "http://127.0.0.1:4096", tcpLine(0, lo4, "0A", 0), "", 0, gateSameUser},
		{"nothing listens: undeterminable", "http://127.0.0.1:4096", "", "", ownerBridge, gateOwnerUnknown},
		{"another port: undeterminable", "http://127.0.0.1:4096", tcpLine(0, otherPort, "0A", 1002), "", ownerBridge, gateOwnerUnknown},
		{"not listening state: undeterminable", "http://127.0.0.1:4096", tcpLine(0, lo4, "06", 1002), "", ownerBridge, gateOwnerUnknown},
		{"a non-loopback server: undeterminable", "http://203.0.113.5:4096", tcpLine(0, any4, "0A", 1002), "", ownerBridge, gateOwnerUnknown},
		{"a URL it does not understand: undeterminable", "not a url", tcpLine(0, lo4, "0A", 1002), "", ownerBridge, gateOwnerUnknown},
		{"an empty URL: undeterminable", "", tcpLine(0, lo4, "0A", 1002), "", ownerBridge, gateOwnerUnknown},
	}
	for _, tc := range cases {
		word, detail := extensionsOwnerGate(tc.url, tc.bridge, netFor(tc.tcp, tc.tcp6))
		if word != tc.word {
			t.Errorf("%s: word %q, want %q (%s)", tc.name, word, tc.word, detail)
		}
		if tc.word != "" && detail == "" {
			t.Errorf("%s: a refusal without a detail", tc.name)
		}
	}
	// the tables unreadable, or no reader at all, is undeterminable too
	if word, _ := extensionsOwnerGate("http://127.0.0.1:4096", ownerBridge, func(string) ([]byte, error) { return nil, os.ErrPermission }); word != gateOwnerUnknown {
		t.Errorf("unreadable tables: %q", word)
	}
	if word, _ := extensionsOwnerGate("http://127.0.0.1:4096", ownerBridge, nil); word != gateOwnerUnknown {
		t.Errorf("no reader: %q", word)
	}
	// the detail redacts the URL: no credential of it is carried
	if _, d := extensionsOwnerGate("http://user:s3cret@127.0.0.1:4096", ownerBridge, netFor(tcpLine(0, lo4, "0A", ownerBridge), "")); strings.Contains(d, "s3cret") {
		t.Errorf("the detail carries a credential: %q", d)
	}
}

func TestProductionExtensionsGateReadsTheConfiguredOpenCodeURL(t *testing.T) {
	read := netFor(tcpLine(0, "0100007F:1F90", "0A", ownerBridge), "") // port 8080 under the Bridge's uid
	env := func(k string) string {
		if k == "OPENCODE_URL" {
			return "http://127.0.0.1:8080"
		}
		return ""
	}
	if w, _ := prodExtensionsGate(env, ownerBridge, read)(); w != gateSameUser {
		t.Errorf("the configured URL: %q", w)
	}
	// unset: the default URL of the Bridge (port 4096), where nothing listens in this table
	if w, _ := prodExtensionsGate(func(string) string { return "" }, ownerBridge, read)(); w != gateOwnerUnknown {
		t.Errorf("the default URL: %q", w)
	}
}

func TestConfigCheckRefusesTheExtensionsSocketInASameUserDeployment(t *testing.T) {
	sock := map[string]string{"CIRAK_CONSOLE_EXTENSIONS_SOCKET": "/run/user/1000/cirak/extensions.sock", "OPENCODE_URL": "http://127.0.0.1:4096"}
	env := func(m map[string]string) func(string) string { return func(k string) string { return m[k] } }
	run := func(m map[string]string, read func(string) ([]byte, error)) (*report, string) {
		var out bytes.Buffer
		rep := &report{out: &out}
		checkExtensionsSocketOwner(rep, env(m), ownerBridge, read)
		return rep, out.String()
	}
	rep, out := run(sock, netFor(tcpLine(0, lo4, "0A", ownerBridge), ""))
	if rep.refused != 1 || !strings.Contains(out, "console.extensions_socket") || !strings.Contains(out, "same user") {
		t.Errorf("same user: refused %d %q", rep.refused, out)
	}
	rep, out = run(sock, netFor(tcpLine(0, lo4, "0A", 1002), ""))
	if rep.refused != 0 || rep.warnings != 0 || strings.Contains(out, "REFUSED") {
		t.Errorf("another user: refused %d warnings %d %q", rep.refused, rep.warnings, out)
	}
	rep, out = run(sock, netFor("", ""))
	if rep.refused != 1 || !strings.Contains(out, "could not be determined") {
		t.Errorf("undeterminable: refused %d %q", rep.refused, out)
	}
	rep, _ = run(sock, nil)
	if rep.refused != 1 {
		t.Errorf("no reader: refused %d", rep.refused)
	}
	// the key unset: the check says nothing, whatever the tables hold
	rep, out = run(map[string]string{"OPENCODE_URL": "http://127.0.0.1:4096"}, netFor(tcpLine(0, lo4, "0A", ownerBridge), ""))
	if rep.refused != 0 || out != "" {
		t.Errorf("key unset: refused %d %q", rep.refused, out)
	}
}

func TestOpenExtensionsSocketOpensNothingInASameUserOrUnknownDeployment(t *testing.T) {
	for word, want := range map[string]bool{"": true, gateSameUser: false, gateOwnerUnknown: false} {
		rig := newExtRig(t, true)
		w := word
		rig.svc.userGate = func() (string, string) { return w, "detail" }
		p := filepath.Join(sockDir(t), "e.sock")
		s, err := openExtensionsSocket(psEnv(map[string]string{"CIRAK_CONSOLE_EXTENSIONS_SOCKET": p}), rig.svc, false)
		if err != nil {
			t.Fatalf("%q: %v", word, err)
		}
		_, statErr := os.Lstat(p)
		if want && (s == nil || statErr != nil) || !want && (s != nil || statErr == nil) {
			t.Errorf("gate %q: socket opened %v (file err %v), want %v", word, s != nil, statErr, want)
		}
		s.Close()
	}
	// no gate at all is the fail-closed case
	rig := newExtRig(t, true)
	rig.svc.userGate = nil
	p := filepath.Join(sockDir(t), "e2.sock")
	if s, err := openExtensionsSocket(psEnv(map[string]string{"CIRAK_CONSOLE_EXTENSIONS_SOCKET": p}), rig.svc, false); s != nil || err != nil {
		t.Errorf("no gate: %v %v", s, err)
	}
}

// The gate is asked again on every approval: a deployment that became same-user after the start still refuses, with zero writes.
func TestEveryApprovalAsksTheSameUserGateAgain(t *testing.T) {
	for word, status := range map[string]int{gateSameUser: 403, gateOwnerUnknown: 403} {
		rig := newExtRig(t, true)
		rig.seed(t, extSet([]string{"old"}, nil), extSet([]string{"p"}, nil))
		d := rig.digest(t)
		w := word
		rig.svc.userGate = func() (string, string) { return w, "detail" }
		resp := extPost(rig.svc, "/workers/w1/extensions/approve", `{"digest":"`+d+`"}`)
		if resp.Code != status || !strings.Contains(resp.Body.String(), `"reason":"`+word+`"`) {
			t.Errorf("%s: %d %q", word, resp.Code, resp.Body.String())
		}
		if got := approvedNames(t, rig); got != "old|" {
			t.Errorf("%s: a refusal wrote %q", word, got)
		}
		if len(rig.audit) != 1 || rig.audit[0].Outcome != "refused" || rig.audit[0].Reason != word {
			t.Errorf("%s: audit %+v", word, rig.audit)
		}
		rig.svc.userGate = func() (string, string) { return "", "" }
		if resp := extPost(rig.svc, "/workers/w1/extensions/approve", `{"digest":"`+d+`"}`); resp.Code != http.StatusOK {
			t.Errorf("%s: allowed again: %d %q", word, resp.Code, resp.Body.String())
		}
	}
	rig := newExtRig(t, true)
	rig.seed(t, nil, extSet([]string{"p"}, nil))
	rig.svc.userGate = nil
	if resp := extPost(rig.svc, "/workers/w1/extensions/approve", `{"digest":"`+rig.digest(t)+`"}`); resp.Code != 403 || !strings.Contains(resp.Body.String(), gateOwnerUnknown) {
		t.Errorf("no gate: %d %q", resp.Code, resp.Body.String())
	}
}

func TestTheModelIsBlockedWhenTheGateRefuses(t *testing.T) {
	for word := range map[string]bool{gateSameUser: true, gateOwnerUnknown: true} {
		rig := newExtRig(t, true)
		rig.seed(t, nil, extSet([]string{"p"}, nil))
		w := word
		rig.svc.userGate = func() (string, string) { return w, "detail" }
		m, err := rig.svc.Extensions(nil, "w1") //nolint:staticcheck // the source ignores the context
		if err != nil || m.Blocked != word || m.Approvable || len(m.Rows) != 1 {
			t.Errorf("%s: %+v %v", word, m, err)
		}
	}
	rig := newExtRig(t, true)
	rig.seed(t, nil, extSet([]string{"p"}, nil))
	if m, _ := rig.svc.Extensions(nil, "w1"); m.Blocked != "" || !m.Approvable { //nolint:staticcheck
		t.Errorf("allowed: %+v", m)
	}
}
