package main

import (
	"bytes"
	"context"
	"crypto/tls"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/nevzatcirak/cirak/internal/admin"
	"github.com/nevzatcirak/cirak/internal/execution"
)

// Task #1308 (D85 item 1): `cirak upgrade --channel rc|stable`, `--if-idle`. The resolver takes the newest verified prerelease from the GitHub releases API (a fixed host, no
// token) and then runs the existing verify path unchanged: the signed tag must equal the resolved one.

func rel(tag string, pre, draft bool) releaseInfo {
	return releaseInfo{Tag: tag, Prerelease: pre, Draft: draft}
}

func TestNewestRCPicksTheHighestPublishedRC(t *testing.T) {
	cases := []struct {
		name string
		in   []releaseInfo
		want string
		ok   bool
	}{
		{"rc.10 is newer than rc.9", []releaseInfo{rel("v0.2.0-rc.9", true, false), rel("v0.2.0-rc.10", true, false), rel("v0.2.0-rc.2", true, false)}, "v0.2.0-rc.10", true},
		{"a higher patch beats a higher rc number", []releaseInfo{rel("v0.2.0-rc.9", true, false), rel("v0.2.1-rc.1", true, false)}, "v0.2.1-rc.1", true},
		{"a draft is ignored", []releaseInfo{rel("v0.2.0-rc.3", true, false), rel("v0.2.0-rc.4", true, true)}, "v0.2.0-rc.3", true},
		{"a release that is not flagged prerelease is ignored", []releaseInfo{rel("v0.2.0-rc.3", true, false), rel("v0.2.0-rc.4", false, false)}, "v0.2.0-rc.3", true},
		{"a final is ignored", []releaseInfo{rel("v0.3.0", false, false), rel("v0.2.0-rc.1", true, false)}, "v0.2.0-rc.1", true},
		{"a prerelease that is no rc is ignored", []releaseInfo{rel("v0.2.0-beta.1", true, false), rel("v0.2.0-rc.1", true, false)}, "v0.2.0-rc.1", true},
		{"tags of a bad shape are ignored", []releaseInfo{rel("v0.2.0-rc", true, false), rel("v0.2.0-rc.1+x", true, false), rel("latest", true, false), rel("v0.2.0-rc.01", true, false), rel("v0.2.0-rc.1 ", true, false), rel("../v0.2.0-rc.9", true, false), rel("v0.2.0-rc.7", true, false)}, "v0.2.0-rc.7", true},
		{"nothing", nil, "", false},
		{"only finals and drafts", []releaseInfo{rel("v0.3.0", false, false), rel("v0.3.1-rc.1", true, true)}, "", false},
	}
	for _, c := range cases {
		got, ok := newestRC(c.in)
		if got != c.want || ok != c.ok {
			t.Errorf("%s: %q %v, want %q %v", c.name, got, ok, c.want, c.ok)
		}
	}
}

func TestFetchReleasesReadsOnlyTheFixedAPIAndSendsNoToken(t *testing.T) {
	var got *http.Request
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = r
		_, _ = w.Write([]byte(`[{"tag_name":"v0.2.0-rc.5","prerelease":true,"draft":false,"name":"x","body":"ignored"},{"tag_name":"v0.1.0","prerelease":false,"draft":false}]`))
	}))
	srv.TLS = &tls.Config{MinVersion: tls.VersionTLS12}
	srv.StartTLS()
	defer srv.Close()
	list, err := fetchReleases(context.Background(), srv.Client(), srv.URL+"/repos/x/y/releases?per_page=30")
	if err != nil || len(list) != 2 || list[0].Tag != "v0.2.0-rc.5" || !list[0].Prerelease || list[1].Prerelease {
		t.Fatalf("%v %+v", err, list)
	}
	if got.Method != http.MethodGet || got.Header.Get("Authorization") != "" || got.Header.Get("User-Agent") != "cirak-upgrade" || !strings.Contains(got.Header.Get("Accept"), "json") {
		t.Errorf("request: %s %v", got.Method, got.Header)
	}
	if releasesAPIURL != "https://api.github.com/repos/nevzatcirak/cirak/releases?per_page=30" {
		t.Errorf("the fixed API url is %q", releasesAPIURL)
	}
}

