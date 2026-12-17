package security

import (
	"encoding/json"
	"strings"
	"testing"
)

// ADR-039 section 4 (B), S0: the two metadata documents, built from the configured origin only.

func decode(t *testing.T, b []byte) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatalf("%v\n%s", err, b)
	}
	return m
}

func strs(t *testing.T, v any) []string {
	t.Helper()
	a, ok := v.([]any)
	if !ok {
		t.Fatalf("not a list: %#v", v)
	}
	var out []string
	for _, x := range a {
		out = append(out, x.(string))
	}
	return out
}

func TestTheProtectedResourceDocument(t *testing.T) {
	m := decode(t, ProtectedResourceMetadata(origin))
	if m["resource"] != origin+"/mcp" {
		t.Errorf("resource %v", m["resource"])
	}
	if as := strs(t, m["authorization_servers"]); len(as) != 1 || as[0] != origin {
		t.Errorf("authorization_servers %v", as)
	}
	for k := range m {
		if k != "resource" && k != "authorization_servers" {
			t.Errorf("an extra member %q", k)
		}
	}
}

func TestTheAuthorizationServerDocument(t *testing.T) {
	m := decode(t, AuthorizationServerMetadata(origin))
	for k, want := range map[string]string{"issuer": origin, "authorization_endpoint": origin + "/authorize", "token_endpoint": origin + "/token"} {
		if m[k] != want {
			t.Errorf("%s = %v, want %s", k, m[k], want)
		}
	}
	if got := strs(t, m["code_challenge_methods_supported"]); len(got) != 1 || got[0] != "S256" {
		t.Errorf("code_challenge_methods_supported must be exactly [S256], got %v", got)
	}
	if got := strs(t, m["grant_types_supported"]); strings.Join(got, ",") != "authorization_code,refresh_token" {
		t.Errorf("grant_types_supported %v", got)
	}
	if got := strs(t, m["response_types_supported"]); len(got) != 1 || got[0] != "code" {
		t.Errorf("response_types_supported %v", got)
	}
	if got := strs(t, m["token_endpoint_auth_methods_supported"]); len(got) == 0 {
		t.Error("token_endpoint_auth_methods_supported is empty")
	} else {
		for _, g := range got {
			if g == "none" {
				t.Errorf("a public client (none) is not offered: DESIGN-QUESTION 6 chose a confidential client")
			}
		}
	}
	found := false
	for _, s := range strs(t, m["scopes_supported"]) {
		found = found || s == "offline_access"
	}
	if !found {
		t.Error("scopes_supported lacks offline_access")
	}
	if m["authorization_response_iss_parameter_supported"] != true {
		t.Error("authorization_response_iss_parameter_supported must be true")
	}
	// no DCR and no CIMD in this ADR: nothing advertises them
	for _, k := range []string{"registration_endpoint", "client_id_metadata_document_supported", "introspection_endpoint", "revocation_endpoint", "jwks_uri", "userinfo_endpoint"} {
		if _, ok := m[k]; ok {
			t.Errorf("%s is advertised but not built", k)
		}
	}
}

// The documents carry the origin and nothing else of the deployment: no principal, no path of the host, no secret.
func TestTheDocumentsCarryNoDeploymentSecret(t *testing.T) {
	for _, b := range [][]byte{ProtectedResourceMetadata(origin), AuthorizationServerMetadata(origin)} {
		s := string(b)
		for _, bad := range []string{"operator", "/var/", "/home/", "secret", "password"} {
			if strings.Contains(strings.ToLower(s), bad) {
				t.Errorf("the document mentions %q: %s", bad, s)
			}
		}
	}
	if string(ProtectedResourceMetadata(origin)) != string(ProtectedResourceMetadata(origin)) || string(AuthorizationServerMetadata(origin)) != string(AuthorizationServerMetadata(origin)) {
		t.Error("the documents are not deterministic")
	}
}
