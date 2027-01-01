package main

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

// CI-TIME (#3079): a program is built once in a run of the tests, whoever asks and wherever it is asked to be put; what is put there is the build, runnable, and the build does not depend on the
// test that asked first.
func TestAStaticProgramIsBuiltOnceAndCopiedToEveryPlaceThatAsks(t *testing.T) {
	pkg := "github.com/nevzatcirak/cirak/cmd/cirak-egress-proxy"
	a, b := filepath.Join(t.TempDir(), "one"), filepath.Join(t.TempDir(), "two")
	staticBuilds.Lock()
	before := staticBuilds.count
	staticBuilds.Unlock()
	goStatic(t, a, pkg)
	goStatic(t, b, pkg)
	staticBuilds.Lock()
	ran := staticBuilds.count - before
	staticBuilds.Unlock()
	if ran > 1 {
		t.Errorf("the program was built %d times for two asks", ran)
	}
	ba, err := os.ReadFile(a)
	if err != nil {
		t.Fatal(err)
	}
	bb, err := os.ReadFile(b)
	if err != nil {
		t.Fatal(err)
	}
	if len(ba) == 0 || !bytes.Equal(ba, bb) {
		t.Errorf("the two copies differ or are empty (%d, %d bytes)", len(ba), len(bb))
	}
	for _, p := range []string{a, b} {
		if fi, err := os.Stat(p); err != nil || fi.Mode().Perm()&0o111 == 0 {
			t.Errorf("%s is not executable: %v", p, err)
		}
	}
	// another program is another build, and the two copies are separate files (a test that changes its copy changes nobody else's)
	c := filepath.Join(t.TempDir(), "three")
	goStatic(t, c, "github.com/nevzatcirak/cirak/cmd/cirak-ws-run")
	if bc, err := os.ReadFile(c); err != nil || bytes.Equal(bc, ba) {
		t.Errorf("the second program is the first one's bytes (%v)", err)
	}
	if err := os.WriteFile(a, []byte("changed"), 0o755); err != nil {
		t.Fatal(err)
	}
	if bb2, _ := os.ReadFile(b); !bytes.Equal(bb2, bb) {
		t.Error("changing one copy changed another")
	}
	staticBuilds.Lock()
	dir := staticBuilds.dir
	staticBuilds.Unlock()
	if dir == "" || filepath.Dir(staticBuilds.done[pkg]) != dir {
		t.Errorf("the build is not in the run's own directory %q", dir)
	}
}
