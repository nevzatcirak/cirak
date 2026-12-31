package publish

import (
	"context"
	"fmt"
	"testing"
	"time"
)

// PUBLISH-WHY-EARLY (task #2775): Whys is every word the person's gate holds, run to its end, in the order a person can settle them; it is the gate that refuses (gate), so it cannot disagree with
// Ready or with a publication.

func whyWords(t *testing.T, r *rig, cacheOnly bool) ([]string, bool) {
	t.Helper()
	return r.pub.Whys(context.Background(), r.req(), cacheOnly)
}

func TestWhysIsEveryWordThatHoldsInTheOrderOfSettlingThem(t *testing.T) {
	r, f := visRig(t)
	sw := r.cfg.Switches.(*Switches)
	if err := sw.SetOperator(false, Statement{}, "op"); err != nil {
		t.Fatal(err)
	}
	if err := sw.SetProject("proj", false, false, "op"); err != nil {
		t.Fatal(err)
	}
	if err := osRemove(r.cfg.CredentialFile); err != nil {
		t.Fatal(err)
	}
	got, _ := whyWords(t, r, false)
	want := []string{WordNoCredential, WordOff, WordProjectOff}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("Whys %v, want %v", got, want)
	}
	if e := r.pub.Ready(context.Background(), r.req()); e == nil || e.Word != WordOff {
		t.Errorf("Ready refuses with %v: the refusal order of a publication is unchanged (off first)", e)
	}
	if n := f.count("GET /repos/org/repo?"); n != 0 {
		t.Errorf("GitHub was asked %d times while other words hold", n)
	}
}

func TestWhysAndReadyAndAPublicationAgreeInEveryState(t *testing.T) {
	for _, op := range []bool{false, true} {
		for _, pr := range []bool{false, true} {
			for _, pub := range []bool{false, true} {
				for _, cred := range []bool{false, true} {
					for _, vis := range []string{"private", "public"} {
						t.Run(fmt.Sprintf("op=%v,proj=%v,publicOK=%v,cred=%v,%s", op, pr, pub, cred, vis), func(t *testing.T) {
							r, f := visRig(t)
							f.vis = vis
							sw := r.cfg.Switches.(*Switches)
							if err := sw.SetOperator(op, Statement{}, "op"); err != nil {
								t.Fatal(err)
							}
							if err := sw.SetProject("proj", pr, pub, "op"); err != nil {
								t.Fatal(err)
							}
							if !cred {
								if err := osRemove(r.cfg.CredentialFile); err != nil {
									t.Fatal(err)
								}
							}
							words, _ := whyWords(t, r, false)
							rd := r.pub.Ready(context.Background(), r.req())
							if (rd == nil) != (len(words) == 0) {
								t.Fatalf("Ready %v but Whys %v", rd, words)
							}
							if rd != nil {
								in := false
								for _, w := range words {
									in = in || w == rd.Word
								}
								if !in {
									t.Errorf("Ready's word %q is not in Whys %v", rd.Word, words)
								}
							}
						})
					}
				}
			}
		}
	}
}

func TestWhysNeverAsksGitHubWhenAskedFromTheCacheAndSaysItIsUnsure(t *testing.T) {
	r, f := visRig(t)
	words, unsure := whyWords(t, r, true)
	if len(words) != 0 || !unsure {
		t.Fatalf("nothing known yet: %v unsure=%v", words, unsure)
	}
	if n := f.count("GET /repos/org/repo?"); n != 0 {
		t.Fatalf("the cache-only question asked GitHub %d times", n)
	}
	if words, _ := whyWords(t, r, false); len(words) != 0 { // this one asks, and learns "private"
		t.Fatalf("a private repository: %v", words)
	}
	if words, unsure := whyWords(t, r, true); len(words) != 0 || unsure {
		t.Errorf("after it was learned: %v unsure=%v", words, unsure)
	}
	if n := f.count("GET /repos/org/repo?"); n != 1 {
		t.Errorf("GitHub was asked %d times, want 1", n)
	}
}

func TestWhysAsksGitHubNeverWhileAnotherWordHoldsAndSaysTheGuard(t *testing.T) {
	r, f := visRig(t)
	sw := r.cfg.Switches.(*Switches)
	if err := sw.SetOperator(false, Statement{}, "op"); err != nil {
		t.Fatal(err)
	}
	if err := sw.SetProject("proj", false, false, "op"); err != nil {
		t.Fatal(err)
	}
	f.vis = "public" // a public repository without the yes: it would be a word too, but only once the others are settled
	got, _ := whyWords(t, r, false)
	if fmt.Sprint(got) != fmt.Sprint([]string{WordOff, WordProjectOff}) {
		t.Errorf("credential set, both switches off: %v", got)
	}
	if n := f.count("GET /repos/org/repo?"); n != 0 {
		t.Errorf("GitHub was asked %d times while a switch refuses", n)
	}
	if err := sw.SetOperator(true, Statement{}, "op"); err != nil {
		t.Fatal(err)
	}
	if err := sw.SetProject("proj", true, false, "op"); err != nil {
		t.Fatal(err)
	}
	if got, _ := whyWords(t, r, false); fmt.Sprint(got) != fmt.Sprint([]string{WordPublicRepo}) {
		t.Errorf("switches on, repository public: %v", got)
	}
	r.cfg.SameUserHarness = true
	got, _ = whyWords(t, r, false)
	if fmt.Sprint(got) != fmt.Sprint([]string{WordCredentialExposed}) {
		t.Errorf("the guard (D155) is said, and the repository is not asked while it holds: %v", got)
	}
	if e := r.pub.Ready(context.Background(), r.req()); e == nil || e.Word != WordCredentialExposed {
		t.Errorf("a publication's first refusal is the guard, before the public yes: %v", e)
	}
}

// FIX-2877-2 (my P2 of #2878): Whys asks the key the project uses (ForProject), as Ready and a publication do: a project that chose a key of its own and has none usable is told "no key", though the
// common key is set.
func TestWhysSaysNoKeyForAProjectThatChoseItsOwnAndHasNoneAndAgreesWithReady(t *testing.T) {
	r, sw := ownRig(t)
	ctx := context.Background()
	words, _ := r.pub.Whys(ctx, r.req(), true)
	if len(words) != 0 {
		t.Fatalf("the common key is set and the project uses it: %v", words)
	}
	if err := sw.SetKeyChoice("proj", true, "op"); err != nil {
		t.Fatal(err)
	}
	words, _ = r.pub.Whys(ctx, r.req(), true)
	if fmt.Sprint(words) != fmt.Sprint([]string{WordNoCredential}) {
		t.Fatalf("own key chosen, none set: %v", words)
	}
	if e := r.pub.Ready(ctx, r.req()); e == nil || e.Word != WordNoCredential {
		t.Fatalf("Ready: %v", e)
	}
	exp := time.Now().AddDate(0, 1, 0).Format("2006-01-02")
	if err := sw.SetProjectKey("proj", "org/repo", ownToken, exp, "op"); err != nil {
		t.Fatal(err)
	}
	if words, _ = r.pub.Whys(ctx, r.req(), true); len(words) != 0 {
		t.Errorf("own key set: %v", words)
	}
	if e := r.pub.Ready(ctx, r.req()); e != nil {
		t.Errorf("Ready with the key: %v", e)
	}
}
