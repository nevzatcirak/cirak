package workspace

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// ADR-038 A1 section 2 (TW1, D84 item 1, D86 item 2 DQ3): template file format 2. Pure parsing and state: no daemon, no registry.

// dumpV1 is the format-1 view of a loaded file: exactly what the loader returned before format 2 existed.
func dumpV1(ts *Templates) string {
	type row struct {
		Name                           string
		Image                          string
		Harnesses                      []string
		CPUs, MemoryMiB, PIDs, DiskGiB int
		Egress                         []string
		Secrets                        map[string]string
	}
	var rows []row
	for _, n := range ts.Names() {
		x, _ := ts.Lookup(n)
		rows = append(rows, row{n, x.Image, x.Harnesses, x.CPUs, x.MemoryMiB, x.PIDs, x.DiskGiB, x.Egress, x.Secrets})
	}
	out, _ := json.MarshalIndent(rows, "", "  ")
	return string(out) + "\n"
}

// Format 1 files load exactly as before: the golden files were produced by the loader of main before this change, and the new fields are all at today's meaning.
func TestFormatOneGoldenFilesLoadByteIdentically(t *testing.T) {
	files, _ := filepath.Glob("testdata/format1/*.json")
	if len(files) < 2 {
		t.Fatalf("golden inputs: %v", files)
	}
	for _, f := range files {
		in, _ := os.ReadFile(f)
		want, err := os.ReadFile(strings.TrimSuffix(f, ".json") + ".golden")
		if err != nil {
			t.Fatal(err)
		}
		ts, err := ParseTemplates(in)
		if err != nil {
			t.Fatalf("%s: %v", f, err)
		}
		if got := dumpV1(ts); got != string(want) {
			t.Errorf("%s changed:\n%s\nwant\n%s", f, got, want)
		}
		if ts.FormatVersion() != 1 {
			t.Errorf("%s: format %d", f, ts.FormatVersion())
		}
		for _, n := range ts.Names() {
			x, _ := ts.Lookup(n)
			// the new fields mean what they meant before: nothing
			if x.Version != 1 || x.Provider != "" || x.DescriptionForChat != "" || x.HiddenFromChat || x.Toolchain != nil || x.Registries != nil ||
				x.Apps != (Apps{}) || x.Lifecycle != (Lifecycle{}) || x.ReadyPool != 0 || len(x.Questions) != 0 {
				t.Errorf("%s/%s: a format 1 template carries a new field: %+v", f, n, x)
			}
		}
	}
}

func f2(body string) string {
	return `{"formatVersion":2,"templates":{"dev":` + body + `}}`
}

const f2Body = `"version":3,"harnesses":["claudecode","opencode"],"limits":{"cpus":2,"memory_mib":4096,"pids":1024,"disk_gib":20}`

func f2full() string {
	return f2(`{` + f2Body + `,"provider":"docker","description_for_chat":"The trusted template for our own repositories.","hidden_from_chat":false,
"toolchain":{"source":"preset","preset":"go"},
"registries":{"global":true,"own":["registry.example:5000/team/base"]},
"apps":{"code_server":true,"agent":true,"claude_cli":false},
"egress":["github.com","proxy.golang.org"],"secrets":{"gh_dir":"worker"},
"lifecycle":{"idle_stop_minutes":30,"dormant_after_days":14,"delete_after_days":30,"hooks":"repository"},
"ready_pool":{"size":2},
"questions":[{"id":"preset","prompt":"Which toolchain?","answers":["go","node","polyglot"],"default":"go"},{"id":"size","prompt":"Which size?","answers":["small","large"],"default":"small"}]}`)
}

