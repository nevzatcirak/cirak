package oidccheck_test

import (
	"context"
	"net/http"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nevzatcirak/cirak/internal/oidccheck"
	"github.com/nevzatcirak/cirak/internal/oidccheck/oidctest"
)

// LOGIN-OIDC slice L0 (task #2038, ADR-031 A4 section 5): the checker judges a provider by walking a real flow, and every defect of the stand-in fails exactly one row.

type fakeClock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *fakeClock) now() time.Time { c.mu.Lock(); defer c.mu.Unlock(); return c.t }
func (c *fakeClock) sleep(d time.Duration) {
	c.mu.Lock()
	c.t = c.t.Add(d)
	c.mu.Unlock()
}

func check(t *testing.T, k oidctest.Knobs) oidccheck.Report {
	t.Helper()
	clk := &fakeClock{t: time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)}
	p := oidctest.New(k)
	t.Cleanup(p.Server.Close)
	p.Now = clk.now
	hc := &http.Client{Timeout: time.Second}
	if k.Slow {
		hc.Timeout = 200 * time.Millisecond
	}
	cfg := oidccheck.Config{Issuer: p.Issuer, ClientID: oidctest.ClientID, RedirectURI: oidctest.RedirectURI, Client: hc,
		Driver: oidccheck.NewHTTPDriver(hc, oidctest.RedirectURI, oidctest.User, oidctest.Password), Now: clk.now, Sleep: clk.sleep}
	rep := oidccheck.Check(context.Background(), cfg)
	t.Log("\n" + rep.String())
	return rep
}

func TestAnHonestProviderPassesEveryRowWithEitherKeyType(t *testing.T) {
	for _, alg := range []string{"ES256", "RS256"} {
		t.Run(alg, func(t *testing.T) {
			rep := check(t, oidctest.Knobs{Alg: alg})
			if f := rep.Failed(); len(f) != 0 {
				t.Fatalf("failed rows: %v", f)
			}
			for _, r := range rep.Rows {
				want := oidccheck.Pass
				if r.ID == oidccheck.RowEndSession {
					want = oidccheck.Info
				}
				if r.Status != want {
					t.Errorf("%s is %s (%s), want %s", r.ID, r.Status, r.Detail, want)
				}
			}
			if !rep.SignIn() || !rep.StepUp() {
				t.Errorf("sign-in %v step-up %v", rep.SignIn(), rep.StepUp())
			}
		})
	}
}

