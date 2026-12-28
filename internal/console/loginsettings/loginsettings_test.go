package loginsettings

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nevzatcirak/cirak/internal/config"
)

// LOGIN-L2b-3 (task #2262, D161 item 1): the settings file and the secret's file of its own.

const secret = "CanaryS3cret-0123456789"

func in() Input {
	return Input{Issuer: "https://id.example.test/realms/a", ClientID: "cirak-console", ClientSecret: secret, Sub: "abc-123", Name: "maintainer"}
}

func dir(t *testing.T) string {
	t.Helper()
	d := filepath.Join(t.TempDir(), "d")
	if err := os.Mkdir(d, 0o700); err != nil {
		t.Fatal(err)
	}
	return d
}

func TestTheSecretIsInAFileOfItsOwnAndInNoOtherFile(t *testing.T) {
	d := dir(t)
	path := filepath.Join(d, "settings.json")
	pl, err := Prepare(in(), config.ConsoleLoginProvider{}, false)
	if err != nil {
		t.Fatal(err)
	}
	if err := Commit(path, pl); err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{path, SecretPath(path)} {
		fi, err := os.Stat(f)
		if err != nil || fi.Mode().Perm() != 0o600 {
			t.Fatalf("%s: %v %v", f, fi, err)
		}
	}
	b, _ := os.ReadFile(path)
	if strings.Contains(string(b), secret) || strings.Contains(string(b), "secret\"") && strings.Contains(string(b), secret) {
		t.Fatalf("the settings file holds the secret: %s", b)
	}
	sb, _ := os.ReadFile(SecretPath(path))
	if string(sb) != secret+"\n" {
		t.Fatalf("the secret file: %q", sb)
	}
	if ents, _ := os.ReadDir(d); len(ents) != 2 {
		t.Fatalf("a temporary file was left: %v", ents)
	}
	p, present, err := Read(path)
	if err != nil || !present || p.Issuer != "https://id.example.test/realms/a" || p.ClientSecretFile != SecretPath(path) || len(p.SecretID) != 32 || p.Identities[0].Sub != "abc-123" {
		t.Fatalf("%+v %v %v", p, present, err)
	}
	if strings.Contains(p.SecretID, secret) {
		t.Fatal("the secret id is the secret")
	}
}

func TestANewSecretIsANewIdAndAnEmptyOneKeepsTheOldAndTheFirstNeedsOne(t *testing.T) {
	path := filepath.Join(dir(t), "s.json")
	if _, err := Prepare(Input{Issuer: in().Issuer, ClientID: "c", Sub: "a"}, config.ConsoleLoginProvider{}, false); !errors.Is(err, ErrNoSecret) {
		t.Fatalf("the first settings without a secret: %v", err)
	}
	pl, _ := Prepare(in(), config.ConsoleLoginProvider{}, false)
	_ = Commit(path, pl)
	old, _, _ := Read(path)
	keep := in()
	keep.ClientSecret = ""
	keep.ClientID = "other"
	pl2, err := Prepare(keep, old, true)
	if err != nil || pl2.Secret != nil || pl2.File.SecretID != old.SecretID {
		t.Fatalf("%+v %v", pl2, err)
	}
	_ = Commit(path, pl2)
	sb, _ := os.ReadFile(SecretPath(path))
	if string(sb) != secret+"\n" {
		t.Fatal("an empty secret changed the secret file")
	}
	rot := in()
	rot.ClientSecret = "AnotherS3cret-9876543210"
	pl3, _ := Prepare(rot, old, true)
	if pl3.File.SecretID == old.SecretID {
		t.Fatal("a new secret with the old id")
	}
	a, _ := pl.Provider(path)
	b, _ := pl3.Provider(path)
	if a.Digest() == b.Digest() {
		t.Fatal("a new secret did not change the digest")
	}
}

func TestTheValuesAreCheckedAndTheErrorsNeverCarryTheSecret(t *testing.T) {
	for name, mod := range map[string]func(*Input){
		"http":         func(i *Input) { i.Issuer = "http://id.example.test" },
		"loopback":     func(i *Input) { i.Issuer = "https://127.0.0.1" },
		"private":      func(i *Input) { i.Issuer = "https://10.0.0.5/x" },
		"localhost":    func(i *Input) { i.Issuer = "https://localhost" },
		"trailing":     func(i *Input) { i.Issuer = "https://id.example.test/" },
		"query":        func(i *Input) { i.Issuer = "https://id.example.test/?a=b" },
		"userinfo":     func(i *Input) { i.Issuer = "https://u:p@id.example.test" },
		"client id":    func(i *Input) { i.ClientID = "has space" },
		"short secret": func(i *Input) { i.ClientSecret = "short" },
		"quote secret": func(i *Input) { i.ClientSecret = `abcdefgh"ijkl` },
		"space secret": func(i *Input) { i.ClientSecret = "abcdefgh ijkl" },
		"empty sub":    func(i *Input) { i.Sub = "" },
		"space sub":    func(i *Input) { i.Sub = "a b" },
		"name":         func(i *Input) { i.Name = "-x" },
		"long secret":  func(i *Input) { i.ClientSecret = strings.Repeat("a", 257) },
	} {
		i := in()
		mod(&i)
		_, err := Prepare(i, config.ConsoleLoginProvider{}, false)
		if err == nil {
			t.Errorf("%s was accepted", name)
			continue
		}
		if strings.Contains(err.Error(), secret) || strings.Contains(err.Error(), i.ClientSecret) && i.ClientSecret != "" {
			t.Errorf("%s: the error carries the secret: %v", name, err)
		}
	}
}

