package kubernetes

import (
	"strconv"

	"github.com/nevzatcirak/cirak/internal/workspace"
	"github.com/nevzatcirak/cirak/internal/workspace/docker"
	"github.com/nevzatcirak/cirak/internal/workspace/egressproxy"
	"github.com/nevzatcirak/cirak/internal/workspace/wsrun"
)

// The labels and annotations of every object the provider makes. List and every lookup match the Bridge's label: an object of another Bridge is never this one's.
const (
	LabelPartOf    = "app.kubernetes.io/part-of"
	LabelManagedBy = "app.kubernetes.io/managed-by"
	LabelComponent = "app.kubernetes.io/component"
	LabelWorkspace = "cirak.dev/workspace"
	LabelBridge    = "cirak.dev/bridge"

	AnnotationTemplate = "cirak.dev/template"
	AnnotationRoot     = "cirak.dev/root"
	AnnotationWorker   = "cirak.dev/worker"
	// AnnotationCPUs and AnnotationMemory are the project's limits (LIMITS-1) when it set them: the pods made at each Start use them in place of the template's.
	AnnotationCPUs   = "cirak.dev/cpus"
	AnnotationMemory = "cirak.dev/memory-mib"
	// AnnotationProxy is the address the workspace pod was made with: a proxy pod made again has another address, and the workspace pod is then made again too.
	AnnotationProxy = "cirak.dev/proxy"
	// AnnotationProject, AnnotationRemote and AnnotationName keep the workspace's binding to its project (R2592-C P3-6), so List gives it back after a restart.
	AnnotationProject = "cirak.dev/project"
	AnnotationRemote  = "cirak.dev/remote"
	AnnotationName    = "cirak.dev/workspace-name"

	ComponentWorkspace = "workspace" // the selector of allow-opencode-from-cirak and the egress allows of the base
	ComponentProxy     = "egress-proxy"
	ComponentStorage   = "workspace-storage"
	ComponentSecret    = "workspace-credential"
	ComponentSettings  = "workspace-settings"
)

// WorkDir is where the claim is mounted in the workspace pod: the Docker provider's /work.
const WorkDir = "/work"

// The uids the pods run as. A workspace image's user is 1000 by the templates' convention; the proxy runs as the distroless non-root uid, as in the compose file.
const (
	WorkspaceUID = 1000
	ProxyUID     = 65532
)

// defaultDiskGiB is the claim's size for a template that states none.
const defaultDiskGiB = 10

// Names are the workspace id with its underscore turned into a hyphen (an id is "ws_" and base32 in lower case, so the name is a DNS label): ws-<26>, ws-<26>-proxy, ws-<26>-work.
func podName(id workspace.ID) string    { return "ws-" + string(id)[3:] }
func proxyName(id workspace.ID) string  { return podName(id) + "-proxy" }
func claimName(id workspace.ID) string  { return podName(id) + "-work" }
func secretName(id workspace.ID) string { return podName(id) + "-proxy" }

// settingsName is the workspace's pinned files (K8S-5): settings.json and the git configuration, mounted read-only.
func settingsName(id workspace.ID) string { return podName(id) + "-claude" }

const (
	// HomeDir is the workspace user's home, as in a Docker workspace; an emptyDir, so any image works.
	HomeDir = "/home/ws"
	// ClaudeDir is the CLI's configuration directory: the claim's claude/ (transcripts and the CLI's own state live on the claim, never in the Bridge: D185).
	ClaudeDir = HomeDir + "/.claude"
	claimRoot = "/claim" // where the prepare step sees the claim
	// WitnessUID is the witness container's uid and gid (K8S-6b): neither the workspace's nor the proxy's, so a run can neither signal it nor read what it holds.
	WitnessUID = 65533
	partsBin   = "/bin"   // where the parts image has its programs
	partsCopy  = "/parts" // where the copying init container sees the emptyDir
)

// settingsData is what the settings Secret holds: settings.json as a Docker workspace starts with it (empty) and the git configuration of D133.
func settingsData() map[string]string {
	return map[string]string{"settings.json": "", "gitconfig": docker.GitConfigText}
}

func settingsBody(id workspace.ID, bridge string) map[string]any {
	return map[string]any{"apiVersion": "v1", "kind": "Secret", "type": "Opaque", "metadata": meta(settingsName(id), labels(id, bridge, ComponentSettings), nil), "stringData": settingsData()}
}

// PasswordEnv is the variable both pods read the workspace's credential from, out of its Secret (D195 (3)): the proxy checks it, the workspace sends it. Its value is never in a
// pod's spec, only the Secret's name.
const PasswordEnv = "CIRAK_PROXY_PASSWORD"

