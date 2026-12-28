package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nevzatcirak/cirak/internal/config"
	"github.com/nevzatcirak/cirak/internal/machine"
)

// ADR-042 M1.2b (task #2300): the Bridge's keys of pairing, the pair socket and the owner's shell commands. Fake keys, temporary private directories, loopback only.

// pairDir is a short private directory (a Unix socket path is at most 108 bytes).
func pairDir(t *testing.T) string {
	t.Helper()
	d, err := os.MkdirTemp("", "p")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(d, 0o700); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(d) })
	return d
}

func pairEnv(t *testing.T) (map[string]string, string) {
	d := pairDir(t)
	return map[string]string{
		envMachinesListen: "127.0.0.1:0", envMachinesRegistry: filepath.Join(d, "machines.json"), envMachinesServerKey: filepath.Join(d, "server.key"),
		envMachinesHost: "nodes.test", envMachinesPairSocket: filepath.Join(d, "pair.sock"),
	}, d
}

func TestMachinesPairingKeysAreGuardedPathsOrNames(t *testing.T) {
	for _, k := range []string{"machines.server_key_file", "machines.host", "machines.pair_socket"} {
		got, ok := config.Lookup(k)
		if !ok || !got.Guarded {
			t.Errorf("%s: %v %v", k, got, ok)
		}
	}
	for _, k := range []string{"machines.server_key_file", "machines.pair_socket"} {
		if got, _ := config.Lookup(k); !got.AbsPath {
			t.Errorf("%s must be an absolute path", k)
		}
	}
	if got, _ := config.Lookup("machines.server_key_file"); !got.Secret {
		t.Error("the server key file is shown as set/unset, never as a value")
	}
	if _, err := config.Parse([]byte(`{"machines":{"pair_socket":"relative.sock"}}`)); err == nil {
		t.Error("a relative pair socket parsed")
	}
}

func TestMachinesPairingNeedsAllThreeKeysWithTheListenerAndTheRegistry(t *testing.T) {
	for name, drop := range map[string]string{
		"no server key": envMachinesServerKey, "no host": envMachinesHost, "no socket": envMachinesPairSocket, "no listener": envMachinesListen, "no registry": envMachinesRegistry,
	} {
		env, _ := pairEnv(t)
		delete(env, drop)
		if _, key, msg := machinesCheck(machinesEnv(env)); msg == "" || !strings.HasPrefix(key, "machines.") {
			t.Errorf("%s: not refused: %q %q", name, key, msg)
		}
		if h, err := openMachineHub(machinesEnv(env), false); err == nil || h != nil {
			t.Errorf("%s: the Bridge started", name)
		}
	}
}

// any ONE of the three keys switches the rule on: the others are then needed, so a half-set pairing is never started as a plain M1.1 link.
func TestAnyOneOfTheThreePairingKeysAloneMakesTheOthersNeeded(t *testing.T) {
	for _, only := range []string{envMachinesServerKey, envMachinesHost, envMachinesPairSocket} {
		env, _ := pairEnv(t)
		for _, k := range []string{envMachinesServerKey, envMachinesHost, envMachinesPairSocket} {
			if k != only {
				delete(env, k)
			}
		}
		if _, key, msg := machinesCheck(machinesEnv(env)); msg == "" || !strings.HasPrefix(key, "machines.") {
			t.Errorf("only %s: not refused: %q %q", only, key, msg)
		}
		if h, err := openMachineHub(machinesEnv(env), false); err == nil || h != nil {
			t.Errorf("only %s: the Bridge started", only)
		}
		var out bytes.Buffer
		rep := &report{out: &out}
		checkMachines(rep, machinesEnv(map[string]string{only: env[only]}), os.Geteuid()) // even with no listener and no registry the check says it
		if rep.refused == 0 {
			t.Errorf("only %s: the check was silent", only)
		}
	}
}

