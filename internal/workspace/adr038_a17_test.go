package workspace

import (
	"os"
	"strings"
	"testing"
)

// INSTALL-DOCKER (task #2371, D180): the record names the decision, what runs, what the socket still gives for each kind of daemon, the paths, the images, the address, the move of the host
// install, what is lost, the slices and the questions, and claims nothing it does not build.
func TestADR038A17SaysHowCirakInAContainerIsInstalledAndBuildsNothing(t *testing.T) {
	b, err := os.ReadFile("../../docs/adr/ADR-038-A17-cirak-in-a-container-as-the-first-way-to-install.md")
	if err != nil {
		t.Fatal(err)
	}
	s := string(b)
	for _, w := range []string{"# ADR-038 Amendment A17: Cirak itself in a container, the first way to install", "**PROPOSED**", "**no product code**", "**D180**", "**one compose file, one command, a page to open.**",
		"**VERIFIED (docs)**", "**UNVERIFIED**", "**NOT STATED**",
		// what runs, and the filter
		"`docker-filter`", "**Cirak never holds the daemon's own socket**", "`cirak docker-filter`", "same signed binary", "`allowed`", "**the same code**, so the two cannot drift",
		// what the socket still gives
		"**whoever holds the socket is root on the host**", "**A bug in the filter is root on the host**", "**Recommended default: the filtered socket**", "**rootless is the better end**",
		"only trusted users should be allowed to control your Docker daemon", "**Docker Desktop (Mac, Windows)**", "Rootless Docker", "Ordinary Docker on Linux",
		// the provider facts
		"`ReasonDaemonNotRootless`", "**The provider refuses a daemon that is not rootless**", "`ValidateListen`", "refuses a wildcard",
		// the proof
		"`internal/workspace/docker/filterproof_test.go`", "**21 hostile calls are refused with 403", "**nothing refused, and every admitted call reached the daemon**", "**all six are caught by a failing test**", "**the proof does not exercise it**",
		// paths
		"**resolved by the daemon on the host, not in Cirak's container**", "the same absolute path on both sides", "`${CIRAK_DATA}:${CIRAK_DATA}`", "`volume-subpath`",
		// images, first start, upgrade
		"multi-platform index", "cosign sign", "by digest", "**The compose file is a release asset**", "**never from a tag alone**", "a one-time setup code", "**never prints the token**",
		"**`upgrade.sh` (a release asset) checks first that nothing is in flight**", "**the state's files can gain keys a newer Cirak writes, and an older Cirak refuses them**", "backup.sh",
		// address
		"(B) a private address in remote TLS mode", "published on the host's **loopback only**", "`0.0.0.0`", "`127.0.0.1:",
		// the move, the loss
		"nothing about his state moves", "a plan, not run", "sessions made by a harness **on the host**", "OpenCode sessions", "**kept**: the store moves with the state",
		// slices and questions
		"DF-1: the filter", "DF-7: the live check", "about 20 to 26 working days", "DQ-DOCKER-1", "DQ-DOCKER-8", "nothing is**", "**none was**"} {
		if !strings.Contains(s, w) {
			t.Errorf("the record does not say %q", w)
		}
	}
	for _, w := range []string{"## 0. Summary", "## 1. What runs", "## 2. The daemon's socket", "### 2.2 What the socket still gives", "### 2.5 The proof", "## 3. Paths", "## 4. The images", "## 5. The console's and Chat's address",
		"## 7. Moving the maintainer's host install", "## 8. What is lost in a container", "## 10. Slices", "## 11. DESIGN-QUESTIONs", "## 12. What this record does not claim"} {
		if !strings.Contains(s, w) {
			t.Errorf("the record lacks the section %q", w)
		}
	}
	for _, w := range []string{"**BUILT**", "has been built", "Status: **ACCEPTED**", "an image was pushed", "20 hostile calls", "Amendment A16", "ADR-038 A16"} {
		if strings.Contains(s, w) {
			t.Errorf("the record claims %q", w)
		}
	}
}

// The proof is where the record says it is, and it counts what the record says it counts.
func TestADR038A17TheProofIsInTheTreeAndCountsWhatTheRecordSays(t *testing.T) {
	b, err := os.ReadFile("../workspace/docker/filterproof_test.go")
	if err != nil {
		t.Fatal(err)
	}
	s := string(b)
	n := strings.Count(s[strings.Index(s, "hostile := []struct"):], "\t\t{\"")
	if !strings.Contains(s, "TestTheProvidersWholeFlowPassesAClosedFilter") || !strings.Contains(s, "TestAHostileCallIsRefusedByTheFilterAndNeverReachesTheDaemon") || !strings.Contains(s, "TestTheFilterProofHasTeeth") {
		t.Error("a proof test is missing")
	}
	// the record says 21 hostile calls; the proof lists at least that many
	if n < 21 {
		t.Errorf("the proof lists %d hostile calls, the record says 21", n)
	}
}