func TestFormatTwoLoadsEveryFieldOfTheA1List(t *testing.T) {
	ts, err := ParseTemplates([]byte(f2full()))
	if err != nil {
		t.Fatal(err)
	}
	if ts.FormatVersion() != 2 {
		t.Fatalf("format %d", ts.FormatVersion())
	}
	x, ok := ts.Lookup("dev")
	if !ok {
		t.Fatal("no template")
	}
	want := Template{
		Version: 3, Owner: "default", Provider: "docker", DescriptionForChat: "The trusted template for our own repositories.",
		Toolchain: &Toolchain{Source: "preset", Preset: "go"}, Registries: &Registries{Global: true, Own: []string{"registry.example:5000/team/base"}},
		Apps: Apps{CodeServer: true, Agent: true}, Harnesses: []string{"claudecode", "opencode"},
		CPUs: 2, MemoryMiB: 4096, PIDs: 1024, DiskGiB: 20, Egress: []string{"github.com", "proxy.golang.org"}, Secrets: map[string]string{"gh_dir": "worker"},
		Lifecycle: Lifecycle{IdleStopMinutes: 30, DormantAfterDays: 14, DeleteAfterDays: 30, Hooks: "repository"}, ReadyPool: 2,
		Questions: []Question{{ID: "preset", Prompt: "Which toolchain?", Answers: []string{"go", "node", "polyglot"}, Default: "go"}, {ID: "size", Prompt: "Which size?", Answers: []string{"small", "large"}, Default: "small"}},
	}
	if !reflect.DeepEqual(x, want) {
		t.Fatalf("got  %+v\nwant %+v", x, want)
	}
	// a looked-up template is a copy: changing it does not change the loaded file
	x.Registries.Own[0], x.Questions[0].Answers[0], x.Toolchain.Preset = "x", "x", "x"
	y, _ := ts.Lookup("dev")
	if y.Registries.Own[0] != "registry.example:5000/team/base" || y.Questions[0].Answers[0] != "go" || y.Toolchain.Preset != "go" {
		t.Fatal("Lookup shares memory with the loaded file")
	}
}

func TestFormatTwoMinimalTemplateNeedsOnlyTheRequiredFields(t *testing.T) {
	img := `"image":"registry.example/a@` + dig + `",`
	ts, err := ParseTemplates([]byte(f2(`{` + img + f2Body + `}`)))
	if err != nil {
		t.Fatal(err)
	}
	x, _ := ts.Lookup("dev")
	if x.Version != 3 || x.Toolchain != nil || x.Registries != nil || x.Lifecycle != (Lifecycle{}) || x.ReadyPool != 0 || !reflect.DeepEqual(x.Egress, defaultEgress) {
		t.Fatalf("%+v", x)
	}
}

