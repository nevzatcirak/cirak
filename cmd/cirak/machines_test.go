package main

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/hex"
	"log"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nevzatcirak/cirak/internal/config"
)

// ADR-042 M1.1 (task #2240): the Bridge's two keys. Off by default; a bad value refuses; the listener is loopback only; a read-only process opens none.

func machinesEnv(m map[string]string) func(string) string {
	return func(k string) string { return m[k] }
}

func machinesRegistry(t *testing.T, mode os.FileMode) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	pub, _, _ := ed25519.GenerateKey(rand.Reader)
	f := filepath.Join(dir, "machines.json")
	if err := os.WriteFile(f, []byte(`{"machines":[{"id":"m-1","public_key":"`+hex.EncodeToString(pub)+`"}]}`), mode); err != nil {
		t.Fatal(err)
	}
	return f
}

func TestMachinesUnsetChangesNothing(t *testing.T) {
	env := machinesEnv(nil)
	if reg, key, msg := machinesCheck(env); reg != nil || key != "" || msg != "" {
		t.Fatalf("%v %q %q", reg, key, msg)
	}
	h, err := openMachineHub(env, false)
	if h != nil || err != nil {
		t.Fatalf("a hub was opened with nothing set: %v %v", h, err)
	}
	var out bytes.Buffer
	rep := &report{out: &out}
	checkMachines(rep, env, 0)
	if out.Len() != 0 || rep.refused != 0 {
		t.Fatalf("the check wrote %q", out.String())
	}
	(*machineHub)(nil).Close() // safe on nil
}

func TestMachinesCheckRefusesWhatIsNotLoopbackAndHalfSetKeys(t *testing.T) {
	good := machinesRegistry(t, 0o600)
	for name, env := range map[string]map[string]string{
		"wildcard":          {envMachinesListen: "0.0.0.0:9443", envMachinesRegistry: good},
		"all v6":            {envMachinesListen: "[::]:9443", envMachinesRegistry: good},
		"a name":            {envMachinesListen: "localhost:9443", envMachinesRegistry: good},
		"a private address": {envMachinesListen: "10.0.0.5:9443", envMachinesRegistry: good},
		"no port":           {envMachinesListen: "127.0.0.1", envMachinesRegistry: good},
		"no registry":       {envMachinesListen: "127.0.0.1:0"},
		"no listener":       {envMachinesRegistry: good},
		"a missing file":    {envMachinesListen: "127.0.0.1:0", envMachinesRegistry: filepath.Join(t.TempDir(), "none.json")},
		"a readable file":   {envMachinesListen: "127.0.0.1:0", envMachinesRegistry: machinesRegistry(t, 0o644)},
	} {
		if _, key, msg := machinesCheck(machinesEnv(env)); msg == "" || !strings.HasPrefix(key, "machines.") {
			t.Errorf("%s: accepted (%q %q)", name, key, msg)
		}
		if h, err := openMachineHub(machinesEnv(env), false); err == nil {
			h.Close()
			t.Errorf("%s: a hub was opened", name)
		}
		var out bytes.Buffer
		rep := &report{out: &out}
		checkMachines(rep, machinesEnv(env), os.Geteuid())
		if rep.refused != 1 {
			t.Errorf("%s: the check did not refuse: %q", name, out.String())
		}
	}
}

func TestMachinesHubListensOnLoopbackOnlyAndNotInAReadOnlyProcess(t *testing.T) {
	env := machinesEnv(map[string]string{envMachinesListen: "127.0.0.1:0", envMachinesRegistry: machinesRegistry(t, 0o600)})
	var logbuf bytes.Buffer
	log.SetOutput(&logbuf)
	defer log.SetOutput(os.Stderr)
	if h, err := openMachineHub(env, true); h != nil || err != nil {
		t.Fatalf("a read-only process opened a listener: %v %v", h, err)
	}
	// a read-only start says what `cirak config check` refuses (review #2248 P3-12)
	bad := machinesEnv(map[string]string{envMachinesListen: "0.0.0.0:9443", envMachinesRegistry: machinesRegistry(t, 0o600)})
	logbuf.Reset()
	if h, err := openMachineHub(bad, true); h != nil || err != nil || !strings.Contains(logbuf.String(), "machines.listen") || !strings.Contains(logbuf.String(), "loopback") {
		t.Fatalf("a read-only start with a bad listener: %v %v log=%q", h, err, logbuf.String())
	}
	h, err := openMachineHub(env, false)
	if err != nil || h == nil {
		t.Fatalf("%v", err)
	}
	h.Close()
	var out bytes.Buffer
	rep := &report{out: &out}
	checkMachines(rep, env, os.Geteuid())
	if rep.refused != 0 || !strings.Contains(out.String(), "machines") {
		t.Fatalf("the check: %q", out.String())
	}
	_ = net.IPv4zero
}

func TestMachinesProviderKeyStaysRefusedByTheParser(t *testing.T) {
	if _, err := config.Parse([]byte(`{"machines":{"provider":"host"}}`)); err == nil {
		t.Fatal("machines.provider is a key: D159 says a joined machine runs only containers")
	}
	if _, err := config.Parse([]byte(`{"machines":{"listen":"127.0.0.1:9443","registry_file":"/etc/cirak/machines.json"}}`)); err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{"machines.listen", "machines.registry_file"} {
		got, ok := config.Lookup(k)
		if !ok || !got.Guarded {
			t.Errorf("%s: %v %v", k, got, ok)
		}
	}
}
