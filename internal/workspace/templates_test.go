package workspace

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// ADR-038 section 5 (W1): the templates file is strict. The image is pinned by digest, the resources are required with upper bounds in code,
// the egress list is exact host names, the secrets are the two keys of the ADR with the one value "worker".

const dig = "sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"

func tpl(body string) string {
	return `{"formatVersion":1,"templates":{"go-worker":` + body + `}}`
}

const goodTpl = `{"image":"registry.example/cirak-ws-go@` + dig + `","harnesses":["claudecode","opencode"],"cpus":2,"memory_mib":4096,"pids":1024,"disk_gib":20,
"egress":["github.com","api.github.com"],"secrets":{"gh_dir":"worker","claude_config_dir":"worker"}}`

func TestTheADRExampleLoads(t *testing.T) {
	ts, err := ParseTemplates([]byte(tpl(goodTpl)))
	if err != nil {
		t.Fatal(err)
	}
	g, ok := ts.Lookup("go-worker")
	if !ok || g.Image != "registry.example/cirak-ws-go@"+dig || len(g.Harnesses) != 2 || g.CPUs != 2 || g.MemoryMiB != 4096 || g.PIDs != 1024 || g.DiskGiB != 20 ||
		len(g.Egress) != 2 || g.Secrets["gh_dir"] != "worker" || g.Secrets["claude_config_dir"] != "worker" {
		t.Fatalf("template %+v", g)
	}
	if _, ok := ts.Lookup("missing"); ok {
		t.Fatal("a missing template was found")
	}
	if got := ts.Names(); len(got) != 1 || got[0] != "go-worker" {
		t.Fatalf("names %v", got)
	}
}

