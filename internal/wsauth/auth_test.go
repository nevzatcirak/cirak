package wsauth

import (
	"bytes"
	"crypto/rand"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"
)

const host = "3000--abcdefghijklmnopqrstuvwxyz.ws.nevzatcirak.com"
const host2 = "3001--abcdefghijklmnopqrstuvwxyz.ws.nevzatcirak.com"

var t0 = time.Unix(1_800_000_000, 0)

func key(b byte) []byte {
	k := make([]byte, 40)
	for i := range k {
		k[i] = b + byte(i*7)
	}
	return k
}

func signer(t *testing.T, b byte) *Signer {
	t.Helper()
	s, err := NewSigner(key(b))
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// ticketOf makes a ticket and returns it.
func ticketOf(t *testing.T, s *Signer, h, op, n string, now time.Time) string {
	t.Helper()
	v, err := s.MintTicket(h, op, n, now, rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func TestTheSignerNeedsARealKey(t *testing.T) {
	for _, k := range [][]byte{nil, {}, key(1)[:31], bytes.Repeat([]byte{7}, 40), bytes.Repeat([]byte{0}, 64)} {
		if _, err := NewSigner(k); !errors.Is(err, ErrKey) {
			t.Errorf("a key of %d bytes was accepted: %v", len(k), err)
		}
	}
	if _, err := NewSigner(key(3)); err != nil {
		t.Error(err)
	}
	var zero *Signer
	if _, err := zero.MintTicket(host, "op", "/", t0, rand.Reader); !errors.Is(err, ErrKey) {
		t.Error("a nil signer minted")
	}
	if _, err := (&Signer{}).MintCookie(host, "op", t0); !errors.Is(err, ErrKey) {
		t.Error("an empty signer minted")
	}
}

func TestATicketRoundTripsAndCarriesItsFields(t *testing.T) {
	s := signer(t, 1)
	set := NewJTISet(0)
	v := ticketOf(t, s, host, "Nevzat-C", "/a/b?x=1#f", t0)
	tk, err := s.RedeemTicket(v, host, t0.Add(5*time.Second), set)
	if err != nil {
		t.Fatal(err)
	}
	if tk.Host != host || tk.Operator != "Nevzat-C" || tk.Next != "/a/b?x=1#f" || tk.JTI == "" || !tk.Expires.Equal(t0.Add(TicketTTL)) {
		t.Errorf("%+v", tk)
	}
	// the path is inside the signed bytes: the URL never carries it
	if strings.Contains(v, "a/b") {
		t.Error("the path is readable in the ticket's text without decoding")
	}
}

func TestATicketIsSingleUseHostBoundShortLivedAndKeyBound(t *testing.T) {
	s := signer(t, 1)
	set := NewJTISet(0)
	v := ticketOf(t, s, host, "op", "/", t0)
	if _, err := s.RedeemTicket(v, host, t0, set); err != nil {
		t.Fatal(err)
	}
	if _, err := s.RedeemTicket(v, host, t0, set); !errors.Is(err, ErrReplay) {
		t.Errorf("a second use: %v", err)
	}
	// another host, and a failed redemption does not use the id up
	v2 := ticketOf(t, s, host, "op", "/", t0)
	if _, err := s.RedeemTicket(v2, host2, t0, set); !errors.Is(err, ErrHost) {
		t.Errorf("another host: %v", err)
	}
	if _, err := s.RedeemTicket(v2, host, t0, set); err != nil {
		t.Errorf("a ticket refused for its host was used up: %v", err)
	}
	// time: valid until exp (exclusive)
	v3 := ticketOf(t, s, host, "op", "/", t0)
	if _, err := s.RedeemTicket(v3, host, t0.Add(TicketTTL), NewJTISet(0)); !errors.Is(err, ErrExpired) {
		t.Errorf("at the end instant: %v", err)
	}
	if _, err := s.RedeemTicket(v3, host, t0.Add(TicketTTL-time.Second), NewJTISet(0)); err != nil {
		t.Errorf("one second before: %v", err)
	}
	if _, err := s.RedeemTicket(v3, host, t0.Add(time.Hour), NewJTISet(0)); !errors.Is(err, ErrExpired) {
		t.Errorf("an hour later: %v", err)
	}
	// a ticket dated far in the future (a clock that was wrong when it was minted) is refused
	future := ticketOf(t, s, host, "op", "/", t0.Add(time.Hour))
	if _, err := s.RedeemTicket(future, host, t0, NewJTISet(0)); !errors.Is(err, ErrExpired) {
		t.Errorf("a ticket from the future: %v", err)
	}
	// another key
	other := signer(t, 9)
	if _, err := other.RedeemTicket(v3, host, t0, NewJTISet(0)); !errors.Is(err, ErrSignature) {
		t.Errorf("another key: %v", err)
	}
	// no set: nothing is single use, so nothing is accepted
	if _, err := s.RedeemTicket(v3, host, t0, nil); err == nil {
		t.Error("a redemption with no set was accepted")
	}
}

func TestEveryByteOfATicketIsSigned(t *testing.T) {
	s := signer(t, 1)
	v := ticketOf(t, s, host, "op", "/x", t0)
	for i := 0; i < len(v); i++ {
		b := []byte(v)
		b[i] = flip(b[i])
		if _, err := s.RedeemTicket(string(b), host, t0, NewJTISet(0)); err == nil {
			t.Fatalf("a ticket with byte %d changed was accepted", i)
		}
	}
	for _, bad := range []string{"", ".", "..", "a.b.c", v + ".", "." + v, v[:len(v)-1], v + "A", strings.Replace(v, ".", "", 1), strings.ToUpper(v), v + " ", " " + v, v + "\n"} {
		if _, err := s.RedeemTicket(bad, host, t0, NewJTISet(0)); err == nil {
			t.Errorf("%q was accepted", bad)
		}
	}
	if _, err := s.RedeemTicket(strings.Repeat("A", 5000), host, t0, NewJTISet(0)); !errors.Is(err, ErrFormat) {
		t.Errorf("an oversize value: %v", err)
	}
}

func flip(c byte) byte {
	if c == 'A' {
		return 'B'
	}
	return 'A'
}

// A ticket and a cookie cannot stand for each other: not by the key, not by the type.
func TestATicketIsNotACookieAndACookieIsNotATicket(t *testing.T) {
	s := signer(t, 1)
	tk := ticketOf(t, s, host, "op", "/", t0)
	ck, err := s.MintCookie(host, "op", t0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.VerifyCookie(tk, host, t0); !errors.Is(err, ErrSignature) {
		t.Errorf("a ticket as a cookie: %v", err)
	}
	if _, err := s.RedeemTicket(ck, host, t0, NewJTISet(0)); !errors.Is(err, ErrSignature) {
		t.Errorf("a cookie as a ticket: %v", err)
	}
	// the type tag alone, with the right key for the other kind (a bug that signed both with one key): wrong type
	body := signedBody(t, s.cookieKey, map[string]any{"v": 1, "t": "ticket", "h": host, "op": "op", "exp": t0.Add(time.Hour).Unix()})
	if _, err := s.VerifyCookie(body, host, t0); !errors.Is(err, ErrType) && !errors.Is(err, ErrFormat) {
		t.Errorf("a cookie body typed ticket: %v", err)
	}
	body = signedPayload(t, s.cookieKey, cookiePayload{V: 1, T: "ticket", H: host, Op: "op", Exp: t0.Add(time.Hour).Unix()})
	if _, err := s.VerifyCookie(body, host, t0); !errors.Is(err, ErrType) {
		t.Errorf("a cookie typed ticket: %v", err)
	}
	body = signedPayload(t, s.ticketKey, ticketPayload{V: 1, T: "cookie", H: host, Op: "op", N: "/", Exp: t0.Add(time.Second).Unix(), J: validJTI()})
	if _, err := s.RedeemTicket(body, host, t0, NewJTISet(0)); !errors.Is(err, ErrType) {
		t.Errorf("a ticket typed cookie: %v", err)
	}
}

func validJTI() string { return b64.EncodeToString(bytes.Repeat([]byte{1}, jtiBytes)) }

func signedPayload(t *testing.T, k []byte, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return sign(k, b)
}

func signedBody(t *testing.T, k []byte, m map[string]any) string { return signedPayload(t, k, m) }

func signedRaw(k []byte, raw string) string { return sign(k, []byte(raw)) }

// The decode is closed: the signed bytes must be exactly what MintTicket writes. A body signed with the RIGHT key but written any other way is refused.
func TestTheDecodeIsClosed(t *testing.T) {
	s := signer(t, 1)
	j := validJTI()
	exp := t0.Add(10 * time.Second).Unix()
	good := `{"v":1,"t":"ticket","h":"` + host + `","op":"op","n":"/","exp":` + itoa(exp) + `,"j":"` + j + `"}`
	if _, err := s.RedeemTicket(signedRaw(s.ticketKey, good), host, t0, NewJTISet(0)); err != nil {
		t.Fatalf("the control body was refused: %v", err)
	}
	cases := map[string]string{
		"an extra field":       `{"v":1,"t":"ticket","h":"` + host + `","op":"op","n":"/","exp":` + itoa(exp) + `,"j":"` + j + `","x":1}`,
		"a missing field":      `{"v":1,"t":"ticket","h":"` + host + `","op":"op","exp":` + itoa(exp) + `,"j":"` + j + `"}`,
		"a duplicate key":      `{"v":1,"t":"ticket","h":"` + host + `","op":"op","n":"/","exp":` + itoa(exp) + `,"j":"` + j + `","op":"op"}`,
		"another order":        `{"t":"ticket","v":1,"h":"` + host + `","op":"op","n":"/","exp":` + itoa(exp) + `,"j":"` + j + `"}`,
		"whitespace":           `{"v":1, "t":"ticket","h":"` + host + `","op":"op","n":"/","exp":` + itoa(exp) + `,"j":"` + j + `"}`,
		"version 2":            `{"v":2,"t":"ticket","h":"` + host + `","op":"op","n":"/","exp":` + itoa(exp) + `,"j":"` + j + `"}`,
		"version as a string":  `{"v":"1","t":"ticket","h":"` + host + `","op":"op","n":"/","exp":` + itoa(exp) + `,"j":"` + j + `"}`,
		"a numeric path":       `{"v":1,"t":"ticket","h":"` + host + `","op":"op","n":1,"exp":` + itoa(exp) + `,"j":"` + j + `"}`,
		"an expiry as a float": `{"v":1,"t":"ticket","h":"` + host + `","op":"op","n":"/","exp":` + itoa(exp) + `.5,"j":"` + j + `"}`,
		"trailing data":        good + `x`,
		"an array":             `[1]`,
		"null":                 `null`,
		"an escaped slash":     strings.Replace(good, `"n":"/"`, `"n":"\/"`, 1),
		"a path with a quote":  strings.Replace(good, `"n":"/"`, `"n":"/<"`, 1), // the standard encoder escapes `<`; the raw form differs
		"a short jti":          `{"v":1,"t":"ticket","h":"` + host + `","op":"op","n":"/","exp":` + itoa(exp) + `,"j":"AAAA"}`,
		"a jti that is no b64": `{"v":1,"t":"ticket","h":"` + host + `","op":"op","n":"/","exp":` + itoa(exp) + `,"j":"` + strings.Repeat("!", 22) + `"}`,
	}
	for name, body := range cases {
		if _, err := s.RedeemTicket(signedRaw(s.ticketKey, body), host, t0, NewJTISet(0)); err == nil {
			t.Errorf("%s: a ticket signed with the right key but written another way was accepted", name)
		}
	}
	// an operator that is not a login, signed correctly
	bad := signedPayload(t, s.ticketKey, ticketPayload{V: 1, T: "ticket", H: host, Op: "a b", N: "/", Exp: exp, J: j})
	if _, err := s.RedeemTicket(bad, host, t0, NewJTISet(0)); !errors.Is(err, ErrInput) {
		t.Errorf("an operator that is not a login: %v", err)
	}
}

func itoa(n int64) string { b, _ := json.Marshal(n); return string(b) }

// The return path runs through the rule at mint and again at redemption: a signed ticket that carries a bad path (a minting bug, a stolen key) still redeems as "/".
func TestTheReturnPathRuleRunsAtMintAndAgainAtRedemption(t *testing.T) {
	s := signer(t, 1)
	exp := t0.Add(10 * time.Second).Unix()
	for _, n := range []string{"//evil.example", "/\\evil", "https://evil.example", "", "x", "/a\r\nSet-Cookie: x=1", "/a%0d%0a", "/a%0D%0A", "/a%00", "/\x7f", "/é", "/" + strings.Repeat("a", MaxNext)} {
		// minted through the API
		v := ticketOf(t, s, host, "op", n, t0)
		tk, err := s.RedeemTicket(v, host, t0, NewJTISet(0))
		if err != nil || tk.Next != "/" {
			t.Errorf("mint %q: %+v %v", n, tk, err)
		}
		// forged into a signed body (the second run)
		forged := signedPayload(t, s.ticketKey, ticketPayload{V: 1, T: "ticket", H: host, Op: "op", N: n, Exp: exp, J: validJTI()})
		tk, err = s.RedeemTicket(forged, host, t0, NewJTISet(0))
		if err != nil || tk.Next != "/" {
			t.Errorf("redeem %q: %+v %v", n, tk, err)
		}
	}
	for _, n := range []string{"/", "/a", "/a/b", "/a/b?x=1&y=2#f", "/%41", "/a%20b", "/" + strings.Repeat("a", MaxNext-1)} {
		v := ticketOf(t, s, host, "op", n, t0)
		tk, err := s.RedeemTicket(v, host, t0, NewJTISet(0))
		if err != nil || tk.Next != n {
			t.Errorf("%q came back as %q (%v)", n, tk.Next, err)
		}
	}
}

func TestCleanNextIsTheWrittenRule(t *testing.T) {
	ok := []string{"/", "/a", "/a/b", "/a?b=c", "/a#f", "/%2e", "/a%20b", "/a;b", "/~x", "/" + strings.Repeat("a", MaxNext-1)}
	bad := []string{"", "a", "a/b", "//", "//a", "/\\", "/\\a", "/a\\b", "\\a", "https://a", "http://a/", "/a\x00", "/a\x01", "/a\n", "/a\r", "/a\t", "/a\x1f", "/a\x7f", "/a\x80", "/é", "/a%0d", "/a%0D", "/a%0a", "/a%0A",
		"/a%00", "/a%0d%0a", "/" + strings.Repeat("a", MaxNext), "/a b"[:2] + " "}
	for _, n := range ok {
		if got := CleanNext(n); got != n {
			t.Errorf("%q became %q", n, got)
		}
	}
	for _, n := range bad {
		if got := CleanNext(n); got != "/" {
			t.Errorf("%q became %q, want /", n, got)
		}
	}
}

func TestACookieRoundTripsIsAbsoluteAndHostBound(t *testing.T) {
	s := signer(t, 1)
	v, err := s.MintCookie(host, "op-1", t0)
	if err != nil {
		t.Fatal(err)
	}
	c, err := s.VerifyCookie(v, host, t0.Add(CookieTTL-time.Second))
	if err != nil || c.Host != host || c.Operator != "op-1" || !c.Expires.Equal(t0.Add(CookieTTL)) {
		t.Errorf("%+v %v", c, err)
	}
	if _, err := s.VerifyCookie(v, host, t0.Add(CookieTTL)); !errors.Is(err, ErrExpired) {
		t.Errorf("at 8 hours: %v", err)
	}
	if _, err := s.VerifyCookie(v, host2, t0); !errors.Is(err, ErrHost) {
		t.Errorf("another host: %v", err)
	}
	if _, err := signer(t, 9).VerifyCookie(v, host, t0); !errors.Is(err, ErrSignature) {
		t.Errorf("another key: %v", err)
	}
	// a cookie is reusable (it is not single use) until it ends
	for i := 0; i < 3; i++ {
		if _, err := s.VerifyCookie(v, host, t0.Add(time.Duration(i)*time.Hour)); err != nil {
			t.Errorf("use %d: %v", i, err)
		}
	}
	// dated far ahead
	far, _ := s.MintCookie(host, "op", t0.Add(48*time.Hour))
	if _, err := s.VerifyCookie(far, host, t0); !errors.Is(err, ErrExpired) {
		t.Errorf("a cookie from the future: %v", err)
	}
	for i := 0; i < len(v); i++ {
		b := []byte(v)
		b[i] = flip(b[i])
		if _, err := s.VerifyCookie(string(b), host, t0); err == nil {
			t.Fatalf("a cookie with byte %d changed was accepted", i)
		}
	}
	for _, extra := range []string{`{"v":1,"t":"cookie","h":"` + host + `","op":"op","exp":` + itoa(t0.Add(time.Hour).Unix()) + `,"n":"/"}`, `{"v":1,"t":"cookie","h":"` + host + `","exp":` + itoa(t0.Add(time.Hour).Unix()) + `}`} {
		if _, err := s.VerifyCookie(signedRaw(s.cookieKey, extra), host, t0); err == nil {
			t.Errorf("a cookie body with another shape was accepted: %s", extra)
		}
	}
}

func TestInputsAreCheckedAtMint(t *testing.T) {
	s := signer(t, 1)
	for _, h := range []string{"", "UPPER.example.com", "a b", "a/b", ".a", "a.", strings.Repeat("a", 254), "é.example.com", "a:443"} {
		if _, err := s.MintTicket(h, "op", "/", t0, rand.Reader); !errors.Is(err, ErrInput) {
			t.Errorf("host %q: %v", h, err)
		}
		if _, err := s.MintCookie(h, "op", t0); !errors.Is(err, ErrInput) {
			t.Errorf("cookie host %q: %v", h, err)
		}
	}
	for _, o := range []string{"", "a b", "a_b", "a.b", "é", strings.Repeat("a", 40), "a\n", "a:b", "mcp:x"} {
		if _, err := s.MintTicket(host, o, "/", t0, rand.Reader); !errors.Is(err, ErrInput) {
			t.Errorf("operator %q: %v", o, err)
		}
		if _, err := s.MintCookie(host, o, t0); !errors.Is(err, ErrInput) {
			t.Errorf("cookie operator %q: %v", o, err)
		}
	}
	if _, err := s.MintTicket(host, "op", "/", t0, bytes.NewReader(nil)); !errors.Is(err, ErrRandom) {
		t.Errorf("no randomness: %v", err)
	}
	// two tickets of one moment differ (the single-use ids are random)
	a, b := ticketOf(t, s, host, "op", "/", t0), ticketOf(t, s, host, "op", "/", t0)
	if a == b {
		t.Error("two tickets are equal")
	}
}

// Canaries: no host, operator, path, key byte or token reaches an error text, and every error is one of the closed set.
func TestNoErrorCarriesAnInput(t *testing.T) {
	canKey := bytes.Repeat([]byte("CANARYKEY!"), 5)
	s, err := NewSigner(canKey)
	if err != nil {
		t.Fatal(err)
	}
	closed := map[error]bool{ErrKey: true, ErrFormat: true, ErrSignature: true, ErrType: true, ErrExpired: true, ErrHost: true, ErrReplay: true, ErrFull: true, ErrInput: true, ErrRandom: true}
	canaries := []string{"CANARYKEY", "canaryhost", "canaryoperator", "/canarypath", "canarytoken"}
	var errs []error
	chk := func(err error) {
		if err != nil {
			errs = append(errs, err)
		}
	}
	chk2 := func(_ any, err error) { chk(err) }
	_, e := NewSigner([]byte("CANARYKEY"))
	chk(e)
	_, e = s.MintTicket("canaryhost UPPER", "canaryoperator", "/canarypath", t0, rand.Reader)
	chk(e)
	_, e = s.MintTicket("canaryhost.example", "canary operator", "/canarypath", t0, rand.Reader)
	chk(e)
	good := ticketOf(t, s, "canaryhost.example", "canaryoperator", "/canarypath", t0)
	chk2(s.RedeemTicket("canarytoken", "canaryhost.example", t0, NewJTISet(0)))
	chk2(s.RedeemTicket(good, "canaryhost2.example", t0, NewJTISet(0)))
	chk2(s.RedeemTicket(good, "canaryhost.example", t0.Add(time.Hour), NewJTISet(0)))
	set := NewJTISet(0)
	chk2(s.RedeemTicket(good, "canaryhost.example", t0, set))
	chk2(s.RedeemTicket(good, "canaryhost.example", t0, set))
	chk2(s.RedeemTicket(good+"x", "canaryhost.example", t0, NewJTISet(0)))
	ck, _ := s.MintCookie("canaryhost.example", "canaryoperator", t0)
	chk2(s.VerifyCookie("canarytoken", "canaryhost.example", t0))
	chk2(s.VerifyCookie(ck, "canaryhost2.example", t0))
	chk2(s.VerifyCookie(good, "canaryhost.example", t0))
	chk2(s.RedeemTicket(ck, "canaryhost.example", t0, NewJTISet(0)))
	full := NewJTISet(1)
	_ = full.Use("a", t0.Add(time.Hour), t0)
	chk(full.Use("b", t0.Add(time.Hour), t0))
	chk(full.Use("a", t0.Add(time.Hour), t0))
	if len(errs) < 12 {
		t.Fatalf("only %d errors were produced", len(errs))
	}
	for _, err := range errs {
		if !closed[err] {
			t.Errorf("an error outside the closed set: %v", err)
		}
		for _, c := range canaries {
			if strings.Contains(strings.ToLower(err.Error()), strings.ToLower(c)) {
				t.Errorf("the error %q carries %q", err, c)
			}
		}
	}
}

// The signature is compared in constant time: the one comparison of a secret-derived value is hmac.Equal, and nothing in the package compares a MAC with == or bytes.Equal.
func TestTheSignatureIsComparedInConstantTime(t *testing.T) {
	src := readSrc(t, "auth.go")
	if !strings.Contains(src, "hmac.Equal(m.Sum(nil), mac)") {
		t.Error("the signature is not compared with hmac.Equal")
	}
	for _, bad := range []string{"bytes.Equal(m.Sum", "bytes.Equal(mac", "string(mac)", "== mac", "mac ==", "subtle.ConstantTimeCompare"} {
		if strings.Contains(src, bad) {
			t.Errorf("auth.go compares a signature with %q", bad)
		}
	}
}
