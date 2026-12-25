package workspace

import (
	"os"
	"strings"
	"testing"
)

// HOME-CACHE (task #1890, D124): the record names what is built, where, and what is not verified.
func TestADR038A10SaysWhatItBuildsAndWhatIsUnverified(t *testing.T) {
	b, err := os.ReadFile("../../docs/adr/ADR-038-A10-what-a-workspace-downloads.md")
	if err != nil {
		t.Fatal(err)
	}
	s := string(b)
	for _, w := range []string{"# ADR-038 Amendment A10: what a workspace downloads survives its container", "D124", "`<state_dir>/<id>/cache`", "`/home/ws/.cache`", "never inside `/work`",
		"`workspace_cache_full`", "`ClearCache`", "half of the template's `disk_gib`", "made before this release", "no released version ever made a container with `rights: work`", "needs a new one to get the cache and the JVM proxy", "javax.net.ssl.trustStore", "`pinnedWorkBody`", "`containerEnvRules`", "`PNPM_HOME`", "`GOMODCACHE`",
		"`MAVEN_OPTS=-Dmaven.repo.local=", "`YARN_GLOBAL_FOLDER`", "UNVERIFIED", "HOME-CACHE-DQ-1", "HOME-CACHE-DQ-3", "Not sharing between workspaces", "### 3a.", "`JAVA_TOOL_OPTIONS`", "`aether.connector.http.useSystemProperties`", "`aether.transport.apache.useSystemProperties`", "`GOFLAGS=-modcacherw`", "replaced, not merged", "`YARN_HTTPS_PROXY`", "**composed**", "workspace_work_body", "-Dmaven.resolver.transport=wagon", "Cargo", "make-fetch-happen", "HOME-CACHE-DQ-4", "Clearing the cache may fail on tool-made read-only files", "R1895-E P2-1", "Not serialized", "replaces an image's own value", "checked **at Start only**"} {
		if !strings.Contains(s, w) {
			t.Errorf("the record does not say %q", w)
		}
	}
	if strings.Contains(s, "npm_config_store_dir=") {
		t.Error("the record sets a pnpm variable current pnpm does not read")
	}
}
