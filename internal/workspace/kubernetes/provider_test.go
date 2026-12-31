package kubernetes

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nevzatcirak/cirak/internal/workspace"
	"github.com/nevzatcirak/cirak/internal/workspace/docker"
)

// K8S-3 (task #2574, ADR-038 A16 section 7, D183): the kubernetes provider against a fake API server.

func reason(err error) string {
	var we *workspace.Error
	if errors.As(err, &we) {
		return we.Reason
	}
	return ""
}

func dig(v any, path ...any) any {
	for _, p := range path {
		switch k := p.(type) {
		case string:
			m, _ := v.(map[string]any)
			v = m[k]
		case int:
			l, _ := v.([]any)
			if k >= len(l) {
				return nil
			}
			v = l[k]
		}
	}
	return v
}

func TestCreateMakesOnlyTheClaimLabelledForThisBridgeAndIsIdempotent(t *testing.T) {
	r := newRig(t, nil)
	ctx := context.Background()
	s := spec(wsA, "go-worker")
	s.Limits = workspace.Limits{CPUs: 3, MemoryMiB: 2048, DiskGiB: 30}
	w, err := r.p.Create(ctx, s)
	if err != nil || w.Status != workspace.StatusStopped || w.Kind != "kubernetes" || w.ID != wsA {
		t.Fatalf("%+v %v", w, err)
	}
	c := r.f.object("persistentvolumeclaims", "ws-aaaaaaaaaaaaaaaaaaaaaaaaaa-work")
	if c == nil || len(r.f.objs["pods"]) != 0 {
		t.Fatalf("claim %v, pods %d", c, len(r.f.objs["pods"]))
	}
	for k, v := range map[string]string{LabelBridge: testBridge, LabelWorkspace: string(wsA), LabelComponent: ComponentStorage, LabelManagedBy: "cirak", LabelPartOf: "cirak"} {
		if dig(c, "metadata", "labels", k) != v {
			t.Errorf("label %s = %v", k, dig(c, "metadata", "labels", k))
		}
	}
	if dig(c, "metadata", "annotations", AnnotationTemplate) != "go-worker" || dig(c, "metadata", "annotations", AnnotationRoot) != "/srv/projects/api" ||
		dig(c, "spec", "resources", "requests", "storage") != "30Gi" || dig(c, "spec", "accessModes", 0) != "ReadWriteOnce" || dig(c, "spec", "storageClassName") != nil {
		t.Errorf("claim %v", c)
	}
	if _, err := r.p.Create(ctx, s); err != nil {
		t.Errorf("a second create: %v", err)
	}
	other := s
	other.Template = "offline"
	if _, err := r.p.Create(ctx, other); reason(err) != workspace.ReasonSpecConflict {
		t.Errorf("another template under the same id: %v", err)
	}
	other = s
	other.Root = "/srv/projects/web"
	if _, err := r.p.Create(ctx, other); reason(err) != workspace.ReasonSpecConflict {
		t.Errorf("another root under the same id: %v", err)
	}
	for _, bad := range []workspace.Spec{spec("ws_short", "go-worker"), spec("../x", "go-worker"), spec(wsB, "nope"), spec(wsB, "")} {
		if _, err := r.p.Create(ctx, bad); reason(err) != workspace.ReasonInvalidSpec {
			t.Errorf("%+v: %v", bad, err)
		}
	}
	if r.f.count(http.MethodPost, "/persistentvolumeclaims") != 4 { // the first create, the second, the two conflicts; never a refused spec
		t.Errorf("%d creates", r.f.count(http.MethodPost, "/persistentvolumeclaims"))
	}
}

