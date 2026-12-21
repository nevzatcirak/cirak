package profiles

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const canary = "CANARY-sk-live-9f8e7d6c5b4a-DO-NOT-LEAK"

var t0 = time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)

func newStore(t *testing.T) *Store {
	t.Helper()
	d, err := os.MkdirTemp("", "hp")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(d) })
	_ = os.Chmod(d, 0o700)
	return &Store{Dir: filepath.Join(d, "profiles"), Now: func() time.Time { return t0 }}
}

// every byte the store has written, to look for a value.
func allBytes(t *testing.T, s *Store) string {
	t.Helper()
	var b strings.Builder
	_ = filepath.Walk(s.Dir, func(p string, fi os.FileInfo, err error) error {
		if err == nil && fi.Mode().IsRegular() && !strings.Contains(p, SecretsDir+string(filepath.Separator)) {
			d, _ := os.ReadFile(p)
			b.Write(d)
		}
		return nil
	})
	return b.String()
}

func TestTheDefaultProfileAlwaysExistsAndIsEmpty(t *testing.T) {
	s := newStore(t)
	ps, err := s.List()
	if err != nil || len(ps) != 1 || ps[0].Name != "default" || ps[0].Version != 1 || len(ps[0].Secrets) != 0 || ps[0].Model != "" {
		t.Fatalf("%+v %v", ps, err)
	}
}

func TestFieldsAreVersionedAndAStaleVersionIsRefused(t *testing.T) {
	s := newStore(t)
	p, err := s.SetFields("default", 1, Fields{Description: "d", Model: "claude-opus-5-5", GitName: "Cirak Worker", GitEmail: "w@users.noreply.github.com"})
	if err != nil || p.Version != 2 || p.Model != "claude-opus-5-5" || p.GitEmail != "w@users.noreply.github.com" {
		t.Fatalf("%+v %v", p, err)
	}
	if _, err := s.SetFields("default", 1, Fields{}); !errors.Is(err, ErrStale) {
		t.Errorf("a stale version: %v", err)
	}
	if p, err = s.SetFields("default", 2, Fields{Description: "e"}); err != nil || p.Version != 3 || p.Model != "" {
		t.Errorf("%+v %v", p, err)
	}
	// a new profile is created with expect 0 and only once
	if p, err = s.SetFields("work", 0, Fields{Description: "w"}); err != nil || p.Version != 1 {
		t.Errorf("%+v %v", p, err)
	}
	if _, err := s.SetFields("other", 3, Fields{}); !errors.Is(err, ErrNotFound) {
		t.Errorf("an unknown profile with a version: %v", err)
	}
	if _, err := s.SetFields("work", 0, Fields{}); !errors.Is(err, ErrStale) {
		t.Errorf("a second create: %v", err)
	}
}

func TestFieldAndNameBounds(t *testing.T) {
	s := newStore(t)
	for _, n := range []string{"", "Default", "a_b", "a b", "../x", strings.Repeat("a", 33), "ä"} {
		if _, err := s.SetFields(n, 0, Fields{}); !errors.Is(err, ErrName) {
			t.Errorf("name %q: %v", n, err)
		}
	}
	for name, f := range map[string]Fields{
		"long description": {Description: strings.Repeat("a", MaxDescLen+1)},
		"control":          {Description: "a\nb"},
		"bidi":             {GitName: "a\u202eb"},
		"bad model":        {Model: "a b"},
		"long model":       {Model: strings.Repeat("a", 65)},
		"bad email":        {GitEmail: "nope"},
		"long git name":    {GitName: strings.Repeat("a", MaxGitLen+1)},
	} {
		if _, err := s.SetFields("default", 1, f); !errors.Is(err, ErrField) {
			t.Errorf("%s: %v", name, err)
		}
	}
	for i := 0; i < MaxProfiles; i++ {
		if _, err := s.SetFields(fmt.Sprintf("p%d", i), 0, Fields{}); err != nil && !errors.Is(err, ErrTooMany) {
			t.Fatal(err)
		}
	}
	if _, err := s.SetFields("onetoomany", 0, Fields{}); !errors.Is(err, ErrTooMany) {
		t.Errorf("past the profile bound: %v", err)
	}
}

