package ocrender

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const canary = "sk-CANARY-0123456789abcdef-NEVER-SHOWN"

const good = `{
 "model": "acme/big-1",
 "small_model": "acme/small-1",
 "provider": {
  "acme": {
   "name": "Acme",
   "options": {"apiKey": {"secret": "acme_key"}, "baseURL": "https://api.acme.example/v1"},
   "models": {"big-1": {"name": "Big"}, "small-1": {}}
  }
 },
 "agent": {
  "review": {"description": "Reviews", "model": "acme/big-1", "prompt": "Be brief.", "temperature": 0.2}
 }
}`

// the same body with every key order changed and spaces added
const goodShuffled = `{"agent":{"review":{"temperature":0.2,"prompt":"Be brief.","model":"acme/big-1","description":"Reviews"}},
"provider":{"acme":{"models":{"small-1":{},"big-1":{"name":"Big"}},"options":{"baseURL":"https://api.acme.example/v1","apiKey":{"secret":"acme_key"}},"name":"Acme"}},
"small_model":"acme/small-1","model":"acme/big-1"}`

// The golden file: the render is deterministic, byte for byte.
const golden = `{
  "model": "acme/big-1",
  "small_model": "acme/small-1",
  "provider": {
    "acme": {
      "name": "Acme",
      "options": {
        "apiKey": "` + canary + `",
        "baseURL": "https://api.acme.example/v1"
      },
      "models": {
        "big-1": {
          "name": "Big"
        },
        "small-1": {}
      }
    }
  },
  "agent": {
    "review": {
      "description": "Reviews",
      "model": "acme/big-1",
      "prompt": "Be brief.",
      "temperature": 0.2
    }
  }
}
`

func resolver(m map[string]string) func(string) (string, error) {
	return func(n string) (string, error) {
		v, ok := m[n]
		if !ok {
			return "", ErrMissingSecret
		}
		return v, nil
	}
}

func TestTheClosedSchemaIsAccepted(t *testing.T) {
	b, err := Decode([]byte(good))
	if err != nil {
		t.Fatal(err)
	}
	if refs := b.SecretRefs(); len(refs) != 1 || refs[0] != "acme_key" {
		t.Errorf("refs %v", refs)
	}
}

func TestTheRenderIsDeterministicAndMatchesTheGolden(t *testing.T) {
	for _, in := range []string{good, goodShuffled} {
		b, err := Decode([]byte(in))
		if err != nil {
			t.Fatal(err)
		}
		out, err := Render(b, resolver(map[string]string{"acme_key": canary}))
		if err != nil {
			t.Fatal(err)
		}
		if string(out) != golden {
			t.Errorf("render differs from the golden:\n%s", out)
		}
	}
	// the canonical form (what is stored) is the same for both and holds the reference, never a value
	c1, err1 := Canonical([]byte(good))
	c2, err2 := Canonical([]byte(goodShuffled))
	if err1 != nil || err2 != nil || !bytes.Equal(c1, c2) {
		t.Fatalf("canonical forms differ: %v %v\n%s\n%s", err1, err2, c1, c2)
	}
	if !bytes.Contains(c1, []byte(`"secret": "acme_key"`)) || bytes.Contains(c1, []byte(canary)) {
		t.Errorf("canonical form %s", c1)
	}
	if again, err := Canonical(c1); err != nil || !bytes.Equal(again, c1) {
		t.Errorf("canonical form is not a fixed point: %v", err)
	}
}