func TestStartMakesTheProxyFirstThenTheWorkspacePodRestrictedAndSentToItsProxy(t *testing.T) {
	r := newRig(t, nil)
	r.f.pendingGets = 2
	ctx := context.Background()
	s := spec(wsA, "go-worker")
	s.Limits = workspace.Limits{CPUs: 3, MemoryMiB: 2048}
	if _, err := r.p.Create(ctx, s); err != nil {
		t.Fatal(err)
	}
	if err := r.p.Start(ctx, wsA); err != nil {
		t.Fatal(err)
	}
	var made []string
	for _, q := range r.f.requests() {
		if q.Method == http.MethodPost && strings.HasSuffix(q.Path, "/pods") {
			made = append(made, dig(q.Body, "metadata", "name").(string))
		}
	}
	if strings.Join(made, ",") != "ws-aaaaaaaaaaaaaaaaaaaaaaaaaa-proxy,ws-aaaaaaaaaaaaaaaaaaaaaaaaaa" {
		t.Fatalf("pods made %v", made)
	}
	px := r.f.object("pods", "ws-aaaaaaaaaaaaaaaaaaaaaaaaaa-proxy")
	ws := r.f.object("pods", "ws-aaaaaaaaaaaaaaaaaaaaaaaaaa")
	proxyIP := dig(px, "status", "podIP").(string)
	for name, pod := range map[string]map[string]any{"proxy": px, "workspace": ws} {
		sp := dig(pod, "spec").(map[string]any)
		if sp["automountServiceAccountToken"] != false || sp["enableServiceLinks"] != false || sp["hostNetwork"] != false || sp["hostPID"] != false || sp["hostIPC"] != false ||
			dig(sp, "securityContext", "runAsNonRoot") != true || dig(sp, "securityContext", "seccompProfile", "type") != "RuntimeDefault" || sp["serviceAccountName"] != nil ||
			sp["runtimeClassName"] != nil {
			t.Errorf("%s pod spec %v", name, sp)
		}
		cs := dig(sp, "containers").([]any)
		if len(cs) != 1 || dig(cs[0], "securityContext", "allowPrivilegeEscalation") != false || dig(cs[0], "securityContext", "capabilities", "drop", 0) != "ALL" ||
			dig(cs[0], "securityContext", "privileged") != false || dig(cs[0], "ports", 0, "hostPort") != nil || dig(cs[0], "resources", "limits", "memory") == nil {
			t.Errorf("%s container %v", name, cs)
		}
		for _, v := range dig(sp, "volumes").([]any) {
			if dig(v, "hostPath") != nil {
				t.Errorf("%s mounts a host path", name)
			}
		}
		if dig(pod, "metadata", "labels", LabelComponent) == nil || dig(pod, "metadata", "labels", LabelBridge) != testBridge {
			t.Errorf("%s labels %v", name, dig(pod, "metadata", "labels"))
		}
	}
	// the proxy: its image, the template's hosts, a read-only root, its own uid, port 3128 and no other
	if dig(px, "spec", "containers", 0, "image") != testProxy || dig(px, "spec", "containers", 0, "env", 0, "value") != "proxy.golang.org,github.com" ||
		dig(px, "spec", "containers", 0, "securityContext", "readOnlyRootFilesystem") != true || dig(px, "spec", "securityContext", "runAsUser") != float64(ProxyUID) ||
		dig(px, "spec", "containers", 0, "ports", 0, "containerPort") != float64(3128) || dig(px, "metadata", "labels", LabelComponent) != ComponentProxy {
		t.Errorf("proxy %v", px)
	}
	// the workspace: the template's image, /work on its claim, the project's limits, HTTPS to the proxy's address
	c := dig(ws, "spec", "containers", 0)
	env := map[string]string{}
	for _, e := range dig(c, "env").([]any) {
		v, _ := dig(e, "value").(string)
		if ref := dig(e, "valueFrom", "secretKeyRef", "name"); ref != nil {
			v = "secret:" + ref.(string) + "/" + dig(e, "valueFrom", "secretKeyRef", "key").(string)
		}
		env[dig(e, "name").(string)] = v
	}
	if dig(c, "image") != testImage || dig(c, "workingDir") != "/work" || dig(c, "volumeMounts", 0, "mountPath") != "/work" ||
		dig(ws, "spec", "volumes", 0, "persistentVolumeClaim", "claimName") != "ws-aaaaaaaaaaaaaaaaaaaaaaaaaa-work" || dig(c, "resources", "limits", "cpu") != "3000m" ||
		dig(c, "resources", "limits", "memory") != "2048Mi" || env["HTTPS_PROXY"] != "http://cirak:$(CIRAK_PROXY_PASSWORD)@"+proxyIP+":3128" || env["CIRAK_PROXY_PASSWORD"] != "secret:ws-aaaaaaaaaaaaaaaaaaaaaaaaaa-proxy/password" || env["https_proxy"] != env["HTTPS_PROXY"] ||
		dig(ws, "metadata", "annotations", AnnotationProxy) != proxyIP || dig(ws, "metadata", "labels", LabelComponent) != ComponentWorkspace || dig(c, "command") != nil {
		t.Errorf("workspace %v env %v", ws, env)
	}
	if st, err := r.p.Status(ctx, wsA); st != workspace.StatusRunning || err != nil {
		t.Errorf("status %s %v", st, err)
	}
	// every request: this namespace only, a bearer token read for each one
	seen := map[string]bool{}
	for _, q := range r.f.requests() {
		if !strings.HasPrefix(q.Path, nsPrefix) || !strings.HasPrefix(q.Auth, "Bearer token-") || seen[q.Auth] {
			t.Errorf("request %s %s auth %q", q.Method, q.Path, q.Auth)
		}
		seen[q.Auth] = true
	}
}

func TestStopKeepsTheClaimAndStartMakesThePodsAgainForTheNewProxyAddress(t *testing.T) {
	r := newRig(t, nil)
	r.f.goneAfter = 2
	ctx := context.Background()
	if _, err := r.p.Create(ctx, spec(wsA, "go-worker")); err != nil {
		t.Fatal(err)
	}
	if err := r.p.Start(ctx, wsA); err != nil {
		t.Fatal(err)
	}
	firstIP := dig(r.f.object("pods", "ws-aaaaaaaaaaaaaaaaaaaaaaaaaa-proxy"), "status", "podIP")
	if err := r.p.Stop(ctx, wsA); err != nil {
		t.Fatal(err)
	}
	if len(r.f.objs["pods"]) != 0 || r.f.object("persistentvolumeclaims", "ws-aaaaaaaaaaaaaaaaaaaaaaaaaa-work") == nil {
		t.Fatalf("after stop: %d pods, claim %v", len(r.f.objs["pods"]), r.f.object("persistentvolumeclaims", "ws-aaaaaaaaaaaaaaaaaaaaaaaaaa-work"))
	}
	if st, _ := r.p.Status(ctx, wsA); st != workspace.StatusStopped {
		t.Errorf("status after stop %s", st)
	}
	if r.f.count(http.MethodDelete, "/persistentvolumeclaims") != 0 {
		t.Error("stop deleted the claim")
	}
	if err := r.p.Stop(ctx, wsA); err != nil {
		t.Errorf("a second stop: %v", err)
	}
	if err := r.p.Start(ctx, wsA); err != nil {
		t.Fatal(err)
	}
	ip := dig(r.f.object("pods", "ws-aaaaaaaaaaaaaaaaaaaaaaaaaa-proxy"), "status", "podIP")
	if ip == firstIP || dig(r.f.object("pods", "ws-aaaaaaaaaaaaaaaaaaaaaaaaaa"), "metadata", "annotations", AnnotationProxy) != ip {
		t.Errorf("the workspace pod was not made for the new proxy %v (first %v)", ip, firstIP)
	}
	// a proxy pod made again while the workspace pod stays: the workspace pod is made again for the new address
	r.f.goneAfter = 0
	if err := r.p.c.do(ctx, http.MethodDelete, objectPath("pods", "ws-aaaaaaaaaaaaaaaaaaaaaaaaaa-proxy"), nil, nil, nil); err != nil {
		t.Fatal(err)
	}
	if err := r.p.Start(ctx, wsA); err != nil {
		t.Fatal(err)
	}
	ip2 := dig(r.f.object("pods", "ws-aaaaaaaaaaaaaaaaaaaaaaaaaa-proxy"), "status", "podIP")
	if ip2 == ip || dig(r.f.object("pods", "ws-aaaaaaaaaaaaaaaaaaaaaaaaaa"), "metadata", "annotations", AnnotationProxy) != ip2 {
		t.Errorf("a stale proxy address stayed: %v, proxy now %v", dig(r.f.object("pods", "ws-aaaaaaaaaaaaaaaaaaaaaaaaaa"), "metadata", "annotations"), ip2)
	}
	// a started workspace started again: nothing is made
	posts := r.f.count(http.MethodPost, "/pods")
	if err := r.p.Start(ctx, wsA); err != nil || r.f.count(http.MethodPost, "/pods") != posts {
		t.Errorf("a second start made pods: %v", err)
	}
}

