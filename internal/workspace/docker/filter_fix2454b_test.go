package docker

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

// FIX-2454-2 (task #2494, review #2487 P2-1, P3-1 to P3-5): the egress policy cannot be bypassed through the filter.

func fxNet(name string, internal string) string {
	b := `{"Name":"` + name + `","Driver":"bridge","Labels":{}`
	if internal != "" {
		b += `,"Internal":` + internal
	}
	return b + `}`
}

// A workspace's own network is internal (no way out but the proxy), the egress network is the one that is not: the filter holds the provider to it.
func TestTheWorkspaceNetworkIsInternalAndOnlyTheEgressNetworkIsNot(t *testing.T) {
	f := NewFilter(state, "", "")
	for name, c := range map[string]struct{ net, internal, want string }{
		"the workspace network, internal":        {"cirak-ws-" + fxWS, "true", ""},
		"the egress network, not internal":       {"cirak-eg-" + fxWS, "false", ""},
		"the workspace network, not internal":    {"cirak-ws-" + fxWS, "false", "network-body"},
		"the workspace network, no Internal key": {"cirak-ws-" + fxWS, "", "network-body"},
		"the egress network, internal":           {"cirak-eg-" + fxWS, "true", "network-body"},
		"the egress network, no Internal key":    {"cirak-eg-" + fxWS, "", "network-body"},
		"the workspace network, Internal a text": {"cirak-ws-" + fxWS, `"true"`, "network-body"},
	} {
		if why := f.Admit("POST", "/v1.52/networks/create", "", []byte(fxNet(c.net, c.internal))); why != c.want {
			t.Errorf("%s: refused by %q, want %q", name, why, c.want)
		}
	}
	off := NewFilter(state, "", "")
	off.off = map[string]bool{"network-body": true}
	if why := off.Admit("POST", "/v1.52/networks/create", "", []byte(fxNet("cirak-ws-"+fxWS, "false"))); why != "" {
		t.Errorf("with the rule off the open workspace network is still refused by %q", why)
	}
}

// The network of a container is the one of its kind: a harness container is on its workspace network (or none), never on the egress network; the helpers on none; the proxy on the workspace network
// (the Bridge connects it to the egress network afterwards, by its own call).
func TestTheNetworkOfAContainerIsTheOneOfItsKind(t *testing.T) {
	f := NewFilter(state, "", "")
	mk := func(network string) string {
		return `{"Image":"x/y@sha256:` + strings.Repeat("c", 64) + `","User":"70000","HostConfig":{"NetworkMode":"` + network + `","CapDrop":["ALL"],"ReadonlyRootfs":true,"Tmpfs":{"/tmp":"size=64m"},"PidsLimit":256,"Memory":1073741824,"MemorySwap":1073741824,"NanoCpus":1000000000,"RestartPolicy":{"Name":"no"},"Mounts":[]}}`
	}
	ws, eg := "cirak-ws-"+fxWS, "cirak-eg-"+fxWS
	for name, c := range map[string]struct{ container, network, want string }{
		"harness on its workspace network":    {"cirak-ws-" + fxWS, ws, ""},
		"harness on none":                     {"cirak-ws-" + fxWS, "none", ""},
		"harness on the egress network":       {"cirak-ws-" + fxWS, eg, "network-mode"},
		"harness (new) on the egress network": {"cirak-ws-" + fxWS + "-new", eg, "network-mode"},
		"proxy on the workspace network":      {"cirak-px-" + fxWS, ws, ""},
		"proxy on the egress network":         {"cirak-px-" + fxWS, eg, "network-mode"},
		"cleaner on none":                     {"cirak-clean-" + fxWS, "none", ""},
		"cleaner on the workspace network":    {"cirak-clean-" + fxWS, ws, "network-mode"},
		"exporter on the egress network":      {"cirak-export-" + fxWS, eg, "network-mode"},
		"exporter on none":                    {"cirak-export-" + fxWS, "none", ""},
		"harness on another workspace's":      {"cirak-ws-" + fxWS, "cirak-ws-ws_bbbbbbbbbbbbbbbbbbbbbbbbbb", "network-mode"},
		"harness on the host network":         {"cirak-ws-" + fxWS, "host", "network-mode"},
	} {
		if why := f.Admit("POST", "/v1.52/containers/create", "name="+c.container, []byte(mk(c.network))); why != c.want {
			t.Errorf("%s: refused by %q, want %q", name, why, c.want)
		}
	}
}

