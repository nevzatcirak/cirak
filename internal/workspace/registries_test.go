package workspace

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/nevzatcirak/cirak/internal/config"
)

// ADR-038 A1 RG1 (section 3.5, task #1344): the registry configuration. Validation only: no pull, no network, no daemon; the credential is a file
// reference whose content is never read; fake values only.

const (
	d64     = "sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	ownHost = "reg.example.test:5000"
)

func regEnv(extra map[string]string) func(string) string {
	m := dockerEnv()
	for k, v := range extra {
		m[k] = v
	}
	return envOf(m)
}

func TestTheRegistryKeysAreInTheSchema(t *testing.T) {
	for path, env := range map[string]string{"workspace.registry_allow": EnvRegistryAllow, "workspace.own_registries": EnvOwnRegistries} {
		k, ok := config.Lookup(path)
		if !ok || k.Env != env || !k.Guarded {
			t.Errorf("%s: %+v %v (want %s, guarded)", path, k, ok, env)
		}
	}
}

func TestNoRegistryKeyMeansNoRestriction(t *testing.T) {
	s, err := SettingsFromEnv(envOf(dockerEnv()))
	if err != nil || len(s.RegistryAllow) != 0 || len(s.OwnRegistries) != 0 {
		t.Fatalf("%+v %v", s, err)
	}
}

func TestTheGlobalAllowlistIsAClosedListOfHosts(t *testing.T) {
	s, err := SettingsFromEnv(regEnv(map[string]string{EnvRegistryAllow: "docker.io,ghcr.io,mcr.microsoft.com,reg.example.test:5000"}))
	if err != nil || len(s.RegistryAllow) != 4 || s.RegistryAllow[1] != "ghcr.io" {
		t.Fatalf("%+v %v", s, err)
	}
	for _, bad := range []string{"https://ghcr.io", "ghcr.io/library", "GHCR.io", "ghcr.io,ghcr.io", "ghcr.io,", ",ghcr.io", "ghcr.io:0", "ghcr.io:99999", "a..b", "-x.io", "ghcr.io@x", "gh cr.io", strings.Repeat("a", 70) + ".io"} {
		if _, err := SettingsFromEnv(regEnv(map[string]string{EnvRegistryAllow: bad})); err == nil {
			t.Errorf("%q was accepted", bad)
		}
	}
	var many []string
	for i := 0; i < 33; i++ {
		many = append(many, "r"+string(rune('a'+i%26))+string(rune('a'+i/26))+".io")
	}
	if _, err := SettingsFromEnv(regEnv(map[string]string{EnvRegistryAllow: strings.Join(many, ",")})); err == nil {
		t.Error("33 hosts were accepted")
	}
	if _, err := SettingsFromEnv(envOf(map[string]string{EnvRegistryAllow: "ghcr.io"})); err == nil {
		t.Error("a registry key with the host provider was accepted")
	}
}

func own(host, cred string) string {
	if cred == "" {
		return `[{"host":"` + host + `"}]`
	}
	return `[{"host":"` + host + `","credential_file":"` + cred + `"}]`
}

func TestAnOwnRegistryIsAHostAndAFileReference(t *testing.T) {
	s, err := SettingsFromEnv(regEnv(map[string]string{EnvOwnRegistries: own(ownHost, "/etc/cirak/reg.cred")}))
	if err != nil || len(s.OwnRegistries) != 1 || s.OwnRegistries[0].Host != ownHost || s.OwnRegistries[0].CredentialFile != "/etc/cirak/reg.cred" {
		t.Fatalf("%+v %v", s, err)
	}
	if s, err = SettingsFromEnv(regEnv(map[string]string{EnvOwnRegistries: own(ownHost, "")})); err != nil || s.OwnRegistries[0].CredentialFile != "" {
		t.Fatalf("an own registry without a credential (an anonymous pull): %+v %v", s, err)
	}
}

