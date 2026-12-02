package claudecode

import (
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"
)

func admitOK(t *testing.T, d *Discovery, uuid, wantDir string) Admitted {
	t.Helper()
	a, err := d.Resolve(t.Context(), uuid)
	if err != nil {
		t.Fatalf("Resolve(%s): %v", uuid, err)
	}
	if a.Dir != wantDir || a.ID != SessionPrefix+uuid || a.UUID != uuid {
		t.Fatalf("admitted %+v, want dir %s", a, wantDir)
	}
	wantT := dHome + "/.claude/projects/" + encodeName(wantDir) + "/" + uuid + ".jsonl"
	if a.Transcript != wantT {
		t.Fatalf("transcript %q, want %q", a.Transcript, wantT)
	}
	return a
}

func TestDiscoveryAdmitsSessionsInSubdirectories(t *testing.T) {
	f := world(t, map[string]string{dUUID1: dRoot + "/sub", dUUID2: dRoot + "/a/b", dUUID3: dRoot},
		dRoot+"/sub", dRoot+"/a/b")
	d := newDisc(f)
	admitOK(t, d, dUUID1, dRoot+"/sub")
	admitOK(t, d, dUUID2, dRoot+"/a/b")
	admitOK(t, d, dUUID3, dRoot)
}

func TestDiscoveryRefusesANameThatResolvesOutsideEveryRoot(t *testing.T) {
	f := world(t, map[string]string{dUUID1: "/srv/app-x"}, "/srv/app-x", dRoot)
	notAdmitted(t, newDisc(f), dUUID1, "a lookalike outside the root")
}

func TestDiscoveryRefusesACollisionWithALookalikeOutsideTheRoot(t *testing.T) {
	// /srv/app/sub and /srv/app-sub both encode to -srv-app-sub: the name is refused, even though one member is inside.
	f := world(t, map[string]string{dUUID1: dRoot + "/sub"}, dRoot+"/sub", "/srv/app-sub")
	notAdmitted(t, newDisc(f), dUUID1, "cross-root collision")
}

func TestDiscoveryRefusesASameRootCollision(t *testing.T) {
	// /srv/app/a-b and /srv/app/a/b both encode to -srv-app-a-b under the SAME root.
	f := world(t, map[string]string{dUUID1: dRoot + "/a/b"}, dRoot+"/a-b", dRoot+"/a/b")
	notAdmitted(t, newDisc(f), dUUID1, "same-root collision")
}

func TestDiscoveryRefusesANameThatResolvesToNothing(t *testing.T) {
	f := world(t, map[string]string{dUUID1: dRoot + "/gone"}, dRoot)
	notAdmitted(t, newDisc(f), dUUID1, "deleted directory")
}

func TestDiscoveryAdmitsTheOneLookalikeThatRemainsWithItsOwnCwd(t *testing.T) {
	// ADR-021 A1 section 3.3 residual (c): the session was created in /srv/app/a/b, which was deleted; /srv/app/a-b encodes
	// the same, is the one member of D(N) and is admitted with its OWN directory.
	f := world(t, map[string]string{dUUID1: dRoot + "/a/b"}, dRoot+"/a-b")
	admitOKAlt(t, newDisc(f), dUUID1, dRoot+"/a-b", dRoot+"/a/b")
}

// admitOKAlt checks the directory and the transcript name taken from the stored session's encoding.
func admitOKAlt(t *testing.T, d *Discovery, uuid, wantDir, storedDir string) {
	t.Helper()
	a, err := d.Resolve(t.Context(), uuid)
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	if a.Dir != wantDir || a.Transcript != dHome+"/.claude/projects/"+encodeName(storedDir)+"/"+uuid+".jsonl" {
		t.Fatalf("admitted %+v", a)
	}
}

func TestDiscoveryRefusesANameOf200CharactersOrMore(t *testing.T) {
	long := dRoot + "/" + strings.Repeat("x", 220)
	f := world(t, map[string]string{dUUID1: long}, long)
	notAdmitted(t, newDisc(f), dUUID1, "a 200+ character name is not admitted by root")
	// 198 characters of name still resolve (199 is the last length).
	ok := dRoot + "/" + strings.Repeat("y", 150)
	f2 := world(t, map[string]string{dUUID2: ok}, ok)
	admitOK(t, newDisc(f2), dUUID2, ok)
}

