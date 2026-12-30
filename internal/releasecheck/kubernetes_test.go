package releasecheck

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"
)

// K8S-2 (ADR-038 A16 section 7, D183): the manifests of deploy/kubernetes/ are read here, the kind job of .github/workflows/kubernetes.yml applies them.

type k8sObject struct {
	file string
	raw  map[string]any
}

func (o k8sObject) kind() string { s, _ := o.raw["kind"].(string); return s }
func (o k8sObject) name() string { s, _ := dig(o.raw, "metadata", "name").(string); return s }
func (o k8sObject) ns() string   { s, _ := dig(o.raw, "metadata", "namespace").(string); return s }

func dig(v any, path ...string) any {
	for _, p := range path {
		m, ok := v.(map[string]any)
		if !ok {
			return nil
		}
		v = m[p]
	}
	return v
}

func list(v any) []any { l, _ := v.([]any); return l }

// k8sBase reads every resource the base kustomization names, and refuses a JSON file of the base it does not name.
func k8sBase(t *testing.T) []k8sObject {
	t.Helper()
	dir := filepath.Join(repoRoot(t), "deploy/kubernetes/base")
	k := read(t, "deploy/kubernetes/base/kustomization.yaml")
	named := regexp.MustCompile(`(?m)^  - (\S+\.json)$`).FindAllStringSubmatch(k, -1)
	files, _ := filepath.Glob(filepath.Join(dir, "*.json"))
	if len(named) == 0 || len(named) != len(files) {
		t.Fatalf("the base kustomization names %d files, the base holds %d", len(named), len(files))
	}
	var out []k8sObject
	for _, n := range named {
		b, err := os.ReadFile(filepath.Join(dir, n[1]))
		if err != nil {
			t.Fatal(err)
		}
		var m map[string]any
		if err := json.Unmarshal(b, &m); err != nil {
			t.Fatalf("%s: %v", n[1], err)
		}
		out = append(out, k8sObject{file: n[1], raw: m})
	}
	return out
}

func find(t *testing.T, objs []k8sObject, kind, ns, name string) k8sObject {
	t.Helper()
	for _, o := range objs {
		if o.kind() == kind && o.ns() == ns && o.name() == name {
			return o
		}
	}
	t.Fatalf("no %s %s/%s in the base", kind, ns, name)
	return k8sObject{}
}

func TestTheKubernetesBaseHasOnlyNamespacedObjectsOfItsTwoNamespaces(t *testing.T) {
	objs := k8sBase(t)
	allowed := map[string]bool{"Namespace": true, "ServiceAccount": true, "PersistentVolumeClaim": true, "Deployment": true, "Service": true, "ResourceQuota": true,
		"NetworkPolicy": true, "Role": true, "RoleBinding": true}
	var workspaceKinds []string
	for _, o := range objs {
		if !allowed[o.kind()] {
			t.Errorf("%s: kind %s (never a ClusterRole, a ClusterRoleBinding, an Ingress, a CRD or a Secret of Cirak's)", o.file, o.kind())
		}
		if o.kind() == "Namespace" {
			if n := o.name(); n != "cirak" && n != "cirak-workspaces" {
				t.Errorf("%s: namespace %q", o.file, n)
			}
			if dig(o.raw, "metadata", "labels", "pod-security.kubernetes.io/enforce") != "restricted" {
				t.Errorf("%s: namespace %s is not enforced restricted", o.file, o.name())
			}
			continue
		}
		if o.ns() != "cirak" && o.ns() != "cirak-workspaces" {
			t.Errorf("%s: namespace %q", o.file, o.ns())
		}
		if o.ns() == "cirak-workspaces" {
			workspaceKinds = append(workspaceKinds, o.kind())
		}
	}
	// A16 section 5: nothing of Cirak's own lives where a workspace pod may reach every Secret
	sort.Strings(workspaceKinds)
	if got := strings.Join(workspaceKinds, ","); got != "NetworkPolicy,NetworkPolicy,NetworkPolicy,NetworkPolicy,NetworkPolicy,NetworkPolicy,ResourceQuota,Role,RoleBinding" {
		t.Errorf("cirak-workspaces holds %s", got)
	}
	svc := find(t, objs, "Service", "cirak", "cirak")
	if dig(svc.raw, "spec", "type") != "ClusterIP" {
		t.Errorf("the Service is %v, not ClusterIP: Cirak exposes nothing outside the cluster", dig(svc.raw, "spec", "type"))
	}
}

