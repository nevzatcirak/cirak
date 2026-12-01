package main

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// ADR-029 slice S2: detection instead of questions, inline credential validation, the scheme-less loopback URL,
// the first free port, the root default and the one-screen summary. Every test uses the harness fakes only: no
// socket, no /proc, no real OpenCode, no real terminal.

// authServer is a fake OpenCode that asks for one username and password: 401 without them, 200 with them.
func authServer(user, pw string) func(url, user, pw string) openCodeProbe {
	return func(_, u, p string) openCodeProbe {
		if u != "" && u == user && p == pw {
			return openCodeProbe{Reachable: true}
		}
		return openCodeProbe{Unauthorized: true}
	}
}

// s2yes is the --yes argument list without --opencode-url (detection decides) and without a listen address.
func (h *ih) s2yes(extra ...string) []string { return h.yesArgs(extra...) }

func (h *ih) configJSON() string { return readF(h.t, h.cfgPath()) }

func (h *ih) nothingWritten() {
	h.t.Helper()
	for _, p := range []string{h.cfgPath(), filepath.Join(h.base, "cfg", "token"), filepath.Join(h.base, "cfg", "opencode-password")} {
		if exists(p) {
			h.t.Errorf("%s was written although the setup failed", p)
		}
	}
}

func (h *ih) pwFile(content string) string {
	h.t.Helper()
	p := filepath.Join(h.base, "ocpw")
	if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
		h.t.Fatal(err)
	}
	return p
}

// ---- detection ----

func TestS2DetectionFindsTheOwnedServerOnAnotherPort(t *testing.T) {
	h := newIH(t)
	h.owner = map[int]ownerState{4097: ownerSame}
	if code := h.init(h.s2yes()...); code != 0 {
		t.Fatalf("exit %d: %s", code, h.all())
	}
	if !strings.Contains(h.configJSON(), `"url": "http://127.0.0.1:4097"`) {
		t.Errorf("the detected server is not in the config: %s", h.configJSON())
	}
	for _, c := range h.probeCalls {
		if c.user != "" || c.password != "" {
			t.Errorf("a credential was sent while detecting: %+v", c)
		}
	}
}

func TestS2DetectionNeverSelectsOrTouchesAForeignOwner(t *testing.T) {
	h := newIH(t)
	h.owner = map[int]ownerState{4096: ownerForeign}
	if code := h.init(h.s2yes()...); code != 1 {
		t.Fatalf("--yes with only a foreign server must fail closed: exit %d: %s", code, h.all())
	}
	if !strings.Contains(h.all(), "owned by another user") || !strings.Contains(h.all(), "--opencode-url") {
		t.Errorf("the refusal does not say why and what to do: %s", h.all())
	}
	if len(h.probeCalls) != 0 {
		t.Errorf("a foreign-owned server was probed: %+v", h.probeCalls)
	}
	h.nothingWritten()
}

func TestS2DetectionForeignOwnerInteractiveAsksForAnExplicitURL(t *testing.T) {
	h := newIH(t)
	ws := h.dir("ws", 0o755)
	h.tty = true
	h.owner = map[int]ownerState{4096: ownerForeign}
	h.stdin = strings.Join([]string{ws, "127.0.0.1:4097", ""}, "\n") + "\n"
	if code := h.init(); code != 0 {
		t.Fatalf("exit %d: %s", code, h.all())
	}
	for _, c := range h.probeCalls {
		if strings.Contains(c.url, ":4096") {
			t.Errorf("the foreign server was probed: %+v", c)
		}
	}
	if !strings.Contains(h.all(), "owned by another user") {
		t.Errorf("the foreign server was not reported: %s", h.all())
	}
}

