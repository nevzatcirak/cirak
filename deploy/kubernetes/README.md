# Cirak on Kubernetes: the first slice

**Status: experimental, not supported, not shipped.** These are the manifests of ADR-038 A16 section 4 (D183): plain Pods with a volume, one Cirak, one cluster. The provider
that makes workspaces in the cluster is built (`workspace.provider: kubernetes`, off by default) and is tried against a test cluster only: Cirak itself has never run in a
cluster (the test uses a stand-in image), and OpenCode sessions, the console's workspace pages, publishing and Archive and Delete are not built for it.

- `base/`: the namespace `cirak` (Cirak's Deployment of one replica, its state volume, its ServiceAccount and a ClusterIP Service) and the namespace `cirak-workspaces` (a
  quota, a default deny of all traffic with DNS and OpenCode's port from the Cirak pod allowed, and the Role Cirak needs there). Both namespaces enforce the Pod Security
  `restricted` profile.
- `overlays/kind/`: what the CI job applies. Its Cirak Deployment runs a **stand-in** test image, not Cirak.

**The image is yours.** No Cirak image is built or published. The base names `cirak-image-unset`; set your own, pinned by digest:

    cd deploy/kubernetes/base && kustomize edit set image cirak-image-unset=<registry>/<name>@sha256:<digest>

**The rights, said plainly.** In `cirak-workspaces` Cirak may create, read, list, watch and delete pods, volumes and Secrets, and exec into pods. That is as much as an
administrator of that namespace: a pod it creates can read every Secret there. So that namespace holds only workspace objects, and nothing of Cirak's own. Cirak gets no
right outside it.

**Network policies need a network that enforces them.** Without one the policies do nothing. The CI job checks that a denied connection is denied on its cluster; check
yours the same way before you trust it.

Cirak exposes nothing outside the cluster. Reach the console with `kubectl -n cirak port-forward service/cirak 8080` or put your own gateway in front of it.

## K8S-3: a workspace as Pods (task #2574)

The base allows a workspace pod to reach the egress proxy pods on port 3128 and nothing else beyond DNS. A proxy pod is reached only from workspace pods, and reaches only public addresses on 443. The provider that makes these pods is `internal/workspace/kubernetes`. It is not driven by the Bridge yet: `workspace.provider kubernetes` stays refused. See ADR-038 A16, "As built: K8S-3".

D195 (task #2603): the Role has `get` and `create` on `pods/exec`. DNS is for the proxy pods only, so a workspace has no resolver and one without egress has no network. Each workspace has a credential (a Secret) at its own proxy, and another workspace's proxy refuses it.