func TestMachinesPairingRefusesBadValues(t *testing.T) {
	other := map[string]func(map[string]string, string){
		"host with a scheme":         func(e map[string]string, d string) { e[envMachinesHost] = "https://nodes.test" },
		"host with a path":           func(e map[string]string, d string) { e[envMachinesHost] = "nodes.test/x" },
		"relative socket":            func(e map[string]string, d string) { e[envMachinesPairSocket] = "pair.sock" },
		"unclean socket":             func(e map[string]string, d string) { e[envMachinesPairSocket] = d + "/../pair.sock" },
		"relative key":               func(e map[string]string, d string) { e[envMachinesServerKey] = "server.key" },
		"socket is the registry":     func(e map[string]string, d string) { e[envMachinesPairSocket] = e[envMachinesRegistry] },
		"socket is the key":          func(e map[string]string, d string) { e[envMachinesPairSocket] = e[envMachinesServerKey] },
		"key is the registry":        func(e map[string]string, d string) { e[envMachinesServerKey] = e[envMachinesRegistry] },
		"socket is the admin socket": func(e map[string]string, d string) { e["CIRAK_ADMIN_SOCKET"] = e[envMachinesPairSocket] },
		"socket is the console one":  func(e map[string]string, d string) { e["CIRAK_CONSOLE_PROJECTS_SOCKET"] = e[envMachinesPairSocket] },
		"listener not loopback":      func(e map[string]string, d string) { e[envMachinesListen] = "0.0.0.0:9443" },
		"key directory not private":  func(e map[string]string, d string) { e[envMachinesServerKey] = "/tmp/never-made/server.key" },
	}
	for name, mut := range other {
		env, d := pairEnv(t)
		mut(env, d)
		if _, key, msg := machinesCheck(machinesEnv(env)); msg == "" || !strings.HasPrefix(key, "machines.") {
			t.Errorf("%s: not refused: %q %q", name, key, msg)
		}
	}
}

func TestTheCheckMakesNoFileAndTheStartMakesThePrivateKeyAndRegistry(t *testing.T) {
	env, d := pairEnv(t)
	var out bytes.Buffer
	rep := &report{out: &out}
	checkMachines(rep, machinesEnv(env), os.Geteuid())
	if rep.refused != 0 || !strings.Contains(out.String(), "pair socket") {
		t.Fatalf("the check: %q", out.String())
	}
	if ents, _ := os.ReadDir(d); len(ents) != 0 {
		t.Fatalf("the check made files: %v", ents)
	}
	h, err := openMachineHub(machinesEnv(env), false)
	if err != nil || h == nil {
		t.Fatalf("%v", err)
	}
	defer h.Close()
	for _, f := range []string{envMachinesServerKey, envMachinesRegistry, envMachinesPairSocket} {
		fi, err := os.Lstat(env[f])
		if err != nil {
			t.Fatalf("%s: %v", f, err)
		}
		if fi.Mode().Perm()&0o077 != 0 {
			t.Errorf("%s is open to others: %v", f, fi.Mode())
		}
	}
	if fi, _ := os.Lstat(env[envMachinesPairSocket]); fi.Mode()&os.ModeSocket == 0 {
		t.Error("the pair socket is not a socket")
	}
}

func TestAReadOnlyProcessOpensNoPairSocketAndMakesNoFile(t *testing.T) {
	env, d := pairEnv(t)
	var buf bytes.Buffer
	log.SetOutput(&buf)
	defer log.SetOutput(os.Stderr)
	if h, err := openMachineHub(machinesEnv(env), true); h != nil || err != nil {
		t.Fatalf("%v %v", h, err)
	}
	if ents, _ := os.ReadDir(d); len(ents) != 0 {
		t.Fatalf("a read-only process made files: %v", ents)
	}
}

func TestThePairSocketGoesWhenTheHubIsClosed(t *testing.T) {
	env, _ := pairEnv(t)
	h, err := openMachineHub(machinesEnv(env), false)
	if err != nil {
		t.Fatal(err)
	}
	h.Close()
	if _, err := os.Lstat(env[envMachinesPairSocket]); err == nil {
		t.Error("the socket file stayed")
	}
	if _, err := callPairSocket(context.Background(), env[envMachinesPairSocket], pairReq{Op: pairOpPending}); err == nil {
		t.Error("a closed socket answered")
	}
}

