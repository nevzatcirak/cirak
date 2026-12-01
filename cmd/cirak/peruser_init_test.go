package main

import (
	"fmt"
	"strings"
	"testing"
)

// D40 on the setup side: detection is per uid (root finds root's own OpenCode), the summary names the owner for
// root, and an explicit URL plus an explicit credential source is honoured for a listener of another uid.

func (h *ih) initAs(uid int, args ...string) int {
	h.t.Helper()
	d := h.deps()
	d.uid = uid
	orig := d.lookup
	d.lookup = func(name string) (userInfo, error) {
		u, err := orig(name)
		if name == "" {
			u.UID = uid // the invoking user is this uid: init writes the final files itself
		}
		return u, err
	}
	return runInit(args, d)
}

func TestD40ProcNetOwnerIsPerUidForRootToo(t *testing.T) {
	const head = "  sl  local_address rem_address   st tx_queue rx_queue tr tm->when retrnsmt   uid  timeout inode\n"
	line := func(port, uid int) string {
		return fmt.Sprintf("   0: 0100007F:%04X 00000000:0000 0A 00000000:00000000 00:00000000 00000000 %5d        0 12345 1 0000000000000000 100 0 0 10 0\n", port, uid)
	}
	cases := []struct {
		name       string
		text       string
		euid, want int
	}{
		{"root sees root's server as its own", head + line(4096, 0), 0, int(ownerSame)},
		{"root never takes a normal user's server", head + line(4096, 1001), 0, int(ownerForeign)},
		{"a normal user never takes root's server", head + line(4096, 0), 1001, int(ownerForeign)},
		{"user 1001 sees its own", head + line(4096, 1001), 1001, int(ownerSame)},
		{"user 1002 never takes 1001's", head + line(4096, 1001), 1002, int(ownerForeign)},
	}
	for _, c := range cases {
		if got := procNetOwner(c.text, 4096, c.euid); int(got) != c.want {
			t.Errorf("%s: got %d want %d", c.name, got, c.want)
		}
	}
}

func TestD40RootSummaryNamesTheOwnerAndNormalUsersGetNoOwnerRow(t *testing.T) {
	for _, tc := range []struct {
		uid  int
		want bool
	}{{0, true}, {1001, false}} {
		h := newIH(t)
		h.owner = map[int]ownerState{4097: ownerSame} // the owner lookup of the invoking uid says: yours
		ws := h.dir("ws", 0o755)
		h.cwd = ws
		h.tty = true
		h.stdin = "\n\n"
		// the exit code is not the point here: the fake uid is not the real owner of the files, so the final config
		// check may refuse; the summary is printed before anything is written
		h.initAs(tc.uid)
		sum := s2Summary(h)
		if got := strings.Contains(sum, "  owner        root\n"); got != tc.want {
			t.Errorf("uid %d: owner row present=%v want %v:\n%s", tc.uid, got, tc.want, sum)
		}
		if !strings.Contains(sum, "http://127.0.0.1:4097") {
			t.Errorf("uid %d: the summary does not show the chosen server:\n%s", tc.uid, sum)
		}
	}
}

func TestD40RootAutoDetectNeverSelectsAnotherUsersServerAndNormalUsersNeverRoots(t *testing.T) {
	for _, uid := range []int{0, 1001} {
		h := newIH(t)
		h.owner = map[int]ownerState{4097: ownerForeign} // as the owner lookup answers for ANY other uid
		h.server = authServer("u", "p")
		h.env["OPENCODE_SERVER_USERNAME"] = "u"
		h.env["OPENCODE_SERVER_PASSWORD_FILE"] = h.pwFile("p\n")
		if code := h.initAs(uid, h.s2yes()...); code == 0 {
			t.Fatalf("uid %d: a foreign server was auto-selected:\n%s", uid, h.all())
		}
		for _, c := range h.probeCalls {
			if c.user != "" || c.password != "" {
				t.Errorf("uid %d: a credential reached an auto-detected foreign server: %+v", uid, c)
			}
		}
		h.nothingWritten()
	}
}

// ---- explicit wins (R2-2) ----

func foreignExplicit(t *testing.T, owner ownerState) *ih {
	t.Helper()
	h := newIH(t)
	h.owner = map[int]ownerState{4097: owner}
	h.server = authServer("envuser", "envpw")
	h.env["OPENCODE_SERVER_USERNAME"] = "envuser"
	return h
}