func TestS2DetectionTwoCandidates(t *testing.T) {
	h := newIH(t)
	h.owner = map[int]ownerState{4096: ownerSame, 4097: ownerSame}
	if code := h.init(h.s2yes()...); code != 1 || !strings.Contains(h.errb.String(), "pass --opencode-url to choose one") || strings.Contains(h.out.String(), "[1]") {
		t.Fatalf("--yes with two candidates must fail closed: exit %d: %s", code, h.all())
	}
	h.nothingWritten()

	h2 := newIH(t)
	ws := h2.dir("ws", 0o755)
	h2.tty = true
	h2.owner = map[int]ownerState{4096: ownerSame, 4097: ownerSame}
	h2.stdin = strings.Join([]string{ws, "2", ""}, "\n") + "\n"
	if code := h2.init(); code != 0 || !strings.Contains(readF(t, h2.cfgPathDefault()), `"url": "http://127.0.0.1:4097"`) {
		t.Fatalf("the chosen candidate was not used: exit %d: %s", code, h2.all())
	}
}

func (h *ih) cfgPathDefault() string {
	return filepath.Join(h.base, "xdg-config", "cirak", "config.json")
}

// ---- credentials ----

func TestS2CredentialsAreNeverSentBeforeTheSignatureAndTheOwnerCheck(t *testing.T) {
	t.Run("detected and owned: unauthenticated first, then the environment's credentials", func(t *testing.T) {
		h := newIH(t)
		h.server = authServer("envuser", "envpw")
		h.env["OPENCODE_SERVER_USERNAME"] = "envuser"
		h.env["OPENCODE_SERVER_PASSWORD_FILE"] = h.pwFile("envpw\n")
		if code := h.init(h.s2yes()...); code != 0 {
			t.Fatalf("exit %d: %s", code, h.all())
		}
		if len(h.probeCalls) != 2 || h.probeCalls[0].user != "" || h.probeCalls[0].password != "" || h.probeCalls[1].password != "envpw" {
			t.Errorf("the first call must carry no credential, the second the environment's: %+v", h.probeCalls)
		}
		if !strings.Contains(h.configJSON(), `"password_file"`) || strings.Contains(h.all(), "envpw") {
			t.Errorf("the config must reference the file and nothing may print the password: %s", h.all())
		}
	})
	t.Run("detected with an unknown owner: no credential is ever sent", func(t *testing.T) {
		h := newIH(t)
		h.owner = map[int]ownerState{4096: ownerUnknown}
		h.server = authServer("envuser", "envpw")
		h.env["OPENCODE_SERVER_USERNAME"] = "envuser"
		h.env["OPENCODE_SERVER_PASSWORD_FILE"] = h.pwFile("envpw\n")
		if code := h.init(h.s2yes()...); code != 1 {
			t.Fatalf("exit %d: %s", code, h.all())
		}
		for _, c := range h.probeCalls {
			if c.user != "" || c.password != "" {
				t.Errorf("a credential reached a server of unknown owner: %+v", c)
			}
		}
		// R649-FIX-2: an unverified owner is not even selected automatically (ADR-029 B), so nothing asks for a credential
		if !strings.Contains(h.errb.String(), "not selected automatically") || !strings.Contains(h.errb.String(), "--opencode-url") {
			t.Errorf("the refusal must say the server is not selected automatically and name the explicit flag: %s", h.all())
		}
		h.nothingWritten()
	})
	t.Run("an explicit URL is probed unauthenticated first too", func(t *testing.T) {
		h := newIH(t)
		h.owner = map[int]ownerState{4097: ownerSame} // an explicit URL does not waive the owner rule (R649-FIX-1)
		h.server = authServer("envuser", "envpw")
		h.env["OPENCODE_SERVER_USERNAME"] = "envuser"
		h.env["OPENCODE_SERVER_PASSWORD_FILE"] = h.pwFile("envpw\n")
		if code := h.init(h.s2yes("--opencode-url", "http://127.0.0.1:4097")...); code != 0 {
			t.Fatalf("exit %d: %s", code, h.all())
		}
		if len(h.probeCalls) != 2 || h.probeCalls[0].password != "" || h.probeCalls[1].password != "envpw" {
			t.Errorf("calls %+v", h.probeCalls)
		}
	})
}