func TestTheCirakDeploymentIsOneRestrictedPodWithItsStateOnAVolume(t *testing.T) {
	objs := k8sBase(t)
	d := find(t, objs, "Deployment", "cirak", "cirak")
	if dig(d.raw, "spec", "replicas") != float64(1) || dig(d.raw, "spec", "strategy", "type") != "Recreate" {
		t.Errorf("replicas %v, strategy %v: one Cirak, never two at once (ADR-010's writer locks, a ReadWriteOnce volume)", dig(d.raw, "spec", "replicas"), dig(d.raw, "spec", "strategy", "type"))
	}
	pod := dig(d.raw, "spec", "template", "spec")
	restrictedPod(t, "the Cirak pod", pod)
	if dig(pod, "serviceAccountName") != "cirak" {
		t.Error("the Cirak pod does not run as the ServiceAccount the Role is bound to")
	}
	c := list(dig(pod, "containers"))[0]
	if dig(c, "image") != "cirak-image-unset" {
		t.Errorf("the base names image %v: the image is the person's to set, pinned by digest", dig(c, "image"))
	}
	state := false
	for _, v := range list(dig(pod, "volumes")) {
		if dig(v, "persistentVolumeClaim", "claimName") == "cirak-state" {
			state = true
		}
	}
	pvc := find(t, objs, "PersistentVolumeClaim", "cirak", "cirak-state")
	if !state || strings.Join(strs(dig(pvc.raw, "spec", "accessModes")), ",") != "ReadWriteOnce" {
		t.Error("the state is not on the cirak-state volume, ReadWriteOnce")
	}
}

// restrictedPod is F12 of A16, the Pod Security "restricted" profile, for one pod spec.
func restrictedPod(t *testing.T, what string, pod any) {
	t.Helper()
	if dig(pod, "securityContext", "runAsNonRoot") != true || dig(pod, "securityContext", "seccompProfile", "type") != "RuntimeDefault" {
		t.Errorf("%s: runAsNonRoot and seccomp RuntimeDefault", what)
	}
	for _, k := range []string{"hostNetwork", "hostPID", "hostIPC"} {
		if dig(pod, k) == true {
			t.Errorf("%s: %s", what, k)
		}
	}
	okVolume := map[string]bool{"configMap": true, "csi": true, "downwardAPI": true, "emptyDir": true, "ephemeral": true, "persistentVolumeClaim": true, "projected": true, "secret": true}
	for _, v := range list(dig(pod, "volumes")) {
		for k := range v.(map[string]any) {
			if k != "name" && !okVolume[k] {
				t.Errorf("%s: volume type %s", what, k)
			}
		}
	}
	cs := list(dig(pod, "containers"))
	if len(cs) == 0 {
		t.Fatalf("%s: no container", what)
	}
	for _, c := range append(cs, list(dig(pod, "initContainers"))...) {
		sc := dig(c, "securityContext")
		if dig(sc, "allowPrivilegeEscalation") != false || dig(sc, "readOnlyRootFilesystem") != true || strings.Join(strs(dig(sc, "capabilities", "drop")), ",") != "ALL" ||
			dig(sc, "capabilities", "add") != nil || dig(sc, "privileged") == true {
			t.Errorf("%s: container %v is not restricted with a read-only root", what, dig(c, "name"))
		}
		for _, p := range list(dig(c, "ports")) {
			if dig(p, "hostPort") != nil {
				t.Errorf("%s: hostPort", what)
			}
		}
		if dig(c, "resources", "limits", "memory") == nil || dig(c, "resources", "requests", "cpu") == nil {
			t.Errorf("%s: container %v has no requests and limits", what, dig(c, "name"))
		}
	}
}

