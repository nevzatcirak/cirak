//go:build linux

package main

import (
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// FIX-SECOND-SERVE (incident #2315): a bare `cirak` started with the live host's environment replaced the unix socket files of the running Bridge and then died on the
// taken TCP port, and the console was cut off until a restart. These tests are the incident, as the real process: a live instance keeps answering on its sockets while a
// second one is started with the same configuration.

// serveRig is the sandbox of one configuration: a private directory with the sockets, the token, the roots and the lock directory, and the environment of a daemon that
// opens every socket of the Bridge that needs no further service.
type serveRig struct {
	t     *testing.T
	bin   string
	dir   string
	addr  string
	env   []string
	socks []string
}

func newServeRig(t *testing.T) *serveRig {
	t.Helper()
	bin := builtBinary(t)
	dir := privDir(t)
	addr := freeAddr(t) // the first daemon of a rig is started with startFirst, which tries another address when this one is taken before it listens (FLAKY-5)
	sockDir := filepath.Join(dir, "run")
	if err := os.Mkdir(sockDir, 0o700); err != nil {
		t.Fatal(err)
	}
	locks := filepath.Join(dir, "locks")
	if err := os.Mkdir(locks, 0o700); err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(dir, "root")
	if err := os.Mkdir(root, 0o700); err != nil {
		t.Fatal(err)
	}
	r := &serveRig{t: t, bin: bin, dir: dir, addr: addr}
	// the two sockets a daemon opens with no further service (the others go through the same admin.Listen, tested in internal/admin)
	named := map[string]string{
		"CIRAK_ADMIN_SOCKET":     "admin.sock",
		"CIRAK_DASHBOARD_SOCKET": "dashboard.sock",
	}
	r.env = []string{
		"PATH=" + os.Getenv("PATH"), "HOME=" + filepath.Join(dir, "home"), "XDG_RUNTIME_DIR=" + sockDir, "OPENCODE_URL=http://127.0.0.1:1",
		"CIRAK_LISTEN=" + addr, "CIRAK_TOKEN=" + strings.Repeat("s", 40), "CIRAK_ALLOWED_ROOTS=" + root, // no session list: nothing is locked at start (ADR-029 A1), as on the host of the incident
		"CIRAK_WRITER_LOCK_DIR=" + locks,
	}
	for k, name := range named {
		p := filepath.Join(sockDir, name)
		r.env = append(r.env, k+"="+p)
		r.socks = append(r.socks, p)
	}
	if err := os.Mkdir(filepath.Join(dir, "home"), 0o700); err != nil {
		t.Fatal(err)
	}
	return r
}

// start runs one daemon of the rig's configuration and returns it, its output and a channel that is closed when it exits.
func (r *serveRig) start(args ...string) (*exec.Cmd, *lockedBuffer, chan struct{}) {
	r.t.Helper()
	c := exec.Command(r.bin, args...)
	c.Env = r.env
	var buf lockedBuffer
	c.Stdout, c.Stderr = &buf, &buf
	if err := c.Start(); err != nil {
		r.t.Fatal(err)
	}
	done := make(chan struct{})
	go func() { _ = c.Wait(); close(done) }()
	r.t.Cleanup(func() {
		_ = c.Process.Signal(syscall.SIGTERM)
		select {
		case <-done:
		case <-time.After(10 * time.Second):
			_ = c.Process.Kill()
		}
	})
	return c, &buf, done
}

// waitAnswering waits until the daemon answers on its TCP listener and on every socket.
func (r *serveRig) waitAnswering(buf *lockedBuffer, done chan struct{}) {
	r.t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		select {
		case <-done:
			r.t.Fatalf("the daemon exited before it answered:\n%s", buf.String())
		default:
		}
		if r.tcpAnswers() && len(r.answering()) == len(r.socks) { // the sockets are bound before the TCP listener answers
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	r.t.Fatalf("the daemon never answered on %s and every socket (answering: %v)\n%s", r.addr, r.answering(), buf.String())
}

// startFirst starts the first daemon of a rig and waits until it answers on its TCP listener and on every socket. A port taken between its choice and the daemon's listening is
// tried again with another, only for the daemon's refusal of exactly that address (FLAKY-5, see freeaddr_test.go).
func (r *serveRig) startFirst(args ...string) (c *exec.Cmd, buf *lockedBuffer, done chan struct{}) {
	r.t.Helper()
	r.up(func() (*lockedBuffer, chan struct{}) { c, buf, done = r.start(args...); return buf, done })
	return c, buf, done
}

// up runs launch (which starts one daemon of the rig) on a free address, as startFirst does, for the starts that are not r.start.
func (r *serveRig) up(launch func() (*lockedBuffer, chan struct{})) {
	r.t.Helper()
	onFreeAddr(r.t, func(addr string) (string, bool) {
		r.setAddr(addr)
		buf, done := launch()
		up := r.answersOrEnds(buf, done)
		return buf.String(), !up // the output is read after the wait: the daemon's refusal is in it
	})
}

// setAddr gives the rig another listen address.
func (r *serveRig) setAddr(addr string) {
	r.addr = addr
	env := make([]string, 0, len(r.env))
	for _, e := range r.env {
		if strings.HasPrefix(e, "CIRAK_LISTEN=") {
			e = "CIRAK_LISTEN=" + addr
		}
		env = append(env, e)
	}
	r.env = env
}

// answersOrEnds is waitAnswering that reports the daemon's end (false) instead of failing on it.
func (r *serveRig) answersOrEnds(buf *lockedBuffer, done chan struct{}) bool {
	r.t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		select {
		case <-done:
			return false
		default:
		}
		if r.tcpAnswers() && len(r.answering()) == len(r.socks) {
			return true
		}
		time.Sleep(50 * time.Millisecond)
	}
	r.t.Fatalf("the daemon never answered on %s and every socket (answering: %v)\n%s", r.addr, r.answering(), buf.String())
	return false
}

func (r *serveRig) tcpAnswers() bool {
	c := &http.Client{Timeout: 2 * time.Second}
	resp, err := c.Post("http://"+r.addr+"/mcp", "application/json", strings.NewReader("{}"))
	if err != nil {
		return false
	}
	resp.Body.Close()
	return resp.StatusCode == http.StatusUnauthorized
}

// answering lists the sockets a connection is accepted on.
func (r *serveRig) answering() []string {
	var out []string
	for _, p := range r.socks {
		if c, err := net.DialTimeout("unix", p, time.Second); err == nil {
			c.Close()
			out = append(out, p)
		}
	}
	return out
}

// inodes is the identity of each socket file: a socket that was removed and bound again is another inode.
func (r *serveRig) inodes() map[string]uint64 {
	m := map[string]uint64{}
	for _, p := range r.socks {
		var st syscall.Stat_t
		if err := syscall.Lstat(p, &st); err == nil {
			m[p] = st.Ino
		}
	}
	return m
}

// waitExit waits for a daemon that must refuse and returns its exit code.
func waitExit(t *testing.T, c *exec.Cmd, buf *lockedBuffer, done chan struct{}) int {
	t.Helper()
	select {
	case <-done:
	case <-time.After(20 * time.Second):
		t.Fatalf("the second daemon did not stop by itself:\n%s", buf.String())
	}
	return c.ProcessState.ExitCode()
}

// The incident: the live instance answers on its TCP listener and on every socket; a second start of the same configuration refuses, names the running service, and
// changes nothing: every socket file is the same file and still answers, and the first instance still serves.
func TestASecondStartRefusesAndLeavesTheLiveBridgesSocketsAlone(t *testing.T) {
	r := newServeRig(t)
	_, buf1, done1 := r.startFirst()
	before := r.inodes()
	if len(before) != len(r.socks) {
		t.Fatalf("the first daemon made %d of %d sockets", len(before), len(r.socks))
	}
	c2, buf2, done2 := r.start("serve")
	code := waitExit(t, c2, buf2, done2)
	out := buf2.String()
	if code == 0 {
		t.Fatalf("the second daemon exited 0:\n%s", out)
	}
	after := r.inodes()
	for p, ino := range before {
		if after[p] != ino {
			t.Errorf("the second start replaced %s (inode %d, now %d)", filepath.Base(p), ino, after[p])
		}
	}
	if got := r.answering(); len(got) != len(r.socks) {
		t.Errorf("after the second start only %d of %d sockets answer: %v", len(got), len(r.socks), got)
	}
	if !r.tcpAnswers() {
		t.Error("the first daemon no longer answers on its TCP listener")
	}
	if !strings.Contains(out, "is already running") || !strings.Contains(out, r.addr) || !strings.Contains(out, "nothing was changed") {
		t.Errorf("the refusal does not name the running service in plain words:\n%s", out)
	}
	for _, p := range r.socks {
		if strings.Contains(out, "listen on") && strings.Contains(out, filepath.Base(p)) {
			t.Errorf("the second daemon reached the socket %s:\n%s", filepath.Base(p), out)
		}
	}
	select {
	case <-done1:
		t.Fatalf("the first daemon stopped:\n%s", buf1.String())
	default:
	}
}

// The order of the start (FIX-SECOND-SERVE): the TCP listener is bound before any lock, state, audit file or socket is opened, so a second start that finds the
// address taken has changed nothing. The calls are found in main's source; each must come after bindBridge.
func TestTheBridgeBindsItsTCPListenerBeforeAnyLockStateOrSocket(t *testing.T) {
	b, err := os.ReadFile("main.go")
	if err != nil {
		t.Fatal(err)
	}
	src := string(b)
	main := src[strings.Index(src, "\nfunc main() {"):]
	bind := strings.Index(main, "bindBridge(cfg.addr")
	if bind < 0 {
		t.Fatal("main does not bind the Bridge's listener")
	}
	for _, call := range []string{
		"execution.OpenSessionLocks(", "acquireOpenCodeOwnership(", "startWorkspaces(", "openClaudeAt(", "openLifecycle(", "openAdmin(", "openOAuth(", "openProjects(",
		"wirePublish(", "startIncarnation(", "previousStopRow(", "openDashboardWith(", "openProjectsSocketRemove(", "openExtensionsSocket(", "openProfilesSocket(",
		"openWorkspacesSocket(", "openMachineHub(", "openLoginSocket(", "openWorkersSocket(",
	} {
		i := strings.Index(main, call)
		if i < 0 {
			t.Errorf("main no longer calls %s: update this list", call)
			continue
		}
		if i < bind {
			t.Errorf("main calls %s before it binds its TCP listener: a second start would change it before it refuses", call)
		}
	}
	probe := strings.Index(main, "refuseLiveSockets(")
	if probe < bind {
		t.Error("the configured sockets are not probed right after the bind (FIX-2324)")
	}
	for _, call := range []string{"execution.OpenSessionLocks(", "acquireOpenCodeOwnership(", "startWorkspaces(", "openClaudeAt(", "openLifecycle(", "openAdmin("} {
		if i := strings.Index(main, call); i >= 0 && i < probe {
			t.Errorf("main calls %s before it probes the configured sockets", call)
		}
	}
	if !strings.Contains(main[:bind+200], "secondStartRefusal(") {
		t.Error("a taken address is not refused with the plain sentence")
	}
}

// A clean restart (SIGTERM, then a new start; an upgrade's restart is the same stop and start of the new binary) and a crash (SIGKILL: the socket files stay,
// nobody answers on them) both start again by themselves: there is no lock file to go stale, the kernel frees the TCP address with the process, and a socket file
// nobody answers on is removed.
func TestTheBridgeStartsAgainAfterACleanStopAndAfterACrash(t *testing.T) {
	r := newServeRig(t)
	c1, buf1, done1 := r.startFirst()
	_ = c1.Process.Signal(syscall.SIGTERM)
	select {
	case <-done1:
	case <-time.After(10 * time.Second):
		t.Fatalf("no clean stop:\n%s", buf1.String())
	}
	c2, buf2, done2 := r.start("serve")
	r.waitAnswering(buf2, done2)

	// the crash of the second one: its socket files stay behind
	c3, buf3, done3 := r.start() // this one finds the second running and refuses: the second is still the live one
	if code := waitExit(t, c3, buf3, done3); code == 0 {
		t.Fatalf("a third start beside a running one exited 0:\n%s", buf3.String())
	}
	_ = c2.Process.Kill() // a crash: no shutdown, the socket files are not removed
	select {
	case <-done2:
	case <-time.After(10 * time.Second):
		t.Fatal("the killed daemon did not end")
	}
	if left := r.inodes(); len(left) != len(r.socks) {
		t.Fatalf("a crash is expected to leave the socket files behind: %v", left)
	}
	if got := r.answering(); len(got) != 0 {
		t.Fatalf("a socket answers after the crash: %v", got)
	}
	_, buf4, done4 := r.start()
	r.waitAnswering(buf4, done4) // every socket answers again: the files nobody answered on were removed and bound anew
}

// A bare `cirak` typed on a terminal (to see what it is) prints the help and starts nothing, even with a full configuration in its environment (incident #2315
// began this way). A terminal on standard input or on standard output is enough. The service units start the bare command with neither (systemd gives /dev/null
// and the journal): they go on serving, as every boot test of this package shows; `cirak serve` on a terminal serves on purpose.
func TestABareCirakOnATerminalPrintsTheHelpAndStartsNothing(t *testing.T) {
	r := newServeRig(t)
	for _, on := range []string{"stdin", "stdout"} {
		master, slave := openPTY(t)
		_ = master
		outPath := filepath.Join(r.dir, "out-"+on)
		out, err := os.Create(outPath)
		if err != nil {
			t.Fatal(err)
		}
		null, err := os.Open(os.DevNull)
		if err != nil {
			t.Fatal(err)
		}
		c := exec.Command(r.bin)
		c.Env = r.env
		c.Stdin, c.Stdout, c.Stderr = null, out, out
		if on == "stdin" {
			c.Stdin = slave
		} else {
			c.Stdout = slave
			c.Stderr = out
		}
		done := make(chan error, 1)
		if err := c.Start(); err != nil {
			t.Fatal(err)
		}
		go func() { done <- c.Wait() }()
		select {
		case err := <-done:
			if err != nil {
				t.Errorf("%s: a bare cirak on a terminal did not exit 0: %v", on, err)
			}
		case <-time.After(10 * time.Second):
			_ = c.Process.Kill()
			t.Fatalf("%s: a bare cirak on a terminal started serving", on)
		}
		out.Close()
		null.Close()
		if on == "stdin" {
			log := readF(t, outPath)
			if !strings.Contains(log, "usage:") || !strings.Contains(log, "starts nothing") || !strings.Contains(log, "cirak serve") {
				t.Errorf("stdin: the help and the note are missing:\n%s", log)
			}
		}
		if len(r.inodes()) != 0 || r.tcpAnswers() {
			t.Errorf("%s: a bare cirak on a terminal opened a socket or the listener", on)
		}
	}
	// `cirak serve` with a terminal on standard input serves: the explicit command is the way to run it in the foreground
	r.up(func() (*lockedBuffer, chan struct{}) { // FLAKY-5: a port taken before the daemon listened is tried again, see freeaddr_test.go
		master, slave := openPTY(t)
		_ = master
		c := exec.Command(r.bin, "serve")
		c.Env = r.env
		var buf lockedBuffer
		c.Stdin, c.Stdout, c.Stderr = slave, &buf, &buf
		if err := c.Start(); err != nil {
			t.Fatal(err)
		}
		done := make(chan struct{})
		go func() { _ = c.Wait(); close(done) }()
		t.Cleanup(func() { _ = c.Process.Kill() })
		return &buf, done
	})
}

// snapshot is every file under dir: its path, kind, size, modification time and inode. A start that changes nothing leaves the same snapshot.
func snapshot(t *testing.T, dir string) map[string]string {
	t.Helper()
	m := map[string]string{}
	_ = filepath.Walk(dir, func(p string, fi os.FileInfo, err error) error {
		if err != nil {
			return nil
		}
		var ino uint64
		if st, ok := fi.Sys().(*syscall.Stat_t); ok {
			ino = st.Ino
		}
		m[p] = fi.Mode().String() + " " + strconv.FormatInt(fi.Size(), 10) + " " + fi.ModTime().String() + " " + strconv.FormatUint(ino, 10)
		return nil
	})
	return m
}

// FIX-2324 (#2320 P2-1): a configuration copied with ANOTHER port (the same sockets, the same state) gets past the TCP bind; it must still refuse before anything
// that opens or writes (the workspaces, the Claude adapter, the lifecycle state and, in docker mode, the recovery of removals), at the first sockets it meets: the
// configured socket paths are probed right after the bind, without removing anything. No file changes, the plain sentence is said, and the live Bridge's own audit
// gains no line from the probe (#2320 P3-1).
func TestASecondStartOnAnotherPortRefusesBeforeItOpensAnything(t *testing.T) {
	r := newServeRig(t)
	_, buf1, _ := r.startFirst()
	time.Sleep(200 * time.Millisecond)
	before := snapshot(t, r.dir)
	liveLog := len(buf1.String())
	other := freeAddr(t) // the second daemon is refused by the socket probe, whatever happens to this address
	second := &serveRig{t: t, bin: r.bin, dir: r.dir, addr: other, socks: r.socks}
	for _, e := range r.env {
		if strings.HasPrefix(e, "CIRAK_LISTEN=") {
			e = "CIRAK_LISTEN=" + other
		}
		second.env = append(second.env, e)
	}
	c2, buf2, done2 := second.start("serve")
	code := waitExit(t, c2, buf2, done2)
	out := buf2.String()
	if code == 0 {
		t.Fatalf("the second daemon exited 0:\n%s", out)
	}
	if !strings.Contains(out, "a process answers on the") || !strings.Contains(out, "already running") || !strings.Contains(out, "nothing was changed") {
		t.Errorf("the refusal is not the plain sentence:\n%s", out)
	}
	for _, later := range []string{"lifecycle:", "projects are off", "permission relay", "dashboard (read-only) listening"} { // the lines of the steps after the probe
		if strings.Contains(out, later) {
			t.Errorf("the second daemon reached a later step (%q) before it refused:\n%s", later, out)
		}
	}
	time.Sleep(300 * time.Millisecond)
	after := snapshot(t, r.dir)
	for p, v := range before {
		if after[p] != v {
			t.Errorf("the second start changed %s: %q -> %q", p, v, after[p])
		}
	}
	for p := range after {
		if _, ok := before[p]; !ok {
			t.Errorf("the second start made %s", p)
		}
	}
	if tail := buf1.String()[liveLog:]; strings.Contains(tail, "guard_release") || strings.Contains(tail, "refused") {
		t.Errorf("the probe left a line in the live Bridge's audit:\n%s", tail)
	}
	if got := r.answering(); len(got) != len(r.socks) || !r.tcpAnswers() {
		t.Errorf("the live Bridge stopped answering: %v", got)
	}
}

// Every socket the Bridge opens through admin.Listen (and the dashboard's) is probed at the start: its key is in liveSocketKeys. A new socket (the machines' pair
// socket of PR #2308, for one) turns this red until it is added.
func TestEverySocketOfTheBridgeIsProbedAtTheStart(t *testing.T) {
	keys, err := os.ReadFile("secondserve.go")
	if err != nil {
		t.Fatal(err)
	}
	list := string(keys)
	files, _ := filepath.Glob("*.go")
	n := 0
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		b, _ := os.ReadFile(f)
		src := string(b)
		if !strings.Contains(src, "admin.Listen(") {
			continue
		}
		found := regexp.MustCompile(`path := env\(([^)]+)\)`).FindAllStringSubmatch(src, -1)
		if len(found) == 0 { // an opener that is given its path (the pair socket of #2308 is) names its key in `var pairSocketKey = KEY`
			found = regexp.MustCompile(`\bpairSocketKey = (\w+)`).FindAllStringSubmatch(src, -1)
		}
		if len(found) == 0 {
			t.Errorf("%s opens a socket through admin.Listen and its key is not read as `path := env(KEY)`: add the key to liveSocketKeys and make it visible here", f)
		}
		for _, m := range found {
			n++
			if !strings.Contains(list, m[1]+",") {
				t.Errorf("%s opens a socket from %s that the start does not probe (liveSocketKeys)", f, m[1])
			}
		}
	}
	if n < 8 {
		t.Fatalf("found %d socket openers, expected at least 8", n)
	}
	if !strings.Contains(list, `"CIRAK_DASHBOARD_SOCKET",`) {
		t.Error("the dashboard socket is not probed")
	}
}

