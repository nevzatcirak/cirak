//go:build kind

package kubernetes

import (
	"bufio"
	"bytes"
	"context"
	"io"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/nevzatcirak/cirak/internal/adapters/claudecode/runner"
	"github.com/nevzatcirak/cirak/internal/workspace"
	"github.com/nevzatcirak/cirak/internal/workspace/docker"
	"github.com/nevzatcirak/cirak/internal/workspace/wsrun"
)

// The kind job of .github/workflows/kubernetes.yml (K8S-3, tasks #2574 and #2603): the provider against a real API server, as Cirak's own ServiceAccount (a token made for it,
// so every call has exactly the Role's rights, `get` and `create` on pods/exec included, D195 (1)), in a cluster where the manifests of deploy/kubernetes are applied.
//
// It proves:
//   - a command really runs in the workspace pod and its exit code comes back (pods/exec over a WebSocket);
//   - the workspace's files survive a stop and a start (the claim stays);
//   - a workspace has no DNS and reaches nothing but proxy pods (D195 (2));
//   - a workspace's proxy serves it and refuses another workspace (D195 (3)): the REAL cirak-egress-proxy runs in each proxy pod, built on the runner and streamed into the
//     pod's /tmp by the job's admin (no image is built or loaded, DQ-K8S-4), so its credential check is the product's own.
//
//   - K8S-5 (task #2640): a Claude run in the pod is the real wrapper over pods/exec (input frames, output, marker, the kubelet's status, an interrupt), with the pinned
//     settings read-only and the CLI's directory on the claim, kept over a stop and a start.
//
// The workspace image is the job's agnhost stand-in (pinned by digest): `pause`, plus its sh, bash, base64, head and timeout for the checks.
//
// Environment: CIRAK_KIND_SERVER (https URL), CIRAK_KIND_CA_FILE, CIRAK_KIND_TOKEN_FILE, CIRAK_KIND_IMAGE, CIRAK_KIND_PROXY_BINARY (a static cirak-egress-proxy),
// CIRAK_KIND_DENIED (an address:port in the cluster a workspace must not reach), CIRAK_KIND_PUBLIC (a public address:port it must not reach either), CIRAK_KIND_DNS (the
// cluster DNS address:port). kubectl on PATH with the job's admin configuration, used only to put the proxy binary into the proxy pods.

const kindHost = "proxy.golang.org" // the one name the kind template allows; the proxy resolves it and dials it on 443

const kindBin = HomeDir + "/bin" // where the Claude step puts the wrapper and the stub CLI

const kindWitnessWrapper = "/tmp/cirak-ws-run" // where the Claude step puts the wrapper in the witness container (its own memory /tmp)

// kindStub is the stand-in for the CLI: it prints where it runs and what it was given; with --sleep it waits to be interrupted.
const kindStub = `#!/bin/sh
case " $* " in *" --sleep "*) echo sleeping; sleep 60; exit 0;; esac
case " $* " in *" --leave "*) bash -c 'set -m; sleep 45 </dev/null >/dev/null 2>&1 &'; echo left; exit 0;; esac
read -r line
echo "stub $(pwd) $HOME $CLAUDE_CONFIG_DIR $GIT_CONFIG_GLOBAL $line"
echo "stub stderr" >&2
test -r "$CLAUDE_CONFIG_DIR/settings.json" && ! test -w "$CLAUDE_CONFIG_DIR/settings.json" && touch "$CLAUDE_CONFIG_DIR/kept" && echo pinned
`

func kindEnv(t *testing.T, k string) string {
	t.Helper()
	v := os.Getenv(k)
	if v == "" {
		t.Fatalf("%s is not set", k)
	}
	return v
}

// connectScript sends one CONNECT for kindHost to the proxy at $1:3128 from the workspace pod and prints the status line. $2 is "own" (the workspace's own credential, read
// from its environment inside the pod: the test never sees it) or "none".
const connectScript = `exec 3<>/dev/tcp/$1/3128 || exit 9
auth=""
if [ "$2" = own ]; then auth="Proxy-Authorization: Basic $(printf 'cirak:%s' "$CIRAK_PROXY_PASSWORD" | base64 | tr -d '\n')"$'\r\n'; fi
printf 'CONNECT ` + kindHost + `:443 HTTP/1.1\r\nHost: ` + kindHost + `:443\r\n%s\r\n' "$auth" >&3
timeout 20 head -n 1 <&3 | tr -d '\r'`