func TestDiscoveryRefusesANonASCIIEntryMetInTheWalk(t *testing.T) {
	// ADR-021 A1 section 7 S3 row, as written: an entry with a non-ASCII byte in a directory the walk reads refuses the name.
	f := world(t, map[string]string{dUUID1: dRoot + "/sub"}, dRoot+"/sub", dRoot+"/caf\xc3\xa9")
	notAdmitted(t, newDisc(f), dUUID1, "a non-ASCII sibling in a directory of the walk")
	// the same walk without the entry admits
	f2 := world(t, map[string]string{dUUID1: dRoot + "/sub"}, dRoot+"/sub")
	admitOK(t, newDisc(f2), dUUID1, dRoot+"/sub")
}

func TestDiscoveryDoesNotAdmitByARootWithANonASCIIByte(t *testing.T) {
	root := "/srv/caf\xc3\xa9"
	f := world(t, map[string]string{dUUID1: root + "/sub"}, root+"/sub")
	d := newDisc(f)
	d.Roots = []string{root}
	notAdmitted(t, d, dUUID1, "a root with a non-ASCII byte")
}

func TestDiscoveryRefusesAUUIDUnderTwoProjectNames(t *testing.T) {
	f := world(t, map[string]string{dUUID1: dRoot + "/sub"}, dRoot+"/sub", dRoot+"/other")
	f.file(dHome + "/.claude/projects/" + encodeName(dRoot+"/other") + "/" + dUUID1 + ".jsonl")
	notAdmitted(t, newDisc(f), dUUID1, "a duplicate across candidates")
	// a duplicate under a name that is not even a candidate
	f2 := world(t, map[string]string{dUUID1: dRoot + "/sub"}, dRoot+"/sub")
	f2.file(dHome + "/.claude/projects/-tmp-elsewhere/" + dUUID1 + ".jsonl")
	notAdmitted(t, newDisc(f2), dUUID1, "a duplicate under a non-candidate name")
}

func TestDiscoveryRefusesSymlinksAtEveryLevelOfTheStore(t *testing.T) {
	cases := map[string]func(f *fakeTree){
		"~/.claude is a symlink": func(f *fakeTree) {
			f.remove(dHome + "/.claude")
			f.symlink(dHome + "/.claude")
		},
		"projects is a symlink": func(f *fakeTree) {
			f.remove(dHome + "/.claude/projects")
			f.symlink(dHome + "/.claude/projects")
		},
		"projects/N is a symlink": func(f *fakeTree) {
			p := dHome + "/.claude/projects/" + encodeName(dRoot+"/sub")
			delete(f.nodes, p+"/"+dUUID1+".jsonl")
			f.nodes[p].mode = 0o777 | 1<<27 // fs.ModeSymlink
		},
		"the jsonl is a symlink": func(f *fakeTree) {
			p := dHome + "/.claude/projects/" + encodeName(dRoot+"/sub") + "/" + dUUID1 + ".jsonl"
			f.nodes[p].mode = 0o777 | 1<<27
		},
	}
	for name, mut := range cases {
		f := world(t, map[string]string{dUUID1: dRoot + "/sub"}, dRoot+"/sub")
		mut(f)
		notAdmitted(t, newDisc(f), dUUID1, name)
	}
}

func TestDiscoveryDoesNotFollowASymlinkInTheWalk(t *testing.T) {
	// /srv/app/sub is a symlink to elsewhere: the walk lstats, never follows, and the symlink is not a member of D(N).
	f := world(t, map[string]string{dUUID1: dRoot + "/sub"}, dRoot)
	f.symlink(dRoot + "/sub")
	notAdmitted(t, newDisc(f), dUUID1, "a symlinked project directory")
}

func TestDiscoveryNeverOpensTheTranscript(t *testing.T) {
	f := world(t, map[string]string{dUUID1: dRoot + "/sub", dUUID2: dRoot}, dRoot+"/sub")
	d := newDisc(f)
	admitOK(t, d, dUUID1, dRoot+"/sub")
	if _, err := d.List(t.Context()); err != nil {
		t.Fatal(err)
	}
	if f.sawJSONL() {
		t.Fatalf("a transcript was opened: %v", f.opened)
	}
}