func TestD40ExplicitURLAndExplicitPasswordFileAreUsedForAForeignOwnerWithANotice(t *testing.T) {
	cases := map[string]func(h *ih) []string{
		"the flag": func(h *ih) []string {
			return h.s2yes("--opencode-url", "http://127.0.0.1:4097", "--opencode-password-file", h.pwFile("envpw\n"))
		},
		"the environment": func(h *ih) []string {
			h.env["OPENCODE_SERVER_PASSWORD_FILE"] = h.pwFile("envpw\n")
			return h.s2yes("--opencode-url", "http://127.0.0.1:4097")
		},
	}
	for name, mk := range cases {
		t.Run(name, func(t *testing.T) {
			h := foreignExplicit(t, ownerForeign)
			args := mk(h)
			if code := h.init(args...); code != 0 {
				t.Fatalf("exit %d\n%s", code, h.all())
			}
			if len(h.probeCalls) < 2 || h.probeCalls[0].user != "" || h.probeCalls[0].password != "" {
				t.Errorf("the signature probe must carry no credential: %+v", h.probeCalls)
			}
			if last := h.probeCalls[len(h.probeCalls)-1]; last.password != "envpw" || last.user != "envuser" {
				t.Errorf("the explicit credential was not used: %+v", h.probeCalls)
			}
			if !strings.Contains(h.out.String(), "owned by another user") || !strings.Contains(h.out.String(), "you chose both") {
				t.Errorf("no one-line notice:\n%s", h.out.String())
			}
			if !strings.Contains(h.configJSON(), `"password_file"`) || strings.Contains(h.all(), "envpw") {
				t.Errorf("the config must reference the file and nothing may print the password:\n%s", h.all())
			}
		})
	}
}

func TestD40ExplicitWithAnUnknownOwnerIsUsedWithAnUnverifiedNotice(t *testing.T) {
	h := foreignExplicit(t, ownerUnknown)
	if code := h.init(h.s2yes("--opencode-url", "http://127.0.0.1:4097", "--opencode-password-file", h.pwFile("envpw\n"))...); code != 0 {
		t.Fatalf("exit %d\n%s", code, h.all())
	}
	if !strings.Contains(h.out.String(), "owner could not be verified") {
		t.Errorf("no notice about the unverified owner:\n%s", h.out.String())
	}
}

func TestD40ExplicitPasswordFileAloneNeverReachesAnAutoDetectedForeignServer(t *testing.T) {
	h := foreignExplicit(t, ownerForeign)
	if code := h.init(h.s2yes("--opencode-password-file", h.pwFile("envpw\n"))...); code == 0 {
		t.Fatalf("an auto-detected foreign server was used:\n%s", h.all())
	}
	for _, c := range h.probeCalls {
		if c.user != "" || c.password != "" {
			t.Errorf("a credential reached an auto-detected foreign server: %+v", c)
		}
	}
}

func TestD40ATypedPasswordForAForeignServerNeedsTheFlagAndAConfirmation(t *testing.T) {
	typed := func(h *ih, stdin string, args ...string) int {
		ws := h.dir("ws", 0o755)
		h.tty = true
		h.passwords = []string{"good"}
		h.stdin = strings.Replace(stdin, "WS", ws, 1)
		return h.init(args...)
	}
	t.Run("--opencode-url and y: sent", func(t *testing.T) {
		h := newIH(t)
		h.owner = map[int]ownerState{4097: ownerForeign}
		h.server = authServer("ocuser", "good")
		if code := typed(h, "WS\ny\nocuser\n\n\n", "--opencode-url", "http://127.0.0.1:4097"); code != 0 {
			t.Fatalf("exit %d\n%s", code, h.all())
		}
		if last := h.probeCalls[len(h.probeCalls)-1]; last.password != "good" {
			t.Errorf("the typed password was not used after the confirmation: %+v", h.probeCalls)
		}
		if !strings.Contains(h.out.String(), "owned by another user") || !strings.Contains(h.out.String(), "[y/N]") {
			t.Errorf("no confirmation question:\n%s", h.out.String())
		}
	})
	t.Run("--opencode-url and n: nothing sent, nothing written", func(t *testing.T) {
		h := newIH(t)
		h.owner = map[int]ownerState{4097: ownerForeign}
		h.server = authServer("ocuser", "good")
		if code := typed(h, "WS\nn\nocuser\n\n\n", "--opencode-url", "http://127.0.0.1:4097"); code != 1 {
			t.Fatalf("exit %d\n%s", code, h.all())
		}
		for _, c := range h.probeCalls {
			if c.user != "" || c.password != "" {
				t.Errorf("a credential was sent after a refusal: %+v", c)
			}
		}
		h.nothingWritten()
	})
	t.Run("an empty answer is no", func(t *testing.T) {
		h := newIH(t)
		h.owner = map[int]ownerState{4097: ownerForeign}
		h.server = authServer("ocuser", "good")
		if code := typed(h, "WS\n\nocuser\n\n\n", "--opencode-url", "http://127.0.0.1:4097"); code != 1 {
			t.Fatalf("exit %d\n%s", code, h.all())
		}
		for _, c := range h.probeCalls {
			if c.password != "" {
				t.Errorf("sent without a yes: %+v", c)
			}
		}
	})
	t.Run("a URL typed at the question is not the flag: refused without a confirmation", func(t *testing.T) {
		h := newIH(t)
		h.owner = map[int]ownerState{4096: ownerForeign}
		h.server = authServer("ocuser", "good")
		if code := typed(h, "WS\nhttp://127.0.0.1:4096\ny\nocuser\n\n\n"); code != 1 {
			t.Fatalf("exit %d\n%s", code, h.all())
		}
		for _, c := range h.probeCalls {
			if c.password != "" {
				t.Errorf("a typed password reached a foreign server without --opencode-url: %+v", c)
			}
		}
		if !strings.Contains(h.all(), "--opencode-url") {
			t.Errorf("the refusal does not name the flag:\n%s", h.all())
		}
	})
}

