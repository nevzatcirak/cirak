package workspace

import (
	"errors"
	"sort"
)

// Named egress sets (task #1891, ADR-038 A11): the exact hosts a language's tools need, so an operator adds `"egress_sets": ["node", "maven"]` to a format 2 template instead of
// listing the hosts. The egress proxy takes exact names only (ADR-038 7.4), so every entry is an exact host name; the registry is closed (a set is code, reviewed, not a file the
// operator or a repository writes) and a set can only add hosts, never a wildcard.
//
// `<language>` is what the language's own tools fetch while they build (packages and plugins); `<language>-versions` is what fetching ANOTHER version of the language needs
// (the first-open installer, ADR-038 A11 section 4). They are separate so a workspace that never changes the language's version does not open the version hosts. The hosts were read
// off the redirect chains of the vendors' own download URLs on 2026-12-25 (curl -IL): see the record, section 3.
var egressSets = map[string][]string{
	"go":              {"proxy.golang.org", "sum.golang.org"},
	"go-versions":     {"go.dev", "dl.google.com"},
	// node: registry.yarnpkg.com is Yarn's default registry (Yarn 1 and 2+) and the host of every address of a Yarn 1 lock file, which Yarn 1 never rewrites to the npm registry;
	// measured through the proxy on 2026-12-30 (PACKAGE-MANAGER, task #2753, internal/workspace/docker/pkgmanagers_net_test.go). corepack's own downloads go to the npm registry
	// (COREPACK_NPM_REGISTRY in the container's environment), so repo.yarnpkg.com is not needed.
	"node":            {"registry.npmjs.org", "registry.yarnpkg.com"},
	"node-versions":   {"nodejs.org"},
	"maven":           {"repo.maven.apache.org", "repo1.maven.org"},
	"gradle":          {"services.gradle.org", "plugins.gradle.org", "github.com", "release-assets.githubusercontent.com"},
	"java-versions":   {"api.adoptium.net", "github.com", "release-assets.githubusercontent.com", "archive.apache.org"},
	"python":          {"pypi.org", "files.pythonhosted.org"},
	"python-versions": {"github.com", "release-assets.githubusercontent.com"},
}

// EgressSetNames lists the names of the sets, sorted.
func EgressSetNames() []string {
	out := make([]string, 0, len(egressSets))
	for n := range egressSets {
		out = append(out, n)
	}
	sort.Strings(out)
	return out
}

// EgressSet is the hosts of a named set: a copy, and false for a name that is not in the registry.
func EgressSet(name string) ([]string, bool) {
	h, ok := egressSets[name]
	if !ok {
		return nil, false
	}
	return append([]string(nil), h...), true
}

// expandEgressSets adds the hosts of the named sets after base, each host once, in the order they are met. A name that is not in the registry, a repeated name and more than
// maxEgressSets names are refused, and so is a result over the template's bound of maxEgress hosts.
func expandEgressSets(base, sets []string) ([]string, error) {
	out := append([]string(nil), base...)
	have := map[string]bool{}
	for _, h := range out {
		have[h] = true
	}
	seen := map[string]bool{}
	for _, n := range sets {
		hosts, ok := EgressSet(n)
		if !ok || seen[n] {
			return nil, errors.New("egress_sets must be distinct names of the closed registry: " + joinNames(EgressSetNames()))
		}
		seen[n] = true
		for _, h := range hosts {
			if !have[h] {
				have[h] = true
				out = append(out, h)
			}
		}
	}
	if len(out) > maxEgress {
		return nil, errors.New("egress and egress_sets together name more than 64 hosts")
	}
	return out, nil
}

func joinNames(n []string) string {
	s := ""
	for i, x := range n {
		if i > 0 {
			s += ", "
		}
		s += x
	}
	return s
}
