package dashboard

import (
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// Task #1090: the console Health page lists the notices of Options.DataNotice (the OpenCode data check) as rows with a level chip.

func healthPage(t *testing.T, opts Options, target string) string {
	t.Helper()
	opts.Now = func() time.Time { return v2Now }
	rec := httptest.NewRecorder()
	NewHandlerOptions(s5Source(), nil, opts).ServeHTTP(rec, httptest.NewRequest("GET", target, nil))
	return rec.Body.String()
}

func TestHealthShowsTheDataNoticesWithTheirLevel(t *testing.T) {
	opts := Options{DataNotice: func() []DataNotice {
		return []DataNotice{{Label: "OpenCode data", Level: "refuse", Text: "other local users can read the OpenCode data; run `cirak doctor --fix`"}}
	}}
	html := healthPage(t, opts, "/health")
	for _, want := range []string{"OpenCode data", "chip--error", "run `cirak doctor --fix`"} {
		if !strings.Contains(html, want) {
			t.Errorf("the page lacks %q:\n%s", want, html)
		}
	}
	js := healthPage(t, opts, "/api/state/health")
	if !strings.Contains(js, "OpenCode data") || !strings.Contains(js, "other local users can read") {
		t.Fatalf("the JSON twin lacks the notice:\n%s", js)
	}
}

func TestHealthDataNoticeToneFollowsTheLevelAndTextIsEscaped(t *testing.T) {
	for level, tone := range map[string]string{"ok": "chip--ok", "warn": "chip--warn", "refuse": "chip--error", "unverified": "chip"} {
		html := healthPage(t, Options{DataNotice: func() []DataNotice {
			return []DataNotice{{Label: "L", Level: level, Text: "<b>x</b>"}}
		}}, "/health")
		if !strings.Contains(html, tone) || strings.Contains(html, "<b>x</b>") || !strings.Contains(html, "&lt;b&gt;x&lt;/b&gt;") {
			t.Errorf("%s: tone %s, text not escaped:\n%s", level, tone, html)
		}
	}
}

func TestHealthWithoutADataNoticeHasNoSuchRow(t *testing.T) {
	if html := healthPage(t, Options{}, "/health"); strings.Contains(html, "OpenCode data") {
		t.Fatalf("a data row without a data check:\n%s", html)
	}
}