func TestD40TwoUsersGetTheirOwnConfigStateAndPortSearch(t *testing.T) {
	var cfgs []string
	for i, uid := range []int{1001, 1002} {
		h := newIH(t)
		h.freePort = 8080 + i // the first user's Bridge holds 8080 once started
		ws := h.dir("ws", 0o755)
		h.cwd = ws
		h.tty = true
		h.stdin = "\n\n"
		_ = uid // two independent users: each has its own base directory, XDG dirs and busy-port view
		if code := h.init(); code != 0 {
			t.Fatalf("user %d: exit %d\n%s", i+1, code, h.all())
		}
		cfgs = append(cfgs, strings.ReplaceAll(readF(t, h.cfgPathDefault()), h.base, "<BASE>"))
		if !strings.Contains(cfgs[i], fmt.Sprintf("127.0.0.1:%d", 8080+i)) {
			t.Errorf("uid %d: listen not the per-user free port:\n%s", uid, cfgs[i])
		}
		for _, want := range []string{"<BASE>/xdg-state/cirak", "<BASE>/xdg-config/cirak"} {
			if !strings.Contains(cfgs[i], want) {
				t.Errorf("uid %d: %q is not under the user's own dirs:\n%s", uid, want, cfgs[i])
			}
		}
	}
}

func TestD40AURLTypedAtTheQuestionIsNeverExplicitEvenWithAPasswordFile(t *testing.T) {
	h := newIH(t)
	ws := h.dir("ws", 0o755)
	h.tty = true
	h.owner = map[int]ownerState{4096: ownerForeign}
	h.server = authServer("envuser", "envpw")
	h.env["OPENCODE_SERVER_USERNAME"] = "envuser"
	h.env["OPENCODE_SERVER_PASSWORD_FILE"] = h.pwFile("envpw\n")
	h.stdin = "\n" + ws + "\nhttp://127.0.0.1:4096\n\n\n"
	if code := h.init(); code == 0 {
		t.Fatalf("a URL typed at the question was taken for an explicit choice:\n%s", h.all())
	}
	for _, c := range h.probeCalls {
		if c.user != "" || c.password != "" {
			t.Errorf("a credential reached a foreign listener chosen without --opencode-url: %+v", c)
		}
	}
	h.nothingWritten()
}

func TestD40AnApprovalDoesNotSurviveAChangeOfOwner(t *testing.T) {
	h := newIH(t)
	h.server = authServer("envuser", "envpw")
	h.env["OPENCODE_SERVER_USERNAME"] = "envuser"
	n := 0
	h.ownerFn = func(port int) ownerState {
		if port != 4097 {
			return ownerNone
		}
		n++
		if n <= 2 { // chosen, then the notice: another user's listener, knowingly
			return ownerForeign
		}
		return ownerUnknown // and then the answer changes (the listener moved, the lookup was lost)
	}
	if code := h.init(h.s2yes("--opencode-url", "http://127.0.0.1:4097", "--opencode-password-file", h.pwFile("envpw\n"))...); code == 0 {
		t.Fatalf("the credential was sent after the owner state changed:\n%s", h.all())
	}
	for _, c := range h.probeCalls {
		if c.password != "" {
			t.Errorf("a credential was sent after a change of owner: %+v", c)
		}
	}
	h.nothingWritten()
}