func TestFetchReleasesRefusesWhatItCannotTrust(t *testing.T) {
	serve := func(status int, body string) *httptest.Server {
		s := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(status); _, _ = w.Write([]byte(body)) }))
		s.TLS = &tls.Config{MinVersion: tls.VersionTLS12}
		s.StartTLS()
		return s
	}
	for name, c := range map[string]struct {
		status int
		body   string
	}{
		"a 403 (rate limit)": {403, `{"message":"API rate limit exceeded"}`},
		"a 403 with a list":  {403, `[{"tag_name":"v0.9.0-rc.1","prerelease":true,"draft":false}]`},
		"a 500 with a list":  {500, `[]`},
		"not json":           {200, `<html>`},
		"an object":          {200, `{"tag_name":"v1.0.0-rc.1"}`},
		"too large":          {200, "[" + strings.Repeat(`{"tag_name":"v0.0.1-rc.1","prerelease":true},`, 40000) + `{}]`},
	} {
		srv := serve(c.status, c.body)
		list, err := fetchReleases(context.Background(), srv.Client(), srv.URL)
		if err == nil {
			t.Errorf("%s: accepted %v", name, list)
		}
		if name == "too large" && (err == nil || !strings.Contains(err.Error(), "larger than the bound")) {
			t.Errorf("the size bound is not what stopped it: %v", err)
		}
		if strings.HasPrefix(name, "a 403 with") || strings.HasPrefix(name, "a 500") {
			if err == nil || !strings.Contains(err.Error(), "unexpected status") {
				t.Errorf("%s: the status is not what stopped it: %v", name, err)
			}
		}
		srv.Close()
	}
	if _, err := fetchReleases(context.Background(), http.DefaultClient, "http://example.invalid/releases"); err == nil {
		t.Error("a plain http url was accepted")
	}
}

func TestUpgradeFlagsChannelAndIfIdle(t *testing.T) {
	f, err := parseUpgradeFlags(nil, &bytes.Buffer{})
	if err != nil || f.channel != "stable" || f.ifIdle {
		t.Fatalf("defaults: %+v %v", f, err)
	}
	if f, err := parseUpgradeFlags([]string{"--channel", "rc", "--if-idle"}, &bytes.Buffer{}); err != nil || f.channel != "rc" || !f.ifIdle {
		t.Fatalf("rc: %+v %v", f, err)
	}
	for _, bad := range [][]string{{"--channel", "beta"}, {"--channel", ""}, {"--channel", "RC"}, {"--channel", "rc", "--version", "v0.2.0-rc.1"}, {"--if-idle", "--force"}, {"--channel", "rc", "--insecure-checksum-only"}} {
		if _, err := parseUpgradeFlags(bad, &bytes.Buffer{}); err == nil {
			t.Errorf("%v was accepted", bad)
		}
	}
}

func rcHarness(t *testing.T, cur, newest string, list ...releaseInfo) (*upHarness, upgradeDeps, *int) {
	t.Helper()
	h := newUpHarness(t)
	h.version, h.newVer, h.serving = cur, newest, cur
	if newest != "" {
		h.buildRelease(newest, true)
	}
	d := h.deps()
	calls := 0
	d.releases = func(context.Context) ([]releaseInfo, error) { calls++; return list, nil }
	return h, d, &calls
}

func TestUpgradeChannelRCInstallsTheNewestVerifiedRC(t *testing.T) {
	h, d, calls := rcHarness(t, "v0.2.0-rc.4", "v0.2.0-rc.5",
		rel("v0.2.0-rc.3", true, false), rel("v0.2.0-rc.5", true, false), rel("v0.2.0-rc.6", true, true), rel("v0.1.0", false, false))
	if code := runUpgrade([]string{"--channel", "rc", "--from-dir", h.relDir}, d); code != 0 {
		t.Fatalf("exit %d:\n%s", code, h.all())
	}
	mustContainUp(t, h.out.String(), positiveLine(), "upgraded to v0.2.0-rc.5 (replaced v0.2.0-rc.4)")
	if *calls != 1 || h.stopCalls != 1 || h.startCalls != 1 {
		t.Errorf("api calls %d, stop %d, start %d", *calls, h.stopCalls, h.startCalls)
	}
	if !strings.Contains(string(h.installedBytes()), "echo cirak v0.2.0-rc.5") {
		t.Errorf("the binary was not replaced: %s", h.installedBytes())
	}
	if !strings.Contains(strings.Join(h.auditLines(), "\n"), "rc") {
		t.Errorf("the audit has no line naming the channel: %v", h.auditLines())
	}
}

// the resolved tag is only a request: the signature must name exactly that tag (the existing rule for --version)
func TestUpgradeChannelRCRefusesAReleaseSignedAsAnotherTag(t *testing.T) {
	h, d, _ := rcHarness(t, "v0.2.0-rc.4", "v0.2.0-rc.5", rel("v0.2.0-rc.6", true, false))
	if code := runUpgrade([]string{"--channel", "rc", "--from-dir", h.relDir}, d); code == 0 || h.stopCalls != 0 || h.startCalls != 0 {
		t.Fatalf("accepted (exit %d, stop %d):\n%s", code, h.stopCalls, h.all())
	}
	mustContainUp(t, h.all(), "signed as v0.2.0-rc.5")
}

