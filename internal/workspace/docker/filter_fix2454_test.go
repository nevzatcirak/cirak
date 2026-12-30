package docker

import (
	"go/ast"
	"go/parser"
	"go/token"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// FIX-2454 (task #2472, review #2464 P2-1, P2-2, P3-1 to P3-6): every admitted call that carries a body or a query is read by a rule, and the list of such calls is DERIVED from the
// engine's own call sites, so a new one that nobody reads fails here.

const (
	fxWS = "ws_aaaaaaaaaaaaaaaaaaaaaaaaaa"
	fxCN = "cirak-cn-aaaaaaaaaaaaaaaaaaaaaaaaaa"
)

type fxCase struct {
	method, path string
	goodQuery    string
	goodBody     string
	badQuery     map[string]string // query -> the rule that refuses it
	badBody      map[string]string // body -> the rule that refuses it
}

// the cases are keyed by the path expression of the engine's call site, as the source writes it.
var fxCases = map[string]fxCase{
	`"/events"`:                  {method: "GET", path: "/events", goodQuery: "since=1&until=2&filters=%7B%22type%22%3A%5B%22container%22%5D%2C%22event%22%3A%5B%22oom%22%5D%2C%22container%22%3A%5B%22cirak-ws-" + fxWS + "%22%5D%7D", badQuery: map[string]string{"since=1": "allowlist"}},
	`"/info"`:                    {method: "GET", path: "/info", badQuery: map[string]string{"x=1": "query"}},
	`"/version"`:                 {method: "GET", path: "/version", badQuery: map[string]string{"x=1": "query"}},
	`"/images/" + ref + "/json"`: {method: "GET", path: "/images/x/y@sha256:" + strings.Repeat("a", 64) + "/json", badQuery: map[string]string{"x=1": "query"}},
	`"/networks/create"`:         {method: "POST", path: "/networks/create", goodBody: `{"Name":"cirak-ws-` + fxWS + `","Driver":"bridge","Internal":true,"Labels":{}}`, badQuery: map[string]string{"x=1": "query"}, badBody: map[string]string{`{"Name":"bridge","Driver":"bridge"}`: "network-body"}},
	`"/networks/" + network + "/connect"`: {method: "POST", path: "/networks/cirak-eg-" + fxWS + "/connect", goodBody: `{"Container":"cirak-px-` + fxWS + `"}`, badQuery: map[string]string{"x=1": "query"},
		badBody: map[string]string{`{"Container":"victim"}`: "connect-body", `{"Container":"cirak-px-ws_bbbbbbbbbbbbbbbbbbbbbbbbbb"}`: "connect-body", `{"Container":"cirak-px-` + fxWS + `","EndpointConfig":{"Aliases":["x"]}}`: "connect-body"}},
	`"/containers/create"`: {method: "POST", path: "/containers/create", goodQuery: "name=cirak-ws-" + fxWS, goodBody: fxCreate(""), badQuery: map[string]string{"name=cirak-ws-" + fxWS + "&platform=x": "name-query"},
		badBody: map[string]string{fxCreate(`"RestartPolicy":{"Name":"always"}`): "restart-policy", fxCreate(`"Tmpfs":{"/proc":"exec,suid,size=900g"}`): "tmpfs", fxCreate(`"Memory":0`): "limits",
			fxCreate(`"PidsLimit":-1`): "limits", fxCreate(`"NanoCpus":0`): "limits", strings.Replace(fxCreate(""), `"User":"70000"`, `"User":"1:0"`, 1): "user",
			strings.Replace(fxCreate(""), `"Mounts":[]`, `"Mounts":{}`, 1): "mounts",
			fxCreate(`"Tmpfs":{"/tmp":"rw,suid,size=1g"}`):                 "tmpfs", fxCreate(`"Tmpfs":{"/tmp":"rw"}`): "tmpfs",
			strings.Replace(fxCreate(""), `"PidsLimit":256,"Memory":1073741824,"MemorySwap":1073741824,"NanoCpus":1000000000,`, "", 1): "limits",
			strings.Replace(fxCreate(""), `"MemorySwap":1073741824`, `"MemorySwap":0`, 1):                                              "limits"}},
	`"/containers/" + name + "/update"`: {method: "POST", path: "/containers/cirak-ws-" + fxWS + "/update", goodBody: `{"Memory":1073741824,"MemorySwap":1073741824,"NanoCpus":1000000000,"PidsLimit":256}`, badQuery: map[string]string{"x=1": "allowlist"},
		badBody: map[string]string{`{"Memory":1}`: "update-body"}},
	`"/containers/" + name + "/stats"`:   {method: "GET", path: "/containers/cirak-ws-" + fxWS + "/stats", goodQuery: "stream=false&one-shot=true", badQuery: map[string]string{"stream=true": "allowlist"}},
	`"/containers/" + name + "/start"`:   {method: "POST", path: "/containers/cirak-ws-" + fxWS + "/start", badQuery: map[string]string{"detachKeys=x": "query"}},
	`"/containers/" + name + "/pause"`:   {method: "POST", path: "/containers/cirak-ws-" + fxWS + "/pause", badQuery: map[string]string{"x=1": "allowlist"}}, // FREEZE (task #2749)
	`"/containers/" + name + "/unpause"`: {method: "POST", path: "/containers/cirak-ws-" + fxWS + "/unpause", badQuery: map[string]string{"x=1": "allowlist"}},
	`"/containers/" + name + "/stop"`:    {method: "POST", path: "/containers/cirak-ws-" + fxWS + "/stop", goodQuery: "t=10", badQuery: map[string]string{"t=100000": "query", "signal=SIGKILL": "query", "t=10&signal=SIGKILL": "query"}},
	`"/containers/" + from + "/rename"`:  {method: "POST", path: "/containers/cirak-ws-" + fxWS + "/rename", goodQuery: "name=cirak-ws-" + fxWS + "-new", badQuery: map[string]string{"name=other": "allowlist"}},
	`DELETE "/containers/" + name`:       {method: "DELETE", path: "/containers/cirak-ws-" + fxWS, badQuery: map[string]string{"force=1": "allowlist", "v=1": "allowlist"}},
	`DELETE "/networks/" + name`:         {method: "DELETE", path: "/networks/cirak-ws-" + fxWS, badQuery: map[string]string{"x=1": "allowlist"}},
	`GET "/networks/" + name`:            {method: "GET", path: "/networks/cirak-ws-" + fxWS, badQuery: map[string]string{"x=1": "query"}},
	`"/containers/" + name + "/json"`:    {method: "GET", path: "/containers/cirak-ws-" + fxWS + "/json", badQuery: map[string]string{"size=1": "query"}},
	`"/containers/json"`: {method: "GET", path: "/containers/json", goodQuery: "all=1&filters=%7B%22label%22%3A%5B%22cirak.bridge%3Dabc%22%5D%7D",
		badQuery: map[string]string{"all=1": "query", "all=1&filters=%7B%22name%22%3A%5B%22x%22%5D%7D": "query", "all=1&filters=%7B%7D": "query", "all=1&filters=%7B%22label%22%3A%5B%22x%22%5D%7D&size=1": "query"}},
	`"/containers/" + container + "/exec"`: {method: "POST", path: "/containers/cirak-ws-" + fxWS + "/exec", goodBody: `{"AttachStdout":true,"Env":[],"WorkingDir":"/","Cmd":["x"]}`, badQuery: map[string]string{"x=1": "query"},
		badBody: map[string]string{`{"Privileged":true,"Cmd":["sh"]}`: "exec-body"}},
	`"/exec/" + id + "/json"`: {method: "GET", path: "/exec/" + strings.Repeat("a", 64) + "/json", badQuery: map[string]string{"x=1": "query"}},
	`"/containers/top"`:       {},
}

func fxCreate(extraHost string) string {
	hc := `"NetworkMode":"cirak-ws-` + fxWS + `","CapDrop":["ALL"],"ReadonlyRootfs":true,"Tmpfs":{"/tmp":"size=64m"},"PidsLimit":256,"Memory":1073741824,"MemorySwap":1073741824,"NanoCpus":1000000000,"RestartPolicy":{"Name":"no"},"Mounts":[]`
	if extraHost != "" {
		hc += "," + extraHost
	}
	return `{"Image":"x/y@sha256:` + strings.Repeat("c", 64) + `","User":"70000","HostConfig":{` + hc + `}}`
}

// callSite is one `e.call(ctx, method, path, query, body, out)` of the engine's sources.
type callSite struct {
	file, method, path string
	hasQuery, hasBody  bool
}

func engineCallSites(t *testing.T) []callSite {
	t.Helper()
	files, _ := filepath.Glob("*.go")
	var out []callSite
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		src, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		fset := token.NewFileSet()
		af, err := parser.ParseFile(fset, f, src, 0)
		if err != nil {
			t.Fatal(err)
		}
		ast.Inspect(af, func(n ast.Node) bool {
			c, ok := n.(*ast.CallExpr)
			if !ok || len(c.Args) != 6 {
				return true
			}
			sel, ok := c.Fun.(*ast.SelectorExpr)
			if !ok || sel.Sel.Name != "call" {
				return true
			}
			text := func(e ast.Expr) string {
				return string(src[fset.Position(e.Pos()).Offset:fset.Position(e.End()).Offset])
			}
			m := strings.TrimPrefix(text(c.Args[1]), "http.Method")
			m = strings.ToUpper(strings.Trim(m, `"`))
			out = append(out, callSite{file: f, method: m, path: text(c.Args[2]), hasQuery: text(c.Args[3]) != "nil", hasBody: text(c.Args[4]) != "nil"})
			return true
		})
	}
	return out
}

