package publish

import (
	"context"
	"os"
	"testing"
)

// FIX-W25 place 2 (D158): PUB-2 built no visibility client, so every project's switch needed the public yes, a private repository too. The Bridge now reads GET /repos/<org>/<repo> with the publish token and
// takes "private": true as private; anything else (public, an error, a shape it does not read, no token) is unknown, which is treated as public.
func visRig(t *testing.T) (*rig, *fakeGH) {
	t.Helper()
	r, f := prRig(t)
	sw := NewSwitches(r.reg, r.cfg.CredentialFile, false)
	if err := sw.SetOperator(true, Statement{}, "op"); err != nil {
		t.Fatal(err)
	}
	if err := sw.SetProject("proj", true, false, "op"); err != nil { // the project's switch is on, WITHOUT the public yes
		t.Fatal(err)
	}
	r.cfg.Switches = sw
	return r, f
}

func TestAPrivateRepositoryNeedsNoPublicYesAndAnythingElseDoes(t *testing.T) {
	for _, c := range []struct{ vis, want string }{
		{"", ""}, {"private", ""},
		{"public", WordPublicRepo}, {"404", WordPublicRepo}, {"500", WordPublicRepo}, {"badjson", WordPublicRepo}, {"missing", WordPublicRepo},
	} {
		t.Run("vis_"+c.vis, func(t *testing.T) {
			r, f := visRig(t)
			f.vis = c.vis
			commit(t, r.agent, "f1.txt", "1\n")
			_, err := r.pub.Publish(context.Background(), r.req())
			got := ""
			if err != nil {
				got = err.Word
			}
			if got != c.want {
				t.Errorf("answer %q, want %q", got, c.want)
			}
			if rd := r.pub.Ready(context.Background(), r.req()); (rd == nil) != (c.want == "") {
				t.Errorf("Ready says %v for %q", rd, c.vis)
			}
			f.only(t)
		})
	}
}

func TestTheVisibilityIsReadFreshByAPublicationAndKeptAMinuteForReadiness(t *testing.T) {
	r, f := visRig(t)
	for i := 0; i < 3; i++ {
		if e := r.pub.Ready(context.Background(), r.req()); e != nil {
			t.Fatalf("ready %d: %v", i, e)
		}
	}
	if n := f.count("GET /repos/org/repo?"); n != 1 {
		t.Errorf("three readiness checks read the repository %d times, want 1", n)
	}
	f.vis = "public" // turned public meanwhile: the next PUBLICATION must see it, whatever readiness remembers
	commit(t, r.agent, "f1.txt", "1\n")
	if _, err := r.pub.Publish(context.Background(), r.req()); err == nil || err.Word != WordPublicRepo {
		t.Errorf("a repository turned public: %v", err)
	}
}

func TestNoTokenMeansNotSetUpAndNotAPublicRepository(t *testing.T) {
	r, f := visRig(t)
	if err := osRemove(r.cfg.CredentialFile); err != nil {
		t.Fatal(err)
	}
	if e := r.pub.Ready(context.Background(), r.req()); e == nil || e.Word != WordNoCredential {
		t.Errorf("no token file: %v", e)
	}
	if n := f.count("GET /repos/org/repo?"); n != 0 {
		t.Errorf("the repository was read %d times with no token", n)
	}
}

func osRemove(p string) error { return os.Remove(p) }