// secretBody is the workspace's credential at its own proxy: 32 random bytes as hex.
func secretBody(id workspace.ID, bridge, password string) map[string]any {
	return map[string]any{"apiVersion": "v1", "kind": "Secret", "type": "Opaque", "metadata": meta(secretName(id), labels(id, bridge, ComponentSecret), nil),
		"stringData": map[string]string{"password": password}}
}

func secretEnv(id workspace.ID) map[string]any {
	return map[string]any{"name": PasswordEnv, "valueFrom": map[string]any{"secretKeyRef": map[string]any{"name": secretName(id), "key": "password"}}}
}

func labels(id workspace.ID, bridge, component string) map[string]string {
	return map[string]string{LabelPartOf: "cirak", LabelManagedBy: "cirak", LabelComponent: component, LabelWorkspace: string(id), LabelBridge: bridge}
}

func meta(name string, l map[string]string, ann map[string]string) map[string]any {
	m := map[string]any{"name": name, "namespace": Namespace, "labels": l}
	if len(ann) > 0 {
		m["annotations"] = ann
	}
	return m
}

// claimBody is the workspace's storage: one claim, ReadWriteOnce (one pod), the template's disk.
func claimBody(spec workspace.Spec, t workspace.Template, bridge, storageClass string) map[string]any {
	gib := t.DiskGiB
	if spec.Limits.DiskGiB > 0 {
		gib = spec.Limits.DiskGiB
	}
	if gib <= 0 {
		gib = defaultDiskGiB
	}
	s := map[string]any{"accessModes": []string{"ReadWriteOnce"}, "resources": map[string]any{"requests": map[string]any{"storage": strconv.Itoa(gib) + "Gi"}}}
	if storageClass != "" {
		s["storageClassName"] = storageClass
	}
	ann := map[string]string{AnnotationTemplate: spec.Template, AnnotationRoot: spec.Root}
	if spec.Worker != "" {
		ann[AnnotationWorker] = spec.Worker
	}
	if b := spec.Binding; b.Project != "" {
		ann[AnnotationProject], ann[AnnotationRemote], ann[AnnotationName] = b.Project, b.Remote, b.Workspace
	}
	if spec.Limits.CPUs > 0 {
		ann[AnnotationCPUs] = strconv.Itoa(spec.Limits.CPUs)
	}
	if spec.Limits.MemoryMiB > 0 {
		ann[AnnotationMemory] = strconv.Itoa(spec.Limits.MemoryMiB)
	}
	return map[string]any{"apiVersion": "v1", "kind": "PersistentVolumeClaim", "metadata": meta(claimName(spec.ID), labels(spec.ID, bridge, ComponentStorage), ann), "spec": s}
}

// restricted is the container security context the namespace's Pod Security level wants (F12), and a read-only root where asked.
func restricted(readOnly bool) map[string]any {
	return map[string]any{"allowPrivilegeEscalation": false, "readOnlyRootFilesystem": readOnly, "privileged": false, "capabilities": map[string]any{"drop": []string{"ALL"}}}
}

func podSecurity(uid int) map[string]any {
	return map[string]any{"runAsNonRoot": true, "runAsUser": uid, "runAsGroup": uid, "fsGroup": uid, "seccompProfile": map[string]any{"type": "RuntimeDefault"}}
}

func resources(cpuMilli, memMiB int) map[string]any {
	r := map[string]any{"cpu": strconv.Itoa(cpuMilli) + "m", "memory": strconv.Itoa(memMiB) + "Mi"}
	return map[string]any{"requests": r, "limits": r}
}

// The proxy's resources (R2592-C2 P2-1, task #2623): it is scheduled on a small request, what a CONNECT relay needs, and held to the Docker egress proxy's own limits
// (docker.BuildProxyBody: 1 CPU, 256 MiB). A request of a whole CPU beside its workspace left a second workspace's proxy unschedulable.
const (
	proxyRequestCPUMilli, proxyRequestMemMiB = 50, 32
	proxyLimitCPUMilli, proxyLimitMemMiB     = 1000, 256
)

func proxyResources() map[string]any {
	return map[string]any{
		"requests": map[string]any{"cpu": strconv.Itoa(proxyRequestCPUMilli) + "m", "memory": strconv.Itoa(proxyRequestMemMiB) + "Mi"},
		"limits":   map[string]any{"cpu": strconv.Itoa(proxyLimitCPUMilli) + "m", "memory": strconv.Itoa(proxyLimitMemMiB) + "Mi"},
	}
}

// podSpecBase is what both pods share: no ServiceAccount token, no Service variables, no host namespace, never a host path.
func podSpecBase(uid int, runtimeClass string) map[string]any {
	s := map[string]any{"restartPolicy": "Always", "automountServiceAccountToken": false, "enableServiceLinks": false, "hostNetwork": false, "hostPID": false, "hostIPC": false,
		"securityContext": podSecurity(uid), "terminationGracePeriodSeconds": 10}
	if runtimeClass != "" {
		s["runtimeClassName"] = runtimeClass
	}
	return s
}

