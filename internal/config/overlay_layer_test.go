package config

import (
	"strings"
	"testing"
)

func ovFile(vals map[string]Value) *File { return &File{Values: vals} }

func ovIn(file, overlay *File, env map[string]string) Input {
	return Input{Env: func(n string) string { return env[n] }, File: file, Overlay: overlay}
}

// SETTINGS-S1 (D202, DQ-SETTINGS-2): flag > environment > overlay > operator's file > default, per key; the source is named "overlay".
func TestTheOverlayWinsOverTheFileAndLosesToTheEnvironmentAndTheFlag(t *testing.T) {
	file := ovFile(map[string]Value{"server.listen": {Str: "127.0.0.1:1111"}})
	ov := ovFile(map[string]Value{"server.listen": {Str: "127.0.0.1:2222"}, "server.read_only": {Bool: true}})
	res, err := Resolve(ovIn(file, ov, nil))
	if err != nil {
		t.Fatal(err)
	}
	if res.Get("CIRAK_LISTEN") != "127.0.0.1:2222" || res.Source["server.listen"] != FromOverlay || res.Source["server.read_only"] != FromOverlay || res.Get("CIRAK_READ_ONLY") != "1" {
		t.Errorf("overlay: %q %v %v", res.Get("CIRAK_LISTEN"), res.Source["server.listen"], res.Source["server.read_only"])
	}
	if FromOverlay != "overlay" {
		t.Errorf("the source is named %q", FromOverlay)
	}
	// the file alone, the overlay alone, none
	if r, _ := Resolve(ovIn(file, nil, nil)); r.Source["server.listen"] != FromFile || r.Get("CIRAK_LISTEN") != "127.0.0.1:1111" {
		t.Errorf("file: %v", r.Source["server.listen"])
	}
	if r, _ := Resolve(ovIn(nil, ov, nil)); r.Source["server.listen"] != FromOverlay {
		t.Errorf("overlay only: %v", r.Source["server.listen"])
	}
	if r, _ := Resolve(ovIn(nil, nil, nil)); r.Source["server.listen"] != FromDefault {
		t.Errorf("default: %v", r.Source["server.listen"])
	}
	// the flag outranks the overlay
	in := ovIn(file, ov, nil)
	in.Flags = map[string]string{"server.listen": "127.0.0.1:3333"}
	if r, _ := Resolve(in); r.Source["server.listen"] != FromFlag || r.Get("CIRAK_LISTEN") != "127.0.0.1:3333" {
		t.Errorf("flag: %v", r.Source["server.listen"])
	}
	// and so does the environment, when it says the same (a warning, as with the file)
	r, err := Resolve(ovIn(file, ov, map[string]string{"CIRAK_LISTEN": "127.0.0.1:2222"}))
	if err != nil || r.Source["server.listen"] != FromEnv || len(r.Warnings) == 0 {
		t.Errorf("env equal: %v %v %v", err, r.Source["server.listen"], r.Warnings)
	}
}

// An environment value that differs from the overlay's is a start refusal, as it is against the file (section 4): a key a drop-in pins cannot be changed by a file the Bridge merges.
func TestAnEnvironmentThatDiffersFromTheOverlayRefusesTheStartNamingTheKeyAndNoValue(t *testing.T) {
	ov := ovFile(map[string]Value{"server.listen": {Str: "127.0.0.1:2222"}})
	_, err := Resolve(ovIn(nil, ov, map[string]string{"CIRAK_LISTEN": "127.0.0.1:9999"}))
	if err == nil || !strings.Contains(err.Error(), "server.listen") || !strings.Contains(err.Error(), "overlay") || strings.Contains(err.Error(), "2222") || strings.Contains(err.Error(), "9999") {
		t.Errorf("the refusal: %v", err)
	}
}

// The overlay may carry only the keys of the closed list: a key that is not a key, and the one key the console never changes, are refusals naming the key.
func TestTheOverlayMayCarryOnlyTheKeysTheConsoleMayChange(t *testing.T) {
	for _, key := range []string{"console.login_allow_private_issuer", "no.such.key"} {
		ov := ovFile(map[string]Value{key: {Bool: true}})
		_, err := Resolve(ovIn(nil, ov, nil))
		if err == nil || !strings.Contains(err.Error(), key) {
			t.Errorf("%s: %v", key, err)
		}
	}
	if err := CheckOverlay(ovFile(map[string]Value{"server.read_only": {Bool: true}})); err != nil {
		t.Errorf("a key of the list: %v", err)
	}
	if err := CheckOverlay(nil); err != nil {
		t.Errorf("no overlay: %v", err)
	}
}

func TestPrintEffectiveNamesTheOverlayAsTheSource(t *testing.T) {
	ov := ovFile(map[string]Value{"server.read_only": {Bool: true}})
	res, err := Resolve(ovIn(nil, ov, nil))
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, e := range res.Describe() {
		if e.Key == "server.read_only" {
			found = e.Source == "overlay" && e.Value == "1"
		}
	}
	if !found {
		t.Error("print-effective does not name the overlay")
	}
}