func TestAKeyOutsideTheClosedListIsRefused(t *testing.T) {
	// every key that could widen the pinned posture (ADR-038 7.3), at every level, and a case variant
	wrap := func(top, prov, opt, mod, agent string) string {
		j := func(k, v string) string {
			if k == "" {
				return ""
			}
			return `,"` + k + `":` + v
		}
		return `{"model":"acme/big-1"` + j(top, `{}`) + `,"provider":{"acme":{"options":{"apiKey":{"secret":"acme_key"}` + j(opt, `{}`) + `}` + j(prov, `{}`) + `,"models":{"big-1":{` + strings.TrimPrefix(j(mod, `{}`), ",") + `}}}},"agent":{"a":{"description":"d"` + j(agent, `{}`) + `}}}`
	}
	for _, k := range []string{"permission", "tools", "mcp", "plugin", "command", "instructions", "lsp", "formatter", "share", "autoupdate", "keybinds", "theme", "server", "watcher", "experimental", "disabled_providers", "enabled_providers", "username", "layout", "snapshot", "$schema", "Permission", "PERMISSION", "agent "} {
		for level, body := range map[string]string{
			"top": wrap(k, "", "", "", ""), "provider": wrap("", k, "", "", ""), "options": wrap("", "", k, "", ""),
			"model": wrap("", "", "", k, ""), "agent": wrap("", "", "", "", k),
		} {
			if _, err := Decode([]byte(body)); !errors.Is(err, ErrKey) {
				t.Errorf("%q at %s: %v", k, level, err)
			}
		}
	}
	// the harmless body of the helper is accepted, so the refusals above come from the key and nothing else
	if _, err := Decode([]byte(wrap("", "", "", "", ""))); err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{"headers", "timeout", "npm", "env", "whitelist", "blacklist", "limit", "mode", "disable", "maxSteps", "tool", "top_p", "color", "options"} {
		for level, body := range map[string]string{"provider": wrap("", k, "", "", ""), "options": wrap("", "", k, "", ""), "model": wrap("", "", "", k, ""), "agent": wrap("", "", "", "", k)} {
			if k == "options" && level == "provider" {
				continue // options is a key of a provider
			}
			if _, err := Decode([]byte(body)); err == nil {
				t.Errorf("%q at %s was accepted", k, level)
			}
		}
	}
}

func TestAKeyIsNeverALiteral(t *testing.T) {
	for _, v := range []string{`"` + canary + `"`, `"sk-x"`, `""`, `null`, `7`, `{}`, `{"secret":""}`, `{"secret":"Bad Name"}`, `{"secret":"a","value":"b"}`, `{"Secret":"a"}`, `{"secret":["a"]}`, `["a"]`} {
		body := `{"provider":{"acme":{"options":{"apiKey":` + v + `},"models":{"m":{}}}}}`
		if _, err := Decode([]byte(body)); err == nil {
			t.Errorf("apiKey %s was accepted", v)
		}
	}
	// a literal at no other place is possible either: the only string that reaches the render from a reference is the resolved one
	for _, body := range []string{
		`{"provider":{"acme":{"options":{"baseURL":"` + canary + `"},"models":{"m":{}}}}}`,
		`{"model":"` + canary + `"}`,
	} {
		if _, err := Decode([]byte(body)); err == nil {
			t.Errorf("%s accepted", body)
		}
	}
}

func TestBadBodiesAreRefused(t *testing.T) {
	long := strings.Repeat("a", 4097)
	for name, body := range map[string]string{
		"empty":            ``,
		"not an object":    `[]`,
		"null":             `null`,
		"trailing data":    good + ` {}`,
		"duplicate key":    `{"model":"a/b","model":"a/c"}`,
		"duplicate nested": `{"provider":{"a":{"models":{"m":{}},"models":{"n":{}}}}}`,
		"too big":          `{"model":"a/b","pad":"` + strings.Repeat("a", MaxBodyBytes) + `"}`,
		"bad model":        `{"model":"nope"}`,
		"bad provider id":  `{"provider":{"A B":{"models":{"m":{}}}}}`,
		"http base":        `{"provider":{"a":{"options":{"baseURL":"http://x.example"},"models":{"m":{}}}}}`,
		"userinfo base":    `{"provider":{"a":{"options":{"baseURL":"https://u:p@x.example"},"models":{"m":{}}}}}`,
		"query base":       `{"provider":{"a":{"options":{"baseURL":"https://x.example/?k=v"},"models":{"m":{}}}}}`,
		"long prompt":      `{"agent":{"a":{"description":"d","prompt":"` + long + `"}}}`,
		"control":          `{"agent":{"a":{"description":"a\u0007b"}}}`,
		"temperature":      `{"agent":{"a":{"description":"d","temperature":9}}}`,
		"agent model":      `{"agent":{"a":{"description":"d","model":"x y"}}}`,
		"too many agents":  manyAgents(17),
	} {
		if _, err := Decode([]byte(body)); err == nil {
			t.Errorf("%s was accepted", name)
		}
	}
	if _, err := Decode([]byte(manyAgents(16))); err != nil {
		t.Errorf("16 agents: %v", err)
	}
}

func manyAgents(n int) string {
	var sb strings.Builder
	sb.WriteString(`{"agent":{`)
	for i := 0; i < n; i++ {
		if i > 0 {
			sb.WriteString(",")
		}
		sb.WriteString(`"a` + string(rune('a'+i)) + `":{"description":"d"}`)
	}
	sb.WriteString(`}}`)
	return sb.String()
}

