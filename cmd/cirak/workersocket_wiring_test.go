package main

import (
	"bytes"
	"path/filepath"
	"strings"
	"testing"
)

// D91 (task #1448): console.workers_socket in the same-user check of the configuration, in the deny list of the Claude workers and in the private path chain.

func TestConfigCheckRefusesTheWorkersSocketInASameUserDeployment(t *testing.T) {
	sock := map[string]string{"CIRAK_CONSOLE_WORKERS_SOCKET": "/run/user/1000/cirak/workers.sock", "OPENCODE_URL": "http://127.0.0.1:4096"}
	env := func(m map[string]string) func(string) string { return func(k string) string { return m[k] } }
	run := func(m map[string]string, read func(string) ([]byte, error)) (*report, string) {
		var out bytes.Buffer
		rep := &report{out: &out}
		checkWorkersSocketOwner(rep, env(m), ownerBridge, read)
		return rep, out.String()
	}
	rep, out := run(sock, netFor(tcpLine(0, lo4, "0A", ownerBridge), ""))
	if rep.refused != 1 || !strings.Contains(out, "console.workers_socket") || !strings.Contains(out, "same user") {
		t.Errorf("same user: refused %d %q", rep.refused, out)
	}
	// the listener elsewhere is not enough: D91 asks for every Claude worker too (#1481); here a seam says they run as another uid
	old := workerUIDsOf
	defer func() { workerUIDsOf = old }()
	workerUIDsOf = func(func(string) string, int) ([]int, error) { return []int{1003}, nil }
	rep, out = run(sock, netFor(tcpLine(0, lo4, "0A", 1002), ""))
	if rep.refused != 0 || rep.warnings != 0 || !strings.Contains(out, "another user") {
		t.Errorf("another user: refused %d warnings %d %q", rep.refused, rep.warnings, out)
	}
	if rep, out = run(sock, netFor("", "")); rep.refused != 1 || !strings.Contains(out, "could not be determined") {
		t.Errorf("undeterminable: refused %d %q", rep.refused, out)
	}
	if rep, _ = run(sock, nil); rep.refused != 1 {
		t.Errorf("no reader: refused %d", rep.refused)
	}
	if rep, out = run(map[string]string{"OPENCODE_URL": "http://127.0.0.1:4096"}, netFor(tcpLine(0, lo4, "0A", ownerBridge), "")); rep.refused != 0 || out != "" {
		t.Errorf("key unset: refused %d %q", rep.refused, out)
	}
}

func TestWorkersSocketDirectoryIsInTheClaudeDenyList(t *testing.T) {
	home := t.TempDir()
	sys := func(string) string { return "" }
	sock := "/srv/cirak/workers/workers.sock"
	with := claudeDenyList(denyEnv(map[string]string{"CIRAK_CONSOLE_WORKERS_SOCKET": sock}), sys, home, "")
	without := claudeDenyList(denyEnv(nil), sys, home, "")
	has := func(l []string, p string) bool {
		for _, v := range l {
			if v == p {
				return true
			}
		}
		return false
	}
	if !has(with, filepath.Dir(sock)) || has(without, filepath.Dir(sock)) {
		t.Fatalf("the directory of console.workers_socket: with %v, without %v", with, without)
	}
	if len(with) != len(without)+1 {
		t.Fatalf("the key added %d entries, want 1", len(with)-len(without))
	}
	if l := claudeDenyList(denyEnv(map[string]string{"CIRAK_CONSOLE_WORKERS_SOCKET": "rel/w.sock"}), sys, home, ""); len(l) != len(without) {
		t.Fatalf("a relative path was added: %v", l)
	}
}
