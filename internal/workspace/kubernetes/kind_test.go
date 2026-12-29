//go:build kind

package kubernetes

import (
	"bytes"
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/nevzatcirak/cirak/internal/workspace"
)

// The kind job of .github/workflows/kubernetes.yml (K8S-3, task #2574): the provider against a real API server, as Cirak's own ServiceAccount (a token made for it, so every
// call has exactly the Role's rights), in a cluster where the manifests of deploy/kubernetes are applied. It starts a workspace, runs a command in it, stops and starts it with
// its file kept, and proves that the workspace pod reaches nothing but its proxy (and DNS).
//
// The images are stand-ins, as the Cirak Deployment of the kind overlay is (DQ-K8S-4): CIRAK_KIND_IMAGE (agnhost, pinned by digest) runs `pause` as the workspace and
// `netexec` on the proxy's port as the proxy; it proves the pods, the volume, the exec and the network policies, not the egress proxy's own allow list (its tests are
// internal/workspace/egressproxy's).
//
// Environment: CIRAK_KIND_SERVER (https URL), CIRAK_KIND_CA_FILE, CIRAK_KIND_TOKEN_FILE, CIRAK_KIND_IMAGE, CIRAK_KIND_DENIED (an address:port in the cluster a workspace must
// not reach), CIRAK_KIND_PUBLIC (a public address:port a workspace must not reach either).

func kindEnv(t *testing.T, k string) string {
	t.Helper()
	v := os.Getenv(k)
	if v == "" {
		t.Fatalf("%s is not set", k)
	}
	return v
}

func TestKindAWorkspaceRunsKeepsItsFilesAndReachesOnlyItsProxy(t *testing.T) {
	image := kindEnv(t, "CIRAK_KIND_IMAGE")
	c, err := NewClient(kindEnv(t, "CIRAK_KIND_SERVER"), kindEnv(t, "CIRAK_KIND_CA_FILE"), kindEnv(t, "CIRAK_KIND_TOKEN_FILE"))
	if err != nil {
		t.Fatal(err)
	}
	ts, err := workspace.ParseTemplates([]byte(`{"formatVersion":1,"templates":{"kind":{"image":"` + image + `","harnesses":["opencode"],"cpus":1,"memory_mib":128,"pids":128,"disk_gib":1,"egress":["proxy.golang.org"]}}}`))
	if err != nil {
		t.Fatal(err)
	}
	p, err := New(c, Config{BridgeID: "0123456789abcdef0123456789abcdef", Templates: ts, ProxyImage: image, Command: []string{"/agnhost", "pause"},
		ProxyCommand: []string{"/agnhost", "netexec", "--http-port=3128"}, Wait: 3 * time.Minute, Poll: 2 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Minute)
	defer cancel()
	id := workspace.ID("ws_kindkindkindkindkindkind23")
	run := func(argv ...string) (int, string) {
		t.Helper()
		var out bytes.Buffer
		code, err := p.Exec(ctx, id, argv, &out, &out)
		if err != nil {
			t.Fatalf("exec %q: %v", argv, err)
		}
		return code, out.String()
	}
	step := func(s string) { t.Logf("%s: %s", time.Now().UTC().Format(time.TimeOnly), s) }

	step("create")
	if _, err := p.Create(ctx, workspace.Spec{ID: id, Root: "/kind", Template: "kind"}); err != nil {
		t.Fatal(err)
	}
	step("start")
	if err := p.Start(ctx, id); err != nil {
		t.Fatal(err)
	}
	if st, err := p.Status(ctx, id); err != nil || st != workspace.StatusRunning && st != workspace.StatusCreating {
		t.Fatalf("status %s %v", st, err)
	}
	step("a command, and a file in /work")
	if code, out := run("sh", "-c", "id -u; echo kept-$((6*7)) > /work/proof && cat /work/proof"); code != 0 || out != "1000\nkept-42\n" {
		t.Fatalf("exit %d: %q", code, out)
	}
	if code, _ := run("sh", "-c", "exit 7"); code != 7 {
		t.Fatalf("exit code %d, want 7", code)
	}

	step("the network: the proxy is reached, nothing else is")
	px, found, err := p.pod(ctx, id, proxyName(id), ComponentProxy)
	if err != nil || !found {
		t.Fatalf("proxy pod: %v %v", found, err)
	}
	proxy := px.Status.PodIP + ":3128"
	// DNS first and the proxy second, from the same pod: a broken network would otherwise pass for the policy
	if code, out := run("/agnhost", "connect", "kube-dns.kube-system.svc.cluster.local:53", "--timeout=5s"); code != 0 {
		t.Fatalf("DNS from the workspace: exit %d %q", code, out)
	}
	if code, out := run("/agnhost", "connect", proxy, "--timeout=5s"); code != 0 {
		t.Fatalf("the proxy %s from the workspace: exit %d %q", proxy, code, out)
	}
	// a deny counts only as the policy's drop (TIMEOUT), never as a refusal or a failed exec (the K8S-2 job's rule, FIX-2455-3 and -4)
	for _, target := range []string{kindEnv(t, "CIRAK_KIND_DENIED"), kindEnv(t, "CIRAK_KIND_PUBLIC"), px.Status.PodIP + ":8080"} {
		if code, out := run("/agnhost", "connect", target, "--timeout=5s"); code != 1 || strings.TrimSpace(out) != "TIMEOUT" {
			t.Errorf("the workspace reached %s, or the check failed: exit %d %q (want exit 1, TIMEOUT)", target, code, out)
		}
	}

	step("stop: the pods go, the claim stays")
	if err := p.Stop(ctx, id); err != nil {
		t.Fatal(err)
	}
	if st, err := p.Status(ctx, id); err != nil || st != workspace.StatusStopped {
		t.Fatalf("status after stop %s %v", st, err)
	}
	if _, err := p.Exec(ctx, id, []string{"true"}, nil, nil); err == nil {
		t.Fatal("an exec in a stopped workspace")
	}
	step("start again: the file is still there")
	if err := p.Start(ctx, id); err != nil {
		t.Fatal(err)
	}
	if code, out := run("cat", "/work/proof"); code != 0 || out != "kept-42\n" {
		t.Fatalf("after a stop and a start: exit %d %q", code, out)
	}
	ws, err := p.List(ctx)
	if err != nil || len(ws) != 1 || ws[0].ID != id {
		t.Fatalf("list %+v %v", ws, err)
	}
	step("done; the job's cluster is thrown away with the runner")
}