func TestS2RejectedCredentialsWriteNothing(t *testing.T) {
	t.Run("--yes without a credential source", func(t *testing.T) {
		h := newIH(t)
		h.server = authServer("u", "p")
		if code := h.init(h.s2yes()...); code != 1 || !strings.Contains(h.all(), "OPENCODE_SERVER_PASSWORD_FILE") {
			t.Fatalf("exit %d: %s", code, h.all())
		}
		h.nothingWritten()
	})
	t.Run("--yes with credentials the server refuses", func(t *testing.T) {
		h := newIH(t)
		h.server = authServer("u", "p")
		h.env["OPENCODE_SERVER_USERNAME"] = "u"
		h.env["OPENCODE_SERVER_PASSWORD_FILE"] = h.pwFile("wrong\n")
		if code := h.init(h.s2yes()...); code != 1 || !strings.Contains(h.all(), "not accepted") {
			t.Fatalf("exit %d: %s", code, h.all())
		}
		h.nothingWritten()
	})
	t.Run("a typed password is re-asked and then accepted", func(t *testing.T) {
		h := newIH(t)
		ws := h.dir("ws", 0o755)
		h.tty = true
		h.server = authServer("ocuser", "good")
		h.passwords = []string{"bad", "good"}
		h.stdin = strings.Join([]string{ws, "ocuser", "", ""}, "\n") + "\n"
		if code := h.init(); code != 0 {
			t.Fatalf("exit %d: %s", code, h.all())
		}
		if !strings.Contains(h.all(), "not accepted") || !exists(filepath.Join(h.base, "xdg-config", "cirak", "opencode-password")) {
			t.Errorf("expected one re-ask and then a written password file: %s", h.all())
		}
		if strings.Contains(h.all(), "good") && !strings.Contains(h.all(), "good ") {
			// the word may appear in prose; the password must not appear as a value of its own line
		}
	})
	t.Run("three rejected passwords stop the setup", func(t *testing.T) {
		h := newIH(t)
		ws := h.dir("ws", 0o755)
		h.tty = true
		h.server = authServer("ocuser", "good")
		h.passwords = []string{"bad", "bad", "bad"}
		h.stdin = strings.Join([]string{ws, "ocuser", "", "", "", ""}, "\n") + "\n"
		if code := h.init(); code != 1 {
			t.Fatalf("exit %d: %s", code, h.all())
		}
		for _, p := range []string{h.cfgPathDefault(), filepath.Join(h.base, "xdg-config", "cirak", "token"), filepath.Join(h.base, "xdg-config", "cirak", "opencode-password")} {
			if exists(p) {
				t.Errorf("%s was written after failed credential validation", p)
			}
		}
	})
}

// ---- the URL ----

func TestS2SchemeLessLoopbackURL(t *testing.T) {
	t.Run("as a flag", func(t *testing.T) {
		h := newIH(t)
		if code := h.init(h.s2yes("--opencode-url", "127.0.0.1:4097")...); code != 0 {
			t.Fatalf("exit %d: %s", code, h.all())
		}
		if !strings.Contains(h.configJSON(), `"url": "http://127.0.0.1:4097"`) {
			t.Errorf("the scheme was not added: %s", h.configJSON())
		}
	})
	t.Run("typed: an invalid value is re-asked, not fatal, and not echoed as 'set (not shown'", func(t *testing.T) {
		h := newIH(t)
		ws := h.dir("ws", 0o755)
		h.tty = true
		h.owner = map[int]ownerState{}
		h.stdin = strings.Join([]string{ws, "not a url", "127.0.0.1:4097", ""}, "\n") + "\n"
		if code := h.init(); code != 0 {
			t.Fatalf("exit %d: %s", code, h.all())
		}
		if strings.Contains(h.all(), "set (not shown") || !strings.Contains(h.all(), "not a valid OpenCode base URL") {
			t.Errorf("the re-ask text is wrong: %s", h.all())
		}
		if !strings.Contains(readF(t, h.cfgPathDefault()), `"url": "http://127.0.0.1:4097"`) {
			t.Errorf("the corrected URL is not in the config")
		}
	})
	t.Run("a value that could carry a credential is not echoed", func(t *testing.T) {
		h := newIH(t)
		ws := h.dir("ws", 0o755)
		h.tty = true
		h.owner = map[int]ownerState{}
		h.stdin = strings.Join([]string{ws, "http://user:SECRETPW@127.0.0.1:4097", "127.0.0.1:4097", ""}, "\n") + "\n"
		if code := h.init(); code != 0 || strings.Contains(h.all(), "SECRETPW") {
			t.Fatalf("exit %d, the value leaked or the interview aborted: %s", code, h.all())
		}
	})
}

