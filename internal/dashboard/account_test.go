package dashboard

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// HOME-ACCOUNT (task #2659, D199) item 1: who I am. The name and its initials sit in the header and open the account page.

func TestInitialsAreTheFirstLettersOfTheFirstTwoWords(t *testing.T) {
	for in, want := range map[string]string{"ada": "A", "Ada Lovelace": "AL", "ada.lovelace-king": "AL", "  ": "", "": "", "\u00e7irak ev": "\u00c7E", "a b c": "AB"} {
		if got := initialsOf(in); got != want {
			t.Errorf("initialsOf(%q) = %q, want %q", in, got, want)
		}
	}
}

func accountGet(t *testing.T, h http.Handler, operator string) string {
	t.Helper()
	return getAs(t, h, "/account", operator)
}

func getAs(t *testing.T, h http.Handler, path, operator string) string {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, path, nil)
	req.Host = "dashboard.invalid" // what the gate gives the dashboard as its authority (RC29-EYES, #2813)
	req.Header.Set(hostHeader, "cirak.example.com")
	if operator != "" {
		req.Header.Set(operatorHeader, operator)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != 200 {
		t.Fatalf("status %d", rec.Code)
	}
	return rec.Body.String()
}

func TestTheHeaderShowsTheNameAndOpensTheAccountPage(t *testing.T) {
	b := getAs(t, quietHandler(), "/", "Ada Lovelace")
	if !strings.Contains(b, `<a class="who" href="/account" aria-label="Your account, Ada Lovelace"><span class="who-name">Ada Lovelace</span><span class="who-sq" aria-hidden="true">AL</span></a>`) {
		t.Errorf("no name and initials in the header")
	}
	if b := fitGet(quietHandler(), "/"); strings.Contains(b, `class="who"`) {
		t.Error("a header with no known operator must show no name")
	}
}

func TestTheAccountPageSaysWhoIsSignedInAndWhatTheyMay(t *testing.T) {
	b := accountGet(t, quietHandler(), "ada")
	for _, w := range []string{`<h1 id="h-main" class="agent-big">ada</h1>`, "Owner of this Cirak", `<span class="sname">Signed in as</span><span class="sval">ada</span>`, `<span class="sname">Through</span><span class="sval">Your proxy</span>`,
		`<span class="sname">On</span><span class="sval">cirak.example.com</span>`, `<span class="sname">You may</span><span class="sval">See and change everything</span>`, `id="theme-pick"`, // the colours are changed on this page now (SETTINGS-FRAME, #2845)

		"Your proxy signs you out."} {
		if !strings.Contains(b, w) {
			t.Errorf("account page lacks %q", w)
		}
	}
	if strings.Contains(b, "Sign out</a>") {
		t.Error("behind the proxy Cirak cannot sign anybody out: no button")
	}
}

func TestTheAccountPageOffersSignOutOnlyWhereCirakCanDoIt(t *testing.T) {
	for _, tc := range []struct {
		readAs  string
		button  bool
		through string
	}{{"oidc", true, "Keycloak"}, {"both", false, "Your proxy"}, {"proxy", false, "Your proxy"}} {
		h := NewHandlerOptions(&fakeSource{}, nil, Options{Signin: fakeSignin{m: LoginPageModel{Mode: tc.readAs, ReadAs: tc.readAs, State: "on", SignIn: true, Issuer: "keycloak"}}})
		b := accountGet(t, h, "ada")
		if got := strings.Contains(b, `<a class="btn" href="/login/oidc/logout">Sign out</a>`); got != tc.button {
			t.Errorf("%s: sign-out button = %v, want %v", tc.readAs, got, tc.button)
		}
		if !strings.Contains(b, `<span class="sval">`+tc.through+`</span>`) {
			t.Errorf("%s: Through is not %q", tc.readAs, tc.through)
		}
	}
}

func TestTheAccountPageHasNoWhatYouDidRowWithoutTheAuditFeed(t *testing.T) {
	b := accountGet(t, quietHandler(), "ada")
	if strings.Contains(b, "What you did") {
		t.Error("the audit feed is not on: the row must not be there")
	}
}

func TestAnUnnamedPersonIsYouAndShowsNoSignedInRow(t *testing.T) {
	b := accountGet(t, quietHandler(), "")
	if !strings.Contains(b, `class="agent-big">You</h1>`) || strings.Contains(b, "Signed in as") {
		t.Error("an unknown person is You, with no Signed in as row")
	}
}

// RC29-EYES (#2813) item 1: the "On" row is the host the gate accepted (X-Cirak-Host), never the stand-in authority the dashboard is addressed with; no known host, no row.
func TestTheAccountPageNamesTheHostTheGateAcceptedAndNeverTheStandIn(t *testing.T) {
	get := func(host string, set bool) string {
		req := httptest.NewRequest(http.MethodGet, "/account", nil)
		req.Host = "dashboard.invalid"
		req.Header.Set(operatorHeader, "ada")
		if set {
			req.Header.Set(hostHeader, host)
		}
		rec := httptest.NewRecorder()
		quietHandler().ServeHTTP(rec, req)
		return rec.Body.String()
	}
	if b := get("Cirak.Example.com", true); !strings.Contains(b, `<span class="sname">On</span><span class="sval">cirak.example.com</span>`) {
		t.Error("the host the gate gave is not shown, lower-case")
	}
	for name, c := range map[string]struct {
		host string
		set  bool
	}{
		"no header": {"", false}, "empty": {"", true}, "a port": {"cirak.example.com:8443", true}, "a path": {"a.example.com/x", true},
		"markup": {"<b>x</b>.example.com", true}, "a space": {"a b.example.com", true}, "too long": {strings.Repeat("a", 64) + ".example.com", true},
	} {
		b := get(c.host, c.set)
		if strings.Contains(b, `<span class="sname">On</span>`) {
			t.Errorf("%s: a row with a host that is not known", name)
		}
		if strings.Contains(b, "dashboard.invalid") {
			t.Errorf("%s: the stand-in authority is shown", name)
		}
	}
}
