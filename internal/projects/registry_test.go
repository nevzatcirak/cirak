package projects

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func testConfig(t *testing.T) (*Config, string) {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "reg")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	return &Config{RemoteAllow: []string{"shyntr"}, CloneRoot: "/srv/p", RegistryDir: dir, DefaultHarnesses: []string{HarnessOpenCode},
		CredentialFile: "/etc/cirak/CRED-CANARY-FILE", MaxProjects: 3, OnboardPerHour: 10}, dir
}

var bothHarnesses = map[string]bool{HarnessOpenCode: true, HarnessClaude: true}

func open(t *testing.T, cfg *Config, writer bool) *Registry {
	t.Helper()
	r, err := Open(cfg, bothHarnesses, writer)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(r.Close)
	return r
}

func writeFile(t *testing.T, dir, body string, mode os.FileMode) {
	t.Helper()
	p := filepath.Join(dir, FileName)
	if err := os.WriteFile(p, []byte(body), mode); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(p, mode); err != nil {
		t.Fatal(err)
	}
}

func entry(name, remote string) string {
	return fmt.Sprintf(`{"name":%q,"remote":%q,"harnesses":["opencode"],"trust_instructions":false,"state":"registered","created_at":"2026-12-04T10:00:00Z"}`, name, remote)
}

func TestRegistryRoundTripIsAtomicAndPrivate(t *testing.T) {
	cfg, dir := testConfig(t)
	r := open(t, cfg, true)
	fixed := time.Date(2026, 12, 4, 10, 0, 0, 0, time.UTC)
	r.now = func() time.Time { return fixed }
	e, err := r.Add("shyntr", "github.com/shyntr/shyntr.git", nil, false)
	if err != nil || e.State != StateRegistered || e.Remote != "shyntr/shyntr" || len(e.Harnesses) != 1 || e.Harnesses[0] != HarnessOpenCode || e.TrustInstructions || e.CreatedAt != "2026-12-04T10:00:00Z" {
		t.Fatalf("add: %+v %v", e, err)
	}
	if _, err := r.Add("support", "shyntr/support", []string{"opencode", "claudecode"}, true); err != nil {
		t.Fatal(err)
	}
	fi, err := os.Lstat(filepath.Join(dir, FileName))
	if err != nil || fi.Mode().Perm() != 0o600 || !fi.Mode().IsRegular() {
		t.Fatalf("registry file: %v %v", fi, err)
	}
	entries, _ := os.ReadDir(dir)
	if len(entries) != 1 {
		t.Fatalf("temp files left behind: %v", entries)
	}
	raw, _ := os.ReadFile(filepath.Join(dir, FileName))
	for _, banned := range []string{"https://", "CRED-CANARY", "/srv/p", "@", "token"} {
		if strings.Contains(string(raw), banned) {
			t.Errorf("the registry file carries %q: %s", banned, raw)
		}
	}
	var body struct {
		V       int     `json:"v"`
		Entries []Entry `json:"entries"`
	}
	if err := json.Unmarshal(raw, &body); err != nil || body.V != 1 || len(body.Entries) != 2 || body.Entries[0].Name != "shyntr" {
		t.Fatalf("body: %s", raw)
	}
	again := open(t, cfg, false)
	got := again.List()
	if len(got) != 2 || got[0].Name != "shyntr" || got[1].Name != "support" || !got[1].TrustInstructions || len(got[1].Harnesses) != 2 || len(again.Warnings()) != 0 {
		t.Fatalf("reloaded: %+v %v", got, again.Warnings())
	}
}

