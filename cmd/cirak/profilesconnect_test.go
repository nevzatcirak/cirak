package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/nevzatcirak/cirak/internal/dashboard"
	"github.com/nevzatcirak/cirak/internal/githubflow"
	"github.com/nevzatcirak/cirak/internal/profiles"
)

// ADR-038 A4 CN1 (D100 item 4): the Bridge chooses the closed word of each account's Connect with the rule of internal/profiles: the secret form's rule (the profiles socket is on,
// the same-uid gate is clear) plus a helper runtime for Claude; the worker-uid rule does not apply. Nothing is built yet, so no deployment says "enabled".

func connectWords(t *testing.T, rig *hpRig, socketOn, helper bool) dashboard.ConnectWords {
	t.Helper()
	rig.svc.socketOn, rig.svc.helper = socketOn, helper
	m, err := rig.svc.Profiles(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return m.Connect
}

func TestTheBridgeChoosesTheConnectWordsWithTheSecretFormsRule(t *testing.T) {
	type words = dashboard.ConnectWords
	for name, tc := range map[string]struct {
		gate             string
		socketOn, helper bool
		clientID         bool
		want             words
	}{
		"the socket is off":                  {"", false, true, true, words{Claude: "socket_off", ClaudeLogin: "socket_off", GitHub: "socket_off"}},
		"OpenCode runs as the Bridge's user": {"same_user", true, true, true, words{Claude: "same_user", ClaudeLogin: "same_user", GitHub: "same_user"}},
		"the owner is not known":             {"owner_unknown", true, true, true, words{Claude: "owner_unknown", ClaudeLogin: "owner_unknown", GitHub: "owner_unknown"}},
		// GitHub needs no helper runtime: the Bridge speaks the device flow itself
		"host mode, no helper runtime":     {"", true, false, true, words{Claude: "no_helper_runtime", ClaudeLogin: "no_helper_runtime", GitHub: "enabled"}},
		"container mode, a helper runtime": {"", true, true, true, words{Claude: "not_built", ClaudeLogin: "not_built", GitHub: "enabled"}},
		// D100 item 4: the gate of the Claude workers (workers_same_user) is not asked for a Connect
		"the Claude workers share the Bridge's user": {"", true, true, true, words{Claude: "not_built", ClaudeLogin: "not_built", GitHub: "enabled"}},
		// the maintainer's OAuth app is not configured: GitHub says so after the gates, Claude is unaffected
		"no client id":                    {"", true, true, false, words{Claude: "not_built", ClaudeLogin: "not_built", GitHub: "no_client_id"}},
		"no client id and the socket off": {"", false, true, false, words{Claude: "socket_off", ClaudeLogin: "socket_off", GitHub: "socket_off"}},
	} {
		rig := newHPRig(t, tc.gate)
		if tc.clientID {
			rig.svc.github = githubflow.New(githubflow.Config{ClientID: "Iv1.0123456789abcdef"})
		}
		if got := connectWords(t, rig, tc.socketOn, tc.helper); got != tc.want {
			t.Errorf("%s: %+v, want %+v", name, got, tc.want)
		}
	}
}

// The client id is read from console.github_client_id (CIRAK_CONSOLE_GITHUB_CLIENT_ID) and is checked for its shape: a value that is not an identifier is no client id.
func TestTheClientIDIsReadFromTheEnvironmentAndItsShapeIsChecked(t *testing.T) {
	for id, want := range map[string]bool{"": false, "Iv1.0123456789abcdef": true, "0123456789abcdef0123": true, "short": false, "has a space in it": false, "x;rm -rf /": false} {
		svc := profilesServiceFromEnv(func(k string) string {
			switch k {
			case "CIRAK_WORKSPACE_STATE_DIR":
				return t.TempDir()
			case "CIRAK_CONSOLE_GITHUB_CLIENT_ID":
				return id
			}
			return ""
		})
		if svc == nil || svc.github.Configured() != want {
			t.Errorf("client id %q: configured %v, want %v", id, svc != nil && svc.github.Configured(), want)
		}
	}
}

// The service reads the two facts from the environment the Bridge starts with: the socket is on when console.profiles_socket is set, a helper runtime exists with the docker provider.
func TestTheServiceReadsTheSocketAndTheHelperRuntimeFromTheEnvironment(t *testing.T) {
	env := func(m map[string]string) func(string) string { return func(k string) string { return m[k] } }
	base := map[string]string{"CIRAK_WORKSPACE_STATE_DIR": t.TempDir()}
	for name, tc := range map[string]struct {
		extra            map[string]string
		socketOn, helper bool
	}{
		"nothing":             {nil, false, false},
		"a socket":            {map[string]string{"CIRAK_CONSOLE_PROFILES_SOCKET": "/run/cirak/profiles.sock"}, true, false},
		"the docker provider": {map[string]string{"CIRAK_WORKSPACE_PROVIDER": "docker"}, false, true},
		"both":                {map[string]string{"CIRAK_CONSOLE_PROFILES_SOCKET": "/run/cirak/profiles.sock", "CIRAK_WORKSPACE_PROVIDER": "docker"}, true, true},
	} {
		m := map[string]string{}
		for k, v := range base {
			m[k] = v
		}
		for k, v := range tc.extra {
			m[k] = v
		}
		svc := profilesServiceFromEnv(env(m))
		if svc == nil || svc.socketOn != tc.socketOn || svc.helper != tc.helper {
			t.Errorf("%s: %+v", name, svc)
		}
	}
}

// End to end through the real page: the account's secret is found under the name the store reserves (the dashboard and the store agree), every word of the table has its own
// sentence, and a stored value is in no byte of the response (canary).
func TestTheCardAndTheStoreAgreeOnTheSecretsAndNoValueReachesThePage(t *testing.T) {
	const canary = "CANARY-cn1-0123456789abcdef"
	rig := newHPRig(t, "")
	if _, err := rig.svc.store.SetFields("default", 0, profiles.Fields{}); err != nil {
		t.Fatal(err)
	}
	for _, a := range profiles.ConnectAccounts {
		if _, _, err := rig.svc.store.PutSecret("default", profiles.AccountSecret(a), canary, false, time.Time{}); err != nil {
			t.Fatalf("%s: %v", a, err)
		}
	}
	rig.svc.socketOn, rig.svc.helper = true, true
	h := dashboard.NewHandlerOptions(dashboard.NullSource{}, nil, dashboard.Options{Profiles: rig.svc, Label: "box"})
	req := httptest.NewRequest(http.MethodGet, "/profiles/default", nil)
	req.Header.Set("X-Cirak-Operator", "nevzat")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	body := rec.Body.String()
	if rec.Code != 200 || strings.Contains(body, canary) || strings.Contains(strings.ToLower(body), "cn1-0123") {
		t.Fatalf("%d, a stored value reached the page: %v", rec.Code, strings.Contains(body, canary))
	}
	for _, a := range profiles.ConnectAccounts {
		row := regexp.MustCompile(`(?s)data-account="` + a + `".*?</div>`).FindString(body)
		if !strings.Contains(row, ">connected<") {
			t.Errorf("%s: the secret %q was not found: %s", a, profiles.AccountSecret(a), row)
		}
	}
	// every word of the table has a sentence of its own on the page
	seen := map[string]string{}
	for _, w := range profiles.ConnectWords {
		if w == profiles.ConnectEnabled {
			continue
		}
		model := dashboard.ProfilesModel{Profiles: []dashboard.ProfileRow{{Name: "x", Version: 1}}, Connect: dashboard.ConnectWords{Claude: w, ClaudeLogin: w, GitHub: w}}
		src := profilesFixed{model}
		h := dashboard.NewHandlerOptions(dashboard.NullSource{}, nil, dashboard.Options{Profiles: src, Label: "box"})
		req := httptest.NewRequest(http.MethodGet, "/profiles/x", nil)
		req.Header.Set("X-Cirak-Operator", "nevzat")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		row := regexp.MustCompile(`(?s)data-account="github".*?</div>`).FindString(rec.Body.String())
		sentence := regexp.MustCompile(`(?s)<p class="field-hint">([^<]*(?:is off|is not available)[^<]*)</p>`).FindStringSubmatch(row)
		if len(sentence) != 2 {
			t.Errorf("%s: no sentence in %s", w, row)
			continue
		}
		if other, dup := seen[sentence[1]]; dup {
			t.Errorf("%s and %s have the same sentence", w, other)
		}
		seen[sentence[1]] = w
	}
}

type profilesFixed struct{ m dashboard.ProfilesModel }

func (f profilesFixed) Profiles(_ context.Context) (dashboard.ProfilesModel, error) { return f.m, nil }