func TestATemplateWithoutEgressHasNoProxyAndOneWithEgressNeedsTheProxyImage(t *testing.T) {
	r := newRig(t, nil)
	ctx := context.Background()
	if _, err := r.p.Create(ctx, spec(wsB, "offline")); err != nil {
		t.Fatal(err)
	}
	if err := r.p.Start(ctx, wsB); err != nil {
		t.Fatal(err)
	}
	if r.f.object("pods", "ws-bbbbbbbbbbbbbbbbbbbbbbbbbb-proxy") != nil {
		t.Error("a proxy for a template with no egress host")
	}
	for _, e := range dig(r.f.object("pods", "ws-bbbbbbbbbbbbbbbbbbbbbbbbbb"), "spec", "containers", 0, "env").([]any) {
		if strings.Contains(strings.ToLower(dig(e, "name").(string)), "proxy") {
			t.Errorf("a proxy variable without a proxy: %v", e)
		}
	}
	np := newRig(t, func(c *Config) { c.ProxyImage = "" })
	if _, err := np.p.Create(ctx, spec(wsA, "go-worker")); reason(err) != workspace.ReasonProxy {
		t.Errorf("egress hosts without a proxy image: %v", err)
	}
	if len(np.f.requests()) != 0 {
		t.Error("a refused create reached the API server")
	}
}

func TestListIsOnlyThisBridgesWorkspaces(t *testing.T) {
	r := newRig(t, nil)
	ctx := context.Background()
	for _, id := range []workspace.ID{wsA, wsB} {
		if _, err := r.p.Create(ctx, spec(id, "offline")); err != nil {
			t.Fatal(err)
		}
	}
	if err := r.p.Start(ctx, wsA); err != nil {
		t.Fatal(err)
	}
	// another Bridge's claim and one with a forged name are never this Bridge's
	alien := claimBody(spec("ws_cccccccccccccccccccccccccc", "offline"), workspace.Template{}, "fedcba9876543210fedcba9876543210", "")
	r.f.put("persistentvolumeclaims", "ws-cccccccccccccccccccccccccc-work", deepCopy(alien))
	forged := deepCopy(claimBody(spec("ws_dddddddddddddddddddddddddd", "offline"), workspace.Template{}, testBridge, ""))
	forged["metadata"].(map[string]any)["name"] = "other-name"
	r.f.put("persistentvolumeclaims", "other-name", forged)
	ws, err := r.p.List(ctx)
	if err != nil {
		t.Fatal(err)
	}
	got := map[workspace.ID]workspace.Status{}
	for _, w := range ws {
		got[w.ID] = w.Status
		if w.Template != "offline" || w.Root != "/srv/projects/api" || w.Kind != Kind {
			t.Errorf("%+v", w)
		}
	}
	if len(got) != 2 || got[wsA] != workspace.StatusRunning || got[wsB] != workspace.StatusStopped {
		t.Errorf("list %v", got)
	}
	if n := len(r.f.requests()); r.f.count(http.MethodGet, "/persistentvolumeclaims") < 1 {
		t.Errorf("%d", n)
	}
	// another Bridge's workspace is unknown to every call, and is never touched
	if err := r.p.Stop(ctx, "ws_cccccccccccccccccccccccccc"); reason(err) != workspace.ReasonUnknown {
		t.Errorf("stop of another Bridge's workspace: %v", err)
	}
	if err := r.p.Start(ctx, "ws_cccccccccccccccccccccccccc"); reason(err) != workspace.ReasonUnknown {
		t.Errorf("start of another Bridge's workspace: %v", err)
	}
	// a pod of the workspace's name that is not this Bridge's is never used nor deleted
	r.f.put("pods", "ws-bbbbbbbbbbbbbbbbbbbbbbbbbb", map[string]any{"metadata": map[string]any{"name": "ws-bbbbbbbbbbbbbbbbbbbbbbbbbb", "labels": map[string]any{}},
		"status": map[string]any{"phase": "Running"}})
	if err := r.p.Stop(ctx, wsB); err == nil || r.f.count(http.MethodDelete, "ws-bbbbbbbbbbbbbbbbbbbbbbbbbb") != 0 {
		t.Errorf("a stranger's pod: %v", err)
	}
}

