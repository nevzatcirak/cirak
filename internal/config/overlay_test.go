package config

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// SETTINGS-S1 (3/3): the overlay file, the change record, the put-back. Fake trees only.
var t0 = time.Date(2026, 12, 30, 10, 0, 0, 0, time.UTC)

func settingsDir(t *testing.T) string {
	d := filepath.Join(t.TempDir(), "settings")
	return d
}

func rd(t *testing.T, p string) string {
	b, err := os.ReadFile(p)
	if err != nil {
		return "<absent>"
	}
	return string(b)
}

func TestAChangeKeepsThePreviousOverlayAndARecordAndThePutBackRestoresThem(t *testing.T) {
	d := settingsDir(t)
	one, two := `{"server":{"read_only":true}}`, `{"server":{"read_only":false}}`
	if err := ApplyOverlay(d, []byte(one), nil, "owner", t0, 5*time.Minute); err != nil {
		t.Fatal(err)
	}
	if fi, err := os.Stat(filepath.Join(d, OverlayName)); err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("the overlay: %v %v", fi, err)
	}
	if fi, _ := os.Stat(d); fi.Mode().Perm() != 0o700 {
		t.Errorf("the dir: %v", fi.Mode())
	}
	p, _ := ReadPending(d)
	if p == nil || p.HadPrev || p.Who != "owner" || p.Deadline != "2026-12-30T10:05:00Z" {
		t.Fatalf("pending: %+v", p)
	}
	if err := ApplyOverlay(d, []byte(two), nil, "owner", t0, time.Minute); !errors.Is(err, ErrChangePending) {
		t.Errorf("a second change while one is pending: %v", err)
	}
	if err := KeepOverlay(d); err != nil {
		t.Fatal(err)
	}
	if err := ApplyOverlay(d, []byte(two), nil, "owner", t0, 5*time.Minute); err != nil {
		t.Fatal(err)
	}
	if rd(t, filepath.Join(d, OverlayPrev)) != one || rd(t, filepath.Join(d, OverlayName)) != two {
		t.Fatalf("prev %q now %q", rd(t, filepath.Join(d, OverlayPrev)), rd(t, filepath.Join(d, OverlayName)))
	}
	if ok, err := PutBack(d); !ok || err != nil {
		t.Fatalf("put back: %v %v", ok, err)
	}
	if rd(t, filepath.Join(d, OverlayName)) != one {
		t.Errorf("not put back: %q", rd(t, filepath.Join(d, OverlayName)))
	}
	if p, _ := ReadPending(d); p != nil {
		t.Error("the record stays")
	}
	if ok, _ := PutBack(d); ok {
		t.Error("a second put-back did something")
	}
}

func TestPutBackOfTheFirstOverlayLeavesNone(t *testing.T) {
	d := settingsDir(t)
	if err := ApplyOverlay(d, []byte(`{"server":{"read_only":true}}`), nil, "o", t0, time.Minute); err != nil {
		t.Fatal(err)
	}
	if ok, err := PutBack(d); !ok || err != nil {
		t.Fatal(ok, err)
	}
	if _, err := os.Stat(filepath.Join(d, OverlayName)); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the first overlay stays: %v", err)
	}
	f, err := ReadOverlay(d, uint32(os.Geteuid()))
	if f != nil || err != nil {
		t.Errorf("%v %v", f, err)
	}
}

func TestAnOverlayThatMayNotBeWrittenIsRefusedBeforeAnythingIsWritten(t *testing.T) {
	d := settingsDir(t)
	for name, body := range map[string]string{
		"a key the console may not change": `{"console":{"login_allow_private_issuer":true}}`,
		"the settings dir itself":          `{"settings":{"dir":"/tmp/x"}}`,
		"an unknown key":                   `{"surprise":1}`,
		"not json":                         `{`,
	} {
		if err := ApplyOverlay(d, []byte(body), nil, "o", t0, time.Minute); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	if err := ApplyOverlay(d, []byte(`{"server":{"read_only":true}}`), []string{"server.read_only"}, "o", t0, time.Minute); err == nil || !strings.Contains(err.Error(), "server.read_only") || strings.Contains(err.Error(), "true") {
		t.Errorf("a locked key: %v", err)
	}
	if _, err := os.Stat(d); err == nil {
		t.Error("the directory was made for a refused change")
	}
}

func TestTheSettingsDirMustBeClosed(t *testing.T) {
	d := settingsDir(t)
	if err := os.MkdirAll(d, 0o755); err != nil {
		t.Fatal(err)
	}
	os.Chmod(d, 0o755)
	if err := ApplyOverlay(d, []byte(`{"server":{"read_only":true}}`), nil, "o", t0, time.Minute); err == nil {
		t.Error("an open directory was used")
	}
	if err := ApplyOverlay("relative/dir", []byte(`{"server":{"read_only":true}}`), nil, "o", t0, time.Minute); err == nil {
		t.Error("a relative directory was used")
	}
}

func TestResolveRefusesALockedKeyInTheOverlayFromTheFileOrTheEnvironment(t *testing.T) {
	ov, _ := Parse([]byte(`{"server":{"read_only":true}}`))
	file, _ := Parse([]byte(`{"console":{"locked_keys":["server.read_only"]}}`))
	_, err := Resolve(Input{Env: func(string) string { return "" }, File: file, Overlay: ov})
	if err == nil || !strings.Contains(err.Error(), "server.read_only") {
		t.Errorf("file: %v", err)
	}
	_, err = Resolve(Input{Env: func(n string) string {
		if n == "CIRAK_CONSOLE_LOCKED_KEYS" {
			return "x.y,server.read_only"
		}
		return ""
	}, Overlay: ov})
	if err == nil {
		t.Error("environment: accepted")
	}
	if _, err := Resolve(Input{Env: func(string) string { return "" }, Overlay: ov}); err != nil {
		t.Errorf("not locked: %v", err)
	}
}

func TestAnOverlayThatIsNotPrivateIsNotRead(t *testing.T) {
	d := settingsDir(t)
	if err := ApplyOverlay(d, []byte(`{"server":{"read_only":true}}`), nil, "o", t0, time.Minute); err != nil {
		t.Fatal(err)
	}
	if f, err := ReadOverlay(d, uint32(os.Geteuid())); err != nil || !f.Has("server.read_only") {
		t.Fatalf("%v %v", f, err)
	}
	os.Chmod(filepath.Join(d, OverlayName), 0o644)
	if _, err := ReadOverlay(d, uint32(os.Geteuid())); err == nil {
		t.Error("a 0644 overlay was read")
	}
}

func TestTheSettingsDirIsHeldByTheFloor(t *testing.T) {
	tr := newFakeTree(t)
	tr.set("settings.dir", tr.mk("st/settings", 0o700)).set("acl.roots", filepath.Join(tr.base, "st"))
	if vs := tr.check("", ""); !find(vs, "acl.roots", "settings.dir", FloorRootHoldsProtected) {
		t.Errorf("%v", vs)
	}
}
