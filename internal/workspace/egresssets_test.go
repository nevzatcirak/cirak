package workspace

import (
	"regexp"
	"strings"
	"testing"

	"github.com/nevzatcirak/cirak/internal/adapters/claudecode"
	"github.com/nevzatcirak/cirak/internal/workspace/toolinstall"
)

// Task #1891 item 3 (ADR-038 A11): named egress sets. A template adds the hosts a language needs with one word instead of twenty lines; the sets are a closed registry of exact
// host names (the egress proxy takes exact names only), and a template with an unknown, repeated or null set is refused.

func f2Sets(egress, sets string) string {
	body := f2Body + `,"image":"registry.example/dev@sha256:` + strings.Repeat("a", 64) + `"`
	if egress != "" {
		body += `,"egress":` + egress
	}
	if sets != "" {
		body += `,"egress_sets":` + sets
	}
	return f2(`{` + body + `}`)
}

func TestEverySetIsAnExactHostListOfTheClosedRegistry(t *testing.T) {
	name := regexp.MustCompile(`^[a-z][a-z0-9-]{0,31}$`)
	all := map[string]bool{}
	for _, n := range EgressSetNames() {
		hosts, ok := EgressSet(n)
		if !name.MatchString(n) || !ok || len(hosts) == 0 || len(hosts) > 8 {
			t.Errorf("set %q: %v %v", n, hosts, ok)
		}
		seen := map[string]bool{}
		for _, h := range hosts {
			if !claudecode.ValidEgressHost(h) || seen[h] {
				t.Errorf("set %q: %q is not one distinct exact host name", n, h)
			}
			seen[h], all[h] = true, true
		}
	}
	for _, want := range []string{"go", "go-versions", "node", "node-versions", "maven", "gradle", "java-versions", "python", "python-versions"} {
		if _, ok := EgressSet(want); !ok {
			t.Errorf("the set %q is missing", want)
		}
	}
	if len(all) > maxEgress {
		t.Errorf("the sets name %d distinct hosts together, over the template's bound of %d", len(all), maxEgress)
	}
	if _, ok := EgressSet("nope"); ok {
		t.Error("an unknown set exists")
	}
	// a lookup is a copy
	h, _ := EgressSet("go")
	h[0] = "evil.example"
	if h2, _ := EgressSet("go"); h2[0] == "evil.example" {
		t.Error("a lookup shares state with the registry")
	}
}

func TestAFormat2TemplateAddsNamedSetsToItsEgress(t *testing.T) {
	// no `egress`: the default list, then the sets (a host already there is not repeated)
	ts, err := ParseTemplates([]byte(f2Sets("", `["node","node-versions","go"]`)))
	if err != nil {
		t.Fatal(err)
	}
	x, _ := ts.Lookup("dev")
	got := strings.Join(x.Egress, ",")
	for _, want := range []string{"github.com", "proxy.golang.org", "registry.npmjs.org", "nodejs.org"} {
		if !strings.Contains(","+got+",", ","+want+",") {
			t.Errorf("%q is not in %s", want, got)
		}
	}
	if strings.Count(","+got+",", ",proxy.golang.org,") != 1 {
		t.Errorf("a host is repeated: %s", got)
	}
	if strings.Join(x.EgressSets, ",") != "node,node-versions,go" {
		t.Errorf("the sets are not recorded: %v", x.EgressSets)
	}
	// an explicit `egress` is kept as it is and the sets come after it
	ts, err = ParseTemplates([]byte(f2Sets(`["github.com"]`, `["python"]`)))
	if err != nil {
		t.Fatal(err)
	}
	x, _ = ts.Lookup("dev")
	if strings.Join(x.Egress, ",") != "github.com,pypi.org,files.pythonhosted.org" {
		t.Errorf("explicit egress and a set: %v", x.Egress)
	}
	// the options a workspace is asked to confirm carry the expanded hosts
	if o := strings.Join(Options(x), " "); !strings.Contains(o, "egress:pypi.org") {
		t.Errorf("the options do not show the hosts of the set: %s", o)
	}
	// the copy a lookup returns does not share the recorded sets
	x.EgressSets[0] = "changed"
	if y, _ := ts.Lookup("dev"); y.EgressSets[0] == "changed" {
		t.Error("a lookup shares the sets")
	}
}

func TestAnEgressSetThatIsUnknownRepeatedNullOrTooManyIsRefused(t *testing.T) {
	for name, sets := range map[string]string{
		"unknown":    `["cobol"]`,
		"repeated":   `["node","node"]`,
		"null":       `null`,
		"not a list": `"node"`,
		"a non-name": `["Node"]`,
		"empty name": `[""]`,
		"a host":     `["registry.npmjs.org"]`,
	} {
		if _, err := ParseTemplates([]byte(f2Sets("", sets))); err == nil {
			t.Errorf("%s: accepted %s", name, sets)
		}
	}
	// the expanded list may not pass the bound of a template's egress
	var hosts []string
	for i := 0; i < maxEgress; i++ {
		hosts = append(hosts, `"h`+strings.Repeat("a", i%20)+string(rune('a'+i%26))+`.example"`)
	}
	if _, err := ParseTemplates([]byte(f2Sets(`[`+strings.Join(distinct(hosts), ",")+`]`, `["node"]`))); err == nil {
		t.Error("an egress of the maximum size plus a set was accepted")
	}
	// format 1 has no such key
	f1 := `{"formatVersion":1,"templates":{"dev":{"image":"registry.example/dev@sha256:` + strings.Repeat("a", 64) + `","harnesses":["claudecode"],"cpus":1,"memory_mib":1024,"pids":256,"disk_gib":5,"egress_sets":["go"]}}}`
	if _, err := ParseTemplates([]byte(f1)); err == nil {
		t.Error("format 1 accepted egress_sets")
	}
}

func distinct(in []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, s := range in {
		if !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	return out
}

// Task #1920: the hosts the first-open installer fetches from are inside the named set an operator adds for that tool, so the one word the "preparing" sentence names is enough.
func TestEveryHostTheInstallerUsesIsInTheNamedSetOfItsTool(t *testing.T) {
	for tool, hosts := range toolinstall.ProductionHosts() {
		set, ok := EgressSet(toolinstall.SetFor(tool))
		if !ok {
			t.Errorf("%s: the set %q is not in the registry", tool, toolinstall.SetFor(tool))
			continue
		}
		have := map[string]bool{}
		for _, h := range set {
			have[h] = true
		}
		for _, h := range hosts {
			if !have[h] {
				t.Errorf("%s: %s is not in the set %q (%v)", tool, h, toolinstall.SetFor(tool), set)
			}
		}
	}
}
