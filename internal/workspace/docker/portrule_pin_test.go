package docker

import (
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/nevzatcirak/cirak/internal/workspace/portrule"
)

// ADR-038 A5 3.2 (PT3): the refused set of the port rule is exactly the ports a Cirak part listens on inside a workspace's container. The provider's constants are pinned to the
// rule's, and every `const <Name>Port = <n>` of this package must be in the refused set, so a part that gains a listening port fails here until the rule lists it.
func TestThePortRuleRefusesEveryPortACiraksPartListensOn(t *testing.T) {
	if OpenCodePort != portrule.OpenCode || CodeServerPort != portrule.CodeServer {
		t.Fatalf("the provider's ports %d/%d are not the rule's %d/%d", OpenCodePort, CodeServerPort, portrule.OpenCode, portrule.CodeServer)
	}
	refused := map[int]bool{}
	for _, p := range portrule.Refused() {
		refused[p] = true
	}
	if len(refused) != 2 || !refused[OpenCodePort] || !refused[CodeServerPort] {
		t.Errorf("the refused set %v is not {OpenCodePort, CodeServerPort}", portrule.Refused())
	}
	names, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	re := regexp.MustCompile(`(?m)^\s*(?:const\s+)?([A-Z][A-Za-z]*Port)\s*=\s*([0-9]+)\s*$`)
	// not a port of the workspace's own container: the egress proxy is a container of its own on the workspace network (ADR-038 7.4), so the relay's 127.0.0.1:3128 is not it
	elsewhere := map[string]bool{"ProxyPort": true}
	seen := 0
	for _, n := range names {
		if strings.HasSuffix(n, "_test.go") {
			continue
		}
		b, err := os.ReadFile(n)
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range re.FindAllStringSubmatch(string(b), -1) {
			seen++
			if elsewhere[m[1]] {
				continue
			}
			p, _ := strconv.Atoi(m[2])
			if !refused[p] {
				t.Errorf("%s: %s = %d is a port of a Cirak part that the port rule does not refuse (internal/workspace/portrule)", n, m[1], p)
			}
		}
	}
	if seen < 2 {
		t.Errorf("found %d port constants: the scan no longer sees OpenCodePort and CodeServerPort", seen)
	}
}