func TestAReferenceToAMissingSecretIsRefused(t *testing.T) {
	b, err := Decode([]byte(good))
	if err != nil {
		t.Fatal(err)
	}
	if err := b.Validate(func(string) bool { return false }); !errors.Is(err, ErrMissingSecret) {
		t.Errorf("validate: %v", err)
	}
	if err := b.Validate(func(n string) bool { return n == "acme_key" }); err != nil {
		t.Errorf("validate with the secret: %v", err)
	}
	// and again at render: nothing is produced
	out, err := Render(b, resolver(nil))
	if !errors.Is(err, ErrMissingSecret) || out != nil {
		t.Errorf("render: %q %v", out, err)
	}
}

func TestAResolvedValueThatCannotBeAKeyIsRefusedAndNeverEchoed(t *testing.T) {
	b, _ := Decode([]byte(good))
	for _, v := range []string{"", "a b", "a\nb", "a\"b", strings.Repeat("a", 4097), "a\\b"} {
		out, err := Render(b, resolver(map[string]string{"acme_key": v}))
		if !errors.Is(err, ErrValue) || out != nil {
			t.Errorf("value %q: %q %v", v, out, err)
		}
		if err != nil && strings.Contains(err.Error(), "a b") {
			t.Errorf("the error holds the value: %v", err)
		}
	}
	// a resolver's own error is replaced by a closed word, whatever it says
	out, err := Render(b, func(string) (string, error) { return "", errors.New("boom " + canary) })
	if err == nil || out != nil || strings.Contains(err.Error(), canary) || !errors.Is(err, ErrMissingSecret) {
		t.Errorf("%q %v", out, err)
	}
}

func TestTheRenderedFileIsAPrivateRegularFile(t *testing.T) {
	dir := t.TempDir()
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	b, _ := Decode([]byte(good))
	if err := RenderToDir(dir, b, resolver(map[string]string{"acme_key": canary})); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(dir, FileName)
	fi, err := os.Lstat(p)
	if err != nil || !fi.Mode().IsRegular() || fi.Mode().Perm() != 0o600 {
		t.Fatalf("%v %v", fi, err)
	}
	if got, _ := os.ReadFile(p); string(got) != golden {
		t.Errorf("file content %s", got)
	}
	ents, _ := os.ReadDir(dir)
	if len(ents) != 1 {
		t.Errorf("leftovers: %v", ents)
	}
	// a second render replaces the file (still 0600, no leftover)
	if err := RenderToDir(dir, b, resolver(map[string]string{"acme_key": canary + "2"})); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(p); !bytes.Contains(got, []byte(canary+"2")) {
		t.Errorf("not replaced")
	}
	if fi, _ := os.Lstat(p); fi.Mode().Perm() != 0o600 {
		t.Errorf("mode %v", fi.Mode())
	}
}

func TestARenderThatFailsLeavesNoFileAndTheOldOneStays(t *testing.T) {
	dir := t.TempDir()
	_ = os.Chmod(dir, 0o700)
	b, _ := Decode([]byte(good))
	if err := RenderToDir(dir, b, resolver(nil)); !errors.Is(err, ErrMissingSecret) {
		t.Fatal(err)
	}
	if ents, _ := os.ReadDir(dir); len(ents) != 0 {
		t.Errorf("a failed render left %v", ents)
	}
	if err := RenderToDir(dir, b, resolver(map[string]string{"acme_key": canary})); err != nil {
		t.Fatal(err)
	}
	if err := RenderToDir(dir, b, resolver(nil)); err == nil {
		t.Fatal("expected an error")
	}
	if got, _ := os.ReadFile(filepath.Join(dir, FileName)); string(got) != golden {
		t.Errorf("the old file did not stay: %s", got)
	}
}

