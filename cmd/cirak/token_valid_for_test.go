package main

import (
	"bytes"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/nevzatcirak/cirak/internal/security"
)

// Task #1203 (D72 item 4): `cirak token rotate --valid-for <Go duration>`. The default stays 168h (capped by limits.token_max_lifetime, as before); an explicit value is
// bounded by that limit (itself at most 720h) and above it the command refuses and names the key to raise; the length rule of a long-lived token holds. Fakes only.

func expiresOf(h *rotHarness) time.Time {
	h.t.Helper()
	_, e := h.configToken()
	x, err := time.Parse(time.RFC3339, e)
	if err != nil {
		h.t.Fatalf("token.expires %q: %v", e, err)
	}
	return x
}

func TestRotateValidForSetsTheDeadlineWithinTheLimit(t *testing.T) {
	for _, c := range []struct{ limit, valid, want string }{
		{"168h", "", "168h"}, // the default is unchanged
		{"24h", "", "24h"},   // and still capped by a smaller limit, silently, as before
		{"720h", "", "168h"}, // a larger limit does not lengthen the default
		{"168h", "168h", "168h"},
		{"168h", "24h", "24h"},
		{"168h", "1h30m", "1h30m0s"},
		{"720h", "720h", "720h"},
		{"720h", "336h", "336h"},
		{"720h", "1m", "1m"},
		{"24h", "24h", "24h"},
	} {
		h := newRotHarness(t)
		h.cfg.TokenMaxLifetime = c.limit
		var code int
		if c.valid == "" {
			code = h.rotate()
		} else {
			code = h.rotate("--valid-for", c.valid)
		}
		if code != 0 {
			t.Errorf("limit %s valid %q: exit %d: %s", c.limit, c.valid, code, h.all())
			continue
		}
		d, _ := time.ParseDuration(c.want)
		if got := expiresOf(h); !got.Equal(rotNow.Add(d)) {
			t.Errorf("limit %s valid %q: expires %s, want now+%s", c.limit, c.valid, got, c.want)
		}
	}
}

func TestRotateValidForAboveTheLimitRefusesAndNamesTheKeyToRaise(t *testing.T) {
	for _, c := range []struct{ limit, valid string }{{"168h", "720h"}, {"168h", "169h"}, {"24h", "25h"}, {"24h", "168h"}} {
		h := newRotHarness(t)
		h.cfg.TokenMaxLifetime = c.limit
		cfgBefore := readF(t, h.cfg.Path)
		files := strings.Join(h.tokenFiles(), ",")
		code := h.rotate("--valid-for", c.valid)
		if code == 0 {
			t.Errorf("limit %s valid %s: accepted", c.limit, c.valid)
			continue
		}
		msg := h.all()
		if !strings.Contains(msg, "limits.token_max_lifetime") || !strings.Contains(msg, c.limit) {
			t.Errorf("limit %s valid %s: the message does not name the key and its value: %q", c.limit, c.valid, msg)
		}
		if readF(t, h.cfg.Path) != cfgBefore || strings.Join(h.tokenFiles(), ",") != files {
			t.Errorf("limit %s valid %s: something was written", c.limit, c.valid)
		}
		if len(h.runner.calls) != 0 {
			t.Errorf("limit %s valid %s: a service command ran: %v", c.limit, c.valid, h.runner.calls)
		}
	}
}

func TestRotateValidForRefusesWhatIsNotAPositiveBoundedDuration(t *testing.T) {
	for _, v := range []string{"", "0", "0s", "0h", "-1h", "-24h", "abc", "1d", "7 days", "1h30", "NaN", "Inf", "1e3h", "721h", "720h1s", "9999h", "30s", "59s", "1ms", "--restart"} {
		h := newRotHarness(t)
		h.cfg.TokenMaxLifetime = "720h"
		cfgBefore := readF(t, h.cfg.Path)
		files := strings.Join(h.tokenFiles(), ",")
		code := h.rotate("--valid-for", v)
		if code != 2 {
			t.Errorf("--valid-for %q: exit %d, want 2 (a usage error): %s", v, code, h.all())
		}
		if !strings.Contains(h.errb.String(), "--valid-for") {
			t.Errorf("--valid-for %q: the message does not name the flag: %q", v, h.errb.String())
		}
		if readF(t, h.cfg.Path) != cfgBefore || strings.Join(h.tokenFiles(), ",") != files {
			t.Errorf("--valid-for %q: something was written", v)
		}
	}
}