func TestAnOwnRegistryRefusesWhatIsNotAHostOrAReference(t *testing.T) {
	for name, v := range map[string]string{
		"scheme":         own("https://reg.example.test", ""),
		"plain http":     own("http://reg.example.test", ""),
		"a path":         own("reg.example.test/team", ""),
		"upper case":     own("Reg.Example.test", ""),
		"relative ref":   own(ownHost, "reg.cred"),
		"unclean ref":    own(ownHost, "/etc/cirak/../x"),
		"a value":        own(ownHost, "hunter2-looks-like-a-secret"),
		"not an array":   `{"host":"reg.example.test"}`,
		"empty array":    `[]`,
		"empty host":     own("", ""),
		"two same hosts": `[{"host":"a.example.test"},{"host":"a.example.test"}]`,
		"unknown key":    `[{"host":"a.example.test","mirror":"b"}]`,
		"duplicate key":  `[{"host":"a.example.test","host":"b.example.test"}]`,
		"null":           `[{"host":"a.example.test","credential_file":null}]`,
		"trailing":       own(ownHost, "") + " x",
		"nine":           `[{"host":"a1.test"},{"host":"a2.test"},{"host":"a3.test"},{"host":"a4.test"},{"host":"a5.test"},{"host":"a6.test"},{"host":"a7.test"},{"host":"a8.test"},{"host":"a9.test"}]`,
	} {
		if _, err := SettingsFromEnv(regEnv(map[string]string{EnvOwnRegistries: v})); err == nil {
			t.Errorf("%s was accepted: %s", name, v)
		}
	}
}

// A credential value (a password, a token, an auth string) is never a field: only a file reference, and the refusal never repeats the value.
func TestACredentialValueIsRefusedAndNeverRepeated(t *testing.T) {
	for _, key := range []string{"password", "token", "auth", "credential", "credentials", "username", "secret"} {
		_, err := SettingsFromEnv(regEnv(map[string]string{EnvOwnRegistries: `[{"host":"` + ownHost + `","` + key + `":"hunter2-FAKE"}]`}))
		if err == nil {
			t.Errorf("an inline %q was accepted", key)
			continue
		}
		if strings.Contains(err.Error(), "hunter2") {
			t.Errorf("the refusal repeats the value: %v", err)
		}
	}
	_, err := SettingsFromEnv(regEnv(map[string]string{EnvOwnRegistries: own(ownHost, "hunter2-FAKE")}))
	if err == nil || strings.Contains(err.Error(), "hunter2") {
		t.Errorf("a value in credential_file: %v", err)
	}
}

// TLS is required: there is no insecure switch (the ADR does not allow one; DESIGN-QUESTION in the as-built note).
func TestThereIsNoInsecureSwitch(t *testing.T) {
	for _, key := range []string{"insecure", "insecure_loopback", "allow_http", "tls", "plain_http"} {
		if _, err := SettingsFromEnv(regEnv(map[string]string{EnvOwnRegistries: `[{"host":"localhost:5000","` + key + `":true}]`})); err == nil {
			t.Errorf("%q was accepted", key)
		}
	}
	if _, err := SettingsFromEnv(regEnv(map[string]string{EnvOwnRegistries: own("localhost:5000", "")})); err != nil {
		t.Errorf("a loopback registry (still over TLS) is a host like another: %v", err)
	}
}

func TestAHostIsEitherGlobalOrOwn(t *testing.T) {
	_, err := SettingsFromEnv(regEnv(map[string]string{EnvRegistryAllow: "ghcr.io," + ownHost, EnvOwnRegistries: own(ownHost, "")}))
	if err == nil {
		t.Fatal("a host both in the global allowlist and own was accepted")
	}
	if _, err := SettingsFromEnv(envOf(map[string]string{EnvOwnRegistries: own(ownHost, "")})); err == nil {
		t.Error("own registries with the host provider were accepted")
	}
}

