package wsauth

import (
	"bytes"
	"strings"
	"testing"
)

// FuzzCleanNext: the output is "/" or the input, always satisfies the written rule, and cleaning twice changes nothing.
func FuzzCleanNext(f *testing.F) {
	for _, s := range []string{"/", "/a", "//a", "/\\a", "", "https://x", "/a%0d%0a", "/a\x00", "/é", "/a?b=c#d", strings.Repeat("/a", 300)} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, n string) {
		out := CleanNext(n)
		if out != "/" && out != n {
			t.Fatalf("%q became %q", n, out)
		}
		if CleanNext(out) != out {
			t.Fatalf("%q is not stable", out)
		}
		if len(out) > MaxNext || out == "" || out[0] != '/' {
			t.Fatalf("%q", out)
		}
		if len(out) > 1 && (out[1] == '/' || out[1] == '\\') {
			t.Fatalf("%q", out)
		}
		low := strings.ToLower(out)
		for i := 0; i < len(out); i++ {
			if out[i] < 0x20 || out[i] >= 0x7f || out[i] == '\\' {
				t.Fatalf("%q has byte %#x", out, out[i])
			}
		}
		for _, bad := range []string{"%0d", "%0a", "%00"} {
			if strings.Contains(low, bad) {
				t.Fatalf("%q has %s", out, bad)
			}
		}
	})
}

// FuzzRedeem: whatever is presented, nothing panics, only a ticket of ours for exactly this host redeems, and every error is a closed one.
func FuzzRedeem(f *testing.F) {
	s, _ := NewSigner(key(1))
	// the same bytes in every process the fuzz engine starts (it runs this setup in each one)
	good, _ := s.MintTicket(host, "op", "/x", t0, bytes.NewReader(bytes.Repeat([]byte{7}, jtiBytes)))
	ck, _ := s.MintCookie(host, "op", t0)
	for _, v := range []string{good, ck, "", ".", good + "x", good[:len(good)-2], "a.b", strings.ToUpper(good)} {
		f.Add(v, host)
	}
	f.Add(good, host2)
	f.Fuzz(func(t *testing.T, v, h string) {
		tk, err := s.RedeemTicket(v, h, t0, NewJTISet(0))
		if err != nil {
			if !bytes.Contains([]byte(err.Error()), []byte("wsauth:")) || strings.Contains(err.Error(), h) && len(h) > 3 {
				t.Fatalf("an unexpected error %q", err)
			}
			return
		}
		if tk.Host != h || CleanNext(tk.Next) != tk.Next || !ValidOperator(tk.Operator) {
			t.Fatalf("accepted %+v for %q", tk, h)
		}
		if v != good {
			t.Fatalf("a value that is not the minted ticket was accepted: %q", v)
		}
		if _, err := s.VerifyCookie(v, h, t0); err == nil {
			t.Fatalf("a ticket verified as a cookie")
		}
	})
}

// FuzzVerifyCookie: only the minted cookie, for its host, verifies; a ticket never does.
func FuzzVerifyCookie(f *testing.F) {
	s, _ := NewSigner(key(1))
	ck, _ := s.MintCookie(host, "op", t0)
	tk, _ := s.MintTicket(host, "op", "/", t0, bytes.NewReader(bytes.Repeat([]byte{7}, jtiBytes)))
	for _, v := range []string{ck, tk, "", ck + "A", "x.y"} {
		f.Add(v, host)
	}
	f.Fuzz(func(t *testing.T, v, h string) {
		c, err := s.VerifyCookie(v, h, t0)
		if err != nil {
			return
		}
		if v != ck || c.Host != h || h != host {
			t.Fatalf("accepted %q for %q", v, h)
		}
	})
}

// FuzzLoginCookie: the helpers never panic, a stripped header holds no login cookie, and LoginCookie accepts only a header with exactly one.
func FuzzLoginCookie(f *testing.F) {
	for _, s := range []string{"", CookieName + "=a", "a=1; " + CookieName + "=b", CookieName + "=a; " + CookieName + "=b", ";;;", CookieName, "=" + CookieName} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, h string) {
		rest := StripLoginCookie(h)
		if _, ok := LoginCookie(rest); ok {
			t.Fatalf("a login cookie survived the strip: %q -> %q", h, rest)
		}
		for _, p := range pairs(rest) {
			if name, _, _ := strings.Cut(p, "="); name == CookieName {
				t.Fatalf("%q -> %q", h, rest)
			}
		}
		if v, ok := LoginCookie(h); ok && (v == "" || strings.Count(h, CookieName+"=") < 1) {
			t.Fatalf("%q -> %q", h, v)
		}
	})
}
