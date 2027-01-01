# ADR-038 Amendment A16: Kubernetes, the second way to install (K8S-1, D180, D181)

Status: proposed (task #2373). It refreshes [ADR-038 A1](ADR-038-A1-deployment-and-toolchain.md) section 1.3 against the official pages read on 2026-12-28, and proposes the smallest
first version for v0.1.0. No product code is written by this record. **D83 item 3 stands** (workspaces are Agent Sandbox objects) until the maintainer answers DQ-K8S-1 below.

## 0. Summary

- **The threshold is met.** D180 (28 December) puts Kubernetes second among the ways to install (Docker first, the computer directly last) and states that ADR-038 9.2's proven-need threshold
  is met by that decision. D181 (3) makes the first version small: **one Cirak, one cluster**.
- **The base: plain Pods with a PVC for the first version, Agent Sandbox later behind the same provider (recommended, DQ-K8S-1).** For one person's small cluster, Agent Sandbox adds a
  controller and its CRDs to install first, on a `v1beta1` API, and buys no narrower rights for Cirak: whether a `SandboxClaim` can name a template without a warm pool is still not shown
  on the pages, so Cirak would need `create` on `sandboxes`, which is as wide as `create` on `pods`. What Agent Sandbox does well (suspend that keeps the volumes, a managed NetworkPolicy,
  warm pools) is either a few lines of Cirak's own provider or not needed for one Cirak.
- **Claude in a workspace through `pods/exec` in the first version (DQ-K8S-2)**, as the Docker provider uses the Engine API's exec today; the workspace agent of ADR-038 section 8 comes later.
- **No proof ran on this machine.** kind runs its nodes as Docker containers, and this worker's rules forbid Docker here; no `kind` or `kubectl` is installed. The proof is the kind job of
  slice K8S-2 in CI (section 7).

## 1. What D180 and D181 decide, and what they leave

- D180 (1): Docker first (Cirak and its agents in containers), **Kubernetes second**, the direct install last; ADR-038 9.2's threshold is met by this decision. (5): nothing of it waits for
  after v0.1.0.
- D181 (3): the first Kubernetes version is small: one Cirak, one cluster. The other answers of D181 (removal time of a machine chosen for each machine, the node's one-time setup code, the
  E-* screens) concern the second computer of D180 (2), not this record.
- **Left as it is:** D83 item 3 (Cirak in the cluster as a Deployment of 1 replica with its state on a PVC, a ServiceAccount with a namespaced Role on `cirak-workspaces`; workspaces are
  Agent Sandbox objects with a gVisor RuntimeClass; the workspace agent dials back to the Cirak Service). This record **recommends** a different base for the first version and asks
  (DQ-K8S-1); it does not change D83.
- ADR-038 9.2 stays word for word; only its demand is now recorded (D180).

## 2. Facts read today (2026-12-28)

Read through a fetch tool. "Summary" marks a sentence that came back as the tool's summary of a long page and is to be re-read against the page before a slice relies on it.

| # | Fact | Source | How read |
|---|---|---|---|
| F1 | The newest Agent Sandbox release is `v1.0.15` ("released this 17 Dec"), API groups `agents.x-k8s.io/v1beta1` (`Sandbox`) and `extensions.agents.x-k8s.io/v1beta1` (`SandboxClaim`, `SandboxTemplate`, `SandboxWarmPool`); no stability statement on the pages | https://github.com/kubernetes-sigs/agent-sandbox/releases, https://agent-sandbox.sigs.k8s.io/docs/api/ | verbatim, the year is not on the page |
| F2 | "Agent Sandbox requires Kubernetes 1.25 or later" (CEL validation), "Kubernetes 1.29 or later is recommended"; installed as `sandbox.yaml`, opt-in `extensions.yaml` (or Helm, OLM) | https://github.com/kubernetes-sigs/agent-sandbox | verbatim |
| F3 | A `SandboxClaim` adopts sandboxes from a warm pool (`warmPoolRef`); no template reference on the claim was found | https://agent-sandbox.sigs.k8s.io/docs/api/ | summary: **UNVERIFIED**, as in A1 1.3 |
| F4 | `operatingMode: Suspended`: "the controller terminates the backing Pod but retains the Sandbox object and its volumes"; "Resuming creates a new Pod from the current podTemplate that reattaches the retained volumes" | https://agent-sandbox.sigs.k8s.io/docs/api/ | verbatim |
| F5 | `persistentVolumeClaimRetentionPolicy.whenDeleted`: `Delete` (default) or `Retain` | https://agent-sandbox.sigs.k8s.io/docs/api/ | verbatim |
| F6 | `SandboxTemplate.spec.networkPolicy` with `networkPolicyManagement` `Managed` (default: "the controller will ensure a shared NetworkPolicy exists") or `Unmanaged` | https://agent-sandbox.sigs.k8s.io/docs/api/ | verbatim |
| F7 | A Sandbox made from a template defaults `AutomountServiceAccountToken` to false; `spec.service` creates a headless Service only when set | https://agent-sandbox.sigs.k8s.io/docs/api/ | verbatim |
| F8 | Isolation is delegated to "Sandbox Runtimes" (gVisor, Kata) through RuntimeClass; nothing says one is required | https://github.com/kubernetes-sigs/agent-sandbox | verbatim |
| F9 | "If the named RuntimeClass does not exist, or the CRI cannot run the corresponding handler, the pod will enter the `Failed` terminal phase." | https://kubernetes.io/docs/concepts/containers/runtime-class/ | summary |
| F10 | gVisor's RuntimeClass: `name: gvisor`, `handler: runsc`; `runsc` and `containerd-shim-runsc-v1` are installed and containerd configured on the node | https://gvisor.dev/docs/user_guide/containerd/quick_start/ | verbatim |
| F11 | A NetworkPolicy "without a controller that implements it will have no effect"; a default deny is `podSelector: {}` with `policyTypes: [Ingress, Egress]`, and a deny of egress also stops DNS | https://kubernetes.io/docs/concepts/services-networking/network-policies/ | summary |
| F12 | Pod Security: a namespace label `pod-security.kubernetes.io/enforce: restricted`; restricted wants `runAsNonRoot: true`, seccomp `RuntimeDefault` or `Localhost`, `drop: [ALL]` (only `NET_BIND_SERVICE` may come back) and `allowPrivilegeEscalation: false` | https://kubernetes.io/docs/concepts/security/pod-security-admission/, https://kubernetes.io/docs/concepts/security/pod-security-standards/ | summary |
| F13 | "You cannot restrict **deletecollection** or top-level **create** requests by resource name." | https://kubernetes.io/docs/reference/access-authn-authz/rbac/ | summary |
| F14 | `ReadWriteOnce`: read-write by a single node (several pods of that node may share it); `ReadWriteOncePod`: by a single Pod, CSI volumes only | https://kubernetes.io/docs/concepts/storage/persistent-volumes/ | summary |
| F15 | k3s packages a "Kube-router Network Policy controller" and a "Local-path-provisioner Persistent Volume controller"; a replaced CNI is told to set `--disable-network-policy` | https://docs.k3s.io/, https://docs.k3s.io/networking/basic-network-options | verbatim; that the controller is on by default is implied, not stated |
| F16 | kind "ships with a simple networking implementation ("kindnetd")"; whether it enforces NetworkPolicy, since which release, and kind's default StorageClass are not on the two pages read | https://kind.sigs.k8s.io/docs/user/configuration/, https://kind.sigs.k8s.io/docs/user/quick-start/ | verbatim; the rest **UNVERIFIED** |

## 3. The two bases, compared

| | Agent Sandbox (D83 item 3) | Plain Pods with a PVC (recommended for the first version) |
|---|---|---|
| what must be installed first | the controller and CRDs (`sandbox.yaml`) and the extensions (`extensions.yaml`) for templates and claims, pinned (F2); a CNI that enforces NetworkPolicy; a StorageClass | a CNI that enforces NetworkPolicy; a StorageClass. Nothing else: Cirak's own manifests |
| isolation | the same pod-level tools: Pod Security restricted (F12), NetworkPolicy (F11, the controller can manage a shared one, F6), RuntimeClass (F8) | the same: the namespace is labelled restricted (F12), Cirak's manifests carry the default deny and the allows (F11); a template **may** name a RuntimeClass (gVisor, F10); a pod naming one that is absent fails (F9) and Cirak says so by name |
| storage | `volumeClaimTemplates`; the PVC is kept while suspended and on `Retain` (F4, F5) | one PVC per workspace that Cirak creates and labels; `ReadWriteOnce` is enough for one pod, `ReadWriteOncePod` where the driver is CSI (F14) |
| stop and start, files kept | `operatingMode: Suspended` and back (F4): the pod goes, the volumes stay and are mounted again | Stop deletes the pod, the PVC stays; Start creates the pod again from the template with the same PVC. The same as ADR-038's "compute stops; storage stays" in `Provider.Stop` |
| rights Cirak needs | `create` on `sandboxes` while F3 is unverified (a claim seems to need a warm pool), so **namespace-admin-equivalent**, as A1 1.3 itself says; plus Secrets (F13) | `create`, `get`, `list`, `watch`, `delete` on `pods`, `persistentvolumeclaims`, `secrets` in `cirak-workspaces` and `create` on `pods/exec` (DQ-K8S-2): **namespace-admin-equivalent** too, and said so (ADR-038 section 8, K3); never a ClusterRole |
| what k3s lacks | nothing of its own; the controller is one more thing to install and upgrade with each release | nothing: kube-router enforces NetworkPolicy (F15, implied), `local-path` gives node-local volumes, which is fine for one node and means a pod is tied to that node |
| what a managed cluster lacks | the controller must be allowed to install CRDs; gVisor is a node-pool choice of the provider, not something a person adds | NetworkPolicy enforcement is an option of some providers (it is to be switched on); gVisor likewise |
| maturity | `v1beta1`, no stability statement, releases often (F1) | the core `v1` API |

**Why plain Pods for the first version.** It is one less component a person must install, trust (A1 1.3: the controller's RBAC is wider than Cirak's) and upgrade; the core API does not
move; the Role is not narrower either way; and the provider stays an implementation of ADR-038's `Provider` interface, so an Agent Sandbox provider can replace it later without a change
of the interface. What would make Agent Sandbox worth it: a warm pool for fast starts, a claim that names a template (F3 shown), or snapshots. None of those is in the first version.

## 4. The smallest honest first version (v0.1.0): one Cirak, one cluster

- **Cirak:** namespace `cirak`; a Deployment of **1 replica**, strategy `Recreate` (ADR-010's writer locks and a `ReadWriteOnce` volume do not allow two); its state on a PVC; a
  ServiceAccount; a ClusterIP Service with **no** external exposure. The console is reached as the person chooses (`kubectl port-forward`, or an Ingress of their own in front of the console
  gate); Cirak creates no Ingress. Its pod runs restricted (F12) as a non-root user with a read-only root file system, as the container of `deploy/cirak-container/`.
- **Workspaces:** namespace `cirak-workspaces`, labelled `pod-security.kubernetes.io/enforce: restricted`, with a ResourceQuota. Each workspace is **one Pod, one PVC and one Secret**,
  named and labelled from the workspace id; the pod spec comes from the template, with no service account token (`automountServiceAccountToken: false`).
- **Network:** a default deny for ingress and egress in `cirak-workspaces`; allowed: DNS, ingress to a workspace's OpenCode port **from the Cirak pod only**, and egress to the workspace's
  own egress proxy pod. The proxy is a separate pod (a container in the workspace pod would share its network and could be bypassed). Without an enforcing CNI the policies do nothing
  (F11): `cirak doctor` checks it with two short probe pods and says so; Cirak does not start workspaces where the check fails (the same refusal ADR-038 section 8 names).
- **Harness:** OpenCode served in the pod and reached by the pod's address from Cirak; Claude through `pods/exec` (DQ-K8S-2).
- **Rights:** a Role in `cirak-workspaces` with the verbs of section 3, bound to Cirak's ServiceAccount by a RoleBinding there. Namespace-admin-equivalent, stated in the guide.
- **Packaging:** kustomize, plain manifests in `deploy/kubernetes/` (a base and one overlay for kind); `kubectl apply -k`. No Helm chart (ADR-038 section 8: not before a second
  consumer). A RuntimeClass is named by a template only when the person sets it; it is never assumed.

## 5. The rights, said plainly

`create` on `pods` in a namespace reaches every Secret of that namespace (ADR-038 section 8, K3), and `create` on Secrets cannot be narrowed by name (F13). So the namespace holds
**only** workspace objects; Cirak writes an audit line for each pod, PVC and Secret it creates or deletes; and nothing of Cirak's own (its token, its state) lives in `cirak-workspaces`.

## 6. What the first version does not do

- more than one Cirak, more than one cluster, or a Cirak outside the cluster driving it;
- a warm pool, snapshots, suspend through a controller, or Agent Sandbox at all (DQ-K8S-1);
- a build of `devcontainer.json` inside the cluster (there is no rootless daemon to build on): a template names a built image, and a build is refused by name;
- the stack of services of ADR-038 A13;
- the workspace agent (DQ-K8S-2), code-server and the transcript stream of D83 item 5: those wait for the agent;
- the second computer, the "node" form of D180 (2): it is the Docker way's;
- gVisor as a requirement (it is a template's choice; F8, F10);
- a Helm chart, an operator, or CRDs of Cirak's own.

## 7. Slices, and how CI tests them

| Slice | What | Test |
|---|---|---|
| K8S-2 | `deploy/kubernetes/`: the two namespaces and their labels, quota, default deny and allows, the Role, Cirak's Deployment, PVC and Service | a **kind** job in a new workflow file (never `release.yml` or `channels.yml`): a pinned kind and node image, `kubectl apply -k`, the rollout waited for, `kubectl auth can-i` for each verb of section 3 and for those it must not have; plus a Go test that reads the manifests (restricted fields, no ClusterRole, no external Service) |
| K8S-3 | the `kubernetes` provider: Create, Start, Stop, Status, List, Exec (pods, PVCs, Secrets, labels); the egress proxy pod with its credential (D195) | unit tests against a fake API server (`httptest`), like the Docker provider's fake daemon; the kind job creates, stops and starts two workspaces, finds a file again, and runs the real proxy in each proxy pod |
| K8S-4 | the Bridge's runtime holds the `Provider` interface (D195 (4)); the Docker-only parts are asked by interface | `cmd/cirak` tests with a provider that has none of them |
| K8S-5 | the harness (D197 DQ-2633-3): Claude by `pods/exec` through the wrapper, its transcripts and its CLI directory on the claim (D185) | the fake server's exec stream with stdin; in kind two runs of the real wrapper with a stub CLI, an interrupt, the CLI directory kept over a stop and a start |
| K8S-6 | the seed by a tar stream over `pods/exec` from the Bridge's own clone (D197 DQ-2633-1); marker, layout and agents from the registry (DQ-2633-2); `workspace.provider kubernetes` opens | in kind: project, workspace, the agent's directory, stop, start |
| later | OpenCode by the pod address; Archive and Delete with the receipt (ADR-038 W6; Delete removes the claim and both Secrets); the user guide | the fake server; the guide is pinned like the other user pages; the order is the desk's |

Whether kind's default CNI enforces NetworkPolicy is **UNVERIFIED** (F16): K8S-2 settles it in its first run, and the job installs an enforcing CNI if it does not.

### As built: K8S-2 (task #2419)

- `deploy/kubernetes/base/`: the objects of section 4 as plain JSON manifests (valid YAML, read by kustomize; the test `internal/releasecheck/kubernetes_test.go` parses
  them with the standard library, the repository has no YAML parser): the two namespaces enforced `restricted` (label version `latest`), Cirak's ServiceAccount, its state PVC
  (`ReadWriteOnce`, 1Gi), its Deployment (1 replica, `Recreate`, uid 65532 as in the compose file, read-only root, its config an optional Secret `cirak-config`), a ClusterIP
  Service on 8080; in `cirak-workspaces` a ResourceQuota, `default-deny`, `allow-dns` (kube-dns, port 53 UDP and TCP) and `allow-opencode-from-cirak` (port 4096, the Docker
  provider's `OpenCodePort`, from the Cirak pod only), the Role of section 3 and its RoleBinding.
- The egress allow to a workspace's own proxy pod is **not** in the base: one NetworkPolicy cannot say "the proxy with the same workspace label", so the provider writes one
  per workspace with the proxy (K8S-5). Until then a workspace pod reaches DNS only.
- **The image.** No Cirak image is built or published (A1, As built: CC1), so the base names `cirak-image-unset` and the person sets theirs, pinned by digest. The kind overlay
  runs a **stand-in**: the Kubernetes e2e image `agnhost`, pinned by digest, serving HTTP on 8080. The kind job therefore proves the manifests (admission, the volume, the
  Service, the rights, the policies), **not** Cirak in a pod (DQ-K8S-4).
- **Not set, and why.** Cirak listens on `127.0.0.1:8080` by default; whether `serve` accepts a pod address without more (a TLS or a login guard) was not checked here, so the
  base sets no listen address and no readiness probe: they come with the slice that runs a real Cirak.
- The kind job (`.github/workflows/kubernetes.yml`): kind `v0.33.0` and kubectl `v1.37.0` pinned by checksum, node image `kindest/node:v1.37.0` pinned by digest (from the
  kind release notes, read 2026-12-29); `kubectl apply -k`, the rollout, the PVC bound; `kubectl auth can-i` for each verb of section 3 and for a list Cirak must not have;
  the Service reached by name; then F16 settled by probe: a control connection without a policy passes, the same connection from `cirak-workspaces` is denied, OpenCode's port
  of a workspace pod is reached from the Cirak pod and denied from elsewhere.
- The summary facts F3, F9, F11 to F14 were read again on 2026-12-29 and still hold as written (F3: `SandboxClaimSpec` has `warmPoolRef` and no template reference). The verb of
  `pods/exec` is not on the RBAC or authorization page; the Role grants `create`, as A1 1.3 says.

### As built: K8S-3 (task #2574)

D183 answered DQ-K8S-1 to DQ-K8S-3: plain Pods with a claim, `pods/exec`, and one egress proxy pod for each workspace.

**The provider.** `internal/workspace/kubernetes` implements ADR-038's `Provider`. It uses the standard library only (the repository has no client-go): JSON over HTTPS to the API server, with the cluster's CA. The bearer token is read again for every request, because a projected token rotates.

- **Errors.** The API server's own words are never carried. A failure is `workspace_unavailable`, a spec that is not valid is `invalid_spec`, and another Bridge's object is `workspace_unknown`.
- **Objects.** Everything lives in `cirak-workspaces` and nowhere else:
  - names `ws-<26>` (the workspace pod), `ws-<26>-proxy` and `ws-<26>-work` (the claim);
  - labels `app.kubernetes.io/component` (`workspace`, `egress-proxy`, `workspace-storage`), `cirak.dev/workspace` and `cirak.dev/bridge`.
  - Every lookup checks the Bridge's label. An object of the name that is not this Bridge's is never used and never deleted.
- **Create** makes the claim only (`ReadWriteOnce`, the template's disk or the project's). The template, root, worker and the project's CPU and memory limits are kept as annotations. Create is idempotent by id, and another template or root under the same id is `spec_conflict`. No pod runs until Start.
- **Start** works in this order:
  1. The proxy pod, when the template has egress hosts (`docker.ProxyHosts`, the Docker provider's list). It runs the proxy image pinned by digest, with a read-only root, uid 65532 and port 3128.
  2. It waits until the proxy pod runs with an address.
  3. Then the workspace pod: the template's image, `/work` on the claim, uid 1000 with `fsGroup` 1000, and `HTTPS_PROXY` set to the proxy's address.
  - A workspace pod made for another proxy address (the proxy pod was made again) is made again.
  - A pod that ended is made again.
  - A pod that is going is waited for.
  - A template with egress hosts and no proxy image is refused (`workspace_proxy`).
- **Both pods** run under the namespace's `restricted` level: no ServiceAccount token, no Service variables, no host namespace or host path, `drop: [ALL]`, seccomp `RuntimeDefault`, requests equal to limits. A RuntimeClass is named only when the person sets one.
- **Stop** deletes both pods and waits until they are gone. The claim stays.
- **Status** comes from the workspace pod: absent or going is stopped, Running and Ready is running, Pending is creating, ended is failed.
- **List** is two calls (claims and pods, selected by the Bridge's label), whatever the number of workspaces.
- **Exec** runs a command in a running workspace pod through `pods/exec`, over a WebSocket. The client is the standard library: subprotocol `v5.channel.k8s.io`, then `v4`; no stdin and no TTY. It returns the exit code from the status on channel 3. A stream that breaks the protocol, or ends without a status, is an error: the result is unknown, never 0.
- **Not built here:** OpenCode, the Claude spawner (K8S-4), Archive and Delete (K8S-6), the Secret of a workspace (it comes with the OpenCode password).

**The network** (`deploy/kubernetes/base`, three static policies):
- `allow-workspace-to-proxy`: a workspace pod reaches the proxy pods' port 3128;
- `allow-proxy-from-workspaces`: a proxy pod is reached only from workspace pods;
- `allow-proxy-to-public-https`: a proxy pod reaches only public addresses on 443 (the private, loopback, link-local, CGNAT and multicast ranges are excepted). The proxy also refuses every name not in its list and every private address it resolves.

The Role cannot write a NetworkPolicy, and giving it that verb would let Cirak undo `default-deny`. So the policy is not one per workspace: **a workspace can reach another workspace's proxy pod**, and through it that proxy's allow list (DQ-K8S-5).

**The setting.** (Built since: the setting opens the provider, K8S-6; this paragraph is what was decided before it.) `workspace.provider kubernetes` stayed refused at the time, so the provider is off by default. The Bridge's runtime is typed to the Docker provider, and Cirak does not run in a cluster yet (DQ-K8S-4). Nothing in the Bridge constructs this provider; the kind job is its only user (DQ-K8S-6).

**Tests.**
- `internal/workspace/kubernetes/provider_test.go` runs against a fake API server over TLS: pods and claims, listing by label, deletion with a grace period, and pods/exec over a WebSocket. The fake covers pings, fragments, masked frames, a wrong accept, an early close, the v4 protocol and exit codes.
- `internal/releasecheck` pins the three new policies.

**The kind job** (`kind_test.go`, build tag `kind`; the workflow text went to the desk, D187, because a worker pushes no workflow file).
- It runs the provider on the runner with a token made for `system:serviceaccount:cirak:cirak`, so it has exactly the Role's rights.
- Steps:
  1. create, start, run a command and write `/work/proof`, check an exit code of 7;
  2. DNS and the proxy are reached;
  3. the Cirak Service's address, a public address and the proxy's port 8080 are dropped: TIMEOUT, the rule of the K8S-2 job;
  4. stop, check that exec is refused, start again and read the file back;
  5. List.
- Both images are the job's `agnhost` stand-in: `pause` as the workspace and `netexec` on port 3128 as the proxy. The job proves the pods, the claim, the exec, the rights and the policies. It does not prove the egress proxy's allow list, whose tests are `internal/workspace/egressproxy`'s.

### As built: D195 on K8S-3 (task #2603, R2592-C)

D195 answered DQ-C2592-1, R2592-C P2-1, DQ-K8S-5 and DQ-K8S-6.

1. **`get` beside `create` on `pods/exec`.** An exec over a WebSocket is a GET. The Role grants both verbs on `pods/exec` and nothing more. The kind job asks `yes get pods/exec`, and its exec step is the proof.
2. **No resolver for a workspace.** `allow-dns` selects the proxy pods only. A workspace reaches its proxy by address (`HTTPS_PROXY` names the proxy pod's IP). A workspace without egress hosts has no proxy, so it has no network at all, as with Docker. The kind job's K8S-2 step uses the proxy as its control (a workspace reaches a proxy pod), and checks that DNS is denied from a workspace but answers from a proxy pod.
3. **A credential for each workspace at its own proxy.** Start makes a Secret `ws-<26>-proxy` (32 random bytes as hex, the Bridge's labels; one of the name that is not this Bridge's is never used).
   - The proxy pod reads it as `CIRAK_PROXY_PASSWORD`. `cirak-egress-proxy` then answers 407 to any request without `Proxy-Authorization: Basic cirak:<password>`, compared in constant time, before it resolves or dials anything.
   - The workspace pod reads the same Secret, and its `HTTPS_PROXY` is `http://cirak:$(CIRAK_PROXY_PASSWORD)@<proxy IP>:3128` (the kubelet's expansion). The value is in no pod spec.
   - The network still lets a workspace reach another workspace's proxy pod, but that proxy refuses it. The Docker proxy is given no password and asks for none.
   - The kind job runs the real proxy (built on the runner and streamed into each proxy pod's `/tmp`; no image is built or loaded). It shows: a workspace's own proxy answers 200 for the allowed name; that proxy without the credential, and the other workspace's proxy with or without it, answer 407.
   - The proxy pod asks what a proxy needs (R2592-C2 P2-1, task #2623): a request of 50m CPU and 32 MiB, so a second workspace's proxy is always scheduled, and the Docker egress proxy's own limits (1 CPU, 256 MiB). The workspace pod keeps its template's ceilings as request and limit.
   - A 409 on the Secret's create reads the winner back through the same test as a found one (P3-3). Inside the running workspace pod `HTTPS_PROXY` carries the credential: a secret of the pod, good at its own proxy only (P3-2).
   - **The Delete slice (K8S-4 or later) must remove `ws-<id>-proxy`**, the workspace's Secret, with its claim (P3-4); Delete is `provider_not_built` until then.
4. **The runtime takes the `Provider` interface first** (K8S-4, its own pull request). `workspace.provider kubernetes` stays refused until then.

Also from R2592-C:
- `Exec` has its own deadline (`ExecTimeout`, 10 minutes by default; P3-1).
- A redirect of the API server is never followed (P3-2).
- The binding is kept on the claim and given back by List (P3-6).
- Tests now cover a frame over the bound, a 409 on a pod create, and the Stop order (P3-7).

### DQ-K8S-5, DQ-K8S-6 (K8S-3)

- **DQ-K8S-5 (one proxy for one workspace, by the network).** One NetworkPolicy per workspace would pin a workspace to its own proxy, but it needs `create` and `delete` on `networkpolicies` in the Role. That verb could also remove `default-deny`. Recommended: keep the static policies and give each proxy a credential of its own, sent by its workspace (a `Proxy-Authorization` the proxy checks). This needs a change to `internal/workspace/egressproxy` that the Docker provider does not need today.
- **DQ-K8S-6 (the setting that turns it on).** The Bridge builds only the Docker provider (`cmd/cirak/workspaceruntime.go` holds a `*docker.Provider`). Recommended: `workspace.provider kubernetes` turns it on in the slice that runs Cirak in the cluster (K8S-4, with DQ-K8S-4 answered), after the runtime is made to hold the `Provider` interface. Until then the key stays refused.

### As built: K8S-4 (task #2603, D195 (4))

The Bridge's runtime holds a `workspace.Provider`, no longer a `*docker.Provider`. The parts only the Docker provider has are asked of the provider by interface, one each (`cmd/cirak/workspacecaps.go`): limits applied to a running workspace, the project's limits and runs, the seed's probe, the workspace pages' notes, the removal's export and give-back, the use sample, the agents' slots, the publish bundle. A provider without a part has that part off, as a runtime without a provider has. The Docker provider has every part, so a host with Docker sees no change, and the existing tests prove it. `workspace.provider kubernetes` is still refused by the settings; it opens in a later slice.

### As built: K8S-5 (task #2640, D197)

The numbers of the table above are the slices as they stand on 2026-12-30 (D197): the egress proxy came with K8S-3 (D195), the runtime with K8S-4, so the harness is K8S-5 and the
first full way in kind is K8S-6.

- **Exec with stdin.** The exec client sends channel 0 in masked frames (up to 32 KiB each, so the 16-bit length) while the output comes back, and ends it with v5's close
  signal (`{255, 0}`). v4 cannot close stdin, so an exec with stdin needs v5 and is refused on v4.
- **The pod's layout.** The claim holds `work/` (mounted at `/work`) and `claude/` (mounted at `/home/ws/.claude`, the CLI's `CLAUDE_CONFIG_DIR`: its transcripts and its own
  state, on the claim and never in the Bridge, D185). A prepare step (the template's image, the workspace's uid, `mkdir -p`) makes both, since a subPath the kubelet makes is
  root's on a volume without `fsGroup`. `/home/ws` is an emptyDir (1 GiB), so any image works. `settings.json` and the git configuration of D133 lie read-only over the claim's
  directory, from the workspace's own Secret `ws-<26>-claude` (component `workspace-settings`): one of the name that is not this Bridge's is never used; one whose content is not
  this version's is deleted and made again at the next start. The pod's environment names `HOME`, `CLAUDE_CONFIG_DIR` and `GIT_CONFIG_GLOBAL`.
- **The spawner** (`claude.go`, `Provider.ClaudeSpawner`): `/usr/bin/env -i` with the closed allowlist of a Docker run (`docker.MapClaudeEnv`, now shared), then the wrapper
  `cirak-ws-run run --deadline-seconds N --dir <dir> -- <claude> <argv>`; pods/exec has neither an environment nor a working directory, so the wrapper takes the child's directory
  from its new `--dir` (absolute and clean, at most once, first; anything else refuses the command line). The input, its end, SIGINT and SIGTERM are the wrapper's frames on
  stdin (never a kill). The Spec's directory is a path of the pod (`/work` or below). Refused before any exec: no `ClaudeRunMax`, a template without `apps.claude_cli`, a pod
  that does not run, a directory, path or environment the map refuses, a work run (WS-WRITE is not built here), a second run (`workspace_runs_full`, limit 1: the provider has
  no registry for `max_runs` yet), and a worker profile whose sandbox probe (`cirak-ws-run probe-sandbox`) does not answer exactly.
- **The proof.** A run is proven ended only by its marker (exactly one, last, `group=empty`), the exec's status on channel 3 (exit 0 of the wrapper: the kubelet gives it,
  the run cannot write it) and `Config.ReapWitness`, a witness from outside the workspace container. Kubernetes has no process list of a container that the Bridge can read
  from outside it, so without a witness every run is `Unknown` and its guard stays held (DQ-2640-1). `Pid` is 0: pods/exec does not say it.
- **The session list** is the registry's (`Executor.Sessions`), never the pod's, so it needs no running pod. A session's history is its transcript on the claim: reading it
  without the host directory (`ContainerView.ClaudeHost`) is the runner's wiring, which comes with the setting in K8S-6.
- **Not built here:** the Bridge does not construct this spawner (the setting stays refused until K8S-6); the work runs of WS-WRITE (D119, D122); the agent's holder check
  (AG1); one login for each person (A18 L2: in this slice the login is the workspace's, on its claim); the parts in the pod (DQ-2640-2); Delete of `ws-<26>-claude`.
- **Tests.** `stream_test.go` (200 KiB through stdin, the close signal, v4 refused), `claude_test.go` (the argv, the frames, the interrupt, nine ways a run is not proven, every
  refusal before an exec), two pod-layout tests in `provider_test.go`, `--dir` in `wsrun`. The kind job (no workflow change: its step runs the same test) builds the real
  wrapper on the runner and streams it and a stub CLI into the pod's home; two runs through the spawner (input and output, the pinned settings read-only, an interrupt), then a
  stop and a start that keep the CLI's directory. Its witness is the test's stand-in, so kind proves the transport, not the proof from outside.

### DQ-2640-1, DQ-2640-2 (K8S-5)

- **DQ-2640-1 (the witness from outside the container).** ADR-038 A7 asks the daemon's process list, never the container. Kubernetes has no such list. Options: (a) a
  witness container in the workspace pod with `shareProcessNamespace`, another uid, read-only, running Cirak's lister, asked by `pods/exec` into that container (outside the
  workspace container, inside the pod); (b) the end of the pod as the only proof (one run per pod); (c) accept the marker and the kubelet's status alone on Kubernetes.
  Recommended: (a), since the run cannot signal or write a process of another uid and the list is the same shape as Docker's `top`; until it is decided every run is `Unknown`.
- **DQ-2640-2 (where a pod gets the wrapper and the CLI).** Docker mounts the digest-pinned volume of Cirak's parts. Options: (a) an `image` volume (Kubernetes 1.31 and
  later, beta) with the parts as an OCI image pinned by digest, read-only at `/opt/cirak`; (b) an init container that copies them from such an image into an emptyDir;
  (c) the workspace image carries them. Recommended: (a), with (b) where the cluster has no image volumes; never (c), which makes the image Cirak's.

### As built: K8S-6b and K8S-6 (task #2660, D201)

- **The witness (DQ-2640-1 (a)).** With a witness image (by default the parts image), the workspace pod sets `shareProcessNamespace` and runs a `witness` container: uid and gid
  65533, a read-only root, no privilege, only its own memory `/tmp`, nothing of the workspace mounted. `cirak-ws-run processes` prints every process it sees as
  `pid ppid uid state threads start`, sorted; a list it cannot read whole fails. The provider's default `ReapWitness` asks it by `pods/exec`, never the workspace container. After a
  run's wrapper has ended, what the run left behind belongs to the pod's init; a run is proven ended only when no process of the workspace's uid, zombie or not, has pid 1 as its
  parent, and the list shows the shared namespace (an init, and a workspace process whose parent is outside it). The init's uid is not asked: the kubelet gives the sandbox the pod's
  `runAsUser`, which is the workspace's.
- **The parts (DQ-2640-2).** `workspace.kubernetes.parts_image` (pinned by digest) gives `cirak-ws-run` and `claude` from its `/bin`, read-only at `/opt/cirak`: (a) as an
  `image` volume; (b) with `workspace.kubernetes.parts_copy`, an init container (`cirak-ws-run copy-parts /bin /parts/bin`) copies them into an emptyDir: regular files only,
  never over an existing file, 0555 files in a 0755 directory whatever the umask.
- **The setting.** `workspace.provider kubernetes` opens. It needs `templates_file`, `state_dir`, `artifact_dir` and `kubernetes.parts_image`; `kubernetes.storage_class`,
  `kubernetes.runtime_class`, `egress_proxy_image` and `default_template` are optional. The API server is `KUBERNETES_SERVICE_HOST`/`_PORT`, the CA and the token the pod's
  service account. `config check` keeps the checks that are not Docker's (the state directory is not `/`, overlaps neither the overlay directory nor an approved root; Claude
  single-user; the default template).
- **The runtime.** The state directory holds the registry and the Bridge's ID. A run's host directory `<state>/<id>/work[/...]` reaches the spawner as `/work[/...]`; the
  view's `ClaudeHost` is `<state>/<id>/claude`, a path checked by its spelling for a resume. The seed (D197): the seeder starts the pod itself, streams the Bridge's own clone
  into `/work/<agent>` (`SeedTree`) and keeps `copying`, `done`, the layout and the agents in the registry; the lifecycle's start guard reads them there. One more agent is a
  stream into the running pod. `Attached` is "unsure" (Cirak cannot count a person who came in by `kubectl exec`), which holds the idle stop.
- **Not built here:** a session's history read from the claim (the harness reads `<state>/<id>/claude`, which stays empty for this provider); OpenCode, the console's workspace
  pages, publishing, Archive and Delete; the idle stop (held, above); the parts image itself (no release builds one; the kind job streams the wrapper in).
- **Tests.** `witness_linux_test.go`, `witness_parse_test.go`, `copyparts_linux_test.go` (wsrun); `witness_test.go` (pod body, proof, bound); `settings_k8s_test.go`;
  `workspace_k8s_test.go`, `workspacek8s_test.go`, `workspacek8sseed_test.go` (cmd/cirak). The kind job: the real witness with the real wrapper in its `/tmp`, a tree seeded into
  `/work/coder`, a run there proven by the witness, a run that leaves a process outside its group **not** proven, and the seeded tree, the CLI's directory and `/work` kept over a
  stop and a start.

### As built: K8S-7a (task #2684)

The first slice of K8S-7: a bounded, read-only way to the history of a session on Kubernetes. The harness reads `<state>/<id>/claude` on the Bridge's host, which is empty for a
Kubernetes workspace; its CLI's directory and work tree live in the claim.

- The workspace container mounts the whole claim a second time, read-only, at `/cirak/history` (`HistoryDir`). The kernel refuses any write there, whatever runs.
- Two read commands of the wrapper, run through `pods/exec` in the running workspace container, only under that mount:
  - `cirak-ws-run tree <root>...`: at most four roots; one quoted line per entry (mode, dev, ino, mtime in ns); links listed, never followed; depth 8, 20000 entries; a last line
    `end complete` or `end truncated`; a missing root is said, an entry that goes away while the tree is read is left out, any other error fails the whole snapshot.
  - `cirak-ws-run read <root> <rel> <offset> <max>`: at most 4 MiB of one regular file, opened inside the root (`os.Root`, `O_NOFOLLOW`); a link, a directory, a pipe or a
    device is refused before a byte is read.
- `Provider.HistoryTree` and `Provider.HistoryRead` read them back, each bounded (8 MiB of snapshot; the asked bytes of a read). A path outside `claude/` and `work/` is refused
  before an exec; an answer that is not a whole snapshot of the two trees is no answer.

Not yet (later slices): the harness's discovery and transcript reads over these two calls (slice b); a stopped workspace's history, which has no pod (slice b or c); the console's
workspace pages, publishing, Archive and Delete for this provider (slices c to e).

### As built: K8S-7b (task #2694, D207)

The Claude harness reads a Kubernetes workspace's sessions from its claim, over K8S-7a's reads.

- `claudewire.WorkspaceDir.Remote`: a workspace whose directories are not on the Bridge's host. Its `Work` and `Claude` keep the fixed shape (`<state>/<id>/work`, `<state>/<id>/claude`)
  and are the paths the Remote answers for; nothing of the host's tree is read for it, even when something is put at those paths.
  - Discovery (list, admit, the runner's resolve and collision check) walks the Remote's snapshot, taken once per call.
  - The native tail rechecks the admitted chain against a fresh snapshot and opens the transcript through the Remote's reader.
  - A workspace that does not run contributes nothing, starts nothing and is reported as `stopped` (`WorkspaceProblems`): its history is read when it is started (D207). Any other
    failure is `unreadable`, as before.
  - The removal of a session works on the host's files only; a remote session has none there, so `CheckRemoval` refuses it before any unlink (the chain's devices and inodes are the
    pod's).
- `cmd/cirak` gives every workspace of the Kubernetes provider its Remote (`kubeRemote`):
  - The snapshot (`Provider.HistoryTree`) is served under the workspace's two paths; every directory above them is a plain directory (no part of the claim); anything else is
    absent. A snapshot cut at its bound is no answer.
  - The tail opens only a path under the claim's `claude/`: `Provider.HistoryStat` gives the size, links and owner the tail checks, and the window is read in one
    `Provider.HistoryRead` pinned to that entry's device and inode (the wrapper's `read` refuses any other file).
- The wrapper's tree lines carry size, links and owner; `read` takes an optional device and inode.

Not yet: the console's readers of `<state>/<id>/claude` (last runs, run starts, last work on the project and agent pages) and the layout of a bound workspace read from the host
(slice c); publishing, Archive and Delete (slices d, e).

## 8. Design questions

- **DQ-K8S-1 (base).** D83 item 3 makes workspaces Agent Sandbox objects. Recommended: plain Pods with a PVC for the first version, Agent Sandbox as a later provider when a warm pool,
  snapshots or a template-naming claim is wanted. Until the maintainer answers, D83 item 3 stands and no slice is built on either base.
- **DQ-K8S-2 (Claude in a pod).** ADR-038 section 8 wants a workspace agent instead of `pods/exec`. Recommended: `pods/exec` in the first version (the Role is
  namespace-admin-equivalent already, and the Docker provider uses the Engine API's exec), the agent later for both providers. The part of the agent that exists today
  (`internal/workspace/wsagent`, slice AG1: the holder scan before Claude starts) is itself reached through an exec in the Docker provider (`internal/workspace/docker/agent.go`), so
  `pods/exec` carries it in Kubernetes unchanged.
- **DQ-K8S-4 (the image Cirak runs in a cluster).** No Cirak image is built or published, and the container is experimental (A1, As built: CC1). Recommended: the person
  builds and pins their own, as for the compose file, until a release publishes a signed image; the kind job keeps its stand-in until then, and the slice that runs a real
  Cirak in kind (K8S-3) builds the binary into the stand-in's place only if the maintainer allows a workflow to build an image.
- **DQ-K8S-3 (egress).** One proxy pod per workspace, as the Docker provider has one proxy container per workspace (recommended), or one proxy for the namespace (fewer pods, but every
  workspace shares one allow list).

## 9. Limitations of this record

- **No proof ran on this machine.** kind needs Docker, which this worker may not use; no `kind` or `kubectl` is installed. Nothing above was run against a cluster.
- F3, F9, F11 to F14 rest on a tool's summary of long pages; F16 is unanswered by the pages read; Agent Sandbox's lifecycle and snapshot pages were not read.
- The managed-cluster row is general, not read from a provider's pages.