func TestAnAnswerOfTheAPIServerNeverReachesAnError(t *testing.T) {
	r := newRig(t, nil)
	ctx := context.Background()
	r.f.fail["POST "+nsPrefix+"persistentvolumeclaims"] = http.StatusInternalServerError
	_, err := r.p.Create(ctx, spec(wsA, "offline"))
	if reason(err) != workspace.ReasonUnavailable || strings.Contains(err.Error(), "SECRET") {
		t.Errorf("%v", err)
	}
	delete(r.f.fail, "POST "+nsPrefix+"persistentvolumeclaims")
	if _, err := r.p.Create(ctx, spec(wsA, "offline")); err != nil {
		t.Fatal(err)
	}
	r.f.fail["POST "+nsPrefix+"pods"] = http.StatusForbidden
	if err := r.p.Start(ctx, wsA); reason(err) != workspace.ReasonUnavailable || strings.Contains(err.Error(), "SECRET") {
		t.Errorf("%v", err)
	}
	r.f.fail["GET "+nsPrefix+"persistentvolumeclaims"] = http.StatusBadGateway
	if _, err := r.p.List(ctx); reason(err) != workspace.ReasonUnavailable || strings.Contains(err.Error(), "SECRET") {
		t.Errorf("%v", err)
	}
}

func TestAPodThatNeverRunsIsAFailureWithinTheWait(t *testing.T) {
	r := newRig(t, func(c *Config) { c.Wait = 50 * 1e6 })
	r.f.pendingGets = 1 << 30
	ctx := context.Background()
	if _, err := r.p.Create(ctx, spec(wsA, "offline")); err != nil {
		t.Fatal(err)
	}
	if err := r.p.Start(ctx, wsA); reason(err) != workspace.ReasonUnavailable {
		t.Errorf("%v", err)
	}
	if st, _ := r.p.Status(ctx, wsA); st != workspace.StatusCreating {
		t.Errorf("status %s", st)
	}
}

func TestExecRunsTheCommandInTheWorkspacePodAndReturnsItsExitCode(t *testing.T) {
	r := newRig(t, nil)
	ctx := context.Background()
	if _, err := r.p.Create(ctx, spec(wsA, "offline")); err != nil {
		t.Fatal(err)
	}
	if _, err := r.p.Exec(ctx, wsA, []string{"true"}, nil, nil); reason(err) != workspace.ReasonUnavailable {
		t.Errorf("exec in a stopped workspace: %v", err)
	}
	if r.f.count(http.MethodGet, "/exec") != 0 {
		t.Error("an exec reached a stopped workspace")
	}
	if err := r.p.Start(ctx, wsA); err != nil {
		t.Fatal(err)
	}
	var gotPod string
	var gotArgv []string
	r.f.exec = func(pod string, argv []string) (string, string, string) {
		gotPod, gotArgv = pod, argv
		return strings.Repeat("o", 70000), "warn\n", `{"status":"Failure","reason":"NonZeroExitCode","details":{"causes":[{"reason":"ExitCode","message":"3"}]}}`
	}
	var so, se bytes.Buffer
	argv := []string{"sh", "-c", "echo 'a b' && exit 3", "--", "x&y=z"}
	code, err := r.p.Exec(ctx, wsA, argv, &so, &se)
	if err != nil || code != 3 || so.Len() != 70000 || se.String() != "warn\n" || gotPod != "ws-aaaaaaaaaaaaaaaaaaaaaaaaaa" || strings.Join(gotArgv, "|") != strings.Join(argv, "|") {
		t.Errorf("code %d err %v stdout %d stderr %q pod %s argv %q", code, err, so.Len(), se.String(), gotPod, gotArgv)
	}
	r.f.exec = func(string, []string) (string, string, string) {
		return "ok\n", "", `{"metadata":{},"status":"Success"}`
	}
	r.f.pingFirst, r.f.fragmentOut = true, true
	so.Reset()
	if code, err := r.p.Exec(ctx, wsA, []string{"cat", "f"}, &so, nil); code != 0 || err != nil || so.String() != "ok\n" {
		t.Errorf("success: %d %v %q", code, err, so.String())
	}
	r.f.pingFirst, r.f.fragmentOut, r.f.execProto = false, false, protoV4
	if code, err := r.p.Exec(ctx, wsA, []string{"true"}, nil, nil); code != 0 || err != nil {
		t.Errorf("v4: %d %v", code, err)
	}
	if _, err := r.p.Exec(ctx, wsA, nil, nil, nil); reason(err) != workspace.ReasonInvalidSpec {
		t.Errorf("no argv: %v", err)
	}
}

func TestExecRefusesAStreamThatBreaksTheProtocolOrEndsWithoutAStatus(t *testing.T) {
	r := newRig(t, nil)
	ctx := context.Background()
	if _, err := r.p.Create(ctx, spec(wsA, "offline")); err != nil {
		t.Fatal(err)
	}
	if err := r.p.Start(ctx, wsA); err != nil {
		t.Fatal(err)
	}
	for name, mod := range map[string]func(){
		"a wrong accept":          func() { r.f.badAccept = true },
		"masked server frames":    func() { r.f.maskFrames = true },
		"closed before a status":  func() { r.f.closeEarly = true },
		"a subprotocol not asked": func() { r.f.execProto = "channel.k8s.io" },
		"a failure without a code": func() {
			r.f.exec = func(string, []string) (string, string, string) {
				return "", "", `{"status":"Failure","reason":"InternalError"}`
			}
		},
		"an exit code out of range": func() {
			r.f.exec = func(string, []string) (string, string, string) {
				return "", "", `{"status":"Failure","reason":"NonZeroExitCode","details":{"causes":[{"reason":"ExitCode","message":"0"}]}}`
			}
		},
	} {
		r.f.badAccept, r.f.maskFrames, r.f.closeEarly, r.f.execProto = false, false, false, protoV5
		r.f.exec = func(string, []string) (string, string, string) { return "out", "", `{"status":"Success"}` }
		mod()
		if code, err := r.p.Exec(ctx, wsA, []string{"true"}, nil, nil); err == nil || code != -1 || strings.Contains(err.Error(), "SECRET") {
			t.Errorf("%s: %d %v", name, code, err)
		}
	}
}

