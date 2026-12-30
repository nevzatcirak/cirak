package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// SETTINGS-S1 (2/3): `cirak config check` refuses what the floor refuses, naming keys and a closed reason and no value, and a clean fixture stays clean.
func TestCheckRefusesARootThatHoldsTheTokenAndNamesBothKeysAndNoValue(t *testing.T) {
	f := newFixture(t)
	// the token is in a directory that is not closed, and the workspace root is the directory above it
	open := filepath.Join(f.dir, "keys")
	if err := os.Mkdir(open, 0o755); err != nil {
		t.Fatal(err)
	}
	tok := filepath.Join(open, "token")
	writeFile(t, tok, f.tokenValue+"\n", 0o600)
	f.write(t, `{"token":{"file":"`+tok+`","expires":"2099-01-01T00:00:00Z"},"acl":{"roots":["`+f.dir+`"],"sessions":["ses_abc"]},"writer":{"lock_dir":"@LOCKS@"}}`)
	out, code := check(t, f, nil, "--config", f.cfg)
	if code != 2 || !strings.Contains(out, "REFUSED  config floor (D200 (8)): acl.roots: root_holds_protected (token.file)") {
		t.Fatalf("exit %d:\n%s", code, out)
	}
	if strings.Contains(out, f.tokenValue) || strings.Contains(out, tok) {
		t.Errorf("a value in the output:\n%s", out)
	}
}

// Both ways round, through the check: the same two keys are named when the key moves into the root.
func TestCheckRefusesAKeyMovedIntoARootToo(t *testing.T) {
	f := newFixture(t)
	work := filepath.Join(f.dir, "work")
	if err := os.Mkdir(work, 0o755); err != nil {
		t.Fatal(err)
	}
	f.write(t, `{"token":{"file":"@TOKEN@","expires":"2099-01-01T00:00:00Z"},"acl":{"roots":["`+work+`"],"sessions":["ses_abc"]},"writer":{"lock_dir":"@LOCKS@"}}`)
	if _, code := check(t, f, nil, "--config", f.cfg); code != 0 {
		t.Fatalf("the clean one: exit %d", code)
	}
	moved := filepath.Join(work, "token")
	writeFile(t, moved, f.tokenValue+"\n", 0o600)
	f.write(t, `{"token":{"file":"`+moved+`","expires":"2099-01-01T00:00:00Z"},"acl":{"roots":["`+work+`"],"sessions":["ses_abc"]},"writer":{"lock_dir":"@LOCKS@"}}`)
	out, code := check(t, f, nil, "--config", f.cfg)
	if code != 2 || !strings.Contains(out, "acl.roots: root_holds_protected (token.file)") {
		t.Fatalf("exit %d:\n%s", code, out)
	}
}

// The start asks the same function: a loaded configuration with a violation yields the line, a clean one none.
func TestTheLoadedConfigurationAsksTheFloor(t *testing.T) {
	f := newFixture(t)
	work := filepath.Join(f.dir, "work")
	if err := os.Mkdir(work, 0o755); err != nil {
		t.Fatal(err)
	}
	moved := filepath.Join(work, "token")
	writeFile(t, moved, f.tokenValue+"\n", 0o600)
	f.write(t, `{"token":{"file":"`+moved+`"},"acl":{"roots":["`+work+`"]},"writer":{"lock_dir":"@LOCKS@"}}`)
	ld, err := loadEffective(serveFlags{config: f.cfg}, envFn(nil), uint32(os.Geteuid()), func() (string, error) { return f.dir, nil })
	if err != nil {
		t.Fatal(err)
	}
	vs := ld.floorViolations(func() (string, error) { return f.dir, nil })
	if len(vs) != 2 || vs[0] != "acl.roots: root_holds_protected (token.file)" || vs[1] != "acl.roots: root_is_protected (token.file (its directory))" {
		t.Errorf("%v", vs)
	}
	f.write(t, cleanConfig)
	ld, _ = loadEffective(serveFlags{config: f.cfg}, envFn(nil), uint32(os.Geteuid()), func() (string, error) { return f.dir, nil })
	if vs := ld.floorViolations(func() (string, error) { return f.dir, nil }); len(vs) != 0 {
		t.Errorf("a clean configuration: %v", vs)
	}
}

// The start of the daemon asks it: main.go names the function (the daemon itself is not started in a test).
func TestTheStartCallsTheSameFloorFunction(t *testing.T) {
	b, err := os.ReadFile("main.go")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), "cfgLoaded.floorViolations(") {
		t.Error("the start does not ask the floor")
	}
	c, _ := os.ReadFile("configcheck.go")
	if !strings.Contains(string(c), "ld.floorViolations(") {
		t.Error("config check does not ask the floor")
	}
}

// The operator's own file is held: a root over the directory that holds it is refused, naming the file's place.
func TestCheckRefusesARootOverTheOperatorsConfigFile(t *testing.T) {
	f := newFixture(t)
	f.write(t, `{"token":{"file":"@TOKEN@","expires":"2099-01-01T00:00:00Z"},"acl":{"roots":["@DIR@"],"sessions":["ses_abc"]},"writer":{"lock_dir":"@LOCKS@"}}`)
	out, code := check(t, f, nil, "--config", f.cfg)
	if code != 2 || !strings.Contains(out, "(the operator's config file)") {
		t.Fatalf("exit %d:\n%s", code, out)
	}
}
