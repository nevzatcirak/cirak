package docker

import (
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/nevzatcirak/cirak/internal/workspace"
)

// PACKAGE-MANAGER (task #2753, D219 (5)): measured on 2026-12-30 with Node 24 and its corepack 0.36 through the real egress proxy, every other route closed (pkgmanagers_net_test.go):
//   - corepack does not read HTTPS_PROXY: it fetched straight from registry.yarnpkg.com (live, 30 December: "corepack could not reach registry.yarnpkg.com"). Node's own switch
//     NODE_USE_ENV_PROXY=1 sends its fetch through the proxy;
//   - corepack fetches Yarn 1 from registry.yarnpkg.com and Yarn 2+ from repo.yarnpkg.com; COREPACK_NPM_REGISTRY moves both to the npm registry, so no repo.yarnpkg.com;
//   - Yarn 1 and Yarn 4 fetch packages from registry.yarnpkg.com, their default, and a Yarn 1 lock file names it in every address: Yarn 1 never rewrites that host to the npm
//     registry (its cleanRegistry goes the other way only). So the node set gains that one host; YARN_REGISTRY is not set, so a lock file Yarn writes keeps the addresses it always had;
//   - pnpm needs registry.npmjs.org only.

func TestTheNodeSetHasTheYarnRegistryAndNothingMore(t *testing.T) {
	got, _ := workspace.EgressSet("node")
	if want := []string{"registry.npmjs.org", "registry.yarnpkg.com"}; !reflect.DeepEqual(got, want) {
		t.Errorf("node set %v, want %v", got, want)
	}
}

func TestCorepackGoesThroughTheProxyToTheNpmRegistry(t *testing.T) {
	if !slices.Contains(CacheEnv(), "COREPACK_NPM_REGISTRY=https://registry.npmjs.org") {
		t.Error("corepack's registry is not the npm registry: Yarn 2+ would need repo.yarnpkg.com")
	}
	if !slices.Contains(proxyComposed(wsA), "NODE_USE_ENV_PROXY=1") {
		t.Error("a workspace with a proxy does not make Node's fetch use it: corepack goes straight out and fails")
	}
	for _, kv := range CacheEnv() {
		if strings.HasPrefix(kv, "NODE_USE_ENV_PROXY=") || strings.HasPrefix(kv, "YARN_REGISTRY=") || strings.HasPrefix(kv, "YARN_NPM_REGISTRY_SERVER=") {
			t.Errorf("%q: set only with a proxy, or not at all", kv)
		}
	}
	// a body with a proxy carries it once, a body without none
	b := proxyEnv(BuildBody(goTemplate(t), wsA, bridg, state, "10001", "", ""), wsA)
	if n := countPrefix(b.Env, "NODE_USE_ENV_PROXY="); n != 1 {
		t.Errorf("NODE_USE_ENV_PROXY %d times with a proxy", n)
	}
	if n := countPrefix(BuildBody(goTemplate(t), wsA, bridg, state, "10001", "", "").Env, "NODE_USE_ENV_PROXY="); n != 0 {
		t.Errorf("NODE_USE_ENV_PROXY %d times without a proxy", n)
	}
}

func countPrefix(env []string, p string) int {
	n := 0
	for _, kv := range env {
		if strings.HasPrefix(kv, p) {
			n++
		}
	}
	return n
}