// Each knob fails exactly one row, and the rows that rest on it are skipped, never passed.
func TestEachFaultFailsExactlyItsOneRow(t *testing.T) {
	for name, tc := range map[string]struct {
		k    oidctest.Knobs
		row  string
		skip []string // rows that must be skipped because they rest on the failed one
	}{
		"a wrong issuer in the token":         {oidctest.Knobs{WrongIss: true}, oidccheck.RowClaims, nil},
		"a wrong audience":                    {oidctest.Knobs{WrongAud: true}, oidccheck.RowClaims, nil},
		"an expired token":                    {oidctest.Knobs{Expired: true}, oidccheck.RowClaims, nil},
		"a wrong nonce":                       {oidctest.Knobs{WrongNonce: true}, oidccheck.RowClaims, nil},
		"alg none":                            {oidctest.Knobs{AlgNone: true}, oidccheck.RowSignature, []string{oidccheck.RowClaims, oidccheck.RowAuthTime, oidccheck.RowMaxAge, oidccheck.RowSub}},
		"HS256 keyed with the public key":     {oidctest.Knobs{HMACWithPublic: true}, oidccheck.RowSignature, []string{oidccheck.RowClaims, oidccheck.RowSub}},
		"HS256 against an RSA key":            {oidctest.Knobs{Alg: "RS256", HMACWithPublic: true}, oidccheck.RowSignature, []string{oidccheck.RowClaims}},
		"an unknown kid":                      {oidctest.Knobs{UnknownKid: true}, oidccheck.RowSignature, []string{oidccheck.RowClaims}},
		"no auth_time":                        {oidctest.Knobs{NoAuthTime: true}, oidccheck.RowAuthTime, []string{oidccheck.RowMaxAge}},
		"a stale auth_time":                   {oidctest.Knobs{StaleAuthTime: true}, oidccheck.RowMaxAge, nil},
		"a future auth_time at first max_age": {oidctest.Knobs{FutureAuthTimeAtFirstMaxAge: true}, oidccheck.RowAuthTime, []string{oidccheck.RowMaxAge}},
		"a future auth_time at prompt":        {oidctest.Knobs{FutureAuthTimeAtPrompt: true}, oidccheck.RowPromptLogn, nil},
		"a future auth_time at max_age":       {oidctest.Knobs{FutureAuthTimeAtMaxAge: true}, oidccheck.RowMaxAge, nil},
		"prompt ignored":                      {oidctest.Knobs{IgnorePrompt: true}, oidccheck.RowPromptLogn, nil},
		"max_age ignored":                     {oidctest.Knobs{IgnoreMaxAge: true}, oidccheck.RowMaxAge, nil},
		"no S256 advertised":                  {oidctest.Knobs{NoS256: true}, oidccheck.RowPKCE, nil},
		"a discovery issuer mismatch":         {oidctest.Knobs{IssuerMismatch: true}, oidccheck.RowDiscovery, []string{oidccheck.RowPKCE, oidccheck.RowSignature, oidccheck.RowClaims, oidccheck.RowAuthTime, oidccheck.RowPromptLogn, oidccheck.RowMaxAge, oidccheck.RowSub}},
		"a provider that is down":             {oidctest.Knobs{Down: true}, oidccheck.RowDiscovery, []string{oidccheck.RowPKCE, oidccheck.RowSignature, oidccheck.RowSub}},
		"a provider that is slow":             {oidctest.Knobs{Slow: true}, oidccheck.RowDiscovery, []string{oidccheck.RowPKCE, oidccheck.RowSignature, oidccheck.RowSub}},
		"a sub that changes":                  {oidctest.Knobs{SubChanges: true}, oidccheck.RowSub, nil},
	} {
		t.Run(name, func(t *testing.T) {
			rep := check(t, tc.k)
			if f := rep.Failed(); !reflect.DeepEqual(f, []string{tc.row}) {
				t.Fatalf("failed rows %v, want only %s", f, tc.row)
			}
			for _, id := range tc.skip {
				if s := rep.Get(id).Status; s != oidccheck.Skip {
					t.Errorf("%s is %s, want skip (it rests on %s)", id, s, tc.row)
				}
			}
			if rep.SignIn() && (tc.row == oidccheck.RowSignature || tc.row == oidccheck.RowClaims || tc.row == oidccheck.RowSub || tc.row == oidccheck.RowDiscovery || tc.row == oidccheck.RowPKCE) {
				t.Error("a provider that failed a sign-in row is accepted for sign-in")
			}
		})
	}
}

// A provider without logout is reported, never failed; a provider that cannot prove a fresh login may still sign a person in.
func TestNoLogoutIsInfoAndAProviderThatCannotStepUpMayStillSignIn(t *testing.T) {
	rep := check(t, oidctest.Knobs{NoEndSession: true})
	if r := rep.Get(oidccheck.RowEndSession); r.Status != oidccheck.Info || !strings.Contains(r.Detail, "not advertised") || len(rep.Failed()) != 0 {
		t.Errorf("end_session: %+v failed %v", r, rep.Failed())
	}
	for name, k := range map[string]oidctest.Knobs{"no auth_time": {NoAuthTime: true}, "prompt ignored": {IgnorePrompt: true}, "max_age ignored": {IgnoreMaxAge: true}} {
		rep := check(t, k)
		if !rep.SignIn() || rep.StepUp() {
			t.Errorf("%s: sign-in %v step-up %v, want true and false", name, rep.SignIn(), rep.StepUp())
		}
	}
}

// The report holds closed sentences: never a token, a code or the text of the provider.
func TestTheReportNeverHoldsATokenACodeOrACookie(t *testing.T) {
	for _, k := range []oidctest.Knobs{{}, {AlgNone: true}, {WrongNonce: true}, {Down: true}} {
		s := check(t, k).String()
		for _, bad := range []string{"eyJ", "sid=", "code=", "state=", "stand-in-only", "stand-in-key"} {
			if strings.Contains(s, bad) {
				t.Errorf("the report holds %q:\n%s", bad, s)
			}
		}
	}
}

func TestAnUnconfiguredCheckFailsTheFirstRowAndRunsNothing(t *testing.T) {
	rep := oidccheck.Check(context.Background(), oidccheck.Config{})
	if f := rep.Failed(); !reflect.DeepEqual(f, []string{oidccheck.RowDiscovery}) || rep.SignIn() || rep.StepUp() {
		t.Errorf("failed %v", f)
	}
}