func TestEntriesOutsideTheAllowlistAreIgnoredWithAWarning(t *testing.T) {
	cfg, dir := testConfig(t)
	cfg.MaxProjects = 10
	writeFile(t, dir, `{"v":1,"entries":[`+strings.Join([]string{
		entry("good", "shyntr/good"),
		entry("outside", "other/repo"),
		entry("evil", "https://user:token@github.com/shyntr/x.git"),
		entry("Bad_Name", "shyntr/x"),
		entry("good", "shyntr/dup"),
		`{"name":"badstate","remote":"shyntr/x","harnesses":["opencode"],"trust_instructions":false,"state":"exploded","created_at":"2026-12-04T10:00:00Z"}`,
		`{"name":"noharness","remote":"shyntr/x","harnesses":[],"trust_instructions":false,"state":"registered","created_at":"2026-12-04T10:00:00Z"}`,
		`{"name":"unknownh","remote":"shyntr/x","harnesses":["codex"],"trust_instructions":false,"state":"registered","created_at":"2026-12-04T10:00:00Z"}`,
		`{"name":"badtime","remote":"shyntr/x","harnesses":["opencode"],"trust_instructions":false,"state":"registered","created_at":"yesterday"}`,
	}, ",")+`]}`, 0o600)
	r := open(t, cfg, false)
	if got := r.List(); len(got) != 1 || got[0].Name != "good" || got[0].Remote != "shyntr/good" {
		t.Fatalf("listed: %+v", got)
	}
	if len(r.Warnings()) != 8 {
		t.Fatalf("warnings: %d %v", len(r.Warnings()), r.Warnings())
	}
	// a harness the process has not enabled is ignored too
	cfg2, dir2 := testConfig(t)
	writeFile(t, dir2, `{"v":1,"entries":[{"name":"c","remote":"shyntr/c","harnesses":["claudecode"],"trust_instructions":false,"state":"registered","created_at":"2026-12-04T10:00:00Z"}]}`, 0o600)
	r2, err := Open(cfg2, map[string]bool{HarnessOpenCode: true}, false)
	if err != nil {
		t.Fatal(err)
	}
	defer r2.Close()
	if len(r2.List()) != 0 || len(r2.Warnings()) != 1 {
		t.Fatalf("a disabled harness: %+v %v", r2.List(), r2.Warnings())
	}
}