func TestTheHarnessArchiveAndDeleteAreNotBuilt(t *testing.T) {
	r := newRig(t, nil)
	ctx := context.Background()
	if _, err := r.p.OpenCode(ctx, wsA); reason(err) != workspace.ReasonNotBuilt {
		t.Error(err)
	}
	if _, err := r.p.ClaudeSpawner(wsA); reason(err) != workspace.ReasonNotBuilt {
		t.Error(err)
	}
	if _, err := r.p.Archive(ctx, wsA, nil); reason(err) != workspace.ReasonNotBuilt {
		t.Error(err)
	}
	if err := r.p.Delete(ctx, wsA, workspace.Receipt{}); reason(err) != workspace.ReasonNotBuilt {
		t.Error(err)
	}
	if len(r.f.requests()) != 0 {
		t.Error("a call that is not built reached the API server")
	}
}

func TestNewRefusesAConfigurationThatIsNotPinnedOrNotOneBridge(t *testing.T) {
	ts := templates(t)
	c := newClient("https://x", nil, nil)
	for name, cfg := range map[string]Config{
		"no bridge":            {Templates: ts},
		"a bridge not hex":     {BridgeID: strings.Repeat("Z", 32), Templates: ts},
		"no templates":         {BridgeID: testBridge},
		"a proxy by tag":       {BridgeID: testBridge, Templates: ts, ProxyImage: "proxy:latest"},
		"a storage class path": {BridgeID: testBridge, Templates: ts, StorageClass: "../x"},
		"a runtime class case": {BridgeID: testBridge, Templates: ts, RuntimeClass: "gVisor"},
	} {
		if _, err := New(c, cfg); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	if _, err := New(nil, Config{BridgeID: testBridge, Templates: ts}); err == nil {
		t.Error("no client: accepted")
	}
}

func TestNewClientWantsAnHTTPSServerACAAndOneWordOfToken(t *testing.T) {
	dir := t.TempDir()
	ca, tok := filepath.Join(dir, "ca.crt"), filepath.Join(dir, "token")
	r := newRig(t, nil)
	pemCert := "-----BEGIN CERTIFICATE-----\n" + b64Lines(r.f.srv.Certificate().Raw) + "-----END CERTIFICATE-----\n"
	if err := os.WriteFile(ca, []byte(pemCert), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(tok, []byte("tok-1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{"http://x", "https://x/api", "https://u:p@x", "https://x?a=b", "x"} {
		if _, err := NewClient(bad, ca, tok); err == nil {
			t.Errorf("%s accepted", bad)
		}
	}
	if _, err := NewClient("https://x", tok, tok); err == nil {
		t.Error("a CA with no certificate accepted")
	}
	c, err := NewClient(r.f.srv.URL, ca, tok)
	if err != nil {
		t.Fatal(err)
	}
	if err := c.do(context.Background(), http.MethodGet, objectPath("pods", ""), nil, nil, nil); err != nil {
		t.Fatalf("the cluster's CA: %v", err)
	}
	if err := os.WriteFile(tok, []byte("tok-2"), 0o600); err != nil {
		t.Fatal(err)
	}
	_ = c.do(context.Background(), http.MethodGet, objectPath("pods", ""), nil, nil, nil)
	q := r.f.requests()
	if q[len(q)-2].Auth != "Bearer tok-1" || q[len(q)-1].Auth != "Bearer tok-2" {
		t.Errorf("the token is not read again: %q %q", q[len(q)-2].Auth, q[len(q)-1].Auth)
	}
	if err := os.WriteFile(tok, []byte("two words"), 0o600); err != nil {
		t.Fatal(err)
	}
	n := len(r.f.requests())
	if err := c.do(context.Background(), http.MethodGet, objectPath("pods", ""), nil, nil, nil); err == nil || len(r.f.requests()) != n {
		t.Error("a token of two words was sent")
	}
	if _, err := InCluster(func(string) string { return "" }); err == nil {
		t.Error("InCluster outside a pod")
	}
}

func TestExecIsRefusedForAPodThatDoesNotRunYet(t *testing.T) {
	r := newRig(t, func(c *Config) { c.Wait = 20 * 1e6 })
	r.f.pendingGets = 1 << 30
	ctx := context.Background()
	if _, err := r.p.Create(ctx, spec(wsA, "offline")); err != nil {
		t.Fatal(err)
	}
	_ = r.p.Start(ctx, wsA) // the pod stays Pending
	if _, err := r.p.Exec(ctx, wsA, []string{"true"}, nil, nil); reason(err) != workspace.ReasonUnavailable || r.f.count(http.MethodGet, "/exec") != 0 {
		t.Errorf("exec in a pending pod: %v, %d execs", err, r.f.count(http.MethodGet, "/exec"))
	}
}

func TestStartWaitsForAPodThatIsGoingAndMakesANewOne(t *testing.T) {
	r := newRig(t, nil)
	r.f.goneAfter = 3
	ctx := context.Background()
	if _, err := r.p.Create(ctx, spec(wsA, "offline")); err != nil {
		t.Fatal(err)
	}
	if err := r.p.Start(ctx, wsA); err != nil {
		t.Fatal(err)
	}
	if err := r.p.c.do(ctx, http.MethodDelete, objectPath("pods", "ws-aaaaaaaaaaaaaaaaaaaaaaaaaa"), nil, nil, nil); err != nil {
		t.Fatal(err)
	}
	if err := r.p.Start(ctx, wsA); err != nil {
		t.Fatal(err)
	}
	o := r.f.object("pods", "ws-aaaaaaaaaaaaaaaaaaaaaaaaaa")
	if o == nil || dig(o, "metadata", "deletionTimestamp") != nil || r.f.count(http.MethodPost, "/pods") != 2 {
		t.Errorf("start returned a pod that is going: %v, %d pods made", dig(o, "metadata"), r.f.count(http.MethodPost, "/pods"))
	}
}

// D195 (3) (task #2603, DQ-K8S-5): each workspace has a credential of its own at its own proxy, in a Secret the Bridge makes. Both pods read it from the Secret by name; its
// value is in no pod's spec and in no request but the Secret's own.
func TestEachWorkspaceHasItsOwnCredentialAtItsProxyAndItIsInNoPodSpec(t *testing.T) {
	r := newRig(t, nil)
	ctx := context.Background()
	for _, id := range []workspace.ID{wsA, wsB} {
		if _, err := r.p.Create(ctx, spec(id, "go-worker")); err != nil {
			t.Fatal(err)
		}
		if err := r.p.Start(ctx, id); err != nil {
			t.Fatal(err)
		}
	}
	pw := map[workspace.ID]string{}
	for _, id := range []workspace.ID{wsA, wsB} {
		sec := r.f.object("secrets", secretName(id))
		v, _ := dig(sec, "stringData", "password").(string)
		if len(v) != 64 || strings.Trim(v, "0123456789abcdef") != "" || dig(sec, "metadata", "labels", LabelBridge) != testBridge ||
			dig(sec, "metadata", "labels", LabelComponent) != ComponentSecret || dig(sec, "metadata", "labels", LabelWorkspace) != string(id) {
			t.Fatalf("secret of %s: %v", id, sec)
		}
		pw[id] = v
		px := r.f.object("pods", proxyName(id))
		if dig(px, "spec", "containers", 0, "env", 1, "name") != PasswordEnv || dig(px, "spec", "containers", 0, "env", 1, "valueFrom", "secretKeyRef", "name") != secretName(id) {
			t.Errorf("the proxy of %s does not read its own secret: %v", id, dig(px, "spec", "containers", 0, "env"))
		}
	}
	if pw[wsA] == pw[wsB] {
		t.Error("two workspaces share a credential")
	}
	for _, q := range r.f.requests() {
		if q.Body == nil || strings.HasSuffix(q.Path, "/secrets") {
			continue
		}
		b, _ := json.Marshal(q.Body)
		for id, v := range pw {
			if strings.Contains(string(b), v) {
				t.Errorf("%s %s carries the credential of %s", q.Method, q.Path, id)
			}
		}
	}
	// a second start reuses the secret; a secret of the name that is not this Bridge's is never used
	posts := r.f.count(http.MethodPost, "/secrets")
	if err := r.p.Start(ctx, wsA); err != nil || r.f.count(http.MethodPost, "/secrets") != posts {
		t.Errorf("a second start made a secret: %v", err)
	}
	if err := r.p.Stop(ctx, wsB); err != nil {
		t.Fatal(err)
	}
	r.f.put("secrets", secretName(wsB), map[string]any{"metadata": map[string]any{"name": secretName(wsB), "labels": map[string]any{LabelBridge: "fedcba9876543210fedcba9876543210"}}})
	if err := r.p.Start(ctx, wsB); reason(err) != workspace.ReasonUnavailable || r.f.object("pods", proxyName(wsB)) != nil {
		t.Errorf("a stranger's secret: %v", err)
	}
}

func TestListGivesBackTheBindingOfAWorkspace(t *testing.T) {
	r := newRig(t, nil)
	ctx := context.Background()
	s := spec(wsA, "offline")
	s.Binding = workspace.Binding{Project: "api", Remote: "org/api", Workspace: "second"}
	if _, err := r.p.Create(ctx, s); err != nil {
		t.Fatal(err)
	}
	ws, err := r.p.List(ctx)
	if err != nil || len(ws) != 1 || ws[0].Binding.Project != "api" || ws[0].Binding.Remote != "org/api" || ws[0].Binding.Workspace != "second" {
		t.Errorf("%+v %v", ws, err)
	}
}

func TestARedirectOfTheAPIServerIsNeverFollowed(t *testing.T) {
	var sawToken []string
	var mu sync.Mutex
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		sawToken = append(sawToken, r.URL.Path+" "+r.Header.Get("Authorization"))
		mu.Unlock()
		if r.URL.Path != "/elsewhere" {
			http.Redirect(w, r, "/elsewhere", http.StatusFound)
		}
	}))
	t.Cleanup(srv.Close)
	dir := t.TempDir()
	ca, tok := filepath.Join(dir, "ca"), filepath.Join(dir, "tok")
	_ = os.WriteFile(ca, []byte("-----BEGIN CERTIFICATE-----\n"+b64Lines(srv.Certificate().Raw)+"-----END CERTIFICATE-----\n"), 0o600)
	_ = os.WriteFile(tok, []byte("t0k"), 0o600)
	c, err := NewClient(srv.URL, ca, tok)
	if err != nil {
		t.Fatal(err)
	}
	if err := c.do(context.Background(), http.MethodGet, objectPath("pods", ""), nil, nil, nil); statusOf(err) != http.StatusFound {
		t.Errorf("a redirect: %v", err)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(sawToken) != 1 {
		t.Errorf("the redirect was followed: %q", sawToken)
	}
}

func TestExecEndsAtItsDeadlineAndRefusesAFrameOverItsBound(t *testing.T) {
	r := newRig(t, func(c *Config) { c.ExecTimeout = 200 * time.Millisecond })
	ctx := context.Background()
	if _, err := r.p.Create(ctx, spec(wsA, "offline")); err != nil {
		t.Fatal(err)
	}
	if err := r.p.Start(ctx, wsA); err != nil {
		t.Fatal(err)
	}
	r.f.hang = true
	start := time.Now()
	if code, err := r.p.Exec(ctx, wsA, []string{"sleep", "1000"}, nil, nil); err == nil || code != -1 || time.Since(start) > 2*time.Second {
		t.Errorf("a silent stream: %d %v after %s", code, err, time.Since(start))
	}
	r.f.hang, r.f.bigFrame = false, true
	r.p.cfg.ExecTimeout = 10 * time.Second
	start = time.Now()
	if code, err := r.p.Exec(ctx, wsA, []string{"true"}, nil, nil); err == nil || code != -1 || time.Since(start) > time.Second {
		t.Errorf("a frame of 2 MiB: %d %v after %s (refused before it is read)", code, err, time.Since(start))
	}
}

func TestStartAcceptsAPodMadeByAnotherCallAndStopDeletesTheWorkspaceBeforeItsProxy(t *testing.T) {
	r := newRig(t, nil)
	ctx := context.Background()
	if _, err := r.p.Create(ctx, spec(wsA, "go-worker")); err != nil {
		t.Fatal(err)
	}
	r.f.conflictOnce = true // the proxy pod is made by another call between the read and the create
	if err := r.p.Start(ctx, wsA); err != nil {
		t.Fatalf("a 409 on create: %v", err)
	}
	if err := r.p.Stop(ctx, wsA); err != nil {
		t.Fatal(err)
	}
	var order []string
	for _, q := range r.f.requests() {
		if q.Method == http.MethodDelete {
			order = append(order, q.Path[strings.LastIndex(q.Path, "/")+1:])
		}
	}
	if strings.Join(order, ",") != podName(wsA)+","+proxyName(wsA) {
		t.Errorf("stop deleted %v: the workspace must go before its proxy, so it is never left without one", order)
	}
}

// R2592-C2 P2-1 (task #2623): a proxy asks what a proxy needs. It is scheduled on its request, a small one, and held to the Docker egress proxy's own limits (BuildProxyBody:
// 1 CPU, 256 MiB), never a workspace's whole CPU beside its workspace: the kind job's second proxy was Pending, Insufficient cpu.
func TestTheProxyPodRequestsLittleAndIsHeldToTheDockerProxysLimits(t *testing.T) {
	r := newRig(t, nil)
	ctx := context.Background()
	if _, err := r.p.Create(ctx, spec(wsA, "go-worker")); err != nil {
		t.Fatal(err)
	}
	if err := r.p.Start(ctx, wsA); err != nil {
		t.Fatal(err)
	}
	res := dig(r.f.object("pods", proxyName(wsA)), "spec", "containers", 0, "resources")
	got := map[string]any{"rc": dig(res, "requests", "cpu"), "rm": dig(res, "requests", "memory"), "lc": dig(res, "limits", "cpu"), "lm": dig(res, "limits", "memory")}
	want := map[string]any{"rc": "50m", "rm": "32Mi", "lc": "1000m", "lm": "256Mi"}
	for k, v := range want {
		if got[k] != v {
			t.Errorf("the proxy's resources %v, want %v", got, want)
			break
		}
	}
	// the workspace pod keeps its template's ceilings as request and limit (Guaranteed): only the proxy changed
	ws := dig(r.f.object("pods", podName(wsA)), "spec", "containers", 0, "resources")
	if dig(ws, "requests", "cpu") != dig(ws, "limits", "cpu") || dig(ws, "requests", "memory") != dig(ws, "limits", "memory") {
		t.Errorf("the workspace's resources %v", ws)
	}
}

// R2592-C2 P3-3 (task #2623): a 409 on the secret's create reads the winner back through the same test as a found one: this Bridge's is used, a stranger's never.
func TestASecretMadeByAnotherCallIsUsedOnlyWhenItIsThisBridges(t *testing.T) {
	ours := func(bridge string) map[string]any {
		return map[string]any{"metadata": map[string]any{"name": secretName(wsA), "labels": map[string]any{LabelBridge: bridge, LabelWorkspace: string(wsA),
			LabelComponent: ComponentSecret, "app.kubernetes.io/managed-by": "cirak", "app.kubernetes.io/part-of": "cirak"}}, "stringData": map[string]any{"password": strings.Repeat("ab", 32)}}
	}
	for _, c := range []struct {
		bridge string
		ok     bool
	}{{testBridge, true}, {"fedcba9876543210fedcba9876543210", false}} {
		r := newRig(t, nil)
		ctx := context.Background()
		if _, err := r.p.Create(ctx, spec(wsA, "go-worker")); err != nil {
			t.Fatal(err)
		}
		r.f.secretRace = ours(c.bridge)
		err := r.p.Start(ctx, wsA)
		if c.ok && err != nil || !c.ok && (reason(err) != workspace.ReasonUnavailable || r.f.object("pods", proxyName(wsA)) != nil) {
			t.Errorf("a 409 with the secret of bridge %s: %v", c.bridge, err)
		}
	}
}

// K8S-5 (task #2640): the claim holds the workspace's /work and its claude/ directory (transcripts, the CLI's own state; on the claim, never in the Bridge: D185), each mounted by
// subPath after a prepare step makes both as the workspace's user; HOME is /home/ws as in a Docker workspace; settings.json and the git configuration (D133) come read-only from
// the workspace's own Secret, so the agent cannot rewrite its settings or what trusts /work.
func TestTheWorkspacePodHoldsWorkAndClaudeOnTheClaimAndItsPinnedFilesReadOnly(t *testing.T) {
	r := newRig(t, nil)
	ctx := context.Background()
	if _, err := r.p.Create(ctx, spec(wsA, "offline")); err != nil {
		t.Fatal(err)
	}
	if err := r.p.Start(ctx, wsA); err != nil {
		t.Fatal(err)
	}
	sec := r.f.object("secrets", podName(wsA)+"-claude")
	if dig(sec, "stringData", "gitconfig") != docker.GitConfigText || dig(sec, "stringData", "settings.json") != "" || dig(sec, "metadata", "labels", LabelBridge) != testBridge ||
		dig(sec, "metadata", "labels", LabelComponent) != ComponentSettings {
		t.Fatalf("the settings secret: %v", sec)
	}
	pod := r.f.object("pods", podName(wsA))
	init := dig(pod, "spec", "initContainers", 0)
	if dig(init, "image") != testImage || dig(pod, "spec", "securityContext", "runAsUser") != float64(WorkspaceUID) || dig(init, "securityContext", "allowPrivilegeEscalation") != false ||
		strings.Join(toStrings(dig(init, "command")), " ") != "mkdir -p /claim/work /claim/claude" || dig(init, "volumeMounts", 0, "mountPath") != "/claim" {
		t.Errorf("the prepare step: %v", init)
	}
	mounts := map[string]string{}
	for _, m := range dig(pod, "spec", "containers", 0, "volumeMounts").([]any) {
		ro, _ := dig(m, "readOnly").(bool)
		sub, _ := dig(m, "subPath").(string)
		mounts[dig(m, "mountPath").(string)] = dig(m, "name").(string) + ":" + sub + ":" + strconv.FormatBool(ro)
	}
	want := map[string]string{"/work": "work:work:false", "/home/ws": "home::false", "/home/ws/.claude": "work:claude:false",
		"/home/ws/.claude/settings.json": "settings:settings.json:true", docker.GitConfigPath: "settings:gitconfig:true",
		HistoryDir: "work::true"} // K8S-7a: the whole claim again, read-only, for the Bridge's reads of the history
	for k, v := range want {
		if mounts[k] != v {
			t.Errorf("mount %s is %q, want %q (all: %v)", k, mounts[k], v, mounts)
		}
	}
	if len(mounts) != len(want) {
		t.Errorf("mounts %v", mounts)
	}
	env := map[string]string{}
	for _, e := range dig(pod, "spec", "containers", 0, "env").([]any) {
		v, _ := dig(e, "value").(string)
		env[dig(e, "name").(string)] = v
	}
	if env["HOME"] != "/home/ws" || env["CLAUDE_CONFIG_DIR"] != "/home/ws/.claude" || env["GIT_CONFIG_GLOBAL"] != docker.GitConfigPath {
		t.Errorf("env %v", env)
	}
	vols := map[string]any{}
	for _, v := range dig(pod, "spec", "volumes").([]any) {
		vols[dig(v, "name").(string)] = v
	}
	if dig(vols["settings"], "secret", "secretName") != podName(wsA)+"-claude" || dig(vols["home"], "emptyDir") == nil || dig(vols["work"], "persistentVolumeClaim", "claimName") != claimName(wsA) {
		t.Errorf("volumes %v", vols)
	}
}

func toStrings(v any) []string {
	var out []string
	l, _ := v.([]any)
	for _, x := range l {
		s, _ := x.(string)
		out = append(out, s)
	}
	return out
}

// K8S-5: a settings Secret of the name that is not this Bridge's is never used; one whose content is not this version's is made again at the next start.
func TestTheSettingsSecretIsThisBridgesAndThisVersions(t *testing.T) {
	r := newRig(t, nil)
	ctx := context.Background()
	if _, err := r.p.Create(ctx, spec(wsA, "offline")); err != nil {
		t.Fatal(err)
	}
	stale := map[string]any{"metadata": map[string]any{"name": settingsName(wsA), "labels": map[string]any{LabelBridge: testBridge, LabelWorkspace: string(wsA),
		LabelComponent: ComponentSettings, LabelManagedBy: "cirak"}}, "data": map[string]any{"settings.json": "", "gitconfig": base64.StdEncoding.EncodeToString([]byte("old"))}}
	r.f.put("secrets", settingsName(wsA), stale)
	if err := r.p.Start(ctx, wsA); err != nil {
		t.Fatal(err)
	}
	if dig(r.f.object("secrets", settingsName(wsA)), "stringData", "gitconfig") != docker.GitConfigText || r.f.count(http.MethodDelete, "/secrets/"+settingsName(wsA)) != 1 {
		t.Error("a stale settings secret was not made again")
	}
	posts := r.f.count(http.MethodPost, "/secrets")
	if err := r.p.Stop(ctx, wsA); err != nil {
		t.Fatal(err)
	}
	if err := r.p.Start(ctx, wsA); err != nil || r.f.count(http.MethodPost, "/secrets") != posts {
		t.Errorf("a current settings secret was made again: %v", err)
	}
	if err := r.p.Stop(ctx, wsA); err != nil {
		t.Fatal(err)
	}
	stale["metadata"].(map[string]any)["labels"].(map[string]any)[LabelBridge] = "fedcba9876543210fedcba9876543210"
	r.f.put("secrets", settingsName(wsA), stale)
	if err := r.p.Start(ctx, wsA); reason(err) != workspace.ReasonUnavailable || r.f.object("pods", podName(wsA)) != nil {
		t.Errorf("a stranger's settings secret: %v", err)
	}
}

// The fake's wrong accept differs from the right one for every first letter of a base64 value (it was the same one in 64).
func TestTheFakesWrongAcceptIsNeverTheRightOne(t *testing.T) {
	const alphabet = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789+/"
	for _, c := range alphabet {
		right := string(c) + "AAAAAAAAAAAAAAAAAAAAAAAAAAA="
		if wrongAccept(right) == right {
			t.Errorf("a right accept starting with %q is its own wrong one", c)
		}
	}
}