func strs(v any) []string {
	var out []string
	for _, x := range list(v) {
		s, _ := x.(string)
		out = append(out, s)
	}
	return out
}

func TestTheRoleHasTheVerbsOfA16AndIsBoundOnlyToCiraksServiceAccount(t *testing.T) {
	objs := k8sBase(t)
	r := find(t, objs, "Role", "cirak-workspaces", "cirak-workspaces")
	var got []string
	for _, rule := range list(dig(r.raw, "rules")) {
		if dig(rule, "resourceNames") != nil || strings.Join(strs(dig(rule, "apiGroups")), ",") != "" {
			t.Errorf("rule %v: core group only, no names", rule)
		}
		for _, res := range strs(dig(rule, "resources")) {
			for _, v := range strs(dig(rule, "verbs")) {
				got = append(got, res+":"+v)
			}
		}
	}
	sort.Strings(got)
	want := []string{"persistentvolumeclaims:create", "persistentvolumeclaims:delete", "persistentvolumeclaims:get", "persistentvolumeclaims:list", "persistentvolumeclaims:watch",
		"pods/exec:create", "pods/exec:get", "pods:create", "pods:delete", "pods:get", "pods:list", "pods:watch",
		"secrets:create", "secrets:delete", "secrets:get", "secrets:list", "secrets:watch"}
	if strings.Join(got, " ") != strings.Join(want, " ") {
		t.Errorf("the Role grants\n%v\nwant\n%v", got, want)
	}
	b := find(t, objs, "RoleBinding", "cirak-workspaces", "cirak-workspaces")
	if dig(b.raw, "roleRef", "kind") != "Role" || dig(b.raw, "roleRef", "name") != "cirak-workspaces" {
		t.Errorf("the binding refers to %v", dig(b.raw, "roleRef"))
	}
	subs := list(dig(b.raw, "subjects"))
	if len(subs) != 1 || dig(subs[0], "kind") != "ServiceAccount" || dig(subs[0], "name") != "cirak" || dig(subs[0], "namespace") != "cirak" {
		t.Errorf("the binding's subjects are %v", subs)
	}
}