// proxyBody is the workspace's own egress proxy (D183, A16 section 4): a pod of its own, never a container of the workspace pod (it would share its network and could be
// bypassed). Its allow list is the template's egress hosts, as the Docker provider's proxy container gets them.
func proxyBody(id workspace.ID, bridge string, cfg Config, hosts []string) map[string]any {
	c := map[string]any{"name": "proxy", "image": cfg.ProxyImage, "env": []map[string]any{envOf(docker.ProxyAllow(hosts)), secretEnv(id)},
		"ports":           []map[string]any{{"name": "proxy", "containerPort": docker.ProxyPort, "protocol": "TCP"}},
		"securityContext": restricted(true), "resources": proxyResources(),
		"volumeMounts": []map[string]any{{"name": "tmp", "mountPath": "/tmp"}}}
	if len(cfg.ProxyCommand) > 0 {
		c["command"] = cfg.ProxyCommand
	}
	s := podSpecBase(ProxyUID, "")
	s["containers"] = []map[string]any{c}
	s["volumes"] = []map[string]any{{"name": "tmp", "emptyDir": map[string]any{"medium": "Memory", "sizeLimit": "64Mi"}}}
	return map[string]any{"apiVersion": "v1", "kind": "Pod", "metadata": meta(proxyName(id), labels(id, bridge, ComponentProxy), nil), "spec": s}
}

// workspaceBody is the workspace pod: the template's image with /work on the claim, HTTPS sent to the proxy's address when there is one.
func workspaceBody(id workspace.ID, bridge string, cfg Config, t workspace.Template, limits workspace.Limits, proxyIP string) map[string]any {
	cpus, mem := t.CPUs, t.MemoryMiB
	if limits.CPUs > 0 {
		cpus = limits.CPUs
	}
	if limits.MemoryMiB > 0 {
		mem = limits.MemoryMiB
	}
	if cpus <= 0 {
		cpus = 1
	}
	if mem <= 0 {
		mem = 1024
	}
	env := []map[string]any{envOf("HOME=" + HomeDir), envOf("CLAUDE_CONFIG_DIR=" + ClaudeDir), envOf("GIT_CONFIG_GLOBAL=" + docker.GitConfigPath)}
	var ann map[string]string
	if proxyIP != "" {
		// the credential comes from the Secret and is put in the URL by the kubelet's $(VAR) expansion: the pod's spec names the variable, never the value. Inside the running
		// pod HTTPS_PROXY therefore carries the credential (R2592-C2 P3-2): it is a secret of the pod, readable by whatever runs in it, and good at its own proxy only.
		p := "http://" + egressproxy.ProxyUser + ":$(" + PasswordEnv + ")@" + proxyIP + ":" + strconv.Itoa(docker.ProxyPort)
		env = append(env, secretEnv(id), envOf("HTTPS_PROXY="+p), envOf("https_proxy="+p))
		ann = map[string]string{AnnotationProxy: proxyIP}
	}
	// K8S-5: the claim's work/ is /work and its claude/ is the CLI's directory; the pinned files lie read-only over it, from the workspace's own Secret
	c := map[string]any{"name": "workspace", "image": t.Image, "workingDir": WorkDir, "env": env, "securityContext": restricted(false), "resources": resources(cpus*1000, mem),
		"volumeMounts": []map[string]any{
			{"name": "work", "mountPath": WorkDir, "subPath": "work"},
			{"name": "home", "mountPath": HomeDir},
			{"name": "work", "mountPath": ClaudeDir, "subPath": "claude"},
			{"name": "work", "mountPath": HistoryDir, "readOnly": true}, // K8S-7a: the claim again, read-only, for the Bridge's reads of the history (history.go)
			{"name": "settings", "mountPath": ClaudeDir + "/settings.json", "subPath": "settings.json", "readOnly": true},
			{"name": "settings", "mountPath": docker.GitConfigPath, "subPath": "gitconfig", "readOnly": true},
		}}
	if len(cfg.Command) > 0 {
		c["command"] = cfg.Command
	}
	s := podSpecBase(WorkspaceUID, cfg.RuntimeClass)
	s["containers"] = []map[string]any{c}
	// the prepare step makes the claim's two directories as the workspace's user: a subPath the kubelet made would be root's on a volume that does not apply fsGroup
	s["initContainers"] = []map[string]any{{"name": "prepare", "image": t.Image, "command": []string{"mkdir", "-p", claimRoot + "/work", claimRoot + "/claude"},
		"securityContext": restricted(false), "resources": proxyResources(), "volumeMounts": []map[string]any{{"name": "work", "mountPath": claimRoot}}}}
	s["volumes"] = []map[string]any{
		{"name": "work", "persistentVolumeClaim": map[string]any{"claimName": claimName(id)}},
		{"name": "home", "emptyDir": map[string]any{"sizeLimit": "1Gi"}},
		{"name": "settings", "secret": map[string]any{"secretName": settingsName(id), "defaultMode": 0o444}},
	}
	if cfg.WitnessImage != "" {
		addWitness(s, c, cfg)
	}
	return map[string]any{"apiVersion": "v1", "kind": "Pod", "metadata": meta(podName(id), labels(id, bridge, ComponentWorkspace), ann), "spec": s}
}

