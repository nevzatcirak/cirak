package dashboard

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/nevzatcirak/cirak/internal/i18n"
)

type fakeSettingsList struct{ rows []SettingsRow }

func (f fakeSettingsList) SettingsRows(context.Context) []SettingsRow { return f.rows }

func settingsKeysGet(t *testing.T, o Options, method string) (int, string) {
	t.Helper()
	req := httptest.NewRequest(method, "/settings/keys", nil)
	rec := httptest.NewRecorder()
	NewHandlerOptions(&fakeSource{}, nil, o).ServeHTTP(rec, req)
	return rec.Code, rec.Body.String()
}

// SETTINGS-S4: the read-only list of the free settings.
func TestTheSettingsListShowsEachKeyItsValueSourceAndStateInShortWords(t *testing.T) {
	rows := []SettingsRow{{Key: "liveness.no_progress_s", Value: "120", Source: "default", State: "changeable"}, {Key: "liveness.tool_long_s", Value: "600", Source: "environment", State: "set_where_started"},
		{Key: "doctor.acknowledge", Value: "x", Source: "config file", State: "locked_by_operator"}, {Key: "harness.claude.model", Value: "m", Source: "overlay", State: "restart_needed"}, {Key: "e.f", Value: "y", Source: "an open word", State: "changeable"},
		{Key: "a.b", Value: "", Source: "default", State: "no_settings_dir"}, {Key: "c.d", Value: "<b>x</b>", Source: "default", State: "an unknown word"}}
	code, b := settingsKeysGet(t, Options{SettingsList: fakeSettingsList{rows}}, http.MethodGet)
	if code != 200 {
		t.Fatalf("status %d", code)
	}
	// SETTINGS-S5: a key the catalogue has words for is said in them, the rest by its name; where a value comes from is said in words, an open word as not known
	for _, w := range []string{`<span class="sname">Seconds without progress before a run is called stalled</span><span class="sval">120</span>`, `<span class="sname">a.b</span>`, "Can be changed here. Comes from: Cirak&#39;s default.",
		"Set where Cirak is started. Comes from: where Cirak is started.", "Locked by the operator. Comes from: the settings file.", "Comes from: not known.",
		"Changed, waits for a restart. Comes from: a change in the console.", "Not set up for changes.", "State not known.", "&lt;b&gt;x&lt;/b&gt;", `<a href="/settings">Back to settings</a>`} {
		if !strings.Contains(b, w) {
			t.Errorf("the list lacks %q", w)
		}
	}
	if strings.Contains(b, "<b>x</b>") || strings.Contains(b, "<form") || strings.Contains(b, "<button") || strings.Contains(b, "<input") {
		t.Error("a read-only list carries markup from a value, a form, a button or an input")
	}
}

func TestTheSettingsListIs404WithoutASourceAndSaysSoWhenEmptyAndOnlyReads(t *testing.T) {
	if code, _ := settingsKeysGet(t, Options{}, http.MethodGet); code != 404 {
		t.Errorf("no source: %d", code)
	}
	if code, b := settingsKeysGet(t, Options{SettingsList: fakeSettingsList{}}, http.MethodGet); code != 200 || !strings.Contains(b, "No setting can be changed here.") {
		t.Errorf("empty: %d", code)
	}
	if code, _ := settingsKeysGet(t, Options{SettingsList: fakeSettingsList{}}, http.MethodPost); code == 200 {
		t.Error("a POST was accepted")
	}
}

func TestTheSettingsListTextsAreOneShortSentenceEach(t *testing.T) {
	for state, key := range settingsKeyTexts {
		for _, l := range i18n.Languages { // the sentence of each language, from the catalogue
			text := l.T(key)
			if text == key || len(text) > 60 || strings.Contains(text, ".") {
				t.Errorf("%s (%s): %q is not one short sentence", state, l, text)
			}
		}
	}
	if len(settingsKeyTexts) != 5 {
		t.Errorf("%d states: the closed list of the core is five", len(settingsKeyTexts))
	}
}