func TestTheWorkspacesNamespaceDeniesAllButDNSAndOpenCodeFromCirak(t *testing.T) {
	objs := k8sBase(t)
	deny := find(t, objs, "NetworkPolicy", "cirak-workspaces", "default-deny")
	if sel, _ := dig(deny.raw, "spec", "podSelector").(map[string]any); sel == nil || len(sel) != 0 ||
		strings.Join(strs(dig(deny.raw, "spec", "policyTypes")), ",") != "Ingress,Egress" || dig(deny.raw, "spec", "ingress") != nil || dig(deny.raw, "spec", "egress") != nil {
		t.Errorf("default-deny is not a deny of ingress and egress for every pod: %v", deny.raw["spec"])
	}
	dns := find(t, objs, "NetworkPolicy", "cirak-workspaces", "allow-dns")
	// D195 (2): no resolver for a workspace; DNS is for the proxy pods only, a workspace reaches its proxy by address, and one without egress has no network at all
	if sel, _ := dig(dns.raw, "spec", "podSelector", "matchLabels").(map[string]any); len(sel) != 1 || sel["app.kubernetes.io/component"] != "egress-proxy" ||
		dig(dns.raw, "spec", "podSelector", "matchExpressions") != nil {
		t.Errorf("allow-dns is for more than the proxy pods: %v", dig(dns.raw, "spec", "podSelector"))
	}
	eg := list(dig(dns.raw, "spec", "egress"))
	if len(eg) != 1 || dig(list(dig(eg[0], "to"))[0], "podSelector", "matchLabels", "k8s-app") != "kube-dns" || len(list(dig(eg[0], "ports"))) != 2 ||
		dig(dns.raw, "spec", "ingress") != nil {
		t.Errorf("allow-dns allows more than DNS: %v", dns.raw["spec"])
	}
	for _, p := range list(dig(eg[0], "ports")) {
		if dig(p, "port") != float64(53) {
			t.Errorf("allow-dns port %v", dig(p, "port"))
		}
	}
	oc := find(t, objs, "NetworkPolicy", "cirak-workspaces", "allow-opencode-from-cirak")
	in := list(dig(oc.raw, "spec", "ingress"))
	if len(in) != 1 || len(list(dig(in[0], "from"))) != 1 || dig(oc.raw, "spec", "egress") != nil {
		t.Fatalf("allow-opencode-from-cirak: %v", oc.raw["spec"])
	}
	from := list(dig(in[0], "from"))[0]
	ports := list(dig(in[0], "ports"))
	if dig(from, "namespaceSelector", "matchLabels", "kubernetes.io/metadata.name") != "cirak" || dig(from, "podSelector", "matchLabels", "app.kubernetes.io/name") != "cirak" ||
		len(ports) != 1 || dig(ports[0], "port") != float64(4096) {
		t.Errorf("OpenCode's port is open to more than the Cirak pod: %v", in)
	}
	// the port is the Docker provider's OpenCodePort
	if !strings.Contains(read(t, "internal/workspace/docker/opencode.go"), "const OpenCodePort = 4096") {
		t.Error("OpenCodePort moved: the policy's port follows it")
	}
}

