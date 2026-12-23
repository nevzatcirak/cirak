package dashboard

import (
	"strings"
	"testing"
)

// Task #1556 (P3-ROLLUP-3), review #1538 of PR #1535.

// P3-1: the secret value field asks the common password managers not to offer to save or fill it: it holds an API key, not a password of the operator.
func TestTheSecretValueFieldIsNotForAPasswordManager(t *testing.T) {
	body := pfGet(t, &fakeProfiles{model: pfModel()}, "/profiles/default").Body.String()
	i := strings.Index(body, `id="pf-svalue"`)
	if i < 0 {
		t.Fatal("no secret value field")
	}
	field := body[i : i+strings.Index(body[i:], ">")]
	for _, want := range []string{`autocomplete="new-password"`, `data-1p-ignore`, `data-lpignore="true"`, `data-bwignore="true"`, `data-form-type="other"`} {
		if !strings.Contains(field, want) {
			t.Errorf("the secret value field lacks %s: %s", want, field)
		}
	}
}

// P3-2: what stops a native form POST when the script did not load is the CSP's form-action; the profile pages carry it, by name.
func TestTheProfilePagesForbidANativeFormPost(t *testing.T) {
	for _, target := range []string{"/profiles", "/profiles/default"} {
		rec := pfGet(t, &fakeProfiles{model: pfModel()}, target)
		if rec.Code != 200 {
			t.Fatalf("%s: %d", target, rec.Code)
		}
		if csp := rec.Header().Get("Content-Security-Policy"); !strings.Contains(csp, "form-action 'none'") {
			t.Errorf("%s: CSP %q", target, csp)
		}
	}
}

// P3-3: the value is cleared before anything is checked, so a refusal says so: the operator knows to type it again.
func TestARefusedSecretSaysTheValueWasCleared(t *testing.T) {
	for name, c := range map[string][3]string{"bad name": {"Key", "v", ""}, "space in value": {"k", "a b", ""}, "bad date": {"k", "v", "2027-3-4"}} {
		r := runProfileScript(t, map[string]any{"els": secretEls(c[0], c[1], c[2]), "target": "pf-secret", "status": 200, "body": `{}`})
		if got := r.Els["pf-result"].Text; !strings.Contains(got, "Nothing was saved.") || !strings.Contains(got, "The value was cleared: type it again.") {
			t.Errorf("%s: %q", name, got)
		}
	}
	r := runProfileScript(t, map[string]any{"els": secretEls("k", "good-value", ""), "target": "pf-secret", "status": 400, "body": `{"error_code":"INVALID_INPUT","reason":"value"}`})
	if got := r.Els["pf-result"].Text; !strings.Contains(got, "The value was cleared: type it again.") {
		t.Errorf("a refusal of the Bridge: %q", got)
	}
	// the Bridge did not answer: the value was cleared all the same, and the form says so (review #1573 P3-2)
	r = runProfileScript(t, map[string]any{"els": secretEls("k", "good-value", ""), "target": "pf-secret", "network": true, "status": 0})
	if got := r.Els["pf-result"].Text; !strings.Contains(got, "did not answer") || !strings.Contains(got, "The value was cleared: type it again.") {
		t.Errorf("the console did not answer: %q", got)
	}
	// the other forms clear nothing, so they do not say it
	r = runProfileScript(t, map[string]any{"els": fieldsEls("pf-fields", map[string]any{"data-profile": "default", "data-version": "4"}), "target": "pf-fields", "status": 409, "body": `{"error_code":"CONFLICT","reason":"stale"}`})
	if got := r.Els["pf-result"].Text; strings.Contains(got, "cleared") {
		t.Errorf("the fields form: %q", got)
	}
}