func TestFormatTwoInvalidFieldsTable(t *testing.T) {
	img := `"image":"registry.example/a@` + dig + `",`
	base := func(extra string) string { return f2(`{` + f2Body + `,` + extra + `}`) }
	withImg := func(extra string) string { return f2(`{` + img + f2Body + `,` + extra + `}`) }
	long := strings.Repeat("a", 201)
	cases := []struct{ name, in string }{
		{"version missing", f2(`{"harnesses":["opencode"],"limits":{"cpus":1,"memory_mib":1,"pids":1,"disk_gib":1},"toolchain":{"source":"detect"}}`)},
		{"version zero", strings.Replace(base(`"toolchain":{"source":"detect"}`), `"version":3`, `"version":0`, 1)},
		{"version negative", strings.Replace(base(`"toolchain":{"source":"detect"}`), `"version":3`, `"version":-1`, 1)},
		{"version too large", strings.Replace(base(`"toolchain":{"source":"detect"}`), `"version":3`, `"version":1000001`, 1)},
		{"version a string", strings.Replace(base(`"toolchain":{"source":"detect"}`), `"version":3`, `"version":"3"`, 1)},
		{"version a fraction", strings.Replace(base(`"toolchain":{"source":"detect"}`), `"version":3`, `"version":3.5`, 1)},
		{"top-level cpus beside limits", base(`"toolchain":{"source":"detect"},"cpus":2`)},
		{"limits missing", f2(`{"version":1,"harnesses":["opencode"],"toolchain":{"source":"detect"}}`)},
		{"limits unknown key", strings.Replace(base(`"toolchain":{"source":"detect"}`), `"pids":1024`, `"pids":1024,"gpus":1`, 1)},
		{"limits over bound", strings.Replace(base(`"toolchain":{"source":"detect"}`), `"cpus":2`, `"cpus":9`, 1)},
		{"limits a key missing", strings.Replace(base(`"toolchain":{"source":"detect"}`), `"pids":1024,`, ``, 1)},
		{"unknown template key", base(`"toolchain":{"source":"detect"},"surprise":1`)},
		{"miscased key", base(`"toolchain":{"source":"detect"},"Provider":"docker"`)},
		{"duplicate key", base(`"toolchain":{"source":"detect"},"provider":"docker","provider":"docker"`)},
		{"provider unknown", base(`"toolchain":{"source":"detect"},"provider":"host"`)},
		{"provider null", base(`"toolchain":{"source":"detect"},"provider":null`)},
		{"description empty", base(`"toolchain":{"source":"detect"},"description_for_chat":""`)},
		{"description too long", base(`"toolchain":{"source":"detect"},"description_for_chat":"` + long + `"`)},
		{"description with a path", base(`"toolchain":{"source":"detect"},"description_for_chat":"see /etc/cirak/token"`)},
		{"description with a backslash path", base(`"toolchain":{"source":"detect"},"description_for_chat":"C:\\x"`)},
		{"description with a newline", base(`"toolchain":{"source":"detect"},"description_for_chat":"a\nb"`)},
		{"description with a control byte", base(`"toolchain":{"source":"detect"},"description_for_chat":"a\u0001b"`)},
		{"description with a C1 control (NEL)", base(`"toolchain":{"source":"detect"},"description_for_chat":"a\u0085b"`)},
		{"description with a C1 control (CSI)", base(`"toolchain":{"source":"detect"},"description_for_chat":"a\u009bb"`)},
		{"description with the first C1 control", base(`"toolchain":{"source":"detect"},"description_for_chat":"a\u0080b"`)},
		{"description with the last C1 control", base(`"toolchain":{"source":"detect"},"description_for_chat":"a\u009fb"`)},
		{"description not a string", base(`"toolchain":{"source":"detect"},"description_for_chat":5`)},
		{"hidden not a bool", base(`"toolchain":{"source":"detect"},"hidden_from_chat":"yes"`)},
		{"toolchain source unknown", base(`"toolchain":{"source":"dockerfile"}`)},
		{"toolchain empty object", base(`"toolchain":{}`)},
		{"toolchain preset without the preset source", base(`"toolchain":{"source":"detect","preset":"go"}`)},
		{"toolchain preset source without a preset", base(`"toolchain":{"source":"preset"}`)},
		{"toolchain unknown preset", base(`"toolchain":{"source":"preset","preset":"cobol"}`)},
		{"toolchain unknown key", base(`"toolchain":{"source":"detect","dockerfile":"x"}`)},
		{"toolchain image source without an image", base(`"toolchain":{"source":"image"}`)},
		{"image beside a non-image source", withImg(`"toolchain":{"source":"preset","preset":"go"}`)},
		{"tag-only image", f2(`{"image":"registry.example/a:latest",` + f2Body + `}`)},
		{"no toolchain and no image", base(`"egress":[]`)},
		{"registries unknown key", base(`"toolchain":{"source":"detect"},"registries":{"global":true,"mirror":"x"}`)},
		{"registries own not a list", base(`"toolchain":{"source":"detect"},"registries":{"own":"x/y"}`)},
		{"registries own with a scheme", base(`"toolchain":{"source":"detect"},"registries":{"own":["https://r.example/a"]}`)},
		{"registries own without a repo", base(`"toolchain":{"source":"detect"},"registries":{"own":["r.example"]}`)},
		{"registries own with a tag", base(`"toolchain":{"source":"detect"},"registries":{"own":["r.example/a:v1"]}`)},
		{"registries own with ..", base(`"toolchain":{"source":"detect"},"registries":{"own":["r.example/../a"]}`)},
		{"registries own upper case", base(`"toolchain":{"source":"detect"},"registries":{"own":["R.example/a"]}`)},
		{"registries own duplicate", base(`"toolchain":{"source":"detect"},"registries":{"own":["r.example/a","r.example/a"]}`)},
		{"registries own too many", base(`"toolchain":{"source":"detect"},"registries":{"own":["a.x/1","a.x/2","a.x/3","a.x/4","a.x/5","a.x/6","a.x/7","a.x/8","a.x/9","a.x/10","a.x/11","a.x/12","a.x/13","a.x/14","a.x/15","a.x/16","a.x/17"]}`)},
		{"registries global not a bool", base(`"toolchain":{"source":"detect"},"registries":{"global":1}`)},
		{"apps unknown", base(`"toolchain":{"source":"detect"},"apps":{"vim":true}`)},
		{"apps not a bool", base(`"toolchain":{"source":"detect"},"apps":{"agent":"yes"}`)},
		{"apps a list", base(`"toolchain":{"source":"detect"},"apps":["agent"]`)},
		{"apps volume not a string", base(`"toolchain":{"source":"detect"},"apps":{"agent":true,"volume":5}`)},
		{"apps volume without the prefix", base(`"toolchain":{"source":"detect"},"apps":{"agent":true,"volume":"` + strings.Repeat("a", 64) + `"}`)},
		{"apps volume upper case", base(`"toolchain":{"source":"detect"},"apps":{"agent":true,"volume":"sha256:` + strings.Repeat("A", 64) + `"}`)},
		{"apps volume too short", base(`"toolchain":{"source":"detect"},"apps":{"agent":true,"volume":"sha256:` + strings.Repeat("a", 63) + `"}`)},
		{"apps volume too long", base(`"toolchain":{"source":"detect"},"apps":{"agent":true,"volume":"sha256:` + strings.Repeat("a", 65) + `"}`)},
		{"apps volume another algorithm", base(`"toolchain":{"source":"detect"},"apps":{"agent":true,"volume":"sha512:` + strings.Repeat("a", 64) + `"}`)},
		{"apps volume empty", base(`"toolchain":{"source":"detect"},"apps":{"agent":true,"volume":""}`)},
		{"apps volume twice", base(`"toolchain":{"source":"detect"},"apps":{"volume":"sha256:` + strings.Repeat("a", 64) + `","volume":"sha256:` + strings.Repeat("b", 64) + `"}`)},
		{"lifecycle idle too low", base(`"toolchain":{"source":"detect"},"lifecycle":{"idle_stop_minutes":9}`)},
		{"lifecycle idle too high", base(`"toolchain":{"source":"detect"},"lifecycle":{"idle_stop_minutes":1441}`)},
		{"lifecycle dormant zero", base(`"toolchain":{"source":"detect"},"lifecycle":{"dormant_after_days":0}`)},
		{"lifecycle dormant too high", base(`"toolchain":{"source":"detect"},"lifecycle":{"dormant_after_days":366}`)},
		{"lifecycle delete too low", base(`"toolchain":{"source":"detect"},"lifecycle":{"delete_after_days":6}`)},
		{"lifecycle delete too high", base(`"toolchain":{"source":"detect"},"lifecycle":{"delete_after_days":366}`)},
		{"lifecycle hooks unknown", base(`"toolchain":{"source":"detect"},"lifecycle":{"hooks":"any"}`)},
		{"lifecycle unknown key", base(`"toolchain":{"source":"detect"},"lifecycle":{"max_workspaces":4}`)},
		{"lifecycle a number", base(`"toolchain":{"source":"detect"},"lifecycle":5`)},
		{"ready_pool negative", base(`"toolchain":{"source":"detect"},"ready_pool":{"size":-1}`)},
		{"ready_pool over bound", base(`"toolchain":{"source":"detect"},"ready_pool":{"size":9}`)},
		{"ready_pool without size", base(`"toolchain":{"source":"detect"},"ready_pool":{}`)},
		{"ready_pool a number", base(`"toolchain":{"source":"detect"},"ready_pool":2`)},
		{"questions not a list", base(`"toolchain":{"source":"detect"},"questions":{}`)},
		{"questions too many", base(`"toolchain":{"source":"detect"},"questions":[` + strings.TrimSuffix(strings.Repeat(`{"id":"q","prompt":"p","answers":["a","b"],"default":"a"},`, 9), ",") + `]`)},
		{"question id duplicate", base(`"toolchain":{"source":"detect"},"questions":[{"id":"q","prompt":"p","answers":["a","b"],"default":"a"},{"id":"q","prompt":"p","answers":["a","b"],"default":"a"}]`)},
		{"question id bad", base(`"toolchain":{"source":"detect"},"questions":[{"id":"Q 1","prompt":"p","answers":["a","b"],"default":"a"}]`)},
		{"question prompt empty", base(`"toolchain":{"source":"detect"},"questions":[{"id":"q","prompt":"","answers":["a","b"],"default":"a"}]`)},
		{"question prompt with a path", base(`"toolchain":{"source":"detect"},"questions":[{"id":"q","prompt":"/etc/x","answers":["a","b"],"default":"a"}]`)},
		{"question one answer", base(`"toolchain":{"source":"detect"},"questions":[{"id":"q","prompt":"p","answers":["a"],"default":"a"}]`)},
		{"question too many answers", base(`"toolchain":{"source":"detect"},"questions":[{"id":"q","prompt":"p","answers":["a","b","c","d","e","f","g","h","i"],"default":"a"}]`)},
		{"question duplicate answers", base(`"toolchain":{"source":"detect"},"questions":[{"id":"q","prompt":"p","answers":["a","a"],"default":"a"}]`)},
		{"question bad answer", base(`"toolchain":{"source":"detect"},"questions":[{"id":"q","prompt":"p","answers":["a","B C"],"default":"a"}]`)},
		{"question default not an answer", base(`"toolchain":{"source":"detect"},"questions":[{"id":"q","prompt":"p","answers":["a","b"],"default":"c"}]`)},
		{"question default missing", base(`"toolchain":{"source":"detect"},"questions":[{"id":"q","prompt":"p","answers":["a","b"]}]`)},
		{"question unknown key", base(`"toolchain":{"source":"detect"},"questions":[{"id":"q","prompt":"p","answers":["a","b"],"default":"a","free_text":true}]`)},
		{"format 3", strings.Replace(f2full(), `"formatVersion":2`, `"formatVersion":3`, 1)},
		{"format 0", strings.Replace(f2full(), `"formatVersion":2`, `"formatVersion":0`, 1)},
		{"format a string", strings.Replace(f2full(), `"formatVersion":2`, `"formatVersion":"2"`, 1)},
		{"format 1 key in a format 2 file (harnesses missing)", f2(`{"toolchain":{"source":"detect"},"version":1,"limits":{"cpus":1,"memory_mib":1,"pids":1,"disk_gib":1}}`)},
	}
	for _, c := range cases {
		if _, err := ParseTemplates([]byte(c.in)); err == nil {
			t.Errorf("%s: accepted:\n%s", c.name, c.in)
		}
	}
	if _, err := ParseTemplates([]byte(f2full())); err != nil {
		t.Fatalf("the base case is itself invalid: %v", err)
	}
}