func TestKindAWorkspaceRunsKeepsItsFilesAndReachesOnlyItsOwnProxy(t *testing.T) {
	image, binary := kindEnv(t, "CIRAK_KIND_IMAGE"), kindEnv(t, "CIRAK_KIND_PROXY_BINARY")
	c, err := NewClient(kindEnv(t, "CIRAK_KIND_SERVER"), kindEnv(t, "CIRAK_KIND_CA_FILE"), kindEnv(t, "CIRAK_KIND_TOKEN_FILE"))
	if err != nil {
		t.Fatal(err)
	}
	// format 2, for the Claude CLI of K8S-5; the parts' volume pin is never read by this provider (where a pod gets the parts from is DQ-2640-2): the job streams them in
	ts, err := workspace.ParseTemplates([]byte(`{"formatVersion":2,"templates":{"kind":{"version":1,"image":"` + image + `","harnesses":["opencode","claudecode"],` +
		`"limits":{"cpus":1,"memory_mib":128,"pids":128,"disk_gib":1},"toolchain":{"source":"image"},"egress":["` + kindHost + `"],` +
		`"apps":{"claude_cli":true,"agent":true,"volume":"sha256:` + strings.Repeat("0", 64) + `"}}}}`))
	if err != nil {
		t.Fatal(err)
	}
	// the proxy pod waits for the binary the job puts into its /tmp, then becomes it
	p, err := New(c, Config{BridgeID: "0123456789abcdef0123456789abcdef", Templates: ts, ProxyImage: image, Command: []string{"/agnhost", "pause"},
		ProxyCommand: []string{"sh", "-c", "while [ ! -e /tmp/ready ]; do sleep 1; done; exec /tmp/cirak-egress-proxy"}, Wait: 3 * time.Minute, Poll: 2 * time.Second,
		// K8S-5: the real wrapper and a stub CLI, streamed into the pod's home. K8S-6b (D201): the witness container is the pod's own, from the stand-in image, with the real
		// wrapper streamed into its /tmp: its list is the proof from outside (no ReapWitness of the test's any more)
		ClaudeRunMax: 2 * time.Minute, WrapperPath: kindBin + "/cirak-ws-run", ClaudePath: kindBin + "/claude",
		WitnessImage: image, WitnessCommand: []string{"/agnhost", "pause"}, WitnessLister: []string{kindWitnessWrapper, "processes"}})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Minute)
	defer cancel()
	a, b := workspace.ID("ws_kindkindkindkindkindkind23"), workspace.ID("ws_kindkindkindkindkindkind45")
	run := func(id workspace.ID, argv ...string) (int, string) {
		t.Helper()
		// the provider's error is a closed reason; on a failure the test asks the client itself once for what the API server answered (a status or a protocol
		// fault, never a body), and tries again: a refusal that lasts fails the test, one that passes says so in the log
		for try := 1; ; try++ {
			var out bytes.Buffer
			code, err := p.Exec(ctx, id, argv, &out, &out)
			if err == nil {
				return code, out.String()
			}
			_, raw := c.exec(ctx, podName(id), "workspace", []string{"true"}, nil, nil, nil)
			st, _ := p.Status(ctx, id)
			t.Logf("exec %q in %s, try %d: %v; the client: %v; status %s", argv, id, try, err, raw, st)
			if try == 5 {
				t.Fatalf("exec in %s refused %d times", id, try)
			}
			time.Sleep(3 * time.Second)
		}
	}
	step := func(s string) { t.Logf("%s: %s", time.Now().UTC().Format(time.TimeOnly), s) }
	feedProxy := func(id workspace.ID) {
		t.Helper()
		f, err := os.Open(binary)
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		k := exec.CommandContext(ctx, "kubectl", "-n", Namespace, "exec", "-i", proxyName(id), "--", "sh", "-c",
			"cat > /tmp/cirak-egress-proxy && chmod 0755 /tmp/cirak-egress-proxy && touch /tmp/ready")
		k.Stdin = f
		if out, err := k.CombinedOutput(); err != nil {
			t.Fatalf("the proxy binary into %s: %v %s", proxyName(id), err, out)
		}
	}
	proxyIP := func(id workspace.ID) string {
		t.Helper()
		px, found, err := p.pod(ctx, id, proxyName(id), ComponentProxy)
		if err != nil || !found {
			t.Fatalf("proxy pod of %s: %v %v", id, found, err)
		}
		return px.Status.PodIP
	}
	// connect asks the proxy at ip from workspace id, retrying while the proxy is still starting (it listens a moment after the binary arrives)
	connect := func(id workspace.ID, ip, cred string) string {
		t.Helper()
		var out string
		for i := 0; i < 15; i++ {
			_, out = run(id, "bash", "-c", connectScript, "_", ip, cred)
			if out = strings.TrimSpace(out); strings.HasPrefix(out, "HTTP/1.1 ") {
				return out
			}
			time.Sleep(2 * time.Second)
		}
		return out
	}

	for _, id := range []workspace.ID{a, b} {
		step("create and start " + string(id))
		if _, err := p.Create(ctx, workspace.Spec{ID: id, Root: "/kind/" + string(id), Template: "kind"}); err != nil {
			t.Fatal(err)
		}
		if err := p.Start(ctx, id); err != nil {
			t.Fatal(err)
		}
		feedProxy(id)
	}
	step("a command really runs in the pod, and a file in /work")
	if code, out := run(a, "sh", "-c", "id -u; echo kept-$((6*7)) > /work/proof && cat /work/proof && test -n \"$CIRAK_PROXY_PASSWORD\" && echo has-credential"); code != 0 ||
		out != "1000\nkept-42\nhas-credential\n" {
		t.Fatalf("exit %d: %q", code, out)
	}
	if code, _ := run(a, "sh", "-c", "exit 7"); code != 7 {
		t.Fatalf("exit code %d, want 7", code)
	}

	step("its own proxy serves it; another workspace's proxy refuses it")
	ipA, ipB := proxyIP(a), proxyIP(b)
	if got := connect(a, ipA, "own"); got != "HTTP/1.1 200 Connection Established" {
		t.Fatalf("workspace a through its own proxy: %q", got)
	}
	for name, x := range map[string][2]string{"its own proxy without the credential": {ipA, "none"}, "the proxy of b with its own credential": {ipB, "own"},
		"the proxy of b without a credential": {ipB, "none"}} {
		if got := connect(a, x[0], x[1]); !strings.HasPrefix(got, "HTTP/1.1 407") {
			t.Errorf("workspace a, %s: %q (want 407)", name, got)
		}
	}
	if got := connect(b, ipB, "own"); got != "HTTP/1.1 200 Connection Established" {
		t.Errorf("workspace b through its own proxy: %q", got)
	}

	step("nothing else: no DNS, no pod of the cluster, no public address, no other port of a proxy")
	// a deny counts only as the policy's drop (TIMEOUT), never as a refusal or a failed exec (the K8S-2 job's rule, FIX-2455-3 and -4); the proxy reached above is the control
	for _, target := range []string{kindEnv(t, "CIRAK_KIND_DNS"), kindEnv(t, "CIRAK_KIND_DENIED"), kindEnv(t, "CIRAK_KIND_PUBLIC"), ipB + ":8080"} {
		if code, out := run(a, "/agnhost", "connect", target, "--timeout=5s"); code != 1 || strings.TrimSpace(out) != "TIMEOUT" {
			t.Errorf("the workspace reached %s, or the check failed: exit %d %q (want exit 1, TIMEOUT)", target, code, out)
		}
	}
	if code, out := run(a, "sh", "-c", "cat /etc/resolv.conf >/dev/null; timeout 8 /agnhost connect "+kindHost+":443 --timeout=5s"); code == 0 {
		t.Errorf("the workspace resolved and reached %s on its own: %q", kindHost, out)
	}

	step("stop: the pods go, the claim stays")
	if err := p.Stop(ctx, a); err != nil {
		t.Fatal(err)
	}
	if st, err := p.Status(ctx, a); err != nil || st != workspace.StatusStopped {
		t.Fatalf("status after stop %s %v", st, err)
	}
	if _, err := p.Exec(ctx, a, []string{"true"}, nil, nil); err == nil {
		t.Fatal("an exec in a stopped workspace")
	}
	step("start again: the file is still there")
	if err := p.Start(ctx, a); err != nil {
		t.Fatal(err)
	}
	if code, out := run(a, "cat", "/work/proof"); code != 0 || out != "kept-42\n" {
		t.Fatalf("after a stop and a start: exit %d %q", code, out)
	}
	ws, err := p.List(ctx)
	if err != nil || len(ws) != 2 {
		t.Fatalf("list %+v %v", ws, err)
	}
	kindClaude(ctx, t, p, a, step)
	step("done; the job's cluster is thrown away with the runner")
}