func fxAdmit(f *Filter, method, path, query, body string) string {
	return f.Admit(method, "/v1.52"+path, query, []byte(body))
}

// Every call site with a body or a query is in the table (so a rule reads it), every call site is listed, and the table holds nothing the code no longer calls.
func TestEveryCallOfTheEngineThatCarriesABodyOrAQueryHasARuleThatReadsIt(t *testing.T) {
	sites := engineCallSites(t)
	if len(sites) < 20 {
		t.Fatalf("only %d call sites found: the scan is broken", len(sites))
	}
	seen := map[string]bool{}
	f := NewFilter(state, "", "")
	for _, s := range sites {
		key := strings.ReplaceAll(s.path, " ", "")
		if s.file == "reap.go" {
			key = `"/containers/top"`
		}
		c, ok := fxCase{}, false
		for k, v := range fxCases {
			if n := strings.ReplaceAll(k, " ", ""); n == key || n == s.method+key {
				c, ok, key = v, true, strings.ReplaceAll(k, " ", "")
			}
		}
		if !ok {
			t.Errorf("%s: %s %s carries a body or a query (%v/%v) that no rule is known to read: add a rule and a case", s.file, s.method, s.path, s.hasBody, s.hasQuery)
			continue
		}
		seen[key] = true
		if key == `"/containers/top"` {
			continue // read by topQueryOK, with its own tests
		}
		if s.method != c.method {
			t.Errorf("%s: the case says %s, the code %s", key, c.method, s.method)
		}
		if why := fxAdmit(f, c.method, c.path, c.goodQuery, c.goodBody); why != "" {
			t.Errorf("%s: the engine's own call is refused by %q", key, why)
		}
		if !s.hasBody && c.goodBody == "" {
			if why := fxAdmit(f, c.method, c.path, c.goodQuery, `{"x":1}`); why != "body" {
				t.Errorf("%s: a body on a call that sends none: %q, want body", key, why)
			}
		}
		if s.hasBody && c.goodBody == "" {
			t.Errorf("%s: the call sends a body but the case has none", key)
		}
		if s.hasQuery && c.goodQuery == "" {
			t.Errorf("%s: the call sends a query but the case has none", key)
		}
		for q, rule := range c.badQuery {
			if why := fxAdmit(f, c.method, c.path, q, c.goodBody); why != rule {
				t.Errorf("%s: query %q refused by %q, want %q", key, q, why, rule)
			}
		}
		for b, rule := range c.badBody {
			if why := fxAdmit(f, c.method, c.path, c.goodQuery, b); why != rule {
				t.Errorf("%s: body %q refused by %q, want %q", key, b, why, rule)
			}
		}
		// every refusal is by the rule that is meant to: with that rule off the same call passes
		if len(c.badBody) > 0 {
			for b, rule := range c.badBody {
				off := NewFilter(state, "", "")
				off.off = map[string]bool{rule: true}
				if why := fxAdmit(off, c.method, c.path, c.goodQuery, b); why == rule {
					t.Errorf("%s: with %q off the body is still refused by it", key, rule)
				}
			}
		}
	}
	for k := range fxCases {
		if !seen[strings.ReplaceAll(k, " ", "")] {
			t.Errorf("the case %s matches no call of the engine any more", k)
		}
	}
}