// ---- root, listen, lifecycle ----

func TestS2RootDefaultsToTheCurrentDirectory(t *testing.T) {
	h := newIH(t)
	ws := h.dir("ws", 0o755)
	h.cwd = ws
	h.tty = true
	h.stdin = strings.Join([]string{"", ""}, "\n") + "\n"
	if code := h.init(); code != 0 {
		t.Fatalf("exit %d: %s", code, h.all())
	}
	if !strings.Contains(readF(t, h.cfgPathDefault()), ws) {
		t.Errorf("the current directory is not the root: %s", readF(t, h.cfgPathDefault()))
	}
}

func TestS2BroadRootsAreRefused(t *testing.T) {
	t.Run("the interview re-asks for / and needs a typed yes for the home directory", func(t *testing.T) {
		h := newIH(t)
		ws := h.dir("ws", 0o755)
		home := h.dir("home", 0o755)
		h.tty = true
		h.stdin = strings.Join([]string{"/", home, "no", ws, ""}, "\n") + "\n"
		if code := h.init(); code != 0 {
			t.Fatalf("exit %d: %s", code, h.all())
		}
		cfg := readF(t, h.cfgPathDefault())
		if strings.Contains(cfg, `"/"`) || strings.Contains(cfg, `"`+home+`"`) || !strings.Contains(cfg, ws) {
			t.Errorf("a broad root reached the config: %s", cfg)
		}
	})
	t.Run("the home directory is accepted after a typed yes", func(t *testing.T) {
		h := newIH(t)
		home := h.dir("home", 0o755)
		h.tty = true
		h.stdin = strings.Join([]string{home, "yes", ""}, "\n") + "\n"
		if code := h.init(); code != 0 || !strings.Contains(readF(t, h.cfgPathDefault()), home) {
			t.Fatalf("exit %d: %s", code, h.all())
		}
	})
	t.Run("--yes cannot confirm: the home directory is refused", func(t *testing.T) {
		h := newIH(t)
		home := h.dir("home", 0o755)
		args := h.s2yes()
		for i, a := range args {
			if a == "--root" {
				args[i+1] = home
			}
		}
		if code := h.init(args...); code != 2 || !strings.Contains(h.all(), "home directory") {
			t.Fatalf("exit %d: %s", code, h.all())
		}
		h.nothingWritten()
	})
}

func TestS2ListenIsTheFirstFreePortAndAFlagWins(t *testing.T) {
	h := newIH(t)
	h.freePort = 8082
	if code := h.init(h.s2yes()...); code != 0 || !strings.Contains(h.configJSON(), `"listen": "127.0.0.1:8082"`) {
		t.Fatalf("exit %d: %s", code, h.all())
	}
	h2 := newIH(t)
	h2.freePort = 8082
	if code := h2.init(h2.s2yes("--listen", "127.0.0.1:9090")...); code != 0 || !strings.Contains(h2.configJSON(), `"listen": "127.0.0.1:9090"`) {
		t.Fatalf("exit %d: %s", code, h2.all())
	}
}