// A format 2 field in a format 1 file is an unknown key: the version 1 loader does not grow.
func TestFormatTwoFieldsAreRefusedInAFormatOneFile(t *testing.T) {
	for _, extra := range []string{`,"version":2`, `,"provider":"docker"`, `,"toolchain":{"source":"detect"}`, `,"limits":{"cpus":1,"memory_mib":1,"pids":1,"disk_gib":1}`,
		`,"description_for_chat":"x"`, `,"hidden_from_chat":true`, `,"registries":{"global":true}`, `,"apps":{"agent":true}`, `,"lifecycle":{"hooks":"none"}`, `,"ready_pool":{"size":1}`, `,"questions":[]`} {
		in := tpl(strings.TrimSuffix(goodTpl, "}") + extra + "}")
		if _, err := ParseTemplates([]byte(in)); err == nil {
			t.Errorf("format 1 accepted %s", extra)
		}
	}
}

func TestACheckedProviderMismatchIsRefusedAtLoad(t *testing.T) {
	ts, err := ParseTemplates([]byte(f2full()))
	if err != nil {
		t.Fatal(err)
	}
	if err := ts.CheckProvider("docker"); err != nil {
		t.Fatalf("matching provider: %v", err)
	}
	err = ts.CheckProvider("kubernetes")
	if err == nil || !strings.Contains(err.Error(), "dev") {
		t.Fatalf("a template of another provider was accepted: %v", err)
	}
	// a template that names no provider fits any, and so does a format 1 file
	v1, _ := ParseTemplates([]byte(tpl(goodTpl)))
	if v1.CheckProvider("kubernetes") != nil || v1.CheckProvider("docker") != nil {
		t.Fatal("a template without a provider was refused")
	}
	var nilT *Templates
	if nilT.CheckProvider("docker") != nil {
		t.Fatal("nil")
	}
}