// Each refusing case has ONE fault: the list query with a stray key (and a good label), and a Memory out of its bounds with a swap equal to it (P3-4 of review #2487).
func TestEachRefusalOfTheListQueryAndTheMemoryHasOneFaultOnly(t *testing.T) {
	f := NewFilter(state, "", "")
	good := "all=1&filters=%7B%22label%22%3A%5B%22cirak.bridge%3Dabc%22%5D%7D"
	if why := f.Admit("GET", "/v1.52/containers/json", good, nil); why != "" {
		t.Fatalf("the good list: %q", why)
	}
	for _, q := range []string{good + "&size=1", good + "&limit=1", "all=1&size=1&filters=%7B%22label%22%3A%5B%22cirak.bridge%3Dabc%22%5D%7D"} {
		if why := f.Admit("GET", "/v1.52/containers/json", q, nil); why != "query" {
			t.Errorf("%q: %q, want query", q, why)
		}
	}
	for name, mem := range map[string]string{"zero": "0", "below a mebibyte": "1048575", "above 32 GiB": "34359738369"} {
		body := strings.NewReplacer(`"Memory":1073741824`, `"Memory":`+mem, `"MemorySwap":1073741824`, `"MemorySwap":`+mem).Replace(fxCreate(""))
		if why := f.Admit("POST", "/v1.52/containers/create", "name=cirak-ws-"+fxWS, []byte(body)); why != "limits" {
			t.Errorf("Memory %s (swap equal): %q, want limits", name, why)
		}
	}
}

// P3-2: a tmpfs has a bounded size (a number and k, m or g, at most 4 GiB): no size, size 0 and a size of hundreds of gigabytes are refused.
func TestATmpfsHasABoundedSize(t *testing.T) {
	f := NewFilter(state, "", "")
	for opts, want := range map[string]string{"size=64m": "", "rw,exec,nosuid,nodev,size=1g": "", "size=4g": "", "size=4194304k": "", "size=0": "tmpfs", "size=0m": "tmpfs", "size=900g": "tmpfs", "size=5g": "tmpfs", "size=64": "tmpfs", "size=": "tmpfs", "rw": "tmpfs"} {
		body := strings.Replace(fxCreate(""), `"Tmpfs":{"/tmp":"size=64m"}`, `"Tmpfs":{"/tmp":"`+opts+`"}`, 1)
		if why := f.Admit("POST", "/v1.52/containers/create", "name=cirak-ws-"+fxWS, []byte(body)); why != want {
			t.Errorf("tmpfs %q: %q, want %q", opts, why, want)
		}
	}
}

// P3-1: the derived test sees every `.call`; the other places where the package makes a request are these, and no others (a new one fails here and gets a rule and a case).
func TestTheOtherRequestSitesOfThePackageAreTheKnownOnes(t *testing.T) {
	files, _ := filepath.Glob("*.go")
	got := map[string]int{}
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") || f != "engine.go" && !strings.HasPrefix(f, "filter") {
			continue
		}
		src, _ := os.ReadFile(f)
		af, err := parser.ParseFile(token.NewFileSet(), f, src, 0)
		if err != nil {
			t.Fatal(err)
		}
		ast.Inspect(af, func(n ast.Node) bool {
			c, ok := n.(*ast.CallExpr)
			if !ok {
				return true
			}
			var name string
			switch fn := c.Fun.(type) {
			case *ast.SelectorExpr:
				name = fn.Sel.Name
			case *ast.Ident:
				name = fn.Name
			}
			if name == "NewRequest" || name == "NewRequestWithContext" || name == "RoundTrip" || name == "Do" && len(c.Args) == 1 {
				got[f+" "+name]++
			}
			return true
		})
		if f == "engine.go" && strings.Count(string(src), `"POST /" + e.version()`) != 1 && strings.Count(string(src), `"POST /"+e.version()`) != 1 {
			t.Error("engine.go: the hand-written exec start request is not exactly one")
		}
	}
	var list []string
	for k, n := range got {
		list = append(list, k+" x"+string(rune('0'+n)))
	}
	sort.Strings(list)
	// engine.go: the one `call`; filter.go: the inspect at start and the info read of the identity answer; filter_df2.go: the Bridge's identity request (DF-2)
	want := []string{"engine.go Do x1", "engine.go NewRequestWithContext x1", "filter.go NewRequestWithContext x2", "filter.go RoundTrip x2", "filter_df2.go Do x1", "filter_df2.go NewRequestWithContext x1"}
	if strings.Join(list, "; ") != strings.Join(want, "; ") {
		t.Errorf("the request sites are %v, want %v", list, want)
	}
}
