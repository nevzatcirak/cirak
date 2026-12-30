package projects

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// CLONE-KEY (D210): the store of the key for reading private projects, git's helper protocol, and the route.

const (
	ckTok  = "github_pat_11AAAAAAA0abcdefghijklmnopqrstuvwxyz0123456789"
	ckTok2 = "github_pat_11BBBBBBB0abcdefghijklmnopqrstuvwxyz0123456789"
)

func ckStore(t *testing.T) (*CloneKey, string, string) {
	t.Helper()
	dir := t.TempDir()
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	pub := filepath.Join(t.TempDir(), "publish-key")
	k := NewCloneKey(dir, pub)
	k.now = func() time.Time { return time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC) }
	return k, dir, pub
}

func reasonOf(err error) string {
	var cr ClosedReasoner
	if errors.As(err, &cr) {
		return cr.ClosedReason()
	}
	return "?"
}

func TestTheCloneKeyIsStoredWriteOnlyAndReplacedAndRemoved(t *testing.T) {
	k, dir, _ := ckStore(t)
	if st := k.Status(); st.Set || k.Usable() {
		t.Fatalf("empty store: %+v", st)
	}
	if err := k.SetToken(ckTok, "2027-02-01", "ada"); err != nil {
		t.Fatal(err)
	}
	if fi, err := os.Stat(filepath.Join(dir, CloneKeyFile)); err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("the key file: %v %v", fi, err)
	}
	meta, _ := os.ReadFile(filepath.Join(dir, CloneKeyMeta))
	if strings.Contains(string(meta), "github_pat") {
		t.Errorf("the record holds the value: %s", meta)
	}
	if st := k.Status(); !st.Set || st.Expires != "2027-02-01" || st.Expired || st.Unusable || !k.Usable() {
		t.Fatalf("status %+v", st)
	}
	if err := k.SetToken(ckTok2, "2027-03-01", "ada"); err != nil { // replace
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(filepath.Join(dir, CloneKeyFile)); strings.TrimSpace(string(b)) != ckTok2 || k.Status().Expires != "2027-03-01" {
		t.Errorf("replace: %q %+v", b, k.Status())
	}
	if err := k.ClearToken("ada"); err != nil {
		t.Fatal(err)
	}
	for _, n := range []string{CloneKeyFile, CloneKeyMeta} {
		if _, err := os.Lstat(filepath.Join(dir, n)); !os.IsNotExist(err) {
			t.Errorf("%s after remove: %v", n, err)
		}
	}
	if err := k.ClearToken("ada"); err != nil { // removing nothing is fine
		t.Errorf("clear twice: %v", err)
	}
}