// the whole way: a code, a machine that joins with it, the owner's list and approval by the short fingerprint, the registry, the removal.
func TestTheOwnersCommandsPairAMachineAndRemoveIt(t *testing.T) {
	env, _ := pairEnv(t)
	var logbuf lockedBuf
	log.SetOutput(&logbuf)
	defer log.SetOutput(os.Stderr)
	h, err := openMachineHub(machinesEnv(env), false)
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()
	sock := env[envMachinesPairSocket]
	call := func(c context.Context, r pairReq) (pairResp, error) { return callPairSocket(c, sock, r) }
	ctx := context.Background()
	var out, errb bytes.Buffer
	if rc := runMachineOwner(ctx, "code", nil, call, &out, &errb); rc != 0 {
		t.Fatalf("code: %d %q", rc, errb.String())
	}
	line := out.String()
	var code string
	for _, f := range strings.Fields(line) {
		if _, ok := machine.ParseCode(f); ok {
			code = f
		}
	}
	if code == "" || !strings.Contains(line, "nodes.test") || !strings.Contains(line, "sha256:") || !strings.Contains(line, "--code -") {
		t.Fatalf("the join line: %q", line)
	}
	if strings.Contains(logbuf.String(), code) {
		t.Fatal("the code is in the log")
	}
	state := filepath.Join(pairDir(t), "state")
	var jout, jerr lockedBuf
	done := make(chan int, 1)
	go func() {
		done <- runMachineJoin(ctx, []string{"nodes.test", "--code", code, "--server-key", serverKeyOf(t, line), "--name", "laptop", "--dial", h.addr, "--state-dir", state}, noEnv, nil, &jout, &jerr, nil)
	}()
	var short, full string
	for i := 0; i < 200 && short == ""; i++ {
		out.Reset()
		runMachineOwner(ctx, "pending", nil, call, &out, &errb)
		if f := strings.Fields(out.String()); len(f) >= 3 && f[0] == "laptop" {
			short, full = f[1], f[2]
		} else {
			time.Sleep(25 * time.Millisecond)
		}
	}
	if short == "" || !strings.HasPrefix(strings.TrimPrefix(full, "sha256:"), short) {
		t.Fatalf("no waiting machine: %q / %q", out.String(), errb.String())
	}
	// a wrong key is refused and nothing is approved
	out.Reset()
	errb.Reset()
	if rc := runMachineOwner(ctx, "approve", []string{"laptop", "000000000000"}, call, &out, &errb); rc == 0 || out.Len() != 0 {
		t.Fatalf("a wrong key was approved: %q", out.String())
	}
	if h.sock == nil || h.h.Pairing() == nil {
		t.Fatal("pairing is off")
	}
	if rc := runMachineOwner(ctx, "approve", []string{"laptop", short}, call, &out, &errb); rc != 0 {
		t.Fatalf("approve: %d %q", rc, errb.String())
	}
	if rc := <-done; rc != 0 {
		t.Fatalf("join: %d %q", rc, jerr.String())
	}
	if !strings.Contains(logbuf.String(), "machine_paired") || !strings.Contains(logbuf.String(), full) {
		t.Errorf("the audit line of the approval holds the fingerprint: %q", logbuf.String())
	}
	reg, err := machine.OpenFileRegistry(env[envMachinesRegistry], false)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := reg.Key("laptop"); !ok {
		t.Fatal("the machine is not in the registry")
	}
	out.Reset()
	if rc := runMachineOwner(ctx, "revoke", []string{"laptop"}, call, &out, &errb); rc != 0 {
		t.Fatalf("revoke: %q", errb.String())
	}
	reg, _ = machine.OpenFileRegistry(env[envMachinesRegistry], false)
	if _, ok := reg.Key("laptop"); ok {
		t.Fatal("the machine is still in the registry")
	}
	if rc := runMachineOwner(ctx, "revoke", []string{"laptop"}, call, &out, &errb); rc == 0 {
		t.Fatal("a second removal said ok")
	}
}

func serverKeyOf(t *testing.T, line string) string {
	t.Helper()
	for _, f := range strings.Fields(line) {
		if machine.ValidFingerprint(f) {
			return f
		}
	}
	t.Fatalf("no fingerprint in %q", line)
	return ""
}