func TestAFileThatIsNotOneOfThisVersionIsNeverRead(t *testing.T) {
	d := dir(t)
	good := `{"version":1,"issuer":"https://id.example.test","client_id":"c","secret_id":"` + strings.Repeat("a", 32) + `","identities":[{"sub":"a"}]}` + "\n"
	write := func(name, body string, mode os.FileMode) string {
		p := filepath.Join(d, name)
		if err := os.WriteFile(p, []byte(body), mode); err != nil {
			t.Fatal(err)
		}
		_ = os.Chmod(p, mode)
		return p
	}
	if _, present, err := Read(write("ok.json", good, 0o600)); err != nil || !present {
		t.Fatalf("a good file: %v", err)
	}
	cases := map[string]struct {
		body string
		mode os.FileMode
	}{
		"group readable": {good, 0o640},
		"world readable": {good, 0o604},
		"unknown field":  {strings.Replace(good, `"version":1,`, `"version":1,"x":1,`, 1), 0o600},
		"duplicate":      {strings.Replace(good, `"client_id":"c",`, `"client_id":"c","client_id":"d",`, 1), 0o600},
		"upper-case key": {strings.Replace(good, `"issuer"`, `"Issuer"`, 1), 0o600},
		"identity key":   {strings.Replace(good, `"sub"`, `"SUB"`, 1), 0o600},
		"version 2":      {strings.Replace(good, `"version":1`, `"version":2`, 1), 0o600},
		"trailing":       {good + "{}", 0o600},
		"no secret id":   {strings.Replace(good, strings.Repeat("a", 32), "", 1), 0o600},
		"http issuer":    {strings.Replace(good, "https://", "http://", 1), 0o600},
		"private issuer": {strings.Replace(good, "id.example.test", "10.0.0.1", 1), 0o600},
		"no identity":    {strings.Replace(good, `[{"sub":"a"}]`, `[]`, 1), 0o600},
		"oversize":       {good + strings.Repeat(" ", MaxFile), 0o600},
		"empty":          {"", 0o600},
	}
	for name, c := range cases {
		if _, present, err := Read(write(strings.ReplaceAll(name, " ", "_")+".json", c.body, c.mode)); err == nil || !present {
			t.Errorf("%s was read (%v)", name, err)
		}
	}
	link := filepath.Join(d, "link.json")
	if err := os.Symlink(filepath.Join(d, "ok.json"), link); err != nil {
		t.Fatal(err)
	}
	if _, _, err := Read(link); err == nil {
		t.Error("a link was read")
	}
	if _, present, err := Read(filepath.Join(d, "absent.json")); err != nil || present {
		t.Errorf("an absent file: %v %v", present, err)
	}
	if _, present, err := Read(""); err != nil || present {
		t.Error("no key")
	}
}

func TestAChangedIssuerNeedsANewSecretAndTheSameIssuerKeepsTheOld(t *testing.T) {
	path := filepath.Join(dir(t), "s.json")
	pl, _ := Prepare(in(), config.ConsoleLoginProvider{}, false)
	_ = Commit(path, pl)
	old, _, _ := Read(path)
	other := in()
	other.ClientSecret = ""
	other.Issuer = "https://other.example.test/realms/a"
	if _, err := Prepare(other, old, true); !errors.Is(err, ErrNoSecret) {
		t.Fatalf("the old secret would go to another issuer: %v", err)
	}
	other.ClientSecret = "NewIssuerS3cret-123456"
	if p, err := Prepare(other, old, true); err != nil || p.Secret == nil || p.File.SecretID == old.SecretID {
		t.Fatalf("%+v %v", p, err)
	}
	same := in()
	same.ClientSecret = ""
	if p, err := Prepare(same, old, true); err != nil || p.Secret != nil || p.File.SecretID != old.SecretID {
		t.Fatalf("the same issuer: %+v %v", p, err)
	}
}