func TestTheCloneKeyFormRefusesWithClosedWordsAndWritesNothing(t *testing.T) {
	k, dir, pub := ckStore(t)
	if err := os.WriteFile(pub, []byte(ckTok+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct{ tok, exp, want string }{
		{"ghp_" + strings.Repeat("a", 36), "2027-02-01", CloneKeyClassic},
		{"hello", "2027-02-01", CloneKeyBadToken},
		{ckTok, "2026-12-30", CloneKeyBadExpiry}, // today is not after today
		{ckTok2, "2026-12-29", CloneKeyBadExpiry},
		{ckTok2, "2029-01-01", CloneKeyBadExpiry},
		{ckTok2, "2027-2-1", CloneKeyBadExpiry},
		{ckTok, "2027-02-01", CloneKeySameAsPublish}, // the publishing key's own value
	} {
		err := k.SetToken(c.tok, c.exp, "ada")
		if reasonOf(err) != c.want {
			t.Errorf("%s %s: %v want %s", c.tok[:8], c.exp, err, c.want)
		}
		if err != nil && strings.Contains(err.Error(), "github_pat") {
			t.Errorf("the refusal holds the value: %v", err)
		}
	}
	if es, _ := os.ReadDir(dir); len(es) != 0 {
		t.Errorf("a refused form wrote %d entries", len(es))
	}
	if reasonOf(NewCloneKey("", "").SetToken(ckTok, "2027-02-01", "")) != CloneKeyNoStore || reasonOf((*CloneKey)(nil).ClearToken("")) != CloneKeyNoStore {
		t.Error("a store without a directory refuses")
	}
	// the same value with a different trailing newline in the other file is still the same
	if err := k.SetToken(ckTok2, "2027-02-01", "ada"); err != nil {
		t.Errorf("a different value: %v", err)
	}
}

func TestTheCloneKeyIsNeverWrittenThroughALinkAndAnExpiredOrLooseOneIsNotUsable(t *testing.T) {
	k, dir, _ := ckStore(t)
	target := filepath.Join(t.TempDir(), "victim")
	if err := os.WriteFile(target, []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, filepath.Join(dir, CloneKeyFile)); err != nil {
		t.Fatal(err)
	}
	if reasonOf(k.SetToken(ckTok, "2027-02-01", "")) != CloneKeyStore {
		t.Error("a link where the file belongs")
	}
	if b, _ := os.ReadFile(target); string(b) != "keep" {
		t.Errorf("written through the link: %q", b)
	}
	if st := k.Status(); !st.Unusable || k.Usable() {
		t.Errorf("a link is not usable: %+v", st)
	}
	_ = os.Remove(filepath.Join(dir, CloneKeyFile))
	if err := k.SetToken(ckTok, "2027-02-01", ""); err != nil {
		t.Fatal(err)
	}
	k.now = func() time.Time { return time.Date(2027, 2, 2, 0, 0, 1, 0, time.UTC) } // the day after it ends
	if st := k.Status(); !st.Expired || k.Usable() {
		t.Errorf("expired: %+v", st)
	}
	k.now = func() time.Time { return time.Date(2027, 2, 1, 23, 0, 0, 0, time.UTC) } // works until the end of the day
	if !k.Usable() {
		t.Error("it works until the end of its day")
	}
	if err := os.Chmod(filepath.Join(dir, CloneKeyFile), 0o644); err != nil {
		t.Fatal(err)
	}
	if k.Usable() {
		t.Error("a key file others can read is not usable")
	}
	_ = os.Chmod(filepath.Join(dir, CloneKeyFile), 0o600)
	_ = os.Remove(filepath.Join(dir, CloneKeyMeta))
	if k.Usable() {
		t.Error("a key without its record is not usable")
	}
}

func TestTheHelperStringIsMadeOnlyOfSafePartsAndNamesTheOrganisations(t *testing.T) {
	if got := CloneKeyHelper("/usr/bin/cirak", "/var/lib/cirak/registry", []string{"shyntr", "acme-co"}); got != "!/usr/bin/cirak clone-credential --dir /var/lib/cirak/registry --orgs shyntr,acme-co" {
		t.Errorf("%q", got)
	}
	for name, a := range map[string][3]any{
		"no binary":          {"", "/d", []string{"o"}},
		"a relative binary":  {"cirak", "/d", []string{"o"}},
		"a space":            {"/usr/bin/ci rak", "/d", []string{"o"}},
		"a quote in the dir": {"/b", "/d'x", []string{"o"}},
		"a semicolon":        {"/b", "/d;rm", []string{"o"}},
		"no orgs":            {"/b", "/d", []string(nil)},
		"an org with slash":  {"/b", "/d", []string{"a/b"}},
		"an org with a $":    {"/b", "/d", []string{"a$b"}},
	} {
		if got := CloneKeyHelper(a[0].(string), a[1].(string), a[2].([]string)); got != "" {
			t.Errorf("%s: %q", name, got)
		}
	}
}

func ckAsk(t *testing.T, dir string, now time.Time, verb string, lines ...string) string {
	t.Helper()
	var out bytes.Buffer
	ServeCloneCredential(verb, strings.NewReader(strings.Join(lines, "\n")+"\n\n"), &out, dir, []string{"shyntr", "Acme"}, now)
	return out.String()
}

func TestGitsHelperProtocolAnswersOnlyForAnAllowedOrganisationOverHTTPSAndAUsableKey(t *testing.T) {
	k, dir, _ := ckStore(t)
	if err := k.SetToken(ckTok, "2027-02-01", "ada"); err != nil {
		t.Fatal(err)
	}
	now := k.now()
	want := "username=x-access-token\npassword=" + ckTok + "\n"
	ok := []string{"protocol=https", "host=github.com", "path=shyntr/shyntr.git"}
	if got := ckAsk(t, dir, now, "get", ok...); got != want {
		t.Fatalf("the allowed request: %q", got)
	}
	if got := ckAsk(t, dir, now, "get", "protocol=https", "host=github.com", "path=/acme/x.git"); got != want { // the organisation without regard to case, a leading slash
		t.Errorf("case and slash: %q", got)
	}
	for name, lines := range map[string][]string{
		"another organisation": {"protocol=https", "host=github.com", "path=other/x.git"},
		"a prefix of one":      {"protocol=https", "host=github.com", "path=shyntr2/x.git"},
		"no path":              {"protocol=https", "host=github.com"},
		"an organisation only": {"protocol=https", "host=github.com", "path=shyntr"},
		"another host":         {"protocol=https", "host=gitlab.com", "path=shyntr/x.git"},
		"a look-alike host":    {"protocol=https", "host=github.com.evil.test", "path=shyntr/x.git"},
		"plain http":           {"protocol=http", "host=github.com", "path=shyntr/x.git"},
		"nothing":              {},
	} {
		if got := ckAsk(t, dir, now, "get", lines...); got != "" {
			t.Errorf("%s: answered %q", name, got)
		}
	}
	for _, verb := range []string{"store", "erase", "", "GET", "get "} {
		if got := ckAsk(t, dir, now, verb, ok...); got != "" {
			t.Errorf("verb %q answered %q", verb, got)
		}
	}
	if got := ckAsk(t, dir, now.AddDate(0, 0, 400), "get", ok...); got != "" {
		t.Errorf("an expired key was given: %q", got)
	}
	if err := k.ClearToken(""); err != nil {
		t.Fatal(err)
	}
	if got := ckAsk(t, dir, now, "get", ok...); got != "" {
		t.Errorf("a removed key was given: %q", got)
	}
}

func TestTheOperatorsHelperWinsAndTheKeysHelperIsAskedAtEveryUse(t *testing.T) {
	on := true
	c := &Config{KeyHelper: func() string {
		if on {
			return "!k"
		}
		return ""
	}}
	if c.EffectiveHelper() != "!k" {
		t.Error("the key's helper")
	}
	on = false
	if c.EffectiveHelper() != "" {
		t.Error("no key: anonymous")
	}
	on = true
	c.CredentialHelper = "/op/helper"
	if c.EffectiveHelper() != "/op/helper" {
		t.Error("the operator's helper wins")
	}
	if (&Config{}).EffectiveHelper() != "" {
		t.Error("nothing set")
	}
}