func TestTheHiddenFromChatDefaultAndItsListing(t *testing.T) {
	ts, err := ParseTemplates([]byte(`{"formatVersion":2,"templates":{
"dev":{"version":1,"harnesses":["opencode"],"limits":{"cpus":1,"memory_mib":1,"pids":1,"disk_gib":1},"toolchain":{"source":"detect"},"description_for_chat":"Own repos."},
"untrusted":{"version":1,"harnesses":["opencode"],"limits":{"cpus":1,"memory_mib":1,"pids":1,"disk_gib":1},"toolchain":{"source":"preset","preset":"polyglot"},"hidden_from_chat":true,"description_for_chat":"Outside code."},
"old":{"version":1,"harnesses":["opencode"],"limits":{"cpus":1,"memory_mib":1,"pids":1,"disk_gib":1},"toolchain":{"source":"detect"}}}}`))
	if err != nil {
		t.Fatal(err)
	}
	// ChatNames is what list_catalog may show: hidden templates and templates without a description for chat are not named to Chat
	if got := ts.ChatNames(); !reflect.DeepEqual(got, []string{"dev"}) {
		t.Fatalf("chat names %v", got)
	}
	if d, ok := ts.ChatDescription("dev"); !ok || d != "Own repos." {
		t.Fatalf("%q %v", d, ok)
	}
	if _, ok := ts.ChatDescription("untrusted"); ok {
		t.Fatal("a hidden template has a chat description")
	}
	if _, ok := ts.ChatDescription("old"); ok {
		t.Fatal("a template without a description has one")
	}
	v1, _ := ParseTemplates([]byte(tpl(goodTpl)))
	if len(v1.ChatNames()) != 0 {
		t.Fatalf("a format 1 file is listed to Chat: %v", v1.ChatNames())
	}
}