func TestTheCredentialFileIsCheckedByItsModeAndNeverRead(t *testing.T) {
	dir := t.TempDir()
	uid := uint32(os.Geteuid())
	good := filepath.Join(dir, "good.cred")
	if err := os.WriteFile(good, []byte("FAKE-SECRET-CONTENT"), 0o600); err != nil {
		t.Fatal(err)
	}
	wide := filepath.Join(dir, "wide.cred")
	if err := os.WriteFile(wide, []byte("FAKE-SECRET-CONTENT"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(wide, 0o644); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "link.cred")
	if err := os.Symlink(good, link); err != nil {
		t.Fatal(err)
	}
	empty := filepath.Join(dir, "empty.cred")
	if err := os.WriteFile(empty, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	unreadable := filepath.Join(dir, "unreadable.cred") // mode 0600 but never opened: a check that opened it would still pass here, so the content test below is the evidence
	if err := os.WriteFile(unreadable, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	mk := func(p string) Settings {
		return Settings{OwnRegistries: []OwnRegistry{{Host: ownHost, CredentialFile: p}}}
	}
	if err := CheckOwnRegistryCredentials(mk(good), uid, ownerOfFile); err != nil {
		t.Errorf("a 0600 file of the user: %v", err)
	}
	if err := CheckOwnRegistryCredentials(Settings{OwnRegistries: []OwnRegistry{{Host: ownHost}}}, uid, ownerOfFile); err != nil {
		t.Errorf("no reference, nothing to check: %v", err)
	}
	for name, p := range map[string]string{"wide": wide, "symlink": link, "missing": filepath.Join(dir, "none"), "directory": dir, "empty": empty} {
		err := CheckOwnRegistryCredentials(mk(p), uid, ownerOfFile)
		if err == nil {
			t.Errorf("%s was accepted", name)
			continue
		}
		if strings.Contains(err.Error(), "FAKE-SECRET-CONTENT") {
			t.Errorf("%s: the refusal repeats the content: %v", name, err)
		}
	}
	if err := CheckOwnRegistryCredentials(mk(good), uid+1, ownerOfFile); err == nil {
		t.Error("a file of another uid was accepted")
	}
}

func dev(reg *Registries, image string) Template {
	return Template{Version: 1, Image: image, Registries: reg}
}

func img(host, repo string) string { return host + "/" + repo + "@" + d64 }

func settingsWith(allow []string, own ...string) Settings {
	s := Settings{Provider: "docker", RegistryAllow: allow}
	for _, h := range own {
		s.OwnRegistries = append(s.OwnRegistries, OwnRegistry{Host: h, CredentialFile: "/etc/cirak/" + h + ".cred"})
	}
	return s
}

func TestWithoutAnAllowlistGlobalRegistriesWorkAsBefore(t *testing.T) {
	e, err := settingsWith(nil).EffectiveRegistries(dev(nil, ""))
	if err != nil || !e.Global || e.GlobalHosts != nil {
		t.Fatalf("%+v %v", e, err)
	}
	for _, im := range []string{img("docker.io", "library/golang"), "library/golang@" + d64, "golang@" + d64, img("ghcr.io", "o/r"), img("mcr.microsoft.com", "devcontainers/go"), img("quay.io", "o/r")} {
		if src, err := e.CheckImage(im); err != nil || src != "global" {
			t.Errorf("%s: %q %v", im, src, err)
		}
	}
}

func TestADigestIsRequired(t *testing.T) {
	s := settingsWith(nil, ownHost)
	e, _ := s.EffectiveRegistries(dev(&Registries{Global: true, Own: []string{ownHost + "/team"}}, ""))
	for _, im := range []string{ownHost + "/team/go:1.23", ownHost + "/team/go", "ghcr.io/o/r:latest", "ghcr.io/o/r", ownHost + "/team/go@sha256:abc", ownHost + "/team/go:1@" + d64, ownHost + "/team/go@sha512:" + strings.Repeat("a", 64)} {
		if _, err := e.CheckImage(im); err == nil {
			t.Errorf("%q was accepted without a valid digest", im)
		}
	}
	if src, err := e.CheckImage(img(ownHost, "team/go")); err != nil || src != "own" {
		t.Errorf("by digest: %q %v", src, err)
	}
}

func TestTheGlobalAllowlistRestrictsGlobalRegistriesOnly(t *testing.T) {
	s := settingsWith([]string{"ghcr.io", "mcr.microsoft.com"}, ownHost)
	e, err := s.EffectiveRegistries(dev(&Registries{Global: true, Own: []string{ownHost + "/team"}}, ""))
	if err != nil || len(e.GlobalHosts) != 2 {
		t.Fatalf("%+v %v", e, err)
	}
	for im, want := range map[string]string{img("ghcr.io", "o/r"): "global", img("mcr.microsoft.com", "x/y"): "global", img(ownHost, "team/go"): "own"} {
		if src, err := e.CheckImage(im); err != nil || src != want {
			t.Errorf("%s: %q %v", im, src, err)
		}
	}
	for _, im := range []string{img("docker.io", "library/golang"), "golang@" + d64, img("quay.io", "o/r"), img("ghcr.io.evil.test", "o/r"), img("evilghcr.io", "o/r")} {
		if _, err := e.CheckImage(im); err == nil {
			t.Errorf("%s passed the allowlist", im)
		}
	}
}

// Our own registry is an additional trusted source, never a gate: an image of a global registry does not have to come through it.
func TestTheOwnRegistryIsNeverMandatory(t *testing.T) {
	s := settingsWith(nil, ownHost)
	e, err := s.EffectiveRegistries(dev(&Registries{Global: true, Own: []string{ownHost + "/team"}}, ""))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.CheckImage(img("ghcr.io", "o/r")); err != nil {
		t.Errorf("a global image with an own registry configured: %v", err)
	}
	e, _ = s.EffectiveRegistries(dev(nil, ""))
	if _, err := e.CheckImage(img("ghcr.io", "o/r")); err != nil {
		t.Errorf("a template that does not name the own registry: %v", err)
	}
	if _, err := e.CheckImage(img(ownHost, "team/go")); err == nil {
		t.Error("a template that does not list the own registry reached it")
	}
}

func TestAnOwnRepositoryIsAPathPrefix(t *testing.T) {
	s := settingsWith(nil, ownHost)
	e, _ := s.EffectiveRegistries(dev(&Registries{Own: []string{ownHost + "/team"}}, ""))
	for im, ok := range map[string]bool{img(ownHost, "team/go"): true, img(ownHost, "team/a/b"): true, img(ownHost, "team"): true, img(ownHost, "teamx/go"): false, img(ownHost, "other/go"): false, img(ownHost, "te/go"): false, img("ghcr.io", "team/go"): false} {
		_, err := e.CheckImage(im)
		if (err == nil) != ok {
			t.Errorf("%s: accepted=%v, want %v (%v)", im, err == nil, ok, err)
		}
	}
	if e.Global {
		t.Error("global:false was not kept")
	}
}

// The untrusted template keeps the global list: it gets no own registry it does not name, and the global allowlist binds it like every template.
func TestTheUntrustedTemplateKeepsTheGlobalList(t *testing.T) {
	s := settingsWith([]string{"ghcr.io"}, ownHost)
	e, err := s.EffectiveRegistries(dev(&Registries{Global: true}, ""))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.CheckImage(img("ghcr.io", "o/r")); err != nil {
		t.Errorf("a listed global registry: %v", err)
	}
	for _, im := range []string{img(ownHost, "team/go"), img("docker.io", "library/golang"), img("evil.test", "x/y")} {
		if _, err := e.CheckImage(im); err == nil {
			t.Errorf("%s reached an untrusted template", im)
		}
	}
	if len(e.Own) != 0 {
		t.Errorf("own registries of a template that names none: %+v", e.Own)
	}
}

func TestEveryTemplateIsCheckedAgainstTheConfiguration(t *testing.T) {
	good := &Templates{by: map[string]Template{
		"dev":       dev(&Registries{Global: true, Own: []string{ownHost + "/team"}}, img(ownHost, "team/go")),
		"untrusted": dev(&Registries{Global: true}, img("ghcr.io", "o/r")),
	}}
	s := settingsWith([]string{"ghcr.io"}, ownHost)
	if err := CheckTemplateRegistries(s, good); err != nil {
		t.Fatalf("%v", err)
	}
	bad := map[string]Template{
		"an own registry the Bridge does not know": dev(&Registries{Own: []string{"other.example.test/team"}}, ""),
		"an image outside the template's list":     dev(&Registries{Global: true}, img(ownHost, "team/go")),
		"an image outside the allowlist":           dev(nil, img("docker.io", "library/golang")),
		"global false with a global image":         dev(&Registries{Global: false}, img("ghcr.io", "o/r")),
	}
	for name, tpl := range bad {
		err := CheckTemplateRegistries(s, &Templates{by: map[string]Template{"t": tpl}})
		if err == nil {
			t.Errorf("%s was accepted", name)
		} else if !strings.Contains(err.Error(), `"t"`) {
			t.Errorf("%s: the refusal does not name the template: %v", name, err)
		}
	}
	if err := CheckTemplateRegistries(s, nil); err != nil {
		t.Errorf("no templates file: %v", err)
	}
}

func ownerOfFile(fi fs.FileInfo) (uint32, bool) {
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !ok {
		return 0, false
	}
	return st.Uid, true
}

// P3 roll-up (#1393), review #1347 F4: "no access for group or others" means a group-readable 0640 file is refused too, and the credential_file path has an exact bound.
func TestTheCredentialFileModeAndPathBounds(t *testing.T) {
	dir := t.TempDir()
	uid := uint32(os.Geteuid())
	for mode, ok := range map[os.FileMode]bool{0o600: true, 0o400: true, 0o640: false, 0o604: false, 0o660: false, 0o700: false} {
		p := filepath.Join(dir, fmt.Sprintf("m%04o.cred", mode))
		if err := os.WriteFile(p, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(p, mode); err != nil {
			t.Fatal(err)
		}
		err := CheckOwnRegistryCredentials(Settings{OwnRegistries: []OwnRegistry{{Host: ownHost, CredentialFile: p}}}, uid, ownerOfFile)
		if (err == nil) != ok {
			t.Errorf("mode %04o: accepted=%v, want %v (%v)", mode, err == nil, ok, err)
		}
	}
	pad := func(n int) string { return "/" + strings.Repeat("a", n-1) }
	if _, err := SettingsFromEnv(regEnv(map[string]string{EnvOwnRegistries: own(ownHost, pad(255))})); err != nil {
		t.Errorf("a 255-byte path: %v", err)
	}
	if _, err := SettingsFromEnv(regEnv(map[string]string{EnvOwnRegistries: own(ownHost, pad(256))})); err == nil {
		t.Error("a 256-byte path was accepted")
	}
}

// Review #1347 F3: a "." component is no repository name; a registry rejects it, and the image rule refuses it like "..".
func TestAnImageWithADotComponentIsRefused(t *testing.T) {
	for _, im := range []string{img(ownHost, "team/./x"), img(ownHost, "./x"), img(ownHost, "team/.")} {
		if validImage(im) {
			t.Errorf("%s was accepted", im)
		}
	}
	if !validImage(img(ownHost, "team/x.y")) || !validImage(img(ownHost, "team/.hidden")) {
		t.Error("a name with a dot inside a component was refused")
	}
}