func TestRegistryRefusesUnsafeOrMalformedState(t *testing.T) {
	good := `{"v":1,"entries":[` + entry("a", "shyntr/a") + `]}`
	for name, tc := range map[string]struct {
		body string
		mode os.FileMode
	}{
		"mode 0644":           {good, 0o644},
		"mode 0660":           {good, 0o660},
		"unknown field":       {`{"v":1,"entries":[],"extra":1}`, 0o600},
		"unknown entry field": {`{"v":1,"entries":[{"name":"a","remote":"shyntr/a","harnesses":["opencode"],"trust_instructions":false,"state":"registered","created_at":"2026-12-04T10:00:00Z","url":"https://x"}]}`, 0o600},
		"trailing data":       {good + "{}", 0o600},
		"not json":            {"not json", 0o600},
		"wrong version":       {`{"v":2,"entries":[]}`, 0o600},
		"missing version":     {`{"entries":[]}`, 0o600},
		"over the bound":      {`{"v":1,"entries":[],"pad":"` + strings.Repeat("x", fileBound) + `"}`, 0o600},
	} {
		cfg, dir := testConfig(t)
		writeFile(t, dir, tc.body, tc.mode)
		if r, err := Open(cfg, bothHarnesses, false); err == nil {
			r.Close()
			t.Errorf("%s: opened", name)
		}
	}
	// a symlinked file and a symlinked or loose directory
	cfg, dir := testConfig(t)
	target := filepath.Join(t.TempDir(), "real.json")
	_ = os.WriteFile(target, []byte(good), 0o600)
	if err := os.Symlink(target, filepath.Join(dir, FileName)); err != nil {
		t.Fatal(err)
	}
	if r, err := Open(cfg, bothHarnesses, false); err == nil {
		r.Close()
		t.Error("a symlinked registry file was opened")
	}
	cfg, dir = testConfig(t)
	if err := os.Chmod(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if r, err := Open(cfg, bothHarnesses, false); err == nil {
		r.Close()
		t.Error("a 0755 registry directory was opened")
	}
	cfg, dir = testConfig(t)
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(dir, link); err != nil {
		t.Fatal(err)
	}
	cfg.RegistryDir = link
	if r, err := Open(cfg, bothHarnesses, false); err == nil {
		r.Close()
		t.Error("a symlinked registry directory was opened")
	}
	cfg.RegistryDir = filepath.Join(t.TempDir(), "absent")
	if r, err := Open(cfg, bothHarnesses, false); err == nil {
		r.Close()
		t.Error("an absent registry directory was opened")
	}
	// a hard-linked file is refused (single link)
	cfg, dir = testConfig(t)
	writeFile(t, dir, good, 0o600)
	if err := os.Link(filepath.Join(dir, FileName), filepath.Join(dir, "second")); err != nil {
		t.Fatal(err)
	}
	if r, err := Open(cfg, bothHarnesses, false); err == nil {
		r.Close()
		t.Error("a hard-linked registry file was opened")
	}
}

func TestAddRefusesWhatTheValidationRefuses(t *testing.T) {
	cfg, dir := testConfig(t)
	r := open(t, cfg, true)
	for name, in := range map[string]struct{ name, remote string }{
		"a URL with credentials": {"x", "https://user:token@github.com/shyntr/x.git"},
		"another organisation":   {"x", "other/x"},
		"file scheme":            {"x", "file:///etc/passwd"},
		"ext transport":          {"x", "ext::sh -c id"},
		"scp-like":               {"x", "git@github.com:shyntr/x.git"},
		"a port":                 {"x", "shyntr/x:22"},
		"a name that escapes":    {"../x", "shyntr/x"},
		"an absolute name":       {"/etc", "shyntr/x"},
		"a name with a slash":    {"a/b", "shyntr/x"},
		"an upper-case name":     {"Upper", "shyntr/x"},
		"a control character":    {"x\n", "shyntr/x"},
	} {
		if e, err := r.Add(in.name, in.remote, nil, false); err == nil {
			t.Errorf("%s accepted: %+v", name, e)
		}
	}
	if _, err := os.Lstat(filepath.Join(dir, FileName)); err == nil {
		t.Error("a refused add wrote the registry file")
	}
	if _, err := r.Add("x", "shyntr/x", []string{"codex"}, false); err == nil {
		t.Error("an unknown harness was accepted")
	}
	r2, err := Open(cfg, map[string]bool{HarnessOpenCode: true}, true)
	if err != nil {
		t.Fatal(err)
	}
	defer r2.Close()
	if _, err := r2.Add("x", "shyntr/x", []string{"claudecode"}, false); err == nil {
		t.Error("a harness the process has not enabled was accepted")
	}
	if _, err := r.Add("a", "shyntr/a", nil, false); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Add("a", "shyntr/b", nil, false); err == nil {
		t.Error("a duplicate name was accepted")
	}
	ro := open(t, cfg, false)
	if _, err := ro.Add("b", "shyntr/b", nil, false); err == nil {
		t.Error("a read-only registry accepted an add")
	}
	// trust_instructions defaults to false and is only what the caller said
	if e, _ := r.Add("c", "shyntr/c", nil, false); e.TrustInstructions {
		t.Error("trust_instructions did not default to false")
	}
}

func TestCapsAreEnforced(t *testing.T) {
	cfg, dir := testConfig(t) // cap 3
	r := open(t, cfg, true)
	for i := 0; i < 3; i++ {
		if _, err := r.Add(fmt.Sprintf("p%d", i), fmt.Sprintf("shyntr/r%d", i), nil, false); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := r.Add("p3", "shyntr/r3", nil, false); err == nil {
		t.Fatal("the cap was not enforced")
	}
	if r.Len() != 3 {
		t.Fatalf("len = %d", r.Len())
	}
	// a file over a lowered cap loads with a warning and accepts no add
	cfg.MaxProjects = 2
	again, err := Open(cfg, bothHarnesses, true)
	if err != nil {
		t.Fatal(err)
	}
	defer again.Close()
	if again.Len() != 3 || len(again.Warnings()) != 1 || !strings.Contains(again.Warnings()[0], "over projects.max_projects") {
		t.Fatalf("over the cap: %d %v", again.Len(), again.Warnings())
	}
	if _, err := again.Add("p9", "shyntr/r9", nil, false); err == nil {
		t.Error("an add was accepted over the cap")
	}
	_ = dir
}

func TestConcurrentAddsLeaveAValidFile(t *testing.T) {
	cfg, dir := testConfig(t)
	cfg.MaxProjects = 40
	r := open(t, cfg, true)
	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			if _, err := r.Add(fmt.Sprintf("p%02d", i), fmt.Sprintf("shyntr/r%02d", i), nil, false); err != nil {
				t.Error(err)
			}
		}(i)
	}
	wg.Wait()
	again := open(t, cfg, false)
	if again.Len() != 20 || len(again.Warnings()) != 0 {
		t.Fatalf("reloaded %d entries, warnings %v", again.Len(), again.Warnings())
	}
	if ents, _ := os.ReadDir(dir); len(ents) != 1 {
		t.Fatalf("leftovers: %v", ents)
	}
}

