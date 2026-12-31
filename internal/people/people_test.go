package people

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nevzatcirak/cirak/internal/owner"
)

var t0 = time.Date(2026, 12, 30, 20, 0, 0, 0, time.UTC)

func dir(t *testing.T) string {
	t.Helper()
	d, err := os.MkdirTemp("", "people")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(d) })
	if err := os.Chmod(d, 0o700); err != nil {
		t.Fatal(err)
	}
	return d
}

func open(t *testing.T, opts ...Option) (*Store, string) {
	t.Helper()
	p := filepath.Join(dir(t), "people.json")
	s, err := Open(p, append([]Option{WithClock(func() time.Time { return t0 })}, opts...)...)
	if err != nil {
		t.Fatal(err)
	}
	return s, p
}

var kc = Identity{Iss: "https://sso.example/realms/x", Sub: "11111111-aaaa", ClientID: "cirak"}

// ---- off by default: today's Cirak stores nothing

func TestAStoreNobodyWritesToHasNoFileAndOneOwner(t *testing.T) {
	s, p := open(t)
	if _, err := os.Lstat(p); err == nil {
		t.Fatal("opening made a file")
	}
	ps, err := s.List()
	if err != nil || len(ps) != 1 || ps[0].ID != owner.Fixed || len(ps[0].Identities) != 0 {
		t.Fatalf("%+v %v", ps, err)
	}
	if o := s.Owner(); o.ID != owner.Fixed || o.Lang != "" || s.Lang(owner.Fixed) != "" {
		t.Errorf("%+v", o)
	}
	if _, err := s.ByIdentity(kc.Iss, kc.Sub); !errors.Is(err, ErrUnknown) {
		t.Errorf("a stranger: %v", err)
	}
	entries, _ := os.ReadDir(filepath.Dir(p))
	if len(entries) != 0 {
		t.Errorf("the directory holds %d entries after reads", len(entries))
	}
}

// ---- the owner is the first person

func TestTheOwnerGetsItsEntryAtItsFirstWriteAndKeepsItsId(t *testing.T) {
	s, p := open(t)
	if err := s.Link(owner.Fixed, kc); err != nil {
		t.Fatal(err)
	}
	if fi, err := os.Stat(p); err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("%v %v", fi, err)
	}
	pe, err := s.ByIdentity(kc.Iss, kc.Sub)
	if err != nil || pe.ID != owner.Fixed || pe.Made != "2026-12-30T20:00:00Z" || len(pe.Identities) != 1 || pe.Identities[0] != kc {
		t.Fatalf("%+v %v", pe, err)
	}
	if id, err := s.PersonOf(kc.Iss, kc.Sub); id != owner.Fixed || err != nil {
		t.Errorf("%q %v", id, err)
	}
	// a second store on the same file (another process) sees it
	s2, err := Open(p)
	if err != nil {
		t.Fatal(err)
	}
	if pe, err := s2.ByIdentity(kc.Iss, kc.Sub); err != nil || pe.ID != owner.Fixed {
		t.Errorf("%+v %v", pe, err)
	}
}

// ---- identities: exact strings, never an email, one person each, four at most, never the last taken

