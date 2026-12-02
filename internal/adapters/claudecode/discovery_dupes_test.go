package claudecode

import (
	"fmt"
	"testing"
)

// R784-FIX-1 (#785 P2, #786 P2-1): the List duplicate check covers EVERY project name but the admitted one, in one linear
// pass, so a uuid stored under an admitted name and under a name that failed is not listed (Resolve refuses it too).

func listUUIDs(t *testing.T, d *Discovery) map[string]bool {
	t.Helper()
	got, err := d.List(t.Context())
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	m := map[string]bool{}
	for _, a := range got {
		m[a.UUID] = true
	}
	return m
}

func TestDiscoveryListRefusesAUUIDAlsoUnderACandidateThatFailed(t *testing.T) {
	proj := dHome + "/.claude/projects/"
	cases := map[string]func(f *fakeTree) *Discovery{
		"a colliding candidate": func(f *fakeTree) *Discovery {
			f.dir(dRoot + "/a-b").dir(dRoot + "/a/b")
			f.file(proj + encodeName(dRoot+"/a-b") + "/" + dUUID1 + ".jsonl")
			return newDisc(f)
		},
		"a candidate that resolves outside every root": func(f *fakeTree) *Discovery {
			f.dir("/srv/app-x")
			f.file(proj + encodeName("/srv/app-x") + "/" + dUUID1 + ".jsonl")
			return newDisc(f)
		},
		"a candidate over its sub-budget": func(f *fakeTree) *Discovery {
			f.dir(dRoot + "/big/deep")
			for i := 0; i < 40; i++ {
				f.dir(fmt.Sprintf("%s/big/pad%02d", dRoot, i))
			}
			f.file(proj + encodeName(dRoot+"/big/deep") + "/" + dUUID1 + ".jsonl")
			d := newDisc(f)
			d.Limits = DiscoveryLimits{PerName: 40}
			return d
		},
		"a candidate with a non-ASCII entry in its walk": func(f *fakeTree) *Discovery {
			f.dir(dRoot + "/n/m").dir(dRoot + "/n/é")
			f.file(proj + encodeName(dRoot+"/n/m") + "/" + dUUID1 + ".jsonl")
			return newDisc(f)
		},
		"an unrelated name": func(f *fakeTree) *Discovery {
			f.file(proj + "-tmp-elsewhere/" + dUUID1 + ".jsonl")
			return newDisc(f)
		},
	}
	for name, build := range cases {
		t.Run(name, func(t *testing.T) {
			f := world(t, map[string]string{dUUID1: dRoot + "/sub", dUUID2: dRoot + "/sub"}, dRoot+"/sub")
			d := build(f)
			got := listUUIDs(t, d)
			if got[dUUID1] {
				t.Errorf("List admits a uuid that also sits under a failed name")
			}
			if !got[dUUID2] {
				t.Errorf("List dropped an unrelated session")
			}
			notAdmitted(t, d, dUUID1, "Resolve refuses the same uuid")
		})
	}
}

// ADR-021 A1 3.3 item 1 / 7 S3: 5001 unrelated names do not disable the feature, at the DEFAULT limits (Entries not overridden).
func TestDiscoveryListWithSixtySessionsAndManyUnrelatedNamesStaysWithinTheDefaultBudget(t *testing.T) {
	sessions := map[string]string{}
	var dirs []string
	for i := 0; i < 60; i++ {
		u := fmt.Sprintf("%08d-1111-4111-8111-111111111111", i)
		d := fmt.Sprintf("%s/s%02d", dRoot, i)
		sessions[u] = d
		dirs = append(dirs, d)
	}
	f := world(t, sessions, dirs...)
	for i := 0; i < 5001; i++ {
		f.dir(fmt.Sprintf("%s/.claude/projects/-other-project-%05d", dHome, i))
	}
	d := newDisc(f)
	if d.Limits != (DiscoveryLimits{}) {
		t.Fatal("the test must run at the default limits")
	}
	got, err := d.List(t.Context())
	if err != nil {
		t.Fatalf("List at the default limits: %v", err)
	}
	if len(got) != 60 {
		t.Fatalf("List = %d sessions, want 60", len(got))
	}
}

// #786 P3-3: a collision stops the walk at once. After the second directory is found nothing more of the name is read.
func TestDiscoveryStopsReadingAtTheFirstCollision(t *testing.T) {
	// the name -srv-app-a-b-c: /srv/app/a/b-c is found first, /srv/app/a/b/c collides, /srv/app/a-b must never be read
	f := world(t, map[string]string{dUUID1: dRoot + "/a/b-c"}, dRoot+"/a/b-c", dRoot+"/a/b/c", dRoot+"/a-b/c")
	d := newDisc(f)
	notAdmitted(t, d, dUUID1, "a collision")
	for _, p := range []string{dRoot + "/a-b"} {
		if n := f.reads[p]; n != 0 {
			t.Errorf("%s was read %d time(s) after the collision was known", p, n)
		}
	}
}