func TestASecretIsWrittenToItsOwnFileAndNowhereElse(t *testing.T) {
	s := newStore(t)
	p, m, err := s.PutSecret("default", "github_token", canary, false, time.Time{})
	if err != nil || p.Version != 2 || m.Name != "github_token" || len(m.Fingerprint) != 8 || !m.SetAt.Equal(t0) || !m.Expires.IsZero() {
		t.Fatalf("%+v %+v %v", p, m, err)
	}
	f := filepath.Join(s.Dir, SecretsDir, "default", "github_token")
	fi, err := os.Lstat(f)
	if err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("secret file: %v %v", fi, err)
	}
	for _, d := range []string{s.Dir, filepath.Join(s.Dir, SecretsDir), filepath.Join(s.Dir, SecretsDir, "default")} {
		if di, _ := os.Lstat(d); di == nil || di.Mode().Perm() != 0o700 {
			t.Errorf("%s is not 0700: %v", d, di)
		}
	}
	if b, _ := os.ReadFile(f); string(b) != canary {
		t.Errorf("the file is not the value")
	}
	if all := allBytes(t, s); strings.Contains(all, canary) || strings.Contains(all, "CANARY") {
		t.Errorf("the value reached profiles.json: %s", all)
	}
	// nothing the package returns holds the value
	ps, _ := s.List()
	if out := fmt.Sprintf("%+v %#v %v", ps, ps, p); strings.Contains(out, "CANARY") {
		t.Errorf("a return value holds the value: %s", out)
	}
	if fi, _ := os.Lstat(filepath.Join(s.Dir, FileName)); fi == nil || fi.Mode().Perm() != 0o600 {
		t.Errorf("profiles.json mode %v", fi)
	}
}

func TestSetReplaceAndDeleteHaveTheirOwnRules(t *testing.T) {
	s := newStore(t)
	if _, _, err := s.PutSecret("default", "k", canary, true, time.Time{}); !errors.Is(err, ErrNoSuchSec) {
		t.Errorf("replace of a missing secret: %v", err)
	}
	_, m1, _ := s.PutSecret("default", "k", canary, false, time.Time{})
	if _, _, err := s.PutSecret("default", "k", canary, false, time.Time{}); !errors.Is(err, ErrExists) {
		t.Errorf("set of an existing secret: %v", err)
	}
	p, m2, err := s.PutSecret("default", "k", canary+"2", true, t0.AddDate(0, 0, 40))
	if err != nil || m2.Fingerprint == m1.Fingerprint || p.Version != 3 || m2.Expires.IsZero() {
		t.Fatalf("%+v %+v %v", p, m2, err)
	}
	if b, _ := os.ReadFile(filepath.Join(s.Dir, SecretsDir, "default", "k")); string(b) != canary+"2" {
		t.Errorf("replace did not write the new value")
	}
	if _, err := s.DeleteSecret("default", "nope"); !errors.Is(err, ErrNoSuchSec) {
		t.Errorf("delete of a missing secret: %v", err)
	}
	p, err = s.DeleteSecret("default", "k")
	if err != nil || p.Version != 4 || len(p.Secrets) != 0 {
		t.Fatalf("%+v %v", p, err)
	}
	if _, err := os.Lstat(filepath.Join(s.Dir, SecretsDir, "default", "k")); !os.IsNotExist(err) {
		t.Errorf("the file is still there: %v", err)
	}
	if _, _, err := s.PutSecret("missing", "k", "v", false, time.Time{}); !errors.Is(err, ErrNotFound) {
		t.Errorf("a secret of an unknown profile: %v", err)
	}
}

func TestSecretBounds(t *testing.T) {
	s := newStore(t)
	for _, n := range []string{"", "A", "a-b", "a b", "../x", strings.Repeat("a", 33)} {
		if _, _, err := s.PutSecret("default", n, "v", false, time.Time{}); !errors.Is(err, ErrSecret) {
			t.Errorf("secret name %q: %v", n, err)
		}
	}
	for _, v := range []string{"", "a b", "a\nb", "a\x00b", "é", strings.Repeat("a", MaxSecretLen+1)} {
		if _, _, err := s.PutSecret("default", "k", v, false, time.Time{}); !errors.Is(err, ErrValue) {
			t.Errorf("value %q: %v", v[:min(len(v), 8)], err)
		}
	}
	if _, _, err := s.PutSecret("default", "k", strings.Repeat("a", MaxSecretLen), false, time.Time{}); err != nil {
		t.Errorf("a value at the bound: %v", err)
	}
	for _, e := range []time.Time{t0, t0.Add(-time.Hour), t0.AddDate(11, 0, 0)} {
		if _, _, err := s.PutSecret("default", "j", "v", false, e); !errors.Is(err, ErrExpiry) {
			t.Errorf("expiry %v: %v", e, err)
		}
	}
	for i := 0; i < MaxSecrets; i++ {
		_, _, _ = s.PutSecret("default", fmt.Sprintf("s%d", i), "v", false, time.Time{})
	}
	if _, _, err := s.PutSecret("default", "onetoomany", "v", false, time.Time{}); !errors.Is(err, ErrTooMany) {
		t.Errorf("past the secret bound: %v", err)
	}
}

func TestTheFingerprintIsSaltedPerStore(t *testing.T) {
	a, b := newStore(t), newStore(t)
	_, ma, _ := a.PutSecret("default", "k", canary, false, time.Time{})
	_, mb, _ := b.PutSecret("default", "k", canary, false, time.Time{})
	if ma.Fingerprint == mb.Fingerprint {
		t.Errorf("the same value has the same fingerprint in two stores: %s", ma.Fingerprint)
	}
	if strings.Contains(allBytes(t, a), canary[:12]) {
		t.Errorf("a value prefix is in the state")
	}
}