func TestLoadTemplatesFormatTwoFromAFile(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "t.json")
	if err := os.WriteFile(p, []byte(f2full()), 0o600); err != nil {
		t.Fatal(err)
	}
	ts, err := LoadTemplates(p, uint32(os.Getuid()))
	if err != nil || ts.FormatVersion() != 2 {
		t.Fatalf("%v", err)
	}
	if err := os.Chmod(p, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadTemplates(p, uint32(os.Getuid())); err == nil {
		t.Fatal("a mode 0644 format 2 file was loaded")
	}
}

// The options a workspace can have chosen, and the ask-again rule of an update.
func TestOptionsAreTheCanonicalSortedSet(t *testing.T) {
	ts, _ := ParseTemplates([]byte(f2full()))
	x, _ := ts.Lookup("dev")
	want := []string{"app:agent", "app:code_server", "egress:github.com", "egress:proxy.golang.org", "hooks:repository", "registry:global",
		"registry:own:registry.example:5000/team/base", "toolchain:preset:go"}
	if got := Options(x); !reflect.DeepEqual(got, want) {
		t.Fatalf("got  %v\nwant %v", got, want)
	}
	v1, _ := ParseTemplates([]byte(tpl(goodTpl)))
	y, _ := v1.Lookup("go-worker")
	if got := Options(y); !reflect.DeepEqual(got, []string{"egress:api.github.com", "egress:github.com"}) {
		t.Fatalf("format 1 options %v", got)
	}
}

func opts(t *testing.T, body string) Template {
	t.Helper()
	ts, err := ParseTemplates([]byte(f2(body)))
	if err != nil {
		t.Fatal(err)
	}
	x, _ := ts.Lookup("dev")
	return x
}