// S1 never opens the credential file: a path that does not exist is a reference, not a read.
func TestTheCredentialFileIsNeverOpened(t *testing.T) {
	cfg, _ := testConfig(t)
	cfg.CredentialFile = filepath.Join(t.TempDir(), "absent-credential")
	r := open(t, cfg, true)
	if _, err := r.Add("a", "shyntr/a", nil, false); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(cfg.CredentialFile); err == nil {
		t.Error("the credential path was created")
	}
}

func TestListReturnsCopiesSortedByName(t *testing.T) {
	cfg, _ := testConfig(t)
	r := open(t, cfg, true)
	for _, n := range []string{"b", "a", "c"} {
		if _, err := r.Add(n, "shyntr/"+n, nil, false); err != nil {
			t.Fatal(err)
		}
	}
	l := r.List()
	if l[0].Name != "a" || l[1].Name != "b" || l[2].Name != "c" {
		t.Fatalf("order: %+v", l)
	}
	l[0].Harnesses[0] = "tampered"
	l[0].Name = "tampered"
	if again := r.List(); again[0].Name != "a" || again[0].Harnesses[0] != HarnessOpenCode {
		t.Fatalf("List returned a shared slice: %+v", again[0])
	}
}

// ADR-033 S2: the state transitions of onboarding are compare-and-set, atomic and persistent.
func TestSetStateIsCompareAndSetAtomicAndPersistent(t *testing.T) {
	cfg, dir := testConfig(t)
	r := open(t, cfg, true)
	if _, err := r.Add("a", "shyntr/a", nil, false); err != nil {
		t.Fatal(err)
	}
	if err := r.SetState("a", StateCloned, StateSessionReady); err == nil {
		t.Fatal("a transition from a state the project is not in was accepted")
	}
	if err := r.SetState("a", StateRegistered, "exploded"); err == nil {
		t.Fatal("an unknown target state was accepted")
	}
	if err := r.SetState("nope", StateRegistered, StateCloning); err == nil {
		t.Fatal("an unknown project was accepted")
	}
	if err := r.SetState("a", StateRegistered, StateCloning); err != nil {
		t.Fatal(err)
	}
	r.Close()
	again := open(t, cfg, true)
	if got := again.List(); len(got) != 1 || got[0].State != StateCloning {
		t.Fatalf("the state did not persist: %+v", got)
	}
	entries, _ := os.ReadDir(dir)
	if len(entries) != 1 {
		t.Fatalf("temp files left behind: %v", entries)
	}
	if fi, err := os.Lstat(filepath.Join(dir, FileName)); err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("registry file mode: %v %v", fi, err)
	}
}

func TestSetStateNeedsTheWriterRoleAndChangesNothingOnAFailedWrite(t *testing.T) {
	cfg, dir := testConfig(t)
	w := open(t, cfg, true)
	if _, err := w.Add("a", "shyntr/a", nil, false); err != nil {
		t.Fatal(err)
	}
	w.Close()
	ro := open(t, cfg, false)
	if err := ro.SetState("a", StateRegistered, StateCloning); err == nil {
		t.Fatal("a read-only registry changed a state")
	}
	w2 := open(t, cfg, true)
	if err := os.Chmod(dir, 0o500); err != nil { // the next atomic write cannot create its temp file
		t.Fatal(err)
	}
	defer os.Chmod(dir, 0o700)
	if os.Geteuid() != 0 { // root ignores the mode: the failed-write branch is only reachable as an ordinary user
		if err := w2.SetState("a", StateRegistered, StateCloning); err == nil {
			t.Fatal("a failed write was reported as success")
		}
		if got := w2.List(); got[0].State != StateRegistered {
			t.Fatalf("memory changed although the write failed: %+v", got)
		}
	}
}