func TestTheKindJobIsPinnedAndChecksTheRights(t *testing.T) {
	w := read(t, ".github/workflows/kubernetes.yml")
	for _, want := range []string{"permissions:\n  contents: read", "KIND_SHA256: ", "KUBECTL_SHA256: ", "sha256sum -c -", "kindest/node:v1.37.0@sha256:",
		"kubectl apply -k deploy/kubernetes/overlays/kind", "rollout status deployment/cirak", "yes create pods/exec -n cirak-workspaces", "no create clusterroles",
		"no deletecollection", "egress-denied", "ingress-denied", "persist-credentials: false"} {
		if !strings.Contains(w, want) {
			t.Errorf("the kind job lacks %q", want)
		}
	}
	// FIX-2455-2 (task #2471): kubectl auth can-i reads TYPE/NAME as a resource and one object's NAME, so a subresource is asked with --subresource; "pods/portforward"
	// passed as it is asked about a pod named portforward, which the Role's create on pods allows (the first kind runs, 52487195183 and 52493164406)
	if !strings.Contains(w, `--subresource="${r#*/}"`) || strings.Contains(w, `kubectl auth can-i --as="$sa" "$@"`) {
		t.Error("the kind job asks a subresource as TYPE/NAME, not with --subresource")
	}
	// FIX-2455-3 (task #2490): kind's enforcer (kube-network-policies) accepts a packet whose source IP it does not yet know as a pod, so a pod made for the check
	// reached the server through default-deny (run 52515366031: egress-denied Completed). The denials are asked from pods that are Ready, a deny counts only as a
	// TIMEOUT (never an exec that failed), and DNS from the same pod must work first, so a broken network does not pass for the policy.
	for _, want := range []string{`kubectl -n "$1" exec "pod/$2" -- /agnhost connect "$4"`, `[ "$rc" = 1 ] && [ "$out" = "TIMEOUT"$'\n'"command terminated with exit code 1" ]`,
		`denied cirak-workspaces workspace egress-denied "$server:8080"`, `denied cirak-probe server ingress-denied "$workspace:4096"`,
		"k8s-app=kube-dns", `kubectl -n cirak-workspaces exec pod/workspace -- /agnhost connect "$proxy:3128"`} {
		if !strings.Contains(w, want) {
			t.Errorf("the kind job's denials lack %q", want)
		}
	}
	// FIX-2455-4 (task #2508): kubectl exec adds "command terminated with exit code 1" to what it prints, so the deny of run 52525201012 (TIMEOUT) was read as no deny; and
	// "describe deployment/cirak pods" names a type beside a TYPE/NAME, which kubectl refuses
	for _, bad := range []string{`[ "$out" = TIMEOUT ]`, "describe deployment/cirak pods"} {
		if strings.Contains(w, bad) {
			t.Errorf("the kind job still has %q", bad)
		}
	}
	for _, bad := range []string{`connect cirak-workspaces egress-denied`, `connect cirak-probe ingress-denied`} {
		if strings.Contains(w, bad) {
			t.Errorf("the kind job still asks a denial from a pod just made: %q", bad)
		}
	}
	// D195 (task #2603): get beside create on pods/exec; a workspace has no DNS (the control is the proxy, DNS is the proxy's); the K8S-3 step runs the real egress proxy,
	// built on the runner and streamed into the proxy pods, and two workspaces, so a foreign proxy's refusal is the product's own
	for _, want := range []string{"yes get pods/exec -n cirak-workspaces", "no get pods/exec -n cirak", `denied cirak-workspaces workspace dns-denied "$dns:53"`,
		`kubectl -n cirak-workspaces exec pod/proxy -- /agnhost connect "$dns:53"`, `CGO_ENABLED=0 go build -trimpath -o "$d/cirak-egress-proxy" ./cmd/cirak-egress-proxy`,
		`CIRAK_KIND_PROXY_BINARY="$d/cirak-egress-proxy"`, `CIRAK_KIND_DNS="$dns"`, "TestKindAWorkspaceRunsKeepsItsFilesAndReachesOnlyItsOwnProxy$",
		`"internal/workspace/egressproxy/**"`} {
		if !strings.Contains(w, want) {
			t.Errorf("the kind job lacks %q", want)
		}
	}
	for _, bad := range []string{"release.yml", "channels.yml", "tags:", "secrets.", "docker build", "kind load"} {
		if strings.Contains(w, bad) {
			t.Errorf("the kind job mentions %q", bad)
		}
	}
	for _, m := range regexp.MustCompile(`uses:\s*(\S+)`).FindAllStringSubmatch(w, -1) {
		if !regexp.MustCompile(`@[0-9a-f]{40}$`).MatchString(m[1]) {
			t.Errorf("action %s is not pinned to a commit", m[1])
		}
	}
	images := regexp.MustCompile(`(?m)^  [A-Z_]+_IMAGE: (\S+)$`).FindAllStringSubmatch(w, -1)
	if len(images) != 2 {
		t.Errorf("the job names %d images, want the node and the probe", len(images))
	}
	for _, m := range images {
		if !regexp.MustCompile(`@sha256:[0-9a-f]{64}$`).MatchString(m[1]) {
			t.Errorf("image %s is not pinned by digest", m[1])
		}
	}
	k := read(t, "deploy/kubernetes/overlays/kind/kustomization.yaml")
	if !regexp.MustCompile(`digest: sha256:[0-9a-f]{64}\n`).MatchString(k) || !strings.Contains(k, "STAND-IN") {
		t.Error("the kind overlay's stand-in is not pinned by digest or not called a stand-in")
	}
}