func TestDiscoveryDirectoriesAreReadOncePerCallAndNothingIsCachedAcrossCalls(t *testing.T) {
	f := world(t, map[string]string{dUUID1: dRoot + "/a/b", dUUID2: dRoot + "/a/c"}, dRoot+"/a/b", dRoot+"/a/c")
	d := newDisc(f)
	if _, err := d.List(t.Context()); err != nil {
		t.Fatal(err)
	}
	for p, n := range f.reads {
		if n > 1 {
			t.Errorf("%s was read %d times in one call", p, n)
		}
	}
	// no cross-call cache: a directory deleted between calls is not admitted from a stale answer
	admitOK(t, d, dUUID1, dRoot+"/a/b")
	f.remove(dRoot + "/a/b")
	notAdmitted(t, d, dUUID1, "a directory deleted between two calls")
}

func TestDiscoveryTotalBudgetFailsTheWholeCallClosed(t *testing.T) {
	// many candidate names, each with a deep resolution: the total entry budget is exceeded and the call fails explicitly.
	var dirs []string
	sessions := map[string]string{}
	for i := 0; i < 30; i++ {
		d := fmt.Sprintf("%s/n%02d/x", dRoot, i)
		dirs = append(dirs, d)
		sessions[fmt.Sprintf("%08d-0000-4000-8000-000000000000", i)] = d
	}
	f := world(t, sessions, dirs...)
	d := newDisc(f)
	d.Limits = DiscoveryLimits{Entries: 60, PerName: 1000}
	got, err := d.List(t.Context())
	if !errors.Is(err, ErrBudget) || len(got) != 0 {
		t.Fatalf("List = %d sessions, err %v: want no partial result and ErrBudget", len(got), err)
	}
	if _, err := d.Resolve(t.Context(), "00000007-0000-4000-8000-000000000000"); !errors.Is(err, ErrBudget) {
		t.Fatalf("Resolve under the same tiny budget: %v", err)
	}
}

func TestDiscoveryDeadlineFailsClosed(t *testing.T) {
	f := world(t, map[string]string{dUUID1: dRoot + "/sub"}, dRoot+"/sub")
	d := newDisc(f)
	now := time.Unix(1_800_000_100, 0)
	calls := 0
	d.Now = func() time.Time { calls++; now = now.Add(4 * time.Second); return now }
	d.Limits = DiscoveryLimits{Time: 10 * time.Second}
	if _, err := d.Resolve(t.Context(), dUUID1); !errors.Is(err, ErrBudget) {
		t.Fatalf("a call past 10 s: %v", err)
	}
}

func TestDiscoveryPerNameBudgetClosesOneNameAndTheOthersAreAdmitted(t *testing.T) {
	// a name whose walk is expensive is closed; the cheap names of the same call are admitted (#708 P3-5).
	f := world(t, map[string]string{dUUID1: dRoot + "/cheap", dUUID2: dRoot + "/big/deep"}, dRoot+"/cheap", dRoot+"/big/deep")
	for i := 0; i < 40; i++ {
		f.dir(fmt.Sprintf("%s/big/pad%02d", dRoot, i))
	}
	d := newDisc(f)
	d.Limits = DiscoveryLimits{PerName: 25}
	got, err := d.List(t.Context())
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if len(got) != 1 || got[0].UUID != dUUID1 {
		t.Fatalf("List = %+v, want only the cheap session", got)
	}
}

func TestDiscoveryCandidateCapAppliesAfterThePrefilter(t *testing.T) {
	f := world(t, map[string]string{dUUID1: dRoot + "/sub"}, dRoot+"/sub")
	for i := 0; i < 5001; i++ { // unrelated names: they must not disable the feature
		f.dir(fmt.Sprintf("%s/.claude/projects/-other-project-%05d", dHome, i))
	}
	d := newDisc(f)
	d.Limits = DiscoveryLimits{Entries: 1_000_000}
	admitOK(t, d, dUUID1, dRoot+"/sub")
	// 5001 candidates fail closed, explicitly
	g := world(t, nil, dRoot)
	for i := 0; i < 5001; i++ {
		g.dir(fmt.Sprintf("%s/.claude/projects/-srv-app-c%05d", dHome, i))
	}
	d2 := newDisc(g)
	d2.Limits = DiscoveryLimits{Entries: 1_000_000}
	if _, err := d2.List(t.Context()); !errors.Is(err, ErrBudget) {
		t.Fatalf("5001 candidates: %v", err)
	}
}

