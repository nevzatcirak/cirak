//go:build kind

package kubernetes

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/nevzatcirak/cirak/internal/workspace"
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
// The workspace image is the job's agnhost stand-in (pinned by digest): `pause`, plus its sh, bash, base64, head and timeout for the checks.
//
// Environment: CIRAK_KIND_SERVER (https URL), CIRAK_KIND_CA_FILE, CIRAK_KIND_TOKEN_FILE, CIRAK_KIND_IMAGE, CIRAK_KIND_PROXY_BINARY (a static cirak-egress-proxy),
// CIRAK_KIND_DENIED (an address:port in the cluster a workspace must not reach), CIRAK_KIND_PUBLIC (a public address:port it must not reach either), CIRAK_KIND_DNS (the
// cluster DNS address:port). kubectl on PATH with the job's admin configuration, used only to put the proxy binary into the proxy pods.

const kindHost = "proxy.golang.org" // the one name the kind template allows; the proxy resolves it and dials it on 443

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
	ts, err := workspace.ParseTemplates([]byte(`{"formatVersion":1,"templates":{"kind":{"image":"` + image + `","harnesses":["opencode"],"cpus":1,"memory_mib":128,"pids":128,"disk_gib":1,"egress":["` + kindHost + `"]}}}`))
	if err != nil {
		t.Fatal(err)
	}
	// the proxy pod waits for the binary the job puts into its /tmp, then becomes it
	p, err := New(c, Config{BridgeID: "0123456789abcdef0123456789abcdef", Templates: ts, ProxyImage: image, Command: []string{"/agnhost", "pause"},
		ProxyCommand: []string{"sh", "-c", "while [ ! -e /tmp/ready ]; do sleep 1; done; exec /tmp/cirak-egress-proxy"}, Wait: 3 * time.Minute, Poll: 2 * time.Second})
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
	step("done; the job's cluster is thrown away with the runner")
}