func TestUpgradeChannelRCSaysUpToDateAndDownloadsNothing(t *testing.T) {
	for _, c := range []struct{ cur, newest string }{{"v0.2.0-rc.5", "v0.2.0-rc.5"}, {"v0.2.0-rc.6", "v0.2.0-rc.5"}, {"v0.3.0", "v0.3.0-rc.9"}} {
		h, d, _ := rcHarness(t, c.cur, "", rel(c.newest, true, false))
		fetched := 0
		d.fetch = func(context.Context, string, string, string) ([]byte, error) {
			fetched++
			return nil, errors.New("must not download")
		}
		if code := runUpgrade([]string{"--channel", "rc"}, d); code != 0 || fetched != 0 || h.stopCalls != 0 {
			t.Fatalf("%v: exit %d fetched %d stop %d:\n%s", c, code, fetched, h.stopCalls, h.all())
		}
		mustContainUp(t, h.out.String(), "up to date", c.cur, c.newest)
	}
}

func TestUpgradeCheckChannelRCPrintsTheVerifiedNewestRC(t *testing.T) {
	h, d, _ := rcHarness(t, "v0.2.0-rc.4", "v0.2.0-rc.5", rel("v0.2.0-rc.5", true, false))
	if code := runUpgrade([]string{"--check", "--channel", "rc", "--from-dir", h.relDir}, d); code != 0 {
		t.Fatalf("exit %d:\n%s", code, h.all())
	}
	mustContainUp(t, h.out.String(), "current: v0.2.0-rc.4", "latest (rc): v0.2.0-rc.5")
	if h.stopCalls+h.startCalls != 0 {
		t.Fatal("--check acted on the service")
	}
}

func TestUpgradeChannelRCWhenTheAPIFailsOrHasNoRCStopsBeforeAnything(t *testing.T) {
	h := newUpHarness(t)
	d := h.deps()
	d.releases = func(context.Context) ([]releaseInfo, error) { return nil, errors.New("api down") }
	if code := runUpgrade([]string{"--channel", "rc"}, d); code == 0 || h.stopCalls != 0 {
		t.Fatalf("exit %d:\n%s", code, h.all())
	}
	mustContainUp(t, h.errb.String(), "api down")
	d.releases = func(context.Context) ([]releaseInfo, error) { return []releaseInfo{rel("v0.3.0", false, false)}, nil }
	h.errb.Reset()
	if code := runUpgrade([]string{"--channel", "rc"}, d); code == 0 || h.stopCalls != 0 {
		t.Fatalf("no rc: exit %d:\n%s", code, h.all())
	}
	mustContainUp(t, h.errb.String(), "no published rc")
}

// ---- --if-idle ----

func idleHarness(t *testing.T) (*upHarness, upgradeDeps, *int) {
	t.Helper()
	h, d, _ := rcHarness(t, "v0.2.0-rc.4", "v0.2.0-rc.5", rel("v0.2.0-rc.5", true, false))
	fetched := 0
	f := d.fetch
	d.fetch = func(ctx context.Context, base, tag, name string) ([]byte, error) {
		fetched++
		if f == nil {
			return nil, errors.New("no network")
		}
		return f(ctx, base, tag, name)
	}
	return h, d, &fetched
}

