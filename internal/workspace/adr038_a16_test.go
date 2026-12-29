package workspace

import (
	"os"
	"strings"
	"testing"
)

// K8S-1 (task #2373, D180, D181): the record refreshes ADR-038 A1 1.3 against the pages read today, compares Agent Sandbox with plain Pods and a PVC, keeps D83's choice until the
// maintainer answers, names the smallest first version and what it does not do, its slices and the kind job of CI, and says that no proof ran on this machine.
func TestADR038A16ComparesTheTwoBasesAndKeepsTheDecisionOpen(t *testing.T) {
	b, err := os.ReadFile("../../docs/adr/ADR-038-A16-kubernetes-first-version.md")
	if err != nil {
		t.Fatal(err)
	}
	s := string(b)
	for _, w := range []string{"# ADR-038 Amendment A16: Kubernetes, the second way to install (K8S-1, D180, D181)",
		"D83 item 3 stands", "DQ-K8S-1", "DQ-K8S-2", "DQ-K8S-3",
		"| what must be installed first |", "| isolation |", "| storage |", "| stop and start, files kept |", "| rights Cirak needs |", "| what k3s lacks |", "| what a managed cluster lacks |",
		"`v1.0.15`", "`v1beta1`", "`operatingMode: Suspended`", "`warmPoolRef`", "UNVERIFIED",
		"\"If the named RuntimeClass does not exist, or the CRI cannot run the corresponding handler, the pod will enter the `Failed` terminal phase.\"",
		"without a controller that implements it will have no effect", "You cannot restrict **deletecollection** or top-level **create** requests by resource name",
		"`pod-security.kubernetes.io/enforce: restricted`", "`ReadWriteOncePod`",
		"**namespace-admin-equivalent** too, and said so", "Namespace-admin-equivalent, stated in the guide.", "`pods/exec`", "one Cirak, one cluster", "`deploy/kubernetes/`", "kustomize",
		"## 6. What the first version does not do", "## 7. Slices", "K8S-2", "K8S-6", "kind", "**No proof ran on this machine.**",
		"No product code is written by this record.", "ADR-038 9.2"} {
		if !strings.Contains(s, w) {
			t.Errorf("the record does not say %q", w)
		}
	}
	for _, bad := range []string{"D83 item 3 is replaced", "gVisor is required", "Helm chart is shipped", "a proof in kind passed"} {
		if strings.Contains(s, bad) {
			t.Errorf("the record says %q", bad)
		}
	}
	if !strings.HasSuffix(s, "\n") || strings.HasSuffix(s, "\n\n") {
		t.Error("the record must end with exactly one newline")
	}
	a1, err := os.ReadFile("../../docs/adr/ADR-038-A1-deployment-and-toolchain.md")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(a1), "**Refreshed by [ADR-038 A16](ADR-038-A16-kubernetes-first-version.md) (K8S-1, D180, D181, 2026-12-28)") {
		t.Error("ADR-038 A1 1.3 does not point at its refresh")
	}
}