// P2-1: the exec into the login helper is the helper's one closed command, with its own environment, and nothing else.
func TestTheExecIntoTheLoginHelperIsTheClosedCommandAndNothingElse(t *testing.T) {
	f := NewFilter(state, "", "")
	path := "/v1.52/containers/" + fxCN + "/exec"
	good := ExecBody{AttachStdin: true, AttachStdout: true, AttachStderr: true, Tty: true, Env: connectEnv, Cmd: connectCmd}
	if why := f.Admit("POST", path, "", []byte(filterJSON(good))); why != "" {
		t.Fatalf("the helper's own exec: refused by %q", why)
	}
	for name, body := range map[string]string{
		"privileged": `{"AttachStdin":true,"AttachStdout":true,"AttachStderr":true,"Tty":true,"Privileged":true,"Env":[],"Cmd":["sh"]}`,
		"a user":     `{"AttachStdin":true,"AttachStdout":true,"AttachStderr":true,"Tty":true,"User":"root","Env":[],"Cmd":["sh"]}`,
		"a command":  filterJSON(ExecBody{AttachStdin: true, AttachStdout: true, AttachStderr: true, Tty: true, Env: connectEnv, Cmd: []string{"sh"}}),
		"an env":     filterJSON(ExecBody{AttachStdin: true, AttachStdout: true, AttachStderr: true, Tty: true, Env: append(append([]string{}, connectEnv...), "LD_PRELOAD=/x"), Cmd: connectCmd}),
		"a workdir":  filterJSON(ExecBody{AttachStdin: true, AttachStdout: true, AttachStderr: true, Tty: true, Env: connectEnv, Cmd: connectCmd, WorkingDir: "/"}),
		"no tty":     filterJSON(ExecBody{AttachStdin: true, AttachStdout: true, AttachStderr: true, Env: connectEnv, Cmd: connectCmd}),
	} {
		if why := f.Admit("POST", path, "", []byte(body)); why != "cn-exec-body" {
			t.Errorf("%s: refused by %q, want cn-exec-body", name, why)
		}
	}
	off := NewFilter(state, "", "")
	off.off = map[string]bool{"cn-exec-body": true}
	if why := off.Admit("POST", path, "", []byte(`{"Privileged":true}`)); why != "" {
		t.Errorf("with the rule off the privileged exec is still refused by %q", why)
	}
}