// The same with a session list: the writer lock (taken after the bind) would stop the second start with "writer ownership unavailable"; the probe comes first, so
// the refusal is the plain sentence about the live Bridge's socket, and the lock directory is not touched.
func TestASecondStartOnAnotherPortIsRefusedBeforeTheWriterLock(t *testing.T) {
	r := newServeRig(t)
	r.env = append(r.env, "CIRAK_ALLOWED_SESSIONS=ses_second")
	r.startFirst()
	other := freeAddr(t) // the second daemon is refused by the socket probe, whatever happens to this address
	second := &serveRig{t: t, bin: r.bin, dir: r.dir, addr: other, socks: r.socks}
	for _, e := range r.env {
		if strings.HasPrefix(e, "CIRAK_LISTEN=") {
			e = "CIRAK_LISTEN=" + other
		}
		second.env = append(second.env, e)
	}
	c2, buf2, done2 := second.start()
	if code := waitExit(t, c2, buf2, done2); code == 0 {
		t.Fatalf("the second daemon exited 0:\n%s", buf2.String())
	}
	out := buf2.String()
	if !strings.Contains(out, "a process answers on the") || strings.Contains(out, "writer ownership") {
		t.Fatalf("the second start was not refused at the probe, before the writer lock:\n%s", out)
	}
}