// the length rule of a long-lived token (more than the default 24h needs at least MinLongLivedTokenLength characters) holds for every deadline the flag can set
func TestRotateValidForNeverMakesAShortTokenForALongDeadline(t *testing.T) {
	h := newRotHarness(t)
	h.cfg.TokenMaxLifetime = "720h"
	if code := h.rotate("--valid-for", "720h"); code != 0 {
		t.Fatalf("exit %d: %s", code, h.all())
	}
	tok := strings.TrimSpace(readF(t, h.newTokenPath()))
	if min := security.TokenMinLength(720 * time.Hour); len(tok) < min || len(tok) < security.MinLongLivedTokenLength {
		t.Fatalf("a 720h token has %d characters, the rule is %d", len(tok), min)
	}
	if !base64urlTok.MatchString(tok) {
		t.Fatalf("the token has the wrong shape")
	}
	if strings.Contains(h.all(), tok) {
		t.Fatal("the token was printed")
	}
	info, _ := os.Lstat(h.newTokenPath())
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("mode %v", info.Mode().Perm())
	}
}

func TestRotateHelpNamesValidForAndItsBounds(t *testing.T) {
	var out, errb bytes.Buffer
	h := newRotHarness(t)
	d := h.deps2()
	d.stdout, d.stderr = &out, &errb
	if code := runToken([]string{"rotate", "--help"}, d); code != 0 {
		t.Fatalf("exit %d", code)
	}
	for _, want := range []string{"--valid-for", "168h", "720h", "limits.token_max_lifetime", "may not exceed limits.token_max_lifetime (itself at most 720h)", "names the key to raise", "at least 1m"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("the help lacks %q: %s", want, out.String())
		}
	}
}

// doctor warns from 5 days before the deadline (it was 48 hours); the wording style is kept
func TestDoctorWarnsFromFiveDaysBeforeTheTokenDeadline(t *testing.T) {
	now := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	for _, c := range []struct {
		left time.Duration
		warn bool
		text string
	}{
		{-time.Hour, true, "token deadline passed"},
		{0, true, "token deadline passed"},
		{time.Hour, true, "token deadline in 1 hour(s)"},
		{47 * time.Hour, true, "token deadline in 47 hour(s)"},
		{48 * time.Hour, true, "token deadline in 48 hour(s)"},
		{5*24*time.Hour - time.Minute, true, "token deadline in 119 hour(s)"},
		{5 * 24 * time.Hour, false, "token deadline in 5 day(s)"},
		{10 * 24 * time.Hour, false, "token deadline in 10 day(s)"},
		{30 * 24 * time.Hour, false, "token deadline in 30 day(s)"},
	} {
		var out bytes.Buffer
		rep := &report{out: &out}
		env := func(k string) string {
			if k == "CIRAK_TOKEN_EXPIRES" {
				return now.Add(c.left).Format(time.RFC3339)
			}
			return ""
		}
		checkTokenDeadline(rep, env, now)
		if (rep.warnings == 1) != c.warn || !strings.Contains(out.String(), c.text) {
			t.Errorf("left %v: warnings %d, text %q, want warn=%v %q", c.left, rep.warnings, out.String(), c.warn, c.text)
		}
		if c.warn && c.left > 0 && !strings.Contains(out.String(), "cirak token rotate") {
			t.Errorf("left %v: the warning does not point at the rotation: %q", c.left, out.String())
		}
	}
}

// the documents say what the command does (QUICKSTART section 8, the help line, ADR-029)
func TestTheDocumentsNameValidForAndTheFiveDayWarning(t *testing.T) {
	for file, wants := range map[string][]string{
		"../../docs/QUICKSTART.md":                      {"cirak token rotate --valid-for", "**`--valid-for <duration>`**", "at most `limits.token_max_lifetime`", "720h", "names the key to raise", "warns from **5 days**", "MinLongLivedTokenLength", "`7d` is not one"},
		"../../docs/adr/ADR-029-zero-friction-setup.md": {"`--valid-for <Go duration>`", "task #1203", "warns from 5 days"},
		"help.go": {"--valid-for 168h", "limits.token_max_lifetime, at most 720h"},
	} {
		b, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		for _, w := range wants {
			if !strings.Contains(string(b), w) {
				t.Errorf("%s lacks %q", file, w)
			}
		}
	}
}