// D164: the approve call carries the FULL fingerprint of the entry that matched, whatever form the person typed; a key that is not one of the waiting entries sends no approve call at all.
func TestApproveCarriesTheFullFingerprintOfTheMatchingEntryOnly(t *testing.T) {
	full := "sha256:" + strings.Repeat("ab", 32)
	other := "sha256:" + strings.Repeat("cd", 32)
	var sent []pairReq
	call := func(_ context.Context, r pairReq) (pairResp, error) {
		sent = append(sent, r)
		if r.Op == pairOpPending {
			return pairResp{OK: true, Waiting: []pairWaiting{{Name: "laptop", Fingerprint: full, Short: "abababababab"}, {Name: "desk", Fingerprint: other, Short: "cdcdcdcdcdcd"}}}, nil
		}
		return pairResp{OK: true}, nil
	}
	approves := func() (n int, last pairReq) {
		for _, r := range sent {
			if r.Op == pairOpApprove {
				n, last = n+1, r
			}
		}
		return
	}
	var out, errb bytes.Buffer
	for _, given := range []string{"abababababab", full, strings.ToUpper("abababababab")} {
		sent = nil
		if rc := runMachineOwner(context.Background(), "approve", []string{"laptop", given}, call, &out, &errb); rc != 0 {
			t.Fatalf("%s: %q", given, errb.String())
		}
		if n, last := approves(); n != 1 || last.Fingerprint != full || last.Name != "laptop" {
			t.Fatalf("%s: %d %+v", given, n, last)
		}
	}
	for name, args := range map[string][]string{
		"another machine's key": {"laptop", "cdcdcdcdcdcd"}, "no such name": {"phone", "abababababab"}, "a short of the wrong length": {"laptop", "ababab"},
		"a whole fingerprint of no entry": {"laptop", "sha256:" + strings.Repeat("ef", 32)}, "not hex": {"laptop", "zzzzzzzzzzzz"},
		"a short that differs in its last digit": {"laptop", "abababababac"}, "a short that differs after four digits": {"laptop", "abab00000000"},
	} {
		sent = nil
		errb.Reset()
		rc := runMachineOwner(context.Background(), "approve", args, call, &out, &errb)
		if rc == 0 {
			t.Errorf("%s: approved", name)
		}
		if n, _ := approves(); n != 0 {
			t.Errorf("%s: an approve call was sent", name)
		}
		if strings.Contains(name, "wrong length") || name == "not hex" { // a value not of its shape is refused before the socket is asked at all
			if len(sent) != 0 || rc != 2 {
				t.Errorf("%s: the socket was asked (%d calls) or the code is %d", name, len(sent), rc)
			}
		}
	}
}

func TestOwnerCommandsTakeExactlyTheirArguments(t *testing.T) {
	call := func(context.Context, pairReq) (pairResp, error) {
		t.Fatal("the socket was called")
		return pairResp{}, nil
	}
	for sub, args := range map[string][]string{"code": {"x"}, "pending": {"x"}, "cancel": {"x"}, "deny": nil, "revoke": {"a", "b"}, "approve": {"laptop"}, "bogus": nil} {
		var out, errb bytes.Buffer
		if rc := runMachineOwner(context.Background(), sub, args, call, &out, &errb); rc != 2 || !strings.Contains(errb.String(), "usage") {
			t.Errorf("%s %v: %d %q", sub, args, rc, errb.String())
		}
	}
}

func TestOwnerCommandsSayAClosedWordInPlainWordsAndNothingElse(t *testing.T) {
	for word, want := range map[string]string{"machines_no_pending_machine": "no waiting machine", "machines_too_many_codes": "cancel", "machines_approve_key_differs": "NOT the one", "weird_word": "weird_word"} {
		call := func(context.Context, pairReq) (pairResp, error) { return pairResp{Error: word}, nil }
		var out, errb bytes.Buffer
		if rc := runMachineOwner(context.Background(), "deny", []string{"laptop"}, call, &out, &errb); rc != 1 || !strings.Contains(errb.String(), want) || out.Len() != 0 {
			t.Errorf("%s: %d %q", word, rc, errb.String())
		}
	}
}