// addWitness gives the pod its witness (D201 DQ-2640-1 (a)) and, with a parts image, the parts (DQ-2640-2): the witness shares the pod's process namespace, runs under WitnessUID
// with a read-only root and only its own memory /tmp (where the kind job streams its wrapper), and mounts nothing of the workspace.
func addWitness(s, ws map[string]any, cfg Config) {
	sc := restricted(true)
	sc["runAsUser"], sc["runAsGroup"] = WitnessUID, WitnessUID
	s["shareProcessNamespace"] = true
	s["containers"] = append(s["containers"].([]map[string]any), map[string]any{"name": "witness", "image": cfg.WitnessImage, "command": cfg.WitnessCommand,
		"securityContext": sc, "resources": proxyResources(), "volumeMounts": []map[string]any{{"name": "witness-tmp", "mountPath": "/tmp"}}})
	vols := append(s["volumes"].([]map[string]any), map[string]any{"name": "witness-tmp", "emptyDir": map[string]any{"medium": "Memory", "sizeLimit": "16Mi"}})
	if cfg.PartsImage != "" {
		ws["volumeMounts"] = append(ws["volumeMounts"].([]map[string]any), map[string]any{"name": "parts", "mountPath": docker.AppsMount, "readOnly": true})
		if cfg.PartsCopy {
			vols = append(vols, map[string]any{"name": "parts", "emptyDir": map[string]any{"sizeLimit": "2Gi"}})
			s["initContainers"] = append(s["initContainers"].([]map[string]any), map[string]any{"name": "parts", "image": cfg.PartsImage,
				"command": []string{partsBin + "/cirak-ws-run", wsrun.CopyPartsCommand, partsBin, partsCopy + "/bin"}, "securityContext": restricted(true), "resources": proxyResources(),
				"volumeMounts": []map[string]any{{"name": "parts", "mountPath": partsCopy}}})
		} else {
			vols = append(vols, map[string]any{"name": "parts", "image": map[string]any{"reference": cfg.PartsImage, "pullPolicy": "IfNotPresent"}})
		}
	}
	s["volumes"] = vols
}

func envOf(kv string) map[string]any {
	for i := 0; i < len(kv); i++ {
		if kv[i] == '=' {
			return map[string]any{"name": kv[:i], "value": kv[i+1:]}
		}
	}
	return map[string]any{"name": kv, "value": ""}
}

// object is what the provider reads back of a pod or a claim.
type object struct {
	Metadata struct {
		Name              string            `json:"name"`
		Labels            map[string]string `json:"labels"`
		Annotations       map[string]string `json:"annotations"`
		DeletionTimestamp *string           `json:"deletionTimestamp"`
	} `json:"metadata"`
	Status struct {
		Phase      string `json:"phase"`
		PodIP      string `json:"podIP"`
		Conditions []struct {
			Type   string `json:"type"`
			Status string `json:"status"`
		} `json:"conditions"`
	} `json:"status"`
}

type objectList struct {
	Items []object `json:"items"`
}

func (o object) ready() bool {
	for _, c := range o.Status.Conditions {
		if c.Type == "Ready" {
			return c.Status == "True"
		}
	}
	return false
}

// ours says the object carries this Bridge's labels for this workspace and component.
func (o object) ours(id workspace.ID, bridge, component string) bool {
	l := o.Metadata.Labels
	return l[LabelBridge] == bridge && l[LabelWorkspace] == string(id) && l[LabelComponent] == component && l[LabelManagedBy] == "cirak"
}

// limitsOf reads the limits a claim was made with; a value that is not a positive number is the template's.
func limitsOf(a map[string]string) workspace.Limits {
	n := func(k string) int {
		v, err := strconv.Atoi(a[k])
		if err != nil || v <= 0 || v > 1<<20 {
			return 0
		}
		return v
	}
	return workspace.Limits{CPUs: n(AnnotationCPUs), MemoryMiB: n(AnnotationMemory)}
}

// bindingOf reads the binding a claim was made with.
func bindingOf(a map[string]string) workspace.Binding {
	return workspace.Binding{Project: a[AnnotationProject], Remote: a[AnnotationRemote], Workspace: a[AnnotationName]}
}
