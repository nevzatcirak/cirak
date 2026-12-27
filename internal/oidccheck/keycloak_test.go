package oidccheck_test

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/nevzatcirak/cirak/internal/oidccheck"
)

// LOGIN-OIDC slice L0 (task #2038, D144): the checklist run against a temporary official Keycloak container. It turns the rows about `prompt=login`, `max_age`, `auth_time`, PKCE S256 and
// `sub` of ADR-031 Amendment A4 section 5 from UNVERIFIED into a test result. It runs ONLY on a GitHub Actions runner (GITHUB_ACTIONS=true, a Linux runner with a Docker daemon of its own) or
// where CIRAK_KEYCLOAK_CI=1 is set on purpose, and not under -race: on a worker host and on a developer's machine it skips, so no test of this repository touches a host's Docker daemon. The
// image is the official one, pinned by digest below. It never contacts an instance of the maintainer: the container is made here, listens on 127.0.0.1 only and is removed at the end.

const realmJSON = `{
  "realm": "cirak-ci", "enabled": true, "sslRequired": "none",
  "clients": [{"clientId": "cirak-check", "enabled": true, "publicClient": true, "standardFlowEnabled": true, "directAccessGrantsEnabled": false,
    "redirectUris": ["http://127.0.0.1:18999/cb"], "attributes": {"pkce.code.challenge.method": "S256"}}],
  "users": [{"username": "tester", "enabled": true, "emailVerified": true, "email": "tester@example.invalid", "firstName": "Test", "lastName": "User",
    "credentials": [{"type": "password", "value": "ci-only-password", "temporary": false}]}]
}`

// keycloakImage is Keycloak 26.8.4 from the official repository, pinned by the digest of its manifest list (read from quay.io on 2026-12-26).
const keycloakImage = "quay.io/keycloak/keycloak@sha256:d6fa62cdbf02f731d58ecc23d26dc90d3696a7bd839d6452189ad19b454bb165"

func TestKeycloakImageIsPinnedByDigest(t *testing.T) {
	if !strings.HasPrefix(keycloakImage, "quay.io/keycloak/keycloak@sha256:") || len(keycloakImage) != len("quay.io/keycloak/keycloak@sha256:")+64 {
		t.Fatalf("the image must be the official one pinned by digest: %q", keycloakImage)
	}
}

func TestKeycloakContainerFollowsTheChecklist(t *testing.T) {
	if os.Getenv("GITHUB_ACTIONS") != "true" && os.Getenv("CIRAK_KEYCLOAK_CI") != "1" {
		t.Skip("runs only on a GitHub Actions runner (or with CIRAK_KEYCLOAK_CI=1): it needs a Docker daemon of its own")
	}
	if raceBuild {
		t.Skip("runs once, not under -race")
	}
	image := keycloakImage
	if h := os.Getenv("DOCKER_HOST"); strings.Contains(h, "cirak-ws") {
		t.Fatalf("DOCKER_HOST names the workspace daemon of a Cirak host: %q", h)
	}
	dir := t.TempDir()
	realm := filepath.Join(dir, "realm.json")
	if err := os.WriteFile(realm, []byte(realmJSON), 0o644); err != nil {
		t.Fatal(err)
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	ln.Close()
	var rnd [6]byte
	_, _ = rand.Read(rnd[:])
	name := "cirak-kc-" + hex.EncodeToString(rnd[:])
	run := func(args ...string) ([]byte, error) { return exec.Command("docker", args...).CombinedOutput() }
	out, err := run("run", "-d", "--rm", "--name", name, "-p", "127.0.0.1:"+strconv.Itoa(port)+":8080", "-v", realm+":/opt/keycloak/data/import/realm.json:ro",
		image, "start-dev", "--import-realm")
	if err != nil {
		t.Fatalf("docker run: %v\n%s", err, out)
	}
	t.Cleanup(func() {
		if t.Failed() {
			logs, _ := run("logs", "--tail", "80", name)
			t.Logf("keycloak log (throwaway container):\n%s", logs)
		}
		_, _ = run("rm", "-f", name)
	})
	issuer := "http://127.0.0.1:" + strconv.Itoa(port) + "/realms/cirak-ci"
	hc := &http.Client{Timeout: 20 * time.Second}
	deadline := time.Now().Add(4 * time.Minute)
	for {
		resp, err := hc.Get(issuer + "/.well-known/openid-configuration")
		if err == nil {
			resp.Body.Close()
			if resp.StatusCode == 200 {
				break
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("keycloak did not come up in four minutes (last error %v)", err)
		}
		time.Sleep(3 * time.Second)
	}
	rep := oidccheck.Check(context.Background(), oidccheck.Config{Issuer: issuer, ClientID: "cirak-check", RedirectURI: "http://127.0.0.1:18999/cb", Client: hc,
		Driver: oidccheck.NewHTTPDriver(hc, "http://127.0.0.1:18999/cb", "tester", "ci-only-password")})
	t.Logf("KEYCLOAK CHECKLIST RESULT (image %s)\n%s", image, rep.String())
	if f := rep.Failed(); len(f) != 0 {
		t.Errorf("rows failed against Keycloak: %v", f)
	}
	if !rep.SignIn() || !rep.StepUp() {
		t.Errorf("sign-in %v, step-up %v", rep.SignIn(), rep.StepUp())
	}
}