func TestDiscoveryListReportsTheAdmittedSet(t *testing.T) {
	f := world(t, map[string]string{dUUID1: dRoot + "/sub", dUUID2: dRoot + "/a/b", dUUID3: "/srv/app-x"}, dRoot+"/sub", dRoot+"/a/b", "/srv/app-x")
	got, err := newDisc(f).List(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 {
		t.Fatalf("List = %+v", got)
	}
	for _, a := range got {
		if a.MTime.IsZero() || a.Dir == "" || a.ID == "" {
			t.Errorf("incomplete entry %+v", a)
		}
	}
}

func TestDiscoveryLayoutDriftFailsClosed(t *testing.T) {
	f := newFakeTree() // no ~/.claude at all
	notAdmitted(t, newDisc(f), dUUID1, "no store")
	if got, err := newDisc(f).List(t.Context()); err == nil && len(got) != 0 {
		t.Fatalf("List without a store = %+v", got)
	}
}

func TestAdmittedRecheckRefusesAChangedComponentDeviceOrInode(t *testing.T) {
	f := world(t, map[string]string{dUUID1: dRoot + "/sub"}, dRoot+"/sub")
	a := admitOK(t, newDisc(f), dUUID1, dRoot+"/sub")
	if err := a.Recheck(f); err != nil {
		t.Fatalf("an unchanged chain: %v", err)
	}
	t.Run("directory replaced (new inode)", func(t *testing.T) {
		g := world(t, map[string]string{dUUID1: dRoot + "/sub"}, dRoot+"/sub")
		b := admitOK(t, newDisc(g), dUUID1, dRoot+"/sub")
		g.nodes[dRoot+"/sub"].ino += 7
		if err := b.Recheck(g); err == nil {
			t.Fatal("a replaced project directory passed the recheck")
		}
	})
	t.Run("transcript device changed", func(t *testing.T) {
		g := world(t, map[string]string{dUUID1: dRoot + "/sub"}, dRoot+"/sub")
		b := admitOK(t, newDisc(g), dUUID1, dRoot+"/sub")
		g.nodes[b.Transcript].dev += 1
		if err := b.Recheck(g); err == nil {
			t.Fatal("a changed device passed the recheck")
		}
	})
	t.Run("transcript inode changed", func(t *testing.T) {
		g := world(t, map[string]string{dUUID1: dRoot + "/sub"}, dRoot+"/sub")
		b := admitOK(t, newDisc(g), dUUID1, dRoot+"/sub")
		g.nodes[b.Transcript].ino += 1
		if err := b.Recheck(g); err == nil {
			t.Fatal("a changed inode passed the recheck")
		}
	})
	t.Run("a component became a symlink", func(t *testing.T) {
		g := world(t, map[string]string{dUUID1: dRoot + "/sub"}, dRoot+"/sub")
		b := admitOK(t, newDisc(g), dUUID1, dRoot+"/sub")
		g.nodes[dRoot].mode = 0o777 | 1<<27
		if err := b.Recheck(g); err == nil {
			t.Fatal("a symlinked component passed the recheck")
		}
	})
	t.Run("a component vanished", func(t *testing.T) {
		g := world(t, map[string]string{dUUID1: dRoot + "/sub"}, dRoot+"/sub")
		b := admitOK(t, newDisc(g), dUUID1, dRoot+"/sub")
		g.remove(b.Transcript)
		if err := b.Recheck(g); err == nil {
			t.Fatal("a vanished transcript passed the recheck")
		}
	})
}

func TestDiscoveryNeverDecodesTheDirectoryName(t *testing.T) {
	// the stored name encodes /srv/app/sub; a real directory /srv/app-sub-x does NOT encode to it, so decoding the name
	// ("-srv-app-sub" -> "/srv/app/sub") would be the wrong source of truth. Only the resolution of real directories counts.
	f := world(t, map[string]string{dUUID1: dRoot + "/sub"}) // the real directory does not exist at all
	notAdmitted(t, newDisc(f), dUUID1, "a name that only decodes to a path")
}