func TestTheDirectoryAndThePathAreChecked(t *testing.T) {
	b, _ := Decode([]byte(good))
	res := resolver(map[string]string{"acme_key": canary})
	mk := func(mode os.FileMode) string {
		d := filepath.Join(t.TempDir(), "d")
		if err := os.Mkdir(d, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(d, mode); err != nil {
			t.Fatal(err)
		}
		return d
	}
	for _, mode := range []os.FileMode{0o755, 0o750, 0o701, 0o770} {
		d := mk(mode)
		if err := RenderToDir(d, b, res); !errors.Is(err, ErrDir) {
			t.Errorf("mode %o: %v", mode, err)
		}
		if ents, _ := os.ReadDir(d); len(ents) != 0 {
			t.Errorf("mode %o wrote %v", mode, ents)
		}
	}
	if err := RenderToDir(filepath.Join(t.TempDir(), "missing"), b, res); !errors.Is(err, ErrDir) {
		t.Errorf("missing dir: %v", err)
	}
	if err := RenderToDir("relative/dir", b, res); !errors.Is(err, ErrDir) {
		t.Errorf("relative dir: %v", err)
	}
	// a link in place of the directory is not followed
	real := mk(0o700)
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(real, link); err != nil {
		t.Fatal(err)
	}
	if err := RenderToDir(link, b, res); !errors.Is(err, ErrDir) {
		t.Errorf("linked dir: %v", err)
	}
	// a file in place of the directory
	f := filepath.Join(t.TempDir(), "f")
	_ = os.WriteFile(f, nil, 0o600)
	if err := RenderToDir(f, b, res); !errors.Is(err, ErrDir) {
		t.Errorf("file as dir: %v", err)
	}
	// a link at the final name is replaced, never followed
	d := mk(0o700)
	victim := filepath.Join(t.TempDir(), "victim")
	_ = os.WriteFile(victim, []byte("keep"), 0o600)
	if err := os.Symlink(victim, filepath.Join(d, FileName)); err != nil {
		t.Fatal(err)
	}
	if err := RenderToDir(d, b, res); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(victim); string(got) != "keep" {
		t.Errorf("the link was followed: %q", got)
	}
	if fi, _ := os.Lstat(filepath.Join(d, FileName)); !fi.Mode().IsRegular() {
		t.Errorf("not replaced by a regular file")
	}
}

func TestNoSecretIsReturnedByAnyErrorOfTheDecoder(t *testing.T) {
	for _, body := range []string{`{"provider":{"acme":{"options":{"apiKey":"` + canary + `"},"models":{"m":{}}}}}`, `{"` + canary + `":1}`, `{"model":"` + canary + `"}`} {
		_, err := Decode([]byte(body))
		if err == nil || strings.Contains(err.Error(), canary) {
			t.Errorf("%v", err)
		}
	}
}

// The temporary name is made exclusively: a file (or a link) already at that name is neither reused, truncated nor followed.
func TestTheTemporaryFileIsCreatedExclusively(t *testing.T) {
	b, _ := Decode([]byte(good))
	res := resolver(map[string]string{"acme_key": canary})
	old := randRead
	defer func() { randRead = old }()
	randRead = func(p []byte) (int, error) {
		for i := range p {
			p[i] = 0x11
		}
		return len(p), nil
	}
	dir := t.TempDir()
	_ = os.Chmod(dir, 0o700)
	tmp := filepath.Join(dir, "."+FileName+".1111111111111111.tmp")
	if err := os.WriteFile(tmp, []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := RenderToDir(dir, b, res); !errors.Is(err, ErrWrite) {
		t.Fatalf("%v", err)
	}
	if got, _ := os.ReadFile(tmp); string(got) != "old" {
		t.Errorf("the file at the temporary name was reused: %q", got)
	}
	if _, err := os.Lstat(filepath.Join(dir, FileName)); err == nil {
		t.Errorf("a target was written")
	}
}

// Review #1520 P2-4 (task #1525): a key reference never names a secret that holds a harness login; the refusal is made at Decode and again at Render.
func TestAKeyReferenceNeverNamesAReservedSecret(t *testing.T) {
	if len(ReservedSecretNames) != 2 || ReservedSecretNames[0] != "claude_oauth_token" || ReservedSecretNames[1] != "claude_credentials" {
		t.Fatalf("the reserved names changed: %v (PR #1515 uses the same ones)", ReservedSecretNames)
	}
	for _, n := range ReservedSecretNames {
		body := `{"provider":{"acme":{"options":{"apiKey":{"secret":"` + n + `"}}}}}`
		if _, err := Decode([]byte(body)); !errors.Is(err, ErrReserved) {
			t.Errorf("%s: decode %v", n, err)
		}
		// a Body made by hand, not by Decode, is refused by Render, and the resolver is never asked
		asked := false
		_, err := Render(&Body{Providers: map[string]Provider{"acme": {Name: "acme", KeyRef: n}}}, func(string) (string, error) { asked = true; return canary, nil })
		if !errors.Is(err, ErrReserved) || asked {
			t.Errorf("%s: render %v asked=%v", n, err, asked)
		}
	}
	// a name that only starts like a reserved one is an ordinary key
	for _, n := range []string{"claude_oauth_token2", "my_claude_credentials", "claude_oauth_toke"} {
		if _, err := Decode([]byte(`{"provider":{"acme":{"options":{"apiKey":{"secret":"` + n + `"}}}}}`)); err != nil {
			t.Errorf("%s: %v", n, err)
		}
	}
	if ErrReserved.Error() != "secret_reserved" {
		t.Errorf("the closed word: %v", ErrReserved)
	}
}