func TestAStoreThatIsNotStrictIsRefused(t *testing.T) {
	good := func(t *testing.T) *Store {
		s := newStore(t)
		if _, err := s.SetFields("default", 1, Fields{Description: "x"}); err != nil {
			t.Fatal(err)
		}
		return s
	}
	rewrite := func(t *testing.T, s *Store, f func(string) string) {
		p := filepath.Join(s.Dir, FileName)
		b, _ := os.ReadFile(p)
		if err := os.WriteFile(p, []byte(f(string(b))), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for name, mut := range map[string]func(*testing.T, *Store){
		"file mode":      func(t *testing.T, s *Store) { _ = os.Chmod(filepath.Join(s.Dir, FileName), 0o644) },
		"directory mode": func(t *testing.T, s *Store) { _ = os.Chmod(s.Dir, 0o755) },
		"unknown key": func(t *testing.T, s *Store) {
			rewrite(t, s, func(x string) string { return strings.Replace(x, `"format"`, `"extra": 1, "format"`, 1) })
		},
		"duplicate key": func(t *testing.T, s *Store) {
			rewrite(t, s, func(x string) string { return strings.Replace(x, `"format": 1,`, `"format": 1, "format": 1,`, 1) })
		},
		"trailing data": func(t *testing.T, s *Store) { rewrite(t, s, func(x string) string { return x + "{}" }) },
		"format 2": func(t *testing.T, s *Store) {
			rewrite(t, s, func(x string) string { return strings.Replace(x, `"format": 1`, `"format": 2`, 1) })
		},
		"bad name": func(t *testing.T, s *Store) {
			rewrite(t, s, func(x string) string { return strings.Replace(x, `"default"`, `"De fault"`, 1) })
		},
		"oversize": func(t *testing.T, s *Store) {
			rewrite(t, s, func(x string) string { return x + strings.Repeat(" ", maxFileBytes) })
		},
		"symlinked file": func(t *testing.T, s *Store) {
			p := filepath.Join(s.Dir, FileName)
			b, _ := os.ReadFile(p)
			real := filepath.Join(filepath.Dir(s.Dir), "real.json")
			_ = os.WriteFile(real, b, 0o600)
			_ = os.Remove(p)
			_ = os.Symlink(real, p)
		},
	} {
		s := good(t)
		mut(t, s)
		if _, err := s.List(); !errors.Is(err, ErrStore) {
			t.Errorf("%s: List = %v", name, err)
		}
		if _, err := s.SetFields("default", 2, Fields{}); !errors.Is(err, ErrStore) {
			t.Errorf("%s: SetFields = %v", name, err)
		}
	}
}

func TestReasonIsAClosedWordWithNoText(t *testing.T) {
	for err, want := range map[error]string{ErrStale: "stale", ErrExists: "exists", fmt.Errorf("open /x/secret: %w", ErrNotFound): "not_found", errors.New("open /state/secrets/x: permission denied"): "store_unusable"} {
		if got := Reason(err); got != want {
			t.Errorf("%v: %q", err, got)
		}
	}
}

func TestExpiryNotesAt30And7And0Days(t *testing.T) {
	mk := func(d time.Duration) []Profile {
		return []Profile{{Name: "default", Secrets: []SecretMeta{{Name: "k", Expires: t0.Add(d)}}}}
	}
	day := 24 * time.Hour
	for _, c := range []struct {
		in    time.Duration
		level string
		days  int
	}{{31 * day, "", 0}, {30 * day, "notice", 30}, {29*day + time.Hour, "notice", 29}, {8 * day, "notice", 8}, {7 * day, "warn", 7}, {day, "warn", 1}, {time.Hour, "warn", 0}, {0, "expired", 0}, {-3 * day, "expired", -4}} {
		n := ExpiryNotes(mk(c.in), t0)
		if c.level == "" {
			if len(n) != 0 {
				t.Errorf("%v: %+v", c.in, n)
			}
			continue
		}
		if len(n) != 1 || n[0].Level != c.level || n[0].Days != c.days {
			t.Errorf("%v: %+v, want %s %d", c.in, n, c.level, c.days)
		}
	}
	if n := ExpiryNotes([]Profile{{Name: "p", Secrets: []SecretMeta{{Name: "k"}}}}, t0); len(n) != 0 {
		t.Errorf("a secret without an expiry: %+v", n)
	}
	if l := (ExpiryNote{Profile: "p", Secret: "k", Level: "expired"}).Line(); l != "profile p: secret k expired" {
		t.Errorf("%q", l)
	}
	if l := (ExpiryNote{Profile: "p", Secret: "k", Level: "warn", Days: 6}).Line(); l != "profile p: secret k expires in 6 day(s)" {
		t.Errorf("%q", l)
	}
}