func TestAnIdentityIsExactStringsAndNothingLikeItMatches(t *testing.T) {
	s, _ := open(t)
	if err := s.Link(owner.Fixed, kc); err != nil {
		t.Fatal(err)
	}
	for name, c := range map[string][2]string{
		"another case":        {kc.Iss, strings.ToUpper(kc.Sub)},
		"a trailing slash":    {kc.Iss + "/", kc.Sub},
		"the sub of another":  {kc.Iss, "22222222"},
		"no issuer":           {"", kc.Sub},
		"no sub":              {kc.Iss, ""},
		"a sub with a suffix": {kc.Iss, kc.Sub + " "},
	} {
		if _, err := s.ByIdentity(c[0], c[1]); !errors.Is(err, ErrUnknown) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestAnIdentityBelongsToOnePersonAndAPersonHasFourAtMost(t *testing.T) {
	s, _ := open(t, Several(true))
	ann, err := s.Add("Ann")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Link(owner.Fixed, kc); err != nil {
		t.Fatal(err)
	}
	if err := s.Link(ann.ID, kc); !errors.Is(err, ErrTaken) {
		t.Errorf("an identity of the owner given to Ann: %v", err)
	}
	if err := s.Link(ann.ID, Identity{Iss: kc.Iss, Sub: kc.Sub, ClientID: "other"}); !errors.Is(err, ErrTaken) {
		t.Errorf("the same login through another client: %v", err)
	}
	if err := s.Link(owner.Fixed, kc); err != nil {
		t.Errorf("the same link twice: %v", err)
	}
	for i := 0; i < MaxIdentities; i++ {
		err := s.Link(ann.ID, Identity{Iss: "https://p/" + fmt.Sprint(i), Sub: "s", ClientID: "c"})
		if (i < MaxIdentities) != (err == nil) {
			t.Errorf("link %d: %v", i, err)
		}
	}
	if err := s.Link(ann.ID, Identity{Iss: "https://p/5", Sub: "s"}); !errors.Is(err, ErrTooMany) {
		t.Errorf("a fifth: %v", err)
	}
}

func TestUnlinkNeverTakesTheLastIdentity(t *testing.T) {
	s, _ := open(t)
	b := Identity{Iss: "https://other", Sub: "2", ClientID: "c"}
	if err := s.Link(owner.Fixed, kc); err != nil {
		t.Fatal(err)
	}
	if err := s.Unlink(owner.Fixed, kc.Iss, kc.Sub); !errors.Is(err, ErrLastIdentity) {
		t.Errorf("the last: %v", err)
	}
	if err := s.Link(owner.Fixed, b); err != nil {
		t.Fatal(err)
	}
	if err := s.Unlink(owner.Fixed, kc.Iss, kc.Sub); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ByIdentity(kc.Iss, kc.Sub); !errors.Is(err, ErrUnknown) {
		t.Errorf("an unlinked identity still signs in: %v", err)
	}
	if pe, err := s.ByIdentity(b.Iss, b.Sub); err != nil || pe.ID != owner.Fixed {
		t.Errorf("%+v %v", pe, err)
	}
	if err := s.Unlink(owner.Fixed, "nothing", "here"); !errors.Is(err, ErrUnknown) {
		t.Errorf("an identity the person does not have: %v", err)
	}
	if err := s.Unlink("p_aaaaaaaaaaaaaaaaaaaaaaaaaa", b.Iss, b.Sub); !errors.Is(err, ErrUnknown) {
		t.Errorf("a person who is not there: %v", err)
	}
}

func TestIdentityValuesOutsideTheirShapeAreRefusedNotRepaired(t *testing.T) {
	s, p := open(t)
	for name, i := range map[string]Identity{
		"empty issuer": {Sub: "s"}, "empty sub": {Iss: "i"}, "a newline": {Iss: "i\n", Sub: "s"}, "a control": {Iss: "i", Sub: "s\x00"},
		"a direction mark": {Iss: "i", Sub: "s\u202e"}, "not utf8": {Iss: "i", Sub: "\xff"}, "a leading space": {Iss: " i", Sub: "s"},
		"too long": {Iss: strings.Repeat("a", maxIdentityString+1), Sub: "s"}, "a client with a control": {Iss: "i", Sub: "s", ClientID: "c\t"},
	} {
		if err := s.Link(owner.Fixed, i); !errors.Is(err, ErrInvalid) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if _, err := os.Lstat(p); err == nil {
		t.Error("a refused value made a file")
	}
}

// ---- name and language

func TestNameAndLanguageAreKeptAndOutsideValuesRefused(t *testing.T) {
	s, _ := open(t)
	if err := s.SetName(owner.Fixed, "Nevzat"); err != nil {
		t.Fatal(err)
	}
	if err := s.SetLang(owner.Fixed, "tr"); err != nil {
		t.Fatal(err)
	}
	if o := s.Owner(); o.Name != "Nevzat" || o.Lang != "tr" || s.Lang(owner.Fixed) != "tr" {
		t.Errorf("%+v", o)
	}
	if err := s.SetLang(owner.Fixed, ""); err != nil || s.Lang(owner.Fixed) != "" {
		t.Errorf("no choice: %v", err)
	}
	for _, l := range []string{"de", "TR", "tr-TR", "xx", "t", " tr"} {
		if err := s.SetLang(owner.Fixed, l); !errors.Is(err, ErrInvalid) {
			t.Errorf("language %q: %v", l, err)
		}
	}
	for _, n := range []string{strings.Repeat("a", MaxName+1), "a\nb", " a", "a ", "a\u202eb", "\xff"} {
		if err := s.SetName(owner.Fixed, n); !errors.Is(err, ErrInvalid) {
			t.Errorf("name %q: %v", n, err)
		}
	}
	if err := s.SetLang("p_nobodynobodynobodynobodyno", "tr"); !errors.Is(err, ErrInvalid) && !errors.Is(err, ErrUnknown) {
		t.Errorf("a person who is not there: %v", err)
	}
	if got := CleanName("  An\u202en \t Demir\n"); got != "An n Demir" {
		t.Errorf("CleanName: %q", got)
	}
	if CleanName("\xff") != "" || len([]rune(CleanName(strings.Repeat("é", 200)))) != MaxName {
		t.Error("CleanName bounds")
	}
}

// ---- a second person is refused until the D-item

func TestASecondPersonIsRefusedAndTheFileIsNotTouched(t *testing.T) {
	s, p := open(t)
	if _, err := s.Add("Ann"); !errors.Is(err, owner.ErrNotSupported) {
		t.Fatalf("%v", err)
	}
	if _, err := os.Lstat(p); err == nil {
		t.Error("a refused second person made a file")
	}
	// a file that holds one, read by a Cirak that does not support it, is refused as every record of ADR-042 section 9 is
	several, p2 := open(t, Several(true))
	if _, err := several.Add("Ann"); err != nil {
		t.Fatal(err)
	}
	if _, err := Open(p2); !errors.Is(err, owner.ErrNotSupported) {
		t.Errorf("a file with a second person, opened without the option: %v", err)
	}
}

func TestSeveralPeopleHaveIdsOfOneShapeAndTheStoreHoldsAtMost256(t *testing.T) {
	s, _ := open(t, Several(true))
	seen := map[string]bool{owner.Fixed: true}
	for i := 0; i < MaxPeople-1; i++ {
		p, err := s.Add(fmt.Sprintf("P%d", i))
		if err != nil {
			t.Fatalf("%d: %v", i, err)
		}
		if !idShape.MatchString(p.ID) || seen[p.ID] || p.Made == "" {
			t.Fatalf("%+v", p)
		}
		seen[p.ID] = true
	}
	if _, err := s.Add("one more"); !errors.Is(err, ErrTooMany) {
		t.Errorf("the 257th: %v", err)
	}
	ps, err := s.List()
	if err != nil || len(ps) != MaxPeople || ps[0].ID != owner.Fixed {
		t.Errorf("%d %v", len(ps), err)
	}
}

func TestAnIdThatCollidesIsNeverGiven(t *testing.T) {
	// a source that answers the same bytes for ever: the second id would be the first, so there is none
	s, _ := open(t, Several(true), WithRandom(bytes.NewReader(bytes.Repeat([]byte{7}, 4096))))
	first, err := s.Add("Ann")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Add("Bob"); err == nil {
		t.Error("a second person got an id that is already given")
	}
	if ps, _ := s.List(); len(ps) != 2 || ps[1].ID != first.ID {
		t.Errorf("%+v", ps)
	}
	// a source that gives one collision and then another id: the collision is skipped
	two := append(bytes.Repeat([]byte{7}, 16), bytes.Repeat([]byte{9}, 16)...)
	s2, _ := open(t, Several(true), WithRandom(bytes.NewReader(append(append([]byte{}, bytes.Repeat([]byte{7}, 16)...), two...))))
	if _, err := s2.Add("Ann"); err != nil {
		t.Fatal(err)
	}
	if p, err := s2.Add("Bob"); err != nil || p.ID == first.ID {
		t.Errorf("%+v %v", p, err)
	}
	short, _ := open(t, Several(true), WithRandom(bytes.NewReader([]byte{1, 2})))
	if _, err := short.Add("Ann"); err == nil {
		t.Error("an id from a source that ran dry")
	}
}

// ---- the file

func TestAFileThatIsNotTheExactShapeIsRefused(t *testing.T) {
	good := `{"version":1,"people":[{"id":"default","name":"","identities":[{"iss":"https://i","sub":"s","client_id":"c"}],"made":"2026-12-30T20:00:00Z"}]}`
	for name, body := range map[string]string{
		"an unknown field":      strings.Replace(good, `"name":""`, `"name":"","email":"a@b"`, 1),
		"another version":       strings.Replace(good, `"version":1`, `"version":2`, 1),
		"two documents":         good + good,
		"not json":              "{",
		"a duplicate id":        `{"version":1,"people":[{"id":"default","name":"","identities":[],"made":"2026-12-30T20:00:00Z"},{"id":"default","name":"","identities":[],"made":"2026-12-30T20:00:00Z"}]}`,
		"a duplicate identity":  `{"version":1,"people":[{"id":"default","name":"","identities":[{"iss":"i","sub":"s","client_id":""},{"iss":"i","sub":"s","client_id":"x"}],"made":"2026-12-30T20:00:00Z"}]}`,
		"a bad id":              strings.Replace(good, `"id":"default"`, `"id":"root"`, 1),
		"a bad time":            strings.Replace(good, `2026-12-30T20:00:00Z`, `yesterday`, 1),
		"a bad language":        strings.Replace(good, `"name":""`, `"name":"","lang":"de"`, 1),
		"five identities":       `{"version":1,"people":[{"id":"default","name":"","identities":[{"iss":"1","sub":"s"},{"iss":"2","sub":"s"},{"iss":"3","sub":"s"},{"iss":"4","sub":"s"},{"iss":"5","sub":"s"}],"made":"2026-12-30T20:00:00Z"}]}`,
		"no identities list":    `{"version":1,"people":[{"id":"default","name":"","made":"2026-12-30T20:00:00Z"}]}`,
		"a control in the name": strings.Replace(good, `"name":""`, `"name":"a\u0007b"`, 1),
	} {
		d := dir(t)
		p := filepath.Join(d, "people.json")
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := Open(p); !errors.Is(err, ErrCorrupt) {
			t.Errorf("%s: %v", name, err)
		}
	}
	d := dir(t)
	p := filepath.Join(d, "people.json")
	if err := os.WriteFile(p, []byte(good), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Open(p); err != nil {
		t.Fatalf("the good file: %v", err)
	}
}

func TestAFileOrADirectoryThatIsNotPrivateIsRefused(t *testing.T) {
	good := `{"version":1,"people":[]}`
	d := dir(t)
	p := filepath.Join(d, "people.json")
	if err := os.WriteFile(p, []byte(good), 0o640); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(p, 0o640); err != nil {
		t.Fatal(err)
	}
	if _, err := Open(p); !errors.Is(err, ErrNotPrivate) {
		t.Errorf("a group-readable file: %v", err)
	}
	_ = os.Remove(p)
	if err := os.Symlink("/etc/hostname", p); err != nil {
		t.Fatal(err)
	}
	if _, err := Open(p); !errors.Is(err, ErrNotPrivate) {
		t.Errorf("a link: %v", err)
	}
	_ = os.Remove(p)
	if err := os.WriteFile(p, bytes.Repeat([]byte(" "), MaxFileBytes+1), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Open(p); !errors.Is(err, ErrCorrupt) {
		t.Errorf("an oversize file: %v", err)
	}
	wd := dir(t)
	if err := os.Chmod(wd, 0o777); err != nil {
		t.Fatal(err)
	}
	if _, err := Open(filepath.Join(wd, "people.json")); !errors.Is(err, ErrNotPrivate) {
		t.Errorf("a directory others can write: %v", err)
	}
	for _, bad := range []string{"people.json", "/tmp/../tmp/people.json", "/nonexistent-dir-x/people.json"} {
		if _, err := Open(bad); err == nil {
			t.Errorf("%q opened", bad)
		}
	}
}

func TestEveryWriteIsOneAtomicReplaceAndLeavesNoTemporaryFile(t *testing.T) {
	s, p := open(t)
	for i := 0; i < 5; i++ {
		if err := s.Link(owner.Fixed, Identity{Iss: "https://p/" + fmt.Sprint(i), Sub: "s"}); i < MaxIdentities && err != nil {
			t.Fatal(err)
		}
	}
	entries, _ := os.ReadDir(filepath.Dir(p))
	for _, e := range entries {
		if e.Name() != "people.json" && e.Name() != "people.json.lock" {
			t.Errorf("a leftover: %s", e.Name())
		}
	}
	b, _ := os.ReadFile(p)
	if !bytes.HasSuffix(b, []byte("}\n")) || bytes.Contains(b, []byte("email")) {
		t.Errorf("the file: %s", b)
	}
}

func TestTwoStoresOnOneFileNeverLoseEachOthersWrites(t *testing.T) {
	a, p := open(t, Several(true))
	b, err := Open(p, Several(true))
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	errs := make(chan error, 16)
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			s := a
			if i%2 == 1 {
				s = b
			}
			_, err := s.Add(fmt.Sprintf("P%d", i))
			errs <- err
		}(i)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Error(err)
		}
	}
	for _, s := range []*Store{a, b} {
		if ps, err := s.List(); err != nil || len(ps) != 9 {
			t.Errorf("%d people, %v", len(ps), err)
		}
	}
}

func TestAReadIsNeverCutByAWrite(t *testing.T) {
	s, _ := open(t)
	if err := s.Link(owner.Fixed, kc); err != nil {
		t.Fatal(err)
	}
	stop := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := 0; ; i++ {
			select {
			case <-stop:
				return
			default:
			}
			_ = s.SetName(owner.Fixed, fmt.Sprintf("n%d", i%50))
		}
	}()
	for i := 0; i < 300; i++ {
		if pe, err := s.ByIdentity(kc.Iss, kc.Sub); err != nil || pe.ID != owner.Fixed {
			t.Fatalf("read %d: %+v %v", i, pe, err)
		}
	}
	close(stop)
	wg.Wait()
}

// FIX-2824 (A's P2-1 of #2834): the directory's every ancestor is checked, as the repository's own rule (loginstate, the artifact directory, internal/security CheckPrivateChain): a private
// leaf under a directory that others can write is not private, because they can rename the leaf away and put their own.
func TestTheStoreRefusesADirectoryWhoseAncestorOthersCanWrite(t *testing.T) {
	top := dir(t) // 0700
	mid := filepath.Join(top, "mid")
	leaf := filepath.Join(mid, "store")
	for _, d := range []string{mid, leaf} {
		if err := os.Mkdir(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := Open(filepath.Join(leaf, "people.json")); err != nil {
		t.Fatalf("a private chain: %v", err)
	}
	for name, mode := range map[string]os.FileMode{"group-writable": 0o770, "other-writable": 0o707, "world-writable": 0o777} {
		if err := os.Chmod(mid, mode); err != nil {
			t.Fatal(err)
		}
		if _, err := Open(filepath.Join(leaf, "people.json")); !errors.Is(err, ErrNotPrivate) {
			t.Errorf("an ancestor that is %s: %v", name, err)
		}
	}
	if err := os.Chmod(mid, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(top, 0o770); err != nil { // the grandparent
		t.Fatal(err)
	}
	if _, err := Open(filepath.Join(leaf, "people.json")); !errors.Is(err, ErrNotPrivate) {
		t.Errorf("a grandparent that the group can write: %v", err)
	}
	_ = os.Chmod(top, 0o700)
	// an ancestor that is a symbolic link is refused too
	real := filepath.Join(top, "real")
	if err := os.MkdirAll(filepath.Join(real, "store"), 0o700); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(top, "link")
	if err := os.Symlink(real, link); err != nil {
		t.Fatal(err)
	}
	if _, err := Open(filepath.Join(link, "store", "people.json")); !errors.Is(err, ErrNotPrivate) {
		t.Errorf("an ancestor that is a link: %v", err)
	}
}

// FIX-2824 (A's P3-1): the same person may change the client of an identity they have already (the provider's client was replaced); another person's identity stays taken, and nothing else moves.
func TestAPersonMayChangeTheClientOfTheirOwnIdentityButNeverTakeAnothers(t *testing.T) {
	s, _ := open(t, Several(true))
	ann, err := s.Add("Ann")
	if err != nil {
		t.Fatal(err)
	}
	bob, err := s.Add("Bob")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Link(ann.ID, kc); err != nil {
		t.Fatal(err)
	}
	if err := s.Link(ann.ID, Identity{Iss: kc.Iss, Sub: kc.Sub, ClientID: "cirak-2"}); err != nil {
		t.Fatalf("the same person, a new client: %v", err)
	}
	got, gerr := s.Person(ann.ID)
	if gerr != nil || len(got.Identities) != 1 || got.Identities[0].ClientID != "cirak-2" {
		t.Errorf("after the change: %+v", got)
	}
	if err := s.Link(bob.ID, Identity{Iss: kc.Iss, Sub: kc.Sub, ClientID: "cirak-2"}); !errors.Is(err, ErrTaken) {
		t.Errorf("another person's identity: %v", err)
	}
	if err := s.Link(bob.ID, kc); !errors.Is(err, ErrTaken) {
		t.Errorf("another person's identity with the old client: %v", err)
	}
	if err := s.Link(ann.ID, Identity{Iss: kc.Iss, Sub: kc.Sub, ClientID: "bad\nclient"}); !errors.Is(err, ErrInvalid) {
		t.Errorf("a client outside its shape: %v", err)
	}
}
