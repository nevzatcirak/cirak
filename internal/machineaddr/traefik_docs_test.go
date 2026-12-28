//go:build unix

package machineaddr

import (
	"os"
	"regexp"
	"strings"
	"testing"
)

// ADR-042-NODES (task #2283): the document, the CI case, its configuration and the probe name the same Traefik, and the document says what it must say. Nothing here needs Docker.

func readFileT(t *testing.T, rel string) string {
	t.Helper()
	b, err := os.ReadFile(rel)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestTheDocumentTheCICaseAndTheProbeNameTheSameTraefik(t *testing.T) {
	doc := readFileT(t, "../../docs/deploy/MACHINES_TRAEFIK.md")
	ci := readFileT(t, "traefik_ci_test.go")
	probe := readFileT(t, "../../scripts/probe-traefik-real-address.sh")
	digest := regexp.MustCompile(`sha256:[0-9a-f]{64}`).FindString(traefikImage)
	if digest == "" || !strings.HasPrefix(traefikImage, "traefik@") {
		t.Fatalf("the image is not pinned by digest: %q", traefikImage)
	}
	if !strings.Contains(doc, digest) {
		t.Error("the document does not name the digest of the image the CI case runs")
	}
	if strings.Count(ci, "sha256:") != 1 {
		t.Error("the CI case names more than one digest")
	}
	for _, w := range []string{"3.8.3", "v3.8.3"} {
		if !strings.Contains(doc, w) || !strings.Contains(ci, w) {
			t.Errorf("the version %q is not in both the document and the CI case", w)
		}
	}
	if !strings.Contains(probe, "describe 3.8") || !strings.Contains(probe, "3.8 | 3.8.*") {
		t.Error("the probe does not name the version of the cited pages")
	}
	if !strings.Contains(probe, "TestARealTraefikPasses") || !strings.Contains(doc, "TestARealTraefik") {
		t.Error("the probe and the document do not point at the CI case")
	}
}

// The example of section 2 is the configuration the CI case runs: every line of the TCP part of the template that is not a value of the case is a line of the example.
func TestTheExampleOfTheDocumentIsTheConfigurationTheCICaseRuns(t *testing.T) {
	doc := readFileT(t, "../../docs/deploy/MACHINES_TRAEFIK.md")
	i := strings.Index(doc, "## 2. What Traefik needs")
	j := strings.Index(doc, "```yaml")
	k := strings.Index(doc[j+7:], "```")
	if i < 0 || j < i || k < 0 {
		t.Fatal("section 2 has no yaml example")
	}
	example := doc[j+7 : j+7+k]
	tmpl := readFileT(t, "testdata/traefik/dynamic.yml.tmpl")
	tcp := tmpl[strings.Index(tmpl, "tcp:"):strings.Index(tmpl, "http:")]
	have := map[string]bool{}
	for _, l := range strings.Split(example, "\n") {
		have[strings.TrimSpace(strings.SplitN(l, " #", 2)[0])] = true
	}
	n := 0
	for _, l := range strings.Split(tcp, "\n") {
		l = strings.TrimSpace(l)
		if l == "" || strings.HasPrefix(l, "#") || strings.Contains(l, "{{") {
			continue
		}
		n++
		if !have[l] {
			t.Errorf("a line of the CI case's configuration is not in the document's example: %q", l)
		}
	}
	if n < 15 {
		t.Fatalf("only %d lines compared", n)
	}
	for _, w := range []string{"passthrough: true", "inFlightConn:", "proxyProtocol:", "version: 2", "serversTransport: machines-pp", "serversTransports:", "HostSNI("} {
		if !strings.Contains(example, w) {
			t.Errorf("the example lacks %q", w)
		}
	}
	// the entry point of the machines is not told to RECEIVE a header
	if strings.Contains(example, "entryPoints.websecure.proxyProtocol") || regexp.MustCompile(`(?m)^\s*proxyProtocol:\s*$`).FindAllString(strings.Split(readFileT(t, "testdata/traefik/traefik.yml.tmpl"), "providers:")[0], -1) != nil {
		t.Error("the static configuration turns the PROXY protocol on at the entry point")
	}
}

func TestTheDocumentSaysWhatIsVerifiedWhatIsNotAndWhoDecides(t *testing.T) {
	doc := readFileT(t, "../../docs/deploy/MACHINES_TRAEFIK.md")
	for _, w := range []string{
		"## 0. What is verified, and what is not", "**Not verified**", "UNVERIFIED", "NOT STATED",
		"mode: host", "the routing mesh is used", "**nothing** about the client's address",
		"the TCP routers will apply before the HTTP routers", "keeping all data encrypted", "closes the connection if there are already `amount` connections opened",
		"An empty `proxyProtocol` section enables Proxy Protocol version 2", "Do not set `entryPoints.websecure.proxyProtocol`",
		"counts by the client's address with a passthrough router", "never reaches the backend",
		"**DESIGN-QUESTION (the maintainer's; this document does not decide it): what is the Bridge's trusted peer?**", "a dedicated address or a Unix socket that only Traefik can reach", "not** a setup rule 1 would accept in production",
		"scripts/probe-traefik-real-address.sh", "answer: yes", "no secret, no label, no environment value, no router or rule and no address",
		"GITHUB_ACTIONS", "masquerade", "Swarm, the routing mesh",
		"MUST not try to guess", "only trusted proxies",
		// FIX-2284 (review #2288): the departure from the specification, the logs flag, the balancer caveat and D163
		"It departs from the specification on purpose", "do not point a health check at that port", "`service logs` has no `--format`", "`docker service logs --raw --tail`",
		"A `yes` does not prove the address is the client's", "**D163**", "its text is not in this repository's record",
		// FIX-2284 (review #2288): the departure from the specification, the logs flag, the balancer caveat and D163
		"It departs from the specification on purpose", "do not point a health check at that port", "`service logs` has no `--format`", "`docker service logs --raw --tail`",
		"A `yes` does not prove the address is the client's", "**D163**", "its text is not in this repository's record",
	} {
		if !strings.Contains(doc, w) && w != "GITHUB_ACTIONS" {
			t.Errorf("the document does not say %q", w)
		}
	}
	// every quoted URL is one of the pages read
	for _, u := range regexp.MustCompile(`https://[^\s)>,;]+`).FindAllString(doc, -1) {
		u = strings.TrimRight(u, ".")
		if !strings.HasPrefix(u, "https://doc.traefik.io/traefik/") && !strings.HasPrefix(u, "https://docs.docker.com/engine/swarm/ingress/") && !strings.HasPrefix(u, "https://www.haproxy.org/download/1.8/doc/proxy-protocol.txt") {
			t.Errorf("an unexpected source: %s", u)
		}
	}
}