func TestIfIdleSkipsAndNeverForcesWhenAnythingIsInFlightOrUnknown(t *testing.T) {
	arg := func(h *upHarness) []string { return []string{"--channel", "rc", "--if-idle", "--from-dir", h.relDir} }
	t.Run("in flight", func(t *testing.T) {
		h, d, _ := idleHarness(t)
		h.inFlight = 2
		if code := runUpgrade(arg(h), d); code != 0 || h.stopCalls != 0 || h.startCalls != 0 {
			t.Fatalf("exit %d stop %d:\n%s", code, h.stopCalls, h.all())
		}
		mustContainUp(t, h.out.String(), "skipped", "2 execution(s) in flight")
		if !strings.Contains(strings.Join(h.auditLines(), "\n"), "skipped") {
			t.Errorf("a skipped attempt is not audited: %v", h.auditLines())
		}
		if string(h.installedBytes()) != "old-binary-v0.2.0" {
			t.Error("the binary changed")
		}
	})
	t.Run("a held guard (unresolved, exited)", func(t *testing.T) {
		h, d, _ := idleHarness(t)
		d.probe = func(context.Context, string) (admin.Report, error) {
			return admin.Report{Protocol: 1, Version: h.serving, Status: admin.Status{InFlight: 0, Unresolved: []execution.UnresolvedRun{{SessionID: unresSession, ExecutionID: unresExec}}}}, nil
		}
		if code := runUpgrade(arg(h), d); code != 0 || h.stopCalls != 0 {
			t.Fatalf("exit %d:\n%s", code, h.all())
		}
		mustContainUp(t, h.out.String(), "skipped", "held")
	})
	t.Run("the state cannot be read", func(t *testing.T) {
		h, d, _ := idleHarness(t)
		h.probeErr = errors.New("socket gone")
		if code := runUpgrade(arg(h), d); code != 0 || h.stopCalls != 0 {
			t.Fatalf("exit %d:\n%s", code, h.all())
		}
		mustContainUp(t, h.out.String(), "skipped", "cannot determine")
	})
	t.Run("no admin socket", func(t *testing.T) {
		h, d, _ := idleHarness(t)
		d.adminSocket = func() string { return "" }
		if code := runUpgrade(arg(h), d); code != 0 || h.stopCalls != 0 {
			t.Fatalf("exit %d:\n%s", code, h.all())
		}
		mustContainUp(t, h.out.String(), "skipped")
	})
	t.Run("never asks, even on a terminal", func(t *testing.T) {
		h, d, _ := idleHarness(t)
		h.probeErr = errors.New("socket gone")
		h.isTTY, h.stdin = true, "y\n"
		d = h.deps2(d)
		runUpgrade(arg(h), d)
		if strings.Contains(h.all(), "[y/N]") || h.stopCalls != 0 {
			t.Fatalf("a prompt was shown or the service stopped:\n%s", h.all())
		}
	})
}

func (h *upHarness) deps2(d upgradeDeps) upgradeDeps {
	d.isTTY = h.isTTY
	d.stdin = strings.NewReader(h.stdin)
	return d
}

func TestIfIdleChecksBeforeItDownloadsAnything(t *testing.T) {
	h, d, fetched := idleHarness(t)
	h.inFlight = 1
	runUpgrade([]string{"--channel", "rc", "--if-idle"}, d)
	if *fetched != 0 {
		t.Fatalf("%d downloads although the Bridge was busy", *fetched)
	}
}

func TestIfIdleInstallsWhenIdleWithoutAnyPrompt(t *testing.T) {
	h, d, _ := idleHarness(t)
	h.isTTY, h.stdin = true, ""
	d = h.deps2(d)
	if code := runUpgrade([]string{"--channel", "rc", "--if-idle", "--from-dir", h.relDir}, d); code != 0 {
		t.Fatalf("exit %d:\n%s", code, h.all())
	}
	mustContainUp(t, h.out.String(), "upgraded to v0.2.0-rc.5")
	if strings.Contains(h.all(), "[y/N]") {
		t.Errorf("a prompt was shown:\n%s", h.all())
	}
}

// a failed post-start check is a real failure (non-zero) and the previous binary is back: `--if-idle` changes nothing about the rollback
func TestIfIdleRollsBackWhenThePostStartCheckFails(t *testing.T) {
	h, d, _ := idleHarness(t)
	h.newVer = "v0.2.0-rc.4" // the new binary never answers its own version
	d.pollTimeout = time.Millisecond
	if code := runUpgrade([]string{"--channel", "rc", "--if-idle", "--from-dir", h.relDir}, d); code == 0 {
		t.Fatalf("a failed upgrade exited 0:\n%s", h.all())
	}
	mustContainUp(t, h.all(), "rollback: restored", "and restarted the previous version")
	if got, _ := os.ReadFile(h.exe); string(got) != "old-binary-v0.2.0" {
		t.Errorf("the previous binary is not back: %q", got)
	}
}

// the Bridge can become busy between the first look and the stop: the second look (the ordinary step-5 guard) is the same strict test, never a prompt and never a force
func TestIfIdleLooksAgainRightBeforeTheStop(t *testing.T) {
	h, d, _ := idleHarness(t)
	n := 0
	d.probe = func(context.Context, string) (admin.Report, error) {
		n++
		inflight := 0
		if n >= 2 {
			inflight = 1 // a run started after the first look
		}
		return admin.Report{Protocol: 1, Version: h.serving, Status: admin.Status{InFlight: inflight}}, nil
	}
	if code := runUpgrade([]string{"--channel", "rc", "--if-idle", "--from-dir", h.relDir}, d); code != 0 {
		t.Fatalf("exit %d:\n%s", code, h.all())
	}
	if n < 2 || h.stopCalls != 0 || h.startCalls != 0 {
		t.Fatalf("probes %d, stop %d, start %d: the service was stopped although a run had started:\n%s", n, h.stopCalls, h.startCalls, h.all())
	}
	mustContainUp(t, h.out.String(), "skipped", "in flight")
	if string(h.installedBytes()) != "old-binary-v0.2.0" {
		t.Error("the binary changed")
	}
}
