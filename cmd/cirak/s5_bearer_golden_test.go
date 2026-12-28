package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// ADR-039 S5 (task #2225): `bearer` is the default and stays byte for byte what it was. The golden file was made by the code BEFORE S5 (main caa109b0): the config check of a remote bearer
// Bridge says exactly these lines, and none of them names oauth, the grant store or auth.mode. CIRAK_UPDATE_GOLDEN=1 rewrites it (never done in CI).
func TestBearerConfigCheckIsByteForByteWhatItWasBeforeS5(t *testing.T) {
	f := newFixture(t)
	f.write(t, `{"token":{"file":"@TOKEN@"},"acl":{"roots":["@WS@"],"sessions":["ses_abc"]},"writer":{"lock_dir":"@LOCKS@"}}`)
	env := map[string]string{
		"CIRAK_LISTEN": "172.18.0.1:8443", "CIRAK_PUBLIC_ORIGIN": "https://bridge.example", "CIRAK_PRINCIPAL": "operator",
		"CIRAK_TOKEN_EXPIRES": time.Now().Add(time.Hour).Format(time.RFC3339), "CIRAK_TLS_CERT": "/not-opened/server.crt", "CIRAK_TLS_KEY": "/not-opened/server.key",
	}
	for _, mode := range []string{"", "bearer"} { // unset and explicit are the same bytes
		e := map[string]string{}
		for k, v := range env {
			e[k] = v
		}
		if mode != "" {
			e["CIRAK_AUTH_MODE"] = mode
		}
		out, code := check(t, f, e, "--config", f.cfg)
		got := strings.NewReplacer(f.dir, "@DIR@").Replace(out)
		golden := filepath.Join("testdata", "s5_bearer_config_check.golden")
		if os.Getenv("CIRAK_UPDATE_GOLDEN") == "1" && mode == "" {
			if err := os.WriteFile(golden, []byte(got), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		want, err := os.ReadFile(golden)
		if err != nil {
			t.Fatal(err)
		}
		if got != string(want) {
			t.Errorf("mode %q (exit %d): the config check of a bearer Bridge changed:\n--- got\n%s--- want\n%s", mode, code, got, want)
		}
		if strings.Contains(strings.ToLower(got), "oauth") || strings.Contains(got, "auth.mode") {
			t.Errorf("mode %q: a bearer config check names oauth:\n%s", mode, got)
		}
	}
}