// A reference without @sha256: is refused at load; so is anything that is not name@sha256:<64 lower-case hex>. The Bridge never pulls a tag.
func TestTheImageMustBePinnedByDigest(t *testing.T) {
	bad := []string{
		"registry.example/x:1.0", "registry.example/x", "registry.example/x:latest", "x",
		"registry.example/x@sha256:abc", "registry.example/x@sha256:" + strings.Repeat("A", 64), "registry.example/x@sha256:" + strings.Repeat("g", 64),
		"registry.example/x@sha256:" + strings.Repeat("a", 65), "registry.example/x@sha512:" + strings.Repeat("a", 64),
		"registry.example/x:1.0@" + dig, // a tag with a digest: ambiguous, refused
		"@" + dig, " registry.example/x@" + dig, "registry.example/x@" + dig + " ", "registry.example/x@" + dig + "\n",
		"registry.example/../x@" + dig, "registry.example//x@" + dig, "Registry.Example/x@" + dig, "registry.example/x@" + dig + "@" + dig, "",
		strings.Repeat("a", 250) + "@" + dig,
	}
	for _, img := range bad {
		body := strings.Replace(goodTpl, `"registry.example/cirak-ws-go@`+dig+`"`, `"`+strings.ReplaceAll(strings.ReplaceAll(img, `\`, `\\`), "\n", `\n`)+`"`, 1)
		if _, err := ParseTemplates([]byte(tpl(body))); err == nil {
			t.Errorf("image %q accepted", img)
		}
	}
	for _, img := range []string{"registry.example/cirak-ws-go@" + dig, "localhost:5000/a/b@" + dig, "r/x_y.z-w@" + dig, "x@" + dig} {
		body := strings.Replace(goodTpl, `"registry.example/cirak-ws-go@`+dig+`"`, `"`+img+`"`, 1)
		if _, err := ParseTemplates([]byte(tpl(body))); err != nil {
			t.Errorf("image %q refused: %v", img, err)
		}
	}
}

func TestUnknownDuplicateAndMiscasedKeysAreRefused(t *testing.T) {
	for name, doc := range map[string]string{
		"top unknown":        `{"formatVersion":1,"templates":{},"extra":1}`,
		"top duplicate":      `{"formatVersion":1,"formatVersion":1,"templates":{}}`,
		"top miscased":       `{"FormatVersion":1,"templates":{}}`,
		"template unknown":   tpl(strings.Replace(goodTpl, `"cpus":2`, `"cpus":2,"privileged":true`, 1)),
		"template duplicate": tpl(strings.Replace(goodTpl, `"cpus":2`, `"cpus":2,"cpus":3`, 1)),
		"template miscased":  tpl(strings.Replace(goodTpl, `"cpus"`, `"CPUs"`, 1)),
		"name duplicate":     `{"formatVersion":1,"templates":{"a":` + goodTpl + `,"a":` + goodTpl + `}}`,
		"secrets unknown":    tpl(strings.Replace(goodTpl, `"gh_dir":"worker"`, `"ssh_dir":"worker"`, 1)),
		"secrets duplicate":  tpl(strings.Replace(goodTpl, `"gh_dir":"worker"`, `"gh_dir":"worker","gh_dir":"worker"`, 1)),
		"no version":         `{"templates":{}}`,
		"version 2":          `{"formatVersion":2,"templates":{}}`,
		"no templates":       `{"formatVersion":1}`,
		"null templates":     `{"formatVersion":1,"templates":null}`,
		"trailing data":      tpl(goodTpl) + ` {}`,
		"not an object":      `[]`,
		"empty":              ``,
		"null":               `null`,
	} {
		if _, err := ParseTemplates([]byte(doc)); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestResourcesAreRequiredAndBounded(t *testing.T) {
	set := func(field, val string) string {
		return tpl(strings.Replace(goodTpl, field, strings.SplitN(field, ":", 2)[0]+":"+val, 1))
	}
	for _, c := range []struct {
		field, ok, over string
	}{
		{`"cpus":2`, "8", "9"}, {`"memory_mib":4096`, "32768", "32769"}, {`"pids":1024`, "4096", "4097"}, {`"disk_gib":20`, "200", "201"},
	} {
		if _, err := ParseTemplates([]byte(set(c.field, c.ok))); err != nil {
			t.Errorf("%s at its bound refused: %v", c.field, err)
		}
		for _, bad := range []string{c.over, "0", "-1", "1.5", `"2"`, "null", "true", "1e2"} {
			if _, err := ParseTemplates([]byte(set(c.field, bad))); err == nil {
				t.Errorf("%s = %s accepted", c.field, bad)
			}
		}
		if _, err := ParseTemplates([]byte(tpl(strings.Replace(goodTpl, c.field+",", "", 1)))); err == nil {
			if _, err := ParseTemplates([]byte(tpl(strings.Replace(goodTpl, ","+c.field, "", 1)))); err == nil {
				t.Errorf("%s may be left out", c.field)
			}
		}
	}
}

func TestHarnessesAreAClosedNonEmptySet(t *testing.T) {
	for _, bad := range []string{`[]`, `["codex"]`, `["claudecode","claudecode"]`, `["opencode",""]`, `null`, `"opencode"`, `[1]`} {
		if _, err := ParseTemplates([]byte(tpl(strings.Replace(goodTpl, `["claudecode","opencode"]`, bad, 1)))); err == nil {
			t.Errorf("harnesses %s accepted", bad)
		}
	}
	if _, err := ParseTemplates([]byte(tpl(strings.Replace(goodTpl, `["claudecode","opencode"]`, `["opencode"]`, 1)))); err != nil {
		t.Fatal(err)
	}
	if _, err := ParseTemplates([]byte(tpl(strings.Replace(goodTpl, `"harnesses":["claudecode","opencode"],`, ``, 1)))); err == nil {
		t.Error("harnesses may be left out")
	}
}

// The egress allowlist is exact host names; absent means ADR-035 Q8's list (D61), an empty list means no egress at all.
func TestEgressIsExactHostNamesWithTheQ8Default(t *testing.T) {
	for _, bad := range []string{`["https://github.com"]`, `["*.github.com"]`, `["github.com:443"]`, `["github.com/x"]`, `["GitHub.com"]`, `["github.com","github.com"]`, `[""]`, `["a b"]`, `null`, `"github.com"`, `["127.0.0.1"]`[:0] + `[1]`} {
		if _, err := ParseTemplates([]byte(tpl(strings.Replace(goodTpl, `["github.com","api.github.com"]`, bad, 1)))); err == nil {
			t.Errorf("egress %s accepted", bad)
		}
	}
	many := `["` + strings.Join(manyHosts(65), `","`) + `"]`
	if _, err := ParseTemplates([]byte(tpl(strings.Replace(goodTpl, `["github.com","api.github.com"]`, many, 1)))); err == nil {
		t.Error("65 egress hosts accepted")
	}
	ts, err := ParseTemplates([]byte(tpl(strings.Replace(goodTpl, `"egress":["github.com","api.github.com"],`, ``, 1))))
	if err != nil {
		t.Fatal(err)
	}
	g, _ := ts.Lookup("go-worker")
	if strings.Join(g.Egress, ",") != "github.com,api.github.com,codeload.github.com,proxy.golang.org,sum.golang.org" {
		t.Fatalf("default egress %v", g.Egress)
	}
	// the default is a copy: changing one template's list never changes another's
	g.Egress[0] = "evil.example"
	ts2, _ := ParseTemplates([]byte(tpl(strings.Replace(goodTpl, `"egress":["github.com","api.github.com"],`, ``, 1))))
	if g2, _ := ts2.Lookup("go-worker"); g2.Egress[0] != "github.com" {
		t.Fatal("the default list is shared")
	}
	ts3, err := ParseTemplates([]byte(tpl(strings.Replace(goodTpl, `["github.com","api.github.com"]`, `[]`, 1))))
	if err != nil {
		t.Fatal(err)
	}
	if g3, _ := ts3.Lookup("go-worker"); len(g3.Egress) != 0 {
		t.Fatalf("an empty list became %v", g3.Egress)
	}
}

func manyHosts(n int) []string {
	out := make([]string, n)
	for i := range out {
		out[i] = "h" + strings.Repeat("a", i%5) + string(rune('a'+i/26)) + string(rune('a'+i%26)) + ".example"
	}
	return out
}

// Secrets are file references per worker: only the two keys of the ADR, and the one value "worker". A path is refused.
func TestSecretsNameOnlyTheWorkersDirectories(t *testing.T) {
	for _, bad := range []string{`"/etc/cirak/token"`, `"../x"`, `"other"`, `""`, `"Worker"`, `"worker "`, `null`, `true`, `["worker"]`} {
		for _, key := range []string{"gh_dir", "claude_config_dir"} {
			body := strings.Replace(goodTpl, `"secrets":{"gh_dir":"worker","claude_config_dir":"worker"}`, `"secrets":{"`+key+`":`+bad+`}`, 1)
			if _, err := ParseTemplates([]byte(tpl(body))); err == nil {
				t.Errorf("%s = %s accepted", key, bad)
			}
		}
	}
	for _, ok := range []string{`{}`, `{"gh_dir":"worker"}`, `{"claude_config_dir":"worker"}`} {
		if _, err := ParseTemplates([]byte(tpl(strings.Replace(goodTpl, `{"gh_dir":"worker","claude_config_dir":"worker"}`, ok, 1)))); err != nil {
			t.Errorf("secrets %s refused: %v", ok, err)
		}
	}
	if _, err := ParseTemplates([]byte(tpl(strings.Replace(goodTpl, `,"secrets":{"gh_dir":"worker","claude_config_dir":"worker"}`, ``, 1)))); err != nil {
		t.Errorf("secrets may be left out: %v", err)
	}
}

func TestTemplateNamesAndTheirNumberAreBounded(t *testing.T) {
	for _, bad := range []string{"", "Go", "1go", "go worker", "go.worker", strings.Repeat("a", 33), "go/worker", "-go", "go\n", "../go"} {
		doc := `{"formatVersion":1,"templates":{"` + strings.ReplaceAll(bad, "\n", `\n`) + `":` + goodTpl + `}}`
		if _, err := ParseTemplates([]byte(doc)); err == nil {
			t.Errorf("name %q accepted", bad)
		}
	}
	var b strings.Builder
	b.WriteString(`{"formatVersion":1,"templates":{`)
	for i := 0; i < MaxTemplates+1; i++ {
		if i > 0 {
			b.WriteString(",")
		}
		b.WriteString(`"t` + string(rune('a'+i/26)) + string(rune('a'+i%26)) + `":` + goodTpl)
	}
	b.WriteString(`}}`)
	if _, err := ParseTemplates([]byte(b.String())); err == nil {
		t.Errorf("%d templates accepted", MaxTemplates+1)
	}
	if _, err := ParseTemplates([]byte(`{"formatVersion":1,"templates":{}}`)); err != nil {
		t.Errorf("an empty set of templates is a valid file: %v", err)
	}
}

// The file rules of the config file: absolute clean path, no symlink, a regular file of the process user with mode 0600, at most 1 MiB.
func TestLoadTemplatesAppliesTheStrictFileRules(t *testing.T) {
	dir := t.TempDir()
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	uid := uint32(os.Geteuid())
	write := func(name, body string, mode os.FileMode) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(body), mode); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(p, mode); err != nil {
			t.Fatal(err)
		}
		return p
	}
	good := write("t.json", tpl(goodTpl), 0o600)
	if ts, err := LoadTemplates(good, uid); err != nil || len(ts.Names()) != 1 {
		t.Fatalf("good file: %v", err)
	}
	if _, err := LoadTemplates(good, uid+1); err == nil {
		t.Error("a file of another user was read")
	}
	if _, err := LoadTemplates(write("w.json", tpl(goodTpl), 0o644), uid); err == nil {
		t.Error("a 0644 file was read")
	}
	if _, err := LoadTemplates(write("g.json", tpl(goodTpl), 0o660), uid); err == nil {
		t.Error("a 0660 file was read")
	}
	link := filepath.Join(dir, "link.json")
	if err := os.Symlink(good, link); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadTemplates(link, uid); err == nil {
		t.Error("a symbolic link was read")
	}
	if _, err := LoadTemplates(filepath.Join(dir, "..", filepath.Base(dir), "t.json"), uid); err == nil {
		t.Error("an unclean path was read")
	}
	if _, err := LoadTemplates("t.json", uid); err == nil {
		t.Error("a relative path was read")
	}
	if _, err := LoadTemplates(filepath.Join(dir, "absent.json"), uid); err == nil {
		t.Error("a missing file was read")
	}
	big := write("big.json", `{"formatVersion":1,"templates":{},"pad":"`+strings.Repeat("x", 1<<20)+`"}`, 0o600)
	if _, err := LoadTemplates(big, uid); err == nil {
		t.Error("a file over 1 MiB was read")
	}
	// the error names the path at most and never a value of the file
	_, err := LoadTemplates(write("s.json", tpl(strings.Replace(goodTpl, `"secrets":{"gh_dir":"worker"`, `"secrets":{"gh_dir":"TOPSECRETVALUE"`, 1)), 0o600), uid)
	if err == nil || strings.Contains(err.Error(), "TOPSECRETVALUE") {
		t.Errorf("error %v", err)
	}
}