// Review #2325 P2-1: when the first socket two configurations share is NOT the admin socket (here only the dashboard socket is configured), the second start used to
// open the lifecycle, the projects and the run record (previousStopRow, which can rewrite the record) and, in docker mode, recover removals, before the dashboard
// socket refused it. The probe right after the bind refuses it before any of them: none of their lines is in its output and no file changes.
func TestSecondStartOnTheDashboardSocketOnly(t *testing.T) {
	r := newServeRig(t)
	var env []string
	for _, e := range r.env {
		if !strings.HasPrefix(e, "CIRAK_ADMIN_SOCKET=") {
			env = append(env, e)
		}
	}
	r.env = env
	var socks []string
	for _, p := range r.socks {
		if filepath.Base(p) == "dashboard.sock" {
			socks = append(socks, p)
		}
	}
	r.socks = socks
	r.startFirst()
	time.Sleep(200 * time.Millisecond)
	before := snapshot(t, r.dir)
	other := freeAddr(t) // the second daemon is refused by the socket probe, whatever happens to this address
	second := &serveRig{t: t, bin: r.bin, dir: r.dir, addr: other, socks: r.socks}
	for _, e := range r.env {
		if strings.HasPrefix(e, "CIRAK_LISTEN=") {
			e = "CIRAK_LISTEN=" + other
		}
		second.env = append(second.env, e)
	}
	c2, buf2, done2 := second.start()
	if code := waitExit(t, c2, buf2, done2); code == 0 {
		t.Fatalf("the second daemon exited 0:\n%s", buf2.String())
	}
	out := buf2.String()
	if !strings.Contains(out, "a process answers on the socket") || !strings.Contains(out, "dashboard.sock") {
		t.Fatalf("not refused at the dashboard socket's probe:\n%s", out)
	}
	for _, later := range []string{"lifecycle:", "projects are off", "permission relay"} {
		if strings.Contains(out, later) {
			t.Errorf("the second daemon opened %q before it refused:\n%s", later, out)
		}
	}
	after := snapshot(t, r.dir)
	for p, v := range before {
		if after[p] != v {
			t.Errorf("the second start changed %s", p)
		}
	}
}