// P3-3: a create is tied to its own workspace: its network and every bind source carry the id of its name.
func TestACreateIsTiedToItsOwnWorkspace(t *testing.T) {
	f := NewFilter(state, "", "")
	other := "ws_bbbbbbbbbbbbbbbbbbbbbbbbbb"
	mk := func(network, src string) string {
		return `{"Image":"x/y@sha256:` + strings.Repeat("c", 64) + `","User":"70000","HostConfig":{"NetworkMode":"` + network + `","CapDrop":["ALL"],"ReadonlyRootfs":true,"Tmpfs":{"/tmp":"size=64m"},"PidsLimit":256,"Memory":1073741824,"MemorySwap":1073741824,"NanoCpus":1000000000,"RestartPolicy":{"Name":"no"},"Mounts":[{"Type":"bind","Source":"` + src + `","Target":"/work"}]}}`
	}
	q := "name=cirak-ws-" + fxWS
	if why := f.Admit("POST", "/v1.52/containers/create", q, []byte(mk("cirak-ws-"+fxWS, state+"/"+fxWS+"/work"))); why != "" {
		t.Fatalf("its own: %q", why)
	}
	if why := f.Admit("POST", "/v1.52/containers/create", q, []byte(mk("cirak-ws-"+other, state+"/"+fxWS+"/work"))); why != "network-mode" {
		t.Errorf("another workspace's network: %q", why)
	}
	if why := f.Admit("POST", "/v1.52/containers/create", q, []byte(mk("cirak-ws-"+fxWS, state+"/"+other+"/profile"))); why != "mount-source" {
		t.Errorf("another workspace's directory: %q", why)
	}
	if why := f.Admit("POST", "/v1.52/containers/create", q, []byte(mk("cirak-ws-"+fxWS, state+"/history"))); why != "mount-source" {
		t.Errorf("a directory of the state that is no workspace's: %q", why)
	}
}

// P3-6: the API version prefix is the daemon's range, not any number.
func TestTheVersionPrefixIsADockerAPIVersionOfTheDaemonsRange(t *testing.T) {
	f := NewFilter(state, "", "")
	for _, v := range []string{"v1.24", "v1.44", "v1.52", "v1.99"} {
		if why := f.Admit("GET", "/"+v+"/containers/json", "all=1&filters=%7B%22label%22%3A%5B%22cirak.bridge%3Dabc%22%5D%7D", nil); why != "" {
			t.Errorf("%s: %q", v, why)
		}
	}
	for _, v := range []string{"v0.0", "v1.0", "v1.23", "v2.1", "v999.1", "v1.100"} {
		if why := f.Admit("GET", "/"+v+"/containers/json", "all=1&filters=%7B%22label%22%3A%5B%22cirak.bridge%3Dabc%22%5D%7D", nil); why == "" {
			t.Errorf("%s was admitted", v)
		}
	}
	_ = url.Values{}
}