// kindClaude is K8S-5's step: two Claude runs in the workspace pod through the spawner, the real wrapper over a real pods/exec.
func kindClaude(ctx context.Context, t *testing.T, p *Provider, id workspace.ID, step func(string)) {
	t.Helper()
	step("claude: the wrapper and the stub into the pod")
	bin := t.TempDir() + "/cirak-ws-run"
	b := exec.CommandContext(ctx, "go", "build", "-trimpath", "-o", bin, "github.com/nevzatcirak/cirak/cmd/cirak-ws-run")
	b.Env = append(os.Environ(), "CGO_ENABLED=0")
	if out, err := b.CombinedOutput(); err != nil {
		t.Fatalf("build the wrapper: %v %s", err, out)
	}
	put := func(name string, in io.Reader) {
		k := exec.CommandContext(ctx, "kubectl", "-n", Namespace, "exec", "-i", podName(id), "-c", "workspace", "--", "sh", "-c",
			"mkdir -p "+kindBin+" && cat > "+kindBin+"/"+name+" && chmod 0755 "+kindBin+"/"+name)
		k.Stdin = in
		if out, err := k.CombinedOutput(); err != nil {
			t.Fatalf("%s into %s: %v %s", name, podName(id), err, out)
		}
	}
	f, err := os.Open(bin)
	if err != nil {
		t.Fatal(err)
	}
	put("cirak-ws-run", f)
	f.Close()
	put("claude", strings.NewReader(kindStub))
	putWitness := func() {
		f, err := os.Open(bin)
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		k := exec.CommandContext(ctx, "kubectl", "-n", Namespace, "exec", "-i", podName(id), "-c", "witness", "--", "sh", "-c",
			"cat > "+kindWitnessWrapper+" && chmod 0755 "+kindWitnessWrapper+" && id -u")
		k.Stdin = f
		out, err := k.CombinedOutput()
		if err != nil || strings.TrimSpace(string(out)) != strconv.Itoa(WitnessUID) {
			t.Fatalf("the wrapper into the witness of %s: %v %q", podName(id), err, out)
		}
	}
	step("witness: the wrapper into the witness container (uid 65533, read-only root, its own /tmp)")
	putWitness()
	step("seed: a tree into /work/coder of the running pod (DQ-2633-1 (a))")
	src := t.TempDir()
	if err := os.WriteFile(src+"/README", []byte("seeded\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := p.SeedTree(ctx, id, src, "coder", 1<<20); err != nil {
		t.Fatal(err)
	}
	if err := p.SeedTree(ctx, id, src, "coder", 1<<20); err == nil {
		t.Fatal("the same agent seeded twice")
	}
	sp, err := p.ClaudeSpawner(id)
	if err != nil {
		t.Fatal(err)
	}
	argv := []string{"--permission-mode", "default", "-p"}
	step("claude: a run with input, its output and its proven end")
	c, err := sp.Start(runner.Spec{Path: "/usr/bin/claude", Dir: WorkDir + "/coder", Argv: argv})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.WriteStdin([]byte("hello-k8s5\n")); err != nil {
		t.Fatal(err)
	}
	if err := c.CloseStdin(); err != nil {
		t.Fatal(err)
	}
	out, _ := io.ReadAll(c.Stdout())
	x := c.Wait()
	want := "stub /work/coder " + HomeDir + " " + ClaudeDir + " " + docker.GitConfigPath + " hello-k8s5\npinned\n"
	if empty, _ := c.GroupEmpty(); x.Unknown || x.Code != 0 || !empty || string(out) != want {
		t.Fatalf("the run: %+v, empty %v, stdout %q (want %q)", x, empty, out, want)
	}
	step("claude: an interrupt ends the run by the wrapper's SIGINT")
	c, err = sp.Start(runner.Spec{Path: "/usr/bin/claude", Dir: WorkDir, Argv: append(argv, "--sleep")})
	if err != nil {
		t.Fatal(err)
	}
	r := bufio.NewReader(c.Stdout())
	if l, err := r.ReadString('\n'); err != nil || l != "sleeping\n" {
		t.Fatalf("the sleeping stub: %q %v", l, err)
	}
	if err := c.Signal(runner.SigInt); err != nil {
		t.Fatal(err)
	}
	_, _ = io.ReadAll(r)
	if x := c.Wait(); x.Unknown || x.Code != 130 || x.Signal != "interrupt" {
		t.Fatalf("the interrupted run: %+v", x)
	}
	step("witness: a run that leaves a process outside its group is not proven ended (the witness sees it under the pod's init)")
	c, err = sp.Start(runner.Spec{Path: "/usr/bin/claude", Dir: WorkDir, Argv: append(argv, "--leave")})
	if err != nil {
		t.Fatal(err)
	}
	if err := c.CloseStdin(); err != nil {
		t.Fatal(err)
	}
	if out, _ := io.ReadAll(c.Stdout()); string(out) != "left\n" {
		t.Fatalf("the leaving stub: %q", out)
	}
	if x := c.Wait(); !x.Unknown {
		t.Fatalf("a run that left a process was proven ended: %+v", x)
	}
	if empty, _ := c.GroupEmpty(); empty {
		t.Fatal("a run that left a process has an empty group")
	}
	step("history: the Bridge reads the claim's CLI directory through the read-only mount, and nothing can write there (K8S-7a; before the stop: the wrapper is in the pod's home, which a start makes anew)")
	var o bytes.Buffer
	if code, err := p.Exec(ctx, id, []string{"sh", "-c", "mkdir -p " + ClaudeDir + "/projects/-work && printf 'line one\\nline two\\n' > " + ClaudeDir + "/projects/-work/s.jsonl"}, &o, &o); err != nil || code != 0 {
		t.Fatalf("the transcript: exit %d %v %q", code, err, o.String())
	}
	tr, err := p.HistoryTree(ctx, id)
	found := false
	for _, e := range tr.Entries {
		found = found || e.Path == HistoryDir+"/claude/projects/-work/s.jsonl" && e.Mode.IsRegular()
	}
	if err != nil || !tr.Complete || !found {
		t.Fatalf("the snapshot: %v %v %d entries", err, tr.Complete, len(tr.Entries))
	}
	if b, err := p.HistoryRead(ctx, id, "claude/projects/-work/s.jsonl", 5, 8, nil); err != nil || string(b) != "one\nline" {
		t.Fatalf("the read: %q %v", b, err)
	}
	e, err := p.HistoryStat(ctx, id, "claude/projects/-work/s.jsonl") // K8S-7b: the size, links and owner the tail checks, and a read pinned to the file's identity
	if err != nil || e.Size != 18 || e.Nlink != 1 || e.UID != WorkspaceUID {
		t.Fatalf("the stat: %+v %v", e, err)
	}
	if b, err := p.HistoryRead(ctx, id, "claude/projects/-work/s.jsonl", 0, 4, &wsrun.FileID{Dev: e.Dev, Ino: e.Ino}); err != nil || string(b) != "line" {
		t.Fatalf("the pinned read: %q %v", b, err)
	}
	if _, err := p.HistoryRead(ctx, id, "claude/projects/-work/s.jsonl", 0, 4, &wsrun.FileID{Dev: e.Dev, Ino: e.Ino + 1}); err == nil {
		t.Fatal("a read pinned to another file")
	}
	o.Reset()
	if code, err := p.Exec(ctx, id, []string{"touch", HistoryDir + "/claude/written"}, &o, &o); err != nil || code == 0 {
		t.Fatalf("a write under the history mount: exit %d %v", code, err)
	}
	step("claude: the CLI's directory is the claim's: it stays over a stop and a start")
	if err := p.Stop(ctx, id); err != nil {
		t.Fatal(err)
	}
	if err := p.Start(ctx, id); err != nil {
		t.Fatal(err)
	}
	o.Reset()
	if code, err := p.Exec(ctx, id, []string{"ls", ClaudeDir + "/kept", "/work/proof", "/work/coder/README"}, &o, &o); err != nil || code != 0 {
		t.Fatalf("after a stop and a start: exit %d %v %q", code, err, o.String())
	}
}