func TestThePairServiceTakesOnlyClosedRequests(t *testing.T) {
	r := newJoinRig(t)
	s := &pairService{p: r.p, host: "nodes.test", serverKey: r.key.Fingerprint()}
	fp := "sha256:" + strings.Repeat("ab", 32)
	for name, req := range map[string]pairReq{
		"unknown op": {Op: "list"}, "empty op": {}, "code with a name": {Op: pairOpCode, Name: "x"}, "pending with a fingerprint": {Op: pairOpPending, Fingerprint: fp},
		"cancel with a name": {Op: pairOpCancel, Name: "x"}, "approve without a fingerprint": {Op: pairOpApprove, Name: "laptop"}, "approve with a short one": {Op: pairOpApprove, Name: "laptop", Fingerprint: "abababababab"},
		"approve with a bad name": {Op: pairOpApprove, Name: "Lap Top", Fingerprint: fp}, "deny with a fingerprint": {Op: pairOpDeny, Name: "laptop", Fingerprint: fp},
		"revoke with a path": {Op: pairOpRevoke, Name: "../x"},
	} {
		if resp := s.handle(req); resp.OK || resp.Error != "pair_bad_request" {
			t.Errorf("%s: %+v", name, resp)
		}
	}
	if resp := s.handle(pairReq{Op: pairOpApprove, Name: "laptop", Fingerprint: fp}); resp.OK || resp.Error != "machines_no_pending_machine" {
		t.Errorf("approve of nobody: %+v", resp)
	}
	if resp := s.handle(pairReq{Op: pairOpRevoke, Name: "ghost"}); resp.OK || resp.Error != "machines_no_machine" {
		t.Errorf("revoke of nobody: %+v", resp)
	}
	if resp := s.handle(pairReq{Op: pairOpDeny, Name: "ghost"}); resp.OK || resp.Error != "machines_no_pending_machine" {
		t.Errorf("deny of nobody: %+v", resp)
	}
	resp := s.handle(pairReq{Op: pairOpCode})
	if !resp.OK || resp.Host != "nodes.test" || resp.ServerKey != r.key.Fingerprint() || resp.Code == "" {
		t.Errorf("code: %+v", resp)
	}
	if n := s.handle(pairReq{Op: pairOpCancel}); !n.OK || n.Count != 1 {
		t.Errorf("cancel: %+v", n)
	}
	for i := 0; i < 8; i++ {
		resp = s.handle(pairReq{Op: pairOpCode})
	}
	if resp.OK || resp.Error != "machines_too_many_codes" {
		t.Errorf("a fifth code: %+v", resp)
	}
}

func TestThePairSocketRefusesUnknownFieldsExtraDocumentsAndBigRequests(t *testing.T) {
	r := newJoinRig(t)
	path := filepath.Join(pairDir(t), "p.sock")
	ps, err := openPairSocket(path, &pairService{p: r.p, host: "nodes.test", serverKey: r.key.Fingerprint()})
	if err != nil {
		t.Fatal(err)
	}
	defer ps.Close()
	if fi, _ := os.Lstat(path); fi.Mode().Perm() != 0o600 {
		t.Errorf("mode %v", fi.Mode())
	}
	raw := func(b []byte) pairResp {
		c, err := net.Dial("unix", path)
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()
		_, _ = c.Write(b)
		_ = c.(*net.UnixConn).CloseWrite()
		var resp pairResp
		_ = json.NewDecoder(io.LimitReader(c, 1<<16)).Decode(&resp)
		return resp
	}
	for name, b := range map[string][]byte{
		"unknown field": []byte(`{"op":"pending","owner":"x"}`), "two documents": []byte(`{"op":"pending"}{"op":"cancel"}`), "not json": []byte(`pending`),
		"too big":                              append([]byte(`{"op":"pending","name":"`), bytes.Repeat([]byte("a"), 2<<10)...),
		"a good request padded past the bound": append([]byte(`{"op":"pending"}`), bytes.Repeat([]byte(" "), 2<<10)...),
	} {
		if resp := raw(b); resp.OK || resp.Error != "pair_bad_request" {
			t.Errorf("%s: %+v", name, resp)
		}
	}
	if resp := raw([]byte(`{"op":"pending"}`)); !resp.OK {
		t.Errorf("a good request: %+v", resp)
	}
}

