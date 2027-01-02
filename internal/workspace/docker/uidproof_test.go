package docker

import (
	"context"
	"strings"
	"testing"

	"github.com/nevzatcirak/cirak/internal/workspace"
)

// D256 (TRIAL-FIX-8): a uid map the operator stated is proved by the first workspace that starts: the container's user makes a file in /work, and the host file's owner must be the uid the map says.

func proofRig(t *testing.T, uid uint32, none, stated bool) *rig {
	t.Helper()
	return newRig(t, func(c *Config) {
		c.UIDMapStated = stated
		if f, ok := c.FS.(*fakeFS); ok && !none {
			f.proof = &FileInfo{Mode: 0o644, UID: uid}
		}
	})
}

func proofRemoved(r *rig) (n int) {
	for _, p := range r.fs.removed {
		if strings.Contains(p, "/work/.cirak-uid-proof-") {
			n++
		}
	}
	return n
}

func TestAStatedUIDMapIsProvedByTheFirstWorkspaceThatStartsAndNotAgain(t *testing.T) {
	r := proofRig(t, tCont, false, true)
	ctx := context.Background()
	if _, err := r.p.Create(ctx, spec); err != nil {
		t.Fatal(err)
	}
	if err := r.p.Start(ctx, wsA); err != nil {
		t.Fatalf("the first start: %v", err)
	}
	if proofRemoved(r) != 1 {
		t.Errorf("the proof file was not taken away: %v", r.fs.removed)
	}
	if err := r.p.Stop(ctx, wsA); err != nil {
		t.Fatal(err)
	}
	if err := r.p.Start(ctx, wsA); err != nil {
		t.Fatalf("the second start: %v", err)
	}
	if proofRemoved(r) != 1 {
		t.Errorf("the proof was made again after it passed: %v", r.fs.removed)
	}
}

func TestAStatedUIDMapThatIsNotTheDaemonsRefusesTheStartAndStopsTheWorkspace(t *testing.T) {
	for name, c := range map[string]struct {
		uid  uint32
		none bool
	}{"another owner": {tCont + 1, false}, "the bridge's own": {1000, false}, "root": {0, false}, "no file": {0, true}} {
		r := proofRig(t, c.uid, c.none, true)
		ctx := context.Background()
		if _, err := r.p.Create(ctx, spec); err != nil {
			t.Fatal(err)
		}
		wantErr(t, r.p.Start(ctx, wsA), workspace.CodeUpstream, workspace.ReasonUIDMap)
		if r.d.Running(ContainerName(wsA)) {
			t.Errorf("%s: the container still runs after the refusal", name)
		}
		if !c.none && proofRemoved(r) != 1 {
			t.Errorf("%s: the proof file was left: %v", name, r.fs.removed)
		}
	}
}

func TestAMapReadFromTheDaemonIsNotProvedAgain(t *testing.T) {
	r := proofRig(t, tCont+1, false, false) // the host's way: the map is the daemon's own, nothing is stated
	ctx := context.Background()
	if _, err := r.p.Create(ctx, spec); err != nil {
		t.Fatal(err)
	}
	if err := r.p.Start(ctx, wsA); err != nil {
		t.Fatalf("start: %v", err)
	}
	if proofRemoved(r) != 0 {
		t.Errorf("a proof was made where no map was stated: %v", r.fs.removed)
	}
}

func TestAStatedUIDMapIsJudgedWithTheRulesOfTheBridge(t *testing.T) {
	ok := "0 1005 1;1 100000 65536"
	if src, err := StatedUIDMap(ok, 1005); err != nil {
		t.Fatal(err)
	} else if m, _ := src("", 0); len(m) != 2 || m[1] != (IDRange{1, 100000, 65536}) {
		t.Errorf("the ranges: %v", m)
	}
	for name, s := range map[string]string{
		"empty":               "",
		"a word":              "0 1005 x",
		"two fields":          "0 1005",
		"four fields":         "0 1005 1 9",
		"an empty range":      "0 1005 0",
		"past 2^32":           "0 1005 1;1 4294967295 2",
		"a sign":              "0 +1005 1",
		"a leading zero":      "0 01005 1",
		"no id 0 to the user": "1 100000 65536",
		"id 0 to another":     "0 1006 1;1 100000 65536",
	} {
		if _, err := StatedUIDMap(s, 1005); err == nil {
			t.Errorf("%s: %q was taken", name, s)
		}
	}
	lines := strings.Repeat("1 100000 1;", 341) + "0 1005 1"
	if _, err := StatedUIDMap(lines, 1005); err == nil {
		t.Error("more than 340 lines were taken")
	}
}