// K8S-3 (task #2574, D183): each workspace has an egress proxy pod of its own. A workspace pod reaches the proxy pods' port 3128 and nothing else beyond DNS; a proxy pod is
// reached only from workspace pods, and reaches only public addresses on 443 (the proxy itself refuses every name not in its list and every private address it resolves).
// The Role cannot write a NetworkPolicy, so these are static: one workspace can reach another workspace's proxy (DQ-K8S-5).
func TestTheWorkspacesReachTheProxiesOnlyAndTheProxiesOnlyPublicHTTPS(t *testing.T) {
	objs := k8sBase(t)
	sel := func(o k8sObject) string {
		s, _ := dig(o.raw, "spec", "podSelector", "matchLabels", "app.kubernetes.io/component").(string)
		return s
	}
	w := find(t, objs, "NetworkPolicy", "cirak-workspaces", "allow-workspace-to-proxy")
	eg := list(dig(w.raw, "spec", "egress"))
	if sel(w) != "workspace" || strings.Join(strs(dig(w.raw, "spec", "policyTypes")), ",") != "Egress" || len(eg) != 1 || len(list(dig(eg[0], "to"))) != 1 ||
		dig(list(dig(eg[0], "to"))[0], "podSelector", "matchLabels", "app.kubernetes.io/component") != "egress-proxy" || dig(list(dig(eg[0], "to"))[0], "namespaceSelector") != nil ||
		dig(list(dig(eg[0], "to"))[0], "ipBlock") != nil || len(list(dig(eg[0], "ports"))) != 1 || dig(list(dig(eg[0], "ports"))[0], "port") != float64(3128) {
		t.Errorf("allow-workspace-to-proxy: %v", w.raw["spec"])
	}
	in := find(t, objs, "NetworkPolicy", "cirak-workspaces", "allow-proxy-from-workspaces")
	il := list(dig(in.raw, "spec", "ingress"))
	if sel(in) != "egress-proxy" || strings.Join(strs(dig(in.raw, "spec", "policyTypes")), ",") != "Ingress" || len(il) != 1 || len(list(dig(il[0], "from"))) != 1 ||
		dig(list(dig(il[0], "from"))[0], "podSelector", "matchLabels", "app.kubernetes.io/component") != "workspace" || dig(list(dig(il[0], "from"))[0], "namespaceSelector") != nil ||
		len(list(dig(il[0], "ports"))) != 1 || dig(list(dig(il[0], "ports"))[0], "port") != float64(3128) {
		t.Errorf("allow-proxy-from-workspaces: %v", in.raw["spec"])
	}
	out := find(t, objs, "NetworkPolicy", "cirak-workspaces", "allow-proxy-to-public-https")
	ol := list(dig(out.raw, "spec", "egress"))
	if sel(out) != "egress-proxy" || strings.Join(strs(dig(out.raw, "spec", "policyTypes")), ",") != "Egress" || len(ol) != 1 || len(list(dig(ol[0], "ports"))) != 1 ||
		dig(list(dig(ol[0], "ports"))[0], "port") != float64(443) {
		t.Fatalf("allow-proxy-to-public-https: %v", out.raw["spec"])
	}
	except := map[string]bool{}
	for _, to := range list(dig(ol[0], "to")) {
		if dig(to, "podSelector") != nil || dig(to, "namespaceSelector") != nil {
			t.Errorf("the proxy reaches pods: %v", to)
		}
		for _, e := range strs(dig(to, "ipBlock", "except")) {
			except[e] = true
		}
	}
	for _, private := range []string{"10.0.0.0/8", "172.16.0.0/12", "192.168.0.0/16", "100.64.0.0/10", "169.254.0.0/16", "127.0.0.0/8", "fc00::/7", "fe80::/10", "::1/128"} {
		if !except[private] {
			t.Errorf("the proxy may reach %s", private)
		}
	}
	// the port and the labels are the provider's
	src := read(t, "internal/workspace/kubernetes/objects.go")
	for _, want := range []string{`ComponentWorkspace = "workspace"`, `ComponentProxy     = "egress-proxy"`, `LabelComponent = "app.kubernetes.io/component"`} {
		if !strings.Contains(src, want) {
			t.Errorf("the provider's labels moved: %s", want)
		}
	}
	if !strings.Contains(read(t, "internal/workspace/docker/opencode.go"), "const ProxyPort = 3128") {
		t.Error("ProxyPort moved: the policies' port follows it")
	}
}