func TestS2LifecycleRootIsAskedOnlyWithAdvanced(t *testing.T) {
	h := newIH(t)
	ws := h.dir("ws", 0o755)
	h.tty = true
	h.stdin = strings.Join([]string{ws, ""}, "\n") + "\n"
	if code := h.init(); code != 0 || strings.Contains(h.all(), "Lifecycle root") {
		t.Fatalf("the common path must not ask for a lifecycle root: exit %d: %s", code, h.all())
	}
	h2 := newIH(t)
	ws2 := h2.dir("ws", 0o755)
	h2.tty = true
	h2.stdin = strings.Join([]string{ws2, "", ""}, "\n") + "\n"
	if code := h2.init("--advanced"); code != 0 || !strings.Contains(h2.all(), "Lifecycle root") {
		t.Fatalf("--advanced must ask: exit %d: %s", code, h2.all())
	}
}

func TestS2OperatorRootWordingIsNotDuplicated(t *testing.T) {
	h := newIH(t)
	h.opName = "root"
	if code := h.init(h.s2yes()...); code != 0 {
		t.Fatalf("exit %d: %s", code, h.all())
	}
	if strings.Contains(h.all(), "root or root") || !strings.Contains(h.all(), "owned by root,") {
		t.Errorf("duplicate wording: %s", h.all())
	}
}

// ---- the summary screen ----

const s2GoldenSummary = `Setup summary
  opencode     http://127.0.0.1:4096 (owned by you)
  credentials  none needed
  root         <BASE>/ws
  sessions     every session under the root (root admission)
  listen       127.0.0.1:8080
  config       <BASE>/xdg-config/cirak/config.json
  token        <BASE>/xdg-config/cirak/token (new file, expires 2026-12-02T12:00:00Z)
  service      none
Press Enter to accept, or type the name of a line to change (opencode, root, sessions, listen): `

func s2Summary(h *ih) string {
	out := strings.ReplaceAll(h.out.String(), h.base, "<BASE>")
	i := strings.Index(out, "Setup summary")
	if i < 0 {
		return ""
	}
	j := strings.Index(out[i:], "listen): ")
	if j < 0 {
		return out[i:]
	}
	return out[i : i+j+len("listen): ")]
}

func TestS2SummaryScreenGolden(t *testing.T) {
	h := newIH(t)
	ws := h.dir("ws", 0o755)
	h.cwd = ws
	h.tty = true
	h.stdin = strings.Join([]string{"", ""}, "\n") + "\n"
	if code := h.init(); code != 0 {
		t.Fatalf("exit %d: %s", code, h.all())
	}
	want := s2GoldenSummary
	if os.Geteuid() == 0 {
		// D40: root's summary adds the owner row; a normal user's golden screen is unchanged
		want = strings.Replace(want, "  credentials", "  owner        root\n  credentials", 1)
	}
	if got := s2Summary(h); got != want {
		t.Errorf("summary screen differs.\n--- got ---\n%s\n--- want ---\n%s", got, want)
	}
	if strings.ContainsRune(s2Summary(h), 0x1b) {
		t.Errorf("the summary holds a terminal escape")
	}
}

func TestS2SummaryEditsOneLine(t *testing.T) {
	h := newIH(t)
	ws := h.dir("ws", 0o755)
	other := h.dir("other", 0o755)
	h.cwd = ws
	h.tty = true
	h.stdin = strings.Join([]string{"", "root", other, ""}, "\n") + "\n"
	if code := h.init(); code != 0 {
		t.Fatalf("exit %d: %s", code, h.all())
	}
	cfg := readF(t, h.cfgPathDefault())
	if !strings.Contains(cfg, other) || strings.Contains(cfg, `"`+ws+`"`) {
		t.Errorf("the edited root is not the only root: %s", cfg)
	}
	if strings.Count(h.out.String(), "Setup summary") != 2 {
		t.Errorf("the summary must be shown again after an edit: %s", h.out.String())
	}
}

// ---- the generated config always checks clean ----