func TestThePairSocketSlowClientsDoNotStopOthers(t *testing.T) {
	r := newJoinRig(t)
	path := filepath.Join(pairDir(t), "p.sock")
	ps, err := openPairSocket(path, &pairService{p: r.p, host: "nodes.test", serverKey: r.key.Fingerprint()})
	if err != nil {
		t.Fatal(err)
	}
	defer ps.Close()
	var idle []net.Conn
	for i := 0; i < pairMaxConns; i++ {
		c, err := net.Dial("unix", path)
		if err != nil {
			t.Fatal(err)
		}
		idle = append(idle, c)
	}
	defer func() {
		for _, c := range idle {
			c.Close()
		}
	}()
	// the slots are full: one more is dropped, not queued behind the slow ones
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if resp, err := callPairSocket(ctx, path, pairReq{Op: pairOpPending}); err == nil && resp.OK {
		t.Error("a ninth connection was served while eight idle ones held the slots")
	}
	for _, c := range idle { // the idle ones close: the slots are free again
		c.Close()
	}
	idle = nil
	ctx2, cancel2 := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel2()
	var last error
	for i := 0; i < 50; i++ {
		if resp, err := callPairSocket(ctx2, path, pairReq{Op: pairOpPending}); err == nil && resp.OK {
			return
		} else {
			last = err
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("the socket never served again: %v", last)
}

func TestOwnerCommandsFindTheSocketFromTheFlagThenTheEnvironment(t *testing.T) {
	r := newJoinRig(t)
	path := filepath.Join(pairDir(t), "p.sock")
	ps, err := openPairSocket(path, &pairService{p: r.p, host: "nodes.test", serverKey: r.key.Fingerprint()})
	if err != nil {
		t.Fatal(err)
	}
	defer ps.Close()
	var out, errb bytes.Buffer
	if rc := runMachineOwnerCLI(context.Background(), "pending", []string{"--socket", path}, noEnv, &out, &errb); rc != 0 || !strings.Contains(out.String(), "no machine is waiting") {
		t.Fatalf("flag: %d %q %q", rc, out.String(), errb.String())
	}
	out.Reset()
	env := machinesEnv(map[string]string{envMachinesPairSocket: path})
	if rc := runMachineOwnerCLI(context.Background(), "cancel", nil, env, &out, &errb); rc != 0 || !strings.Contains(out.String(), "ended 0") {
		t.Fatalf("env: %d %q %q", rc, out.String(), errb.String())
	}
	errb.Reset()
	if rc := runMachineOwnerCLI(context.Background(), "pending", []string{"--socket", filepath.Join(pairDir(t), "none.sock")}, noEnv, &out, &errb); rc != 1 || !strings.Contains(errb.String(), "cannot be reached") {
		t.Fatalf("no socket: %d %q", rc, errb.String())
	}
}

// an error the library does not name never reaches the person: only a closed word does.
func TestAnUnnamedErrorIsSentAsAClosedWordWithoutItsText(t *testing.T) {
	if w := pairWord(errors.New("open /home/svc/.secret: permission denied")); w != "pair_failed" {
		t.Fatalf("%q", w)
	}
	if w := pairWord(fmt.Errorf("wrapped: %w", machine.ErrNoMachine)); w != "machines_no_machine" {
		t.Fatalf("%q", w)
	}
}

// the listener cannot be opened: the pair socket opened before it is closed again, not left behind.
func TestAListenerThatCannotBeOpenedTakesThePairSocketDownWithIt(t *testing.T) {
	busy, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer busy.Close()
	env, _ := pairEnv(t)
	env[envMachinesListen] = busy.Addr().String()
	if h, err := openMachineHub(machinesEnv(env), false); err == nil || h != nil {
		t.Fatalf("the Bridge started on a busy port: %v", err)
	}
	if _, err := callPairSocket(context.Background(), env[envMachinesPairSocket], pairReq{Op: pairOpPending}); err == nil {
		t.Fatal("the pair socket still answers after the start failed")
	}
}

// the list prints the name, the 12 digits AND the whole fingerprint of each waiting machine: the person compares the first and `approve` binds the second (D164).
func TestPendingPrintsTheNameTheShortAndTheWholeFingerprint(t *testing.T) {
	full := "sha256:" + strings.Repeat("ab", 32)
	call := func(context.Context, pairReq) (pairResp, error) {
		return pairResp{OK: true, Waiting: []pairWaiting{{Name: "laptop", Fingerprint: full, Short: "abababababab", Expires: "2026-12-28T10:00:00Z"}}}, nil
	}
	var out, errb bytes.Buffer
	if rc := runMachineOwner(context.Background(), "pending", nil, call, &out, &errb); rc != 0 {
		t.Fatal(errb.String())
	}
	if f := strings.Fields(out.String()); len(f) < 4 || f[0] != "laptop" || f[1] != "abababababab" || f[2] != full {
		t.Fatalf("%q", out.String())
	}
}

// the socket is found from the configuration when neither the flag nor the environment gives it.
func TestOwnerCommandsFindTheSocketInTheConfiguration(t *testing.T) {
	r := newJoinRig(t)
	sock := filepath.Join(pairDir(t), "p.sock")
	ps, err := openPairSocket(sock, &pairService{p: r.p, host: "nodes.test", serverKey: r.key.Fingerprint()})
	if err != nil {
		t.Fatal(err)
	}
	defer ps.Close()
	cfg := filepath.Join(pairDir(t), "cirak.json")
	if err := os.WriteFile(cfg, []byte(`{"machines":{"pair_socket":"`+sock+`"}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	var out, errb bytes.Buffer
	if rc := runMachineOwnerCLI(context.Background(), "pending", []string{"--config", cfg}, noEnv, &out, &errb); rc != 0 || !strings.Contains(out.String(), "no machine is waiting") {
		t.Fatalf("%d %q %q", rc, out.String(), errb.String())
	}
}

// FIX-2308 (#2321 P3-1): an operation the socket does not know is never logged as written (a newline would forge a log line); a known one is.
func TestThePairLogNeverPrintsAnUnknownOperationAsWritten(t *testing.T) {
	for _, op := range []string{pairOpCode, pairOpPending, pairOpApprove, pairOpDeny, pairOpRevoke, pairOpCancel} {
		if got := pairLogOp(op); got != op {
			t.Errorf("%s logged as %q", op, got)
		}
	}
	for _, op := range []string{"", "x\nmachine audit: event=machine_approved machine=evil", "CODE", strings.Repeat("a", 5000)} {
		if got := pairLogOp(op); got != "unknown" {
			t.Errorf("%q logged as %q", op, got)
		}
	}
}

// the same, through the socket: the request with a newline in "op" leaves no second line in the log.
func TestAForgedOpLeavesOneLogLineThroughTheSocket(t *testing.T) {
	var buf bytes.Buffer
	old := log.Writer()
	log.SetOutput(&buf)
	defer log.SetOutput(old)
	c1, c2 := net.Pipe()
	go func() {
		_, _ = c2.Write([]byte(`{"op":"x\nmachine audit: event=machine_approved machine=evil"}`))
		_ = c2.Close()
	}()
	serveOnePair(c1, &pairService{})
	if n := strings.Count(strings.TrimSpace(buf.String()), "\n"); n != 0 || strings.Contains(buf.String(), "evil") {
		t.Fatalf("the log has a forged line:\n%s", buf.String())
	}
	if !strings.Contains(buf.String(), "op=unknown") {
		t.Fatalf("the refusal is not logged as unknown:\n%s", buf.String())
	}
}

// FIX-2308 (#2321 P3-2, mutant B7): a connection has five seconds to send its request (the default is pinned), and one that sends nothing is closed.
func TestAPairConnectionThatSendsNothingIsClosedAfterTheReadLife(t *testing.T) {
	if pairReadDefault != 5*time.Second || pairReadLife != pairReadDefault {
		t.Fatalf("the read life is %v (default %v), the contract is 5 s", pairReadLife, pairReadDefault)
	}
	pairReadLife = 300 * time.Millisecond
	defer func() { pairReadLife = pairReadDefault }()
	c1, c2 := net.Pipe()
	defer c2.Close()
	go func() { _, _ = io.Copy(io.Discard, c2) }() // the refusal it writes is read and dropped
	done := make(chan struct{})
	go func() { serveOnePair(c1, &pairService{}); close(done) }()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("a connection that sends nothing is still held")
	}
}

// FIX-2308 (#2321 P3-2, mutant B6): with eight requests in progress the ninth connection is closed at once, not queued.
func TestTheNinthPairConnectionIsDroppedNotQueued(t *testing.T) {
	d, err := os.MkdirTemp("", "pn")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(d)
	_ = os.Chmod(d, 0o700)
	sock := filepath.Join(d, "p.sock")
	ps, err := openPairSocket(sock, &pairService{})
	if err != nil {
		t.Fatal(err)
	}
	defer ps.Close()
	var held []net.Conn
	defer func() {
		for _, c := range held {
			c.Close()
		}
	}()
	for i := 0; i < pairMaxConns; i++ {
		c, err := net.Dial("unix", sock)
		if err != nil {
			t.Fatal(err)
		}
		held = append(held, c) // sends nothing: its slot stays taken
	}
	time.Sleep(300 * time.Millisecond) // the server has accepted and holds them
	ninth, err := net.Dial("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	defer ninth.Close()
	_ = ninth.SetReadDeadline(time.Now().Add(2 * time.Second))
	if n, err := ninth.Read(make([]byte, 8)); err == nil || n != 0 || strings.Contains(err.Error(), "timeout") {
		t.Fatalf("the ninth connection was not dropped: n=%d err=%v", n, err)
	}
	// and the first eight are still held (the drop did not end one of them)
	_ = held[0].SetReadDeadline(time.Now().Add(200 * time.Millisecond))
	if _, err := held[0].Read(make([]byte, 8)); err == nil || !strings.Contains(err.Error(), "timeout") {
		t.Fatalf("a held connection was ended: %v", err)
	}
}

// FIX-2308 (#2321 P3-2, mutant B1): the word the socket gives when the key differs is said in its own sentence, and every closed word the socket can give has one.
func TestEveryClosedWordOfThePairSocketIsSaidInItsOwnSentence(t *testing.T) {
	for _, e := range []error{machine.ErrTooManyCodes, machine.ErrNoPending, machine.ErrNoMachine, machine.ErrApproveKey, machine.ErrPairRegistry, machine.ErrRegistryFull, machine.ErrMachineKnown} {
		if machinePairWords[e.Error()] == "" {
			t.Errorf("%s has no sentence", e)
		}
	}
	for _, w := range []string{"pair_bad_request", "pair_failed"} {
		if machinePairWords[w] == "" {
			t.Errorf("%s has no sentence", w)
		}
	}
	// the approve whose entry is found, and the socket refuses the key at the last step
	fp := "sha256:" + strings.Repeat("ab", 32)
	call := func(_ context.Context, r pairReq) (pairResp, error) {
		if r.Op == pairOpPending {
			return pairResp{OK: true, Waiting: []pairWaiting{{Name: "laptop", Fingerprint: fp, Short: machine.ShortFingerprint(fp)}}}, nil
		}
		return pairResp{Error: "machines_approve_key_differs"}, nil
	}
	var out, errb bytes.Buffer
	if rc := runMachineOwner(context.Background(), "approve", []string{"laptop", machine.ShortFingerprint(fp)}, call, &out, &errb); rc != 1 || out.Len() != 0 {
		t.Fatalf("rc=%d out=%q", rc, out.String())
	}
	if s := errb.String(); !strings.Contains(s, "NOT the one you gave") || !strings.Contains(s, "nothing was approved") || strings.Contains(s, "refused (") {
		t.Fatalf("the sentence of a key that differs: %q", s)
	}
}

// FIX-2308 (#2321 P3-3): a flag before the words gives the usage; a configuration that cannot be read is said, not taken for "no socket".
func TestTheOwnerCLIGivesUsageForAFlagBeforeTheWordsAndSaysAnUnreadableConfiguration(t *testing.T) {
	var out, errb bytes.Buffer
	env := machinesEnv(nil)
	if rc := runMachineOwnerCLI(context.Background(), "approve", []string{"--socket", "/nonexistent/p.sock", "laptop", "000000000000"}, env, &out, &errb); rc != 2 || !strings.Contains(errb.String(), "usage: cirak machine") {
		t.Fatalf("a flag before the words: rc=%d %q", rc, errb.String())
	}
	errb.Reset()
	bad := filepath.Join(t.TempDir(), "absent.json")
	rc := runMachineOwnerCLI(context.Background(), "pending", []string{"--config", bad}, env, &out, &errb)
	if rc != 1 || !strings.Contains(errb.String(), "configuration cannot be read") || strings.Contains(errb.String(), "no pair socket") {
		t.Fatalf("an unreadable configuration: rc=%d %q", rc, errb.String())
	}
}

// FIX-2308 (#2321 P3-4): a refusal after the pairing was given to the hub ends it: nothing of the hub is left running, and the registry file is free again.
func TestARefusedPairSocketLeavesNoHubListeningAndTheNextStartWorks(t *testing.T) {
	env, d := pairEnv(t)
	env[envMachinesListen] = "127.0.0.1:0"
	// a foreign file at the socket path: openPairSocket refuses
	if err := os.WriteFile(env[envMachinesPairSocket], []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if h, err := openMachineHub(machinesEnv(env), false); err == nil || h != nil || !strings.Contains(err.Error(), "machines.pair_socket") {
		t.Fatalf("%v %v", h, err)
	}
	if err := os.Remove(env[envMachinesPairSocket]); err != nil {
		t.Fatal(err)
	}
	h, err := openMachineHub(machinesEnv(env), false)
	if err != nil || h == nil {
		t.Fatalf("the start after a refusal: %v (%s)", err, d)
	}
	h.Close()
}