func TestAnUpdateThatRemovesAChosenOptionAsksAgainAndChangesNothing(t *testing.T) {
	old := opts(t, `{`+f2Body+`,"toolchain":{"source":"preset","preset":"go"},"apps":{"code_server":true,"agent":true},"registries":{"global":true,"own":["r.example/a"]},"egress":["github.com","x.example"],"lifecycle":{"hooks":"repository"}}`)
	chosen := Options(old)
	next := opts(t, `{`+strings.Replace(f2Body, `"version":3`, `"version":4`, 1)+`,"toolchain":{"source":"preset","preset":"node"},"apps":{"agent":true},"registries":{"global":true},"egress":["github.com"],"lifecycle":{"hooks":"none"},
"questions":[{"id":"preset","prompt":"Which toolchain?","answers":["node","polyglot"],"default":"node"}]}`)
	p := PlanUpdate(chosen, next)
	wantRemoved := []string{"app:code_server", "egress:x.example", "hooks:repository", "registry:own:r.example/a", "toolchain:preset:go"}
	if !reflect.DeepEqual(p.Removed, wantRemoved) {
		t.Fatalf("removed %v\nwant    %v", p.Removed, wantRemoved)
	}
	if !p.AsksAgain || p.Proceed {
		t.Fatalf("a removal must ask again and never proceed on a guess: %+v", p)
	}
	if !reflect.DeepEqual(p.Added, []string{"toolchain:preset:node"}) {
		t.Fatalf("added %v", p.Added)
	}
	if !reflect.DeepEqual(p.Questions, []string{"preset"}) {
		t.Fatalf("the template's questions are what is asked: %v", p.Questions)
	}
}

func TestAnUpdateThatOnlyAddsOptionsChangesNothingUntilThePicks(t *testing.T) {
	old := opts(t, `{`+f2Body+`,"toolchain":{"source":"detect"},"egress":["github.com"]}`)
	next := opts(t, `{`+f2Body+`,"toolchain":{"source":"detect"},"egress":["github.com","new.example"],"apps":{"agent":true}}`)
	p := PlanUpdate(Options(old), next)
	if len(p.Removed) != 0 || p.AsksAgain {
		t.Fatalf("an addition asked again: %+v", p)
	}
	if !reflect.DeepEqual(p.Added, []string{"app:agent", "egress:new.example"}) || !p.Proceed {
		t.Fatalf("%+v", p)
	}
	// nothing is added to what the workspace chose: the plan never returns the new options as chosen
	if !reflect.DeepEqual(p.Keep, Options(old)) {
		t.Fatalf("keep %v", p.Keep)
	}
	same := PlanUpdate(Options(old), old)
	if len(same.Added)+len(same.Removed) != 0 || same.AsksAgain || !same.Proceed {
		t.Fatalf("%+v", same)
	}
}

func TestPlanUpdateDoesNotMutateItsInputs(t *testing.T) {
	old := opts(t, `{`+f2Body+`,"toolchain":{"source":"detect"},"egress":["github.com","b.example"]}`)
	chosen := Options(old)
	cp := append([]string(nil), chosen...)
	_ = PlanUpdate(chosen, opts(t, `{`+f2Body+`,"toolchain":{"source":"detect"}}`))
	if !reflect.DeepEqual(chosen, cp) {
		t.Fatal("the chosen slice was changed")
	}
}

// VP1: the volume's digest is recorded in the template next to the apps it holds (ADR-038 A1 section 4); absent means "not pinned" (the provider then refuses apps).
func TestAppsVolumeIsAnOptionalDigestPin(t *testing.T) {
	pin := "sha256:" + strings.Repeat("0123456789abcdef", 4)
	ts, err := ParseTemplates([]byte(f2(`{` + f2Body + `,"toolchain":{"source":"detect"},"apps":{"agent":true,"claude_cli":true,"volume":"` + pin + `"}}`)))
	if err != nil {
		t.Fatal(err)
	}
	tpl, _ := ts.Lookup("dev")
	if tpl.Apps != (Apps{Agent: true, ClaudeCLI: true, Volume: pin}) {
		t.Errorf("apps = %+v", tpl.Apps)
	}
	ts, err = ParseTemplates([]byte(f2(`{` + f2Body + `,"toolchain":{"source":"detect"},"apps":{"agent":true}}`)))
	if err != nil {
		t.Fatal(err)
	}
	if tpl, _ := ts.Lookup("dev"); tpl.Apps.Volume != "" {
		t.Errorf("an absent pin read as %q", tpl.Apps.Volume)
	}
}