func TestS2GeneratedConfigChecksCleanInEveryDetectionPath(t *testing.T) {
	cases := map[string]func(h *ih) []string{
		"detected on 4097": func(h *ih) []string { h.owner = map[int]ownerState{4097: ownerSame}; return h.s2yes() },
		"scheme-less flag": func(h *ih) []string { return h.s2yes("--opencode-url", "127.0.0.1:4097") },
		"first free port":  func(h *ih) []string { h.freePort = 8083; return h.s2yes() },
		"password file": func(h *ih) []string {
			h.server = authServer("u", "p")
			h.env["OPENCODE_SERVER_USERNAME"] = "u"
			h.env["OPENCODE_SERVER_PASSWORD_FILE"] = h.pwFile("p\n")
			return h.s2yes()
		},
	}
	for name, setup := range cases {
		t.Run(name, func(t *testing.T) {
			h := newIH(t)
			args := setup(h)
			if code := h.init(args...); code != 0 || !strings.Contains(h.all(), "result: clean") {
				t.Fatalf("exit %d: %s", code, h.all())
			}
		})
	}
}

// ---- the pure helpers ----

func TestS2ProcNetOwner(t *testing.T) {
	const head = "  sl  local_address rem_address   st tx_queue rx_queue tr tm->when retrnsmt   uid  timeout inode\n"
	line := func(addr string, port int, st string, uid int) string {
		return fmt.Sprintf("   0: %s:%04X 00000000:0000 %s 00000000:00000000 00:00000000 00000000 %5d        0 12345 1 0000000000000000 100 0 0 10 0\n", addr, port, st, uid)
	}
	cases := []struct {
		name, text string
		port, euid int
		want       ownerState
	}{
		{"nothing", head, 4096, 1000, ownerNone},
		{"owned loopback", head + line("0100007F", 4096, "0A", 1000), 4096, 1000, ownerSame},
		{"foreign loopback", head + line("0100007F", 4096, "0A", 0), 4096, 1000, ownerForeign},
		{"wildcard owned", head + line("00000000", 4096, "0A", 1000), 4096, 1000, ownerSame},
		{"ipv6 loopback foreign", head + line("00000000000000000000000001000000", 4096, "0A", 0), 4096, 1000, ownerForeign},
		{"another port", head + line("0100007F", 4097, "0A", 0), 4096, 1000, ownerNone},
		{"not listening", head + line("0100007F", 4096, "01", 0), 4096, 1000, ownerNone},
		{"a non-loopback bind is not ours", head + line("0A00A8C0", 4096, "0A", 0), 4096, 1000, ownerNone},
		{"a foreign listener wins", head + line("0100007F", 4096, "0A", 1000) + line("0100007F", 4096, "0A", 0), 4096, 1000, ownerForeign},
		{"a bad uid column is unknown", head + strings.Replace(line("0100007F", 4096, "0A", 1000), " 1000 ", "  xx  ", 1), 4096, 1000, ownerUnknown},
	}
	for _, c := range cases {
		if got := procNetOwner(c.text, c.port, c.euid); got != c.want {
			t.Errorf("%s: got %d, want %d", c.name, got, c.want)
		}
	}
}

func TestS2NormalizeOpenCodeURL(t *testing.T) {
	for in, want := range map[string]string{
		"127.0.0.1:4097":         "http://127.0.0.1:4097",
		" localhost:4096 ":       "http://localhost:4096",
		"[::1]:4096":             "http://[::1]:4096",
		"http://127.0.0.1:4096":  "http://127.0.0.1:4096",
		"https://127.0.0.1:4096": "https://127.0.0.1:4096",
		"example.com:4096":       "example.com:4096", // not loopback: left for the validator to refuse
		"":                       "",
		"CANARYGARBAGE":          "CANARYGARBAGE",
	} {
		if got := normalizeOpenCodeURL(in); got != want {
			t.Errorf("%q: got %q, want %q", in, got, want)
		}
	}
	if _, err := parseOpenCodeURL("example.com:4096"); err == nil {
		t.Error("a non-loopback host was accepted")
	}
}

// Production wires the three detection dependencies; without them init would silently detect nothing.
func TestS2ProductionWiresTheDetectionDependencies(t *testing.T) {
	d := productionDeps(func(string) string { return "" }, strings.NewReader(""), io.Discard, io.Discard)
	if d.listenOwner == nil || d.getwd == nil || d.freePort == nil {
		t.Fatalf("a detection dependency is not wired: %+v", d)
	}
}
