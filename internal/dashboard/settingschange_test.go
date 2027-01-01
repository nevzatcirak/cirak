package dashboard

import (
	"encoding/json"
	"html"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"

	"github.com/nevzatcirak/cirak/internal/i18n"
)

// SETTINGS-S5 (task #2941, D200, D202): the settings of the free class, each in plain words with its value and where it comes from, and a Change for the ones that can be changed here.

var skRows = []SettingsRow{
	{Key: "liveness.no_progress_s", Value: "120", Source: "default", State: "changeable", Kind: "int"},
	{Key: "server.read_only", Value: "0", Source: "config file", State: "changeable", Kind: "bool"},
	{Key: "doctor.acknowledge", Value: "a,b", Items: []string{"a", "b"}, Source: "overlay", State: "changeable", Kind: "list"},
	{Key: "harness.claude.model", Value: "<b>m</b>", Source: "default", State: "changeable", Kind: "text"},
	{Key: "liveness.tool_long_s", Value: "600", Source: "environment", State: "set_where_started", Kind: "int"},
	{Key: "liveness.monitor_max_s", Value: "7200", Source: "config file", State: "locked_by_operator", Kind: "int"},
	{Key: "harness.claude.lang", Value: "C.UTF-8", Source: "overlay", State: "restart_needed", Kind: "text"},
	{Key: "token.expires", Value: "", Source: "default", State: "changeable", Kind: "a kind not known"},
}

func skPage(t *testing.T, o Options, lang string) string {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, settingsKeysRoute, nil)
	req.Header.Set(operatorHeader, "ada")
	if lang != "" {
		req.Header.Set(langHeader, lang)
	}
	rec := httptest.NewRecorder()
	NewHandlerOptions(&fakeSource{}, nil, o).ServeHTTP(rec, req)
	if rec.Code != 200 {
		t.Fatalf("status %d", rec.Code)
	}
	return rec.Body.String()
}

func changeOn() bool { return true }

func TestEachFreeSettingIsSaidInPlainWordsAndOnlyAChangeableOneHasAChange(t *testing.T) {
	b := skPage(t, Options{SettingsList: fakeSettingsList{skRows}, SettingsChangeOn: changeOn}, "")
	for _, w := range []string{
		`<span class="sname">Seconds without progress before a run is called stalled</span><span class="sval">120</span>`, `<code>liveness.no_progress_s</code>`,
		`<span class="sname">Cirak changes nothing</span><span class="sval">Off</span>`, `<span class="sval">a, b</span>`, `&lt;b&gt;m&lt;/b&gt;`,
		"Can be changed here. Comes from: Cirak&#39;s default.", "Comes from: the settings file.", "Comes from: a change in the console.", "Set where Cirak is started. Comes from: where Cirak is started.",
		"Locked by the operator.", "Changed, waits for a restart.",
		`data-key="liveness.no_progress_s" data-kind="int"`, `type="number" step="1" inputmode="numeric" value="120"`,
		`data-key="server.read_only" data-kind="bool"`, `<option value="0" selected>Off</option>`,
		`data-key="doctor.acknowledge" data-kind="list"`, ">a\nb</textarea>",
		`data-key="harness.claude.model" data-kind="text"`, `type="text" maxlength="1024" value="&lt;b&gt;m&lt;/b&gt;"`,
		"Turning it off opens more, so that needs a second yes.", "It takes effect when Cirak starts again. Nothing stops now.", "If Cirak does not start with it, the old setting comes back by itself.",
		`<script src="/dashboard-settings.js"></script>`, `id="sk-words" hidden data-words="`,
		`<a href="/settings/keys" aria-current="page">Cirak&#39;s settings</a>`,
	} {
		if !strings.Contains(b, w) {
			t.Errorf("the page lacks %q", w)
		}
	}
	for _, not := range []string{`data-key="liveness.tool_long_s"`, `data-key="liveness.monitor_max_s"`, `data-key="harness.claude.lang"`, `data-key="token.expires"`, "<b>m</b>", `class="wrap" lang=`} {
		if strings.Contains(b, not) {
			t.Errorf("the page has %q", not)
		}
	}
	if n := strings.Count(b, `<form class="skform"`); n != 4 {
		t.Errorf("%d forms, want the four changeable rows of a known kind", n)
	}
	if strings.Count(b, "opens more") != 1 {
		t.Error("a key without a direction says it opens more")
	}
}

func TestWithoutTheSettingsSocketTheListOnlyReads(t *testing.T) {
	for name, on := range map[string]func() bool{"no seam": nil, "off": func() bool { return false }} {
		b := skPage(t, Options{SettingsList: fakeSettingsList{skRows}, SettingsChangeOn: on}, "")
		if strings.Contains(b, "<form") || strings.Contains(b, "dashboard-settings.js") || strings.Contains(b, "<button") || strings.Contains(b, "sk-words") || !strings.Contains(b, "Can be changed here") {
			t.Errorf("%s: the list carries a change", name)
		}
	}
}

func TestTheSettingsPageAndItsChangeSpeakTurkish(t *testing.T) {
	b := skPage(t, Options{SettingsList: fakeSettingsList{skRows}, SettingsChangeOn: changeOn}, "tr")
	for _, w := range []string{`<html lang="tr">`, "Değiştir", "İlerleme olmadan geçen saniye", "Kapalı", "Cirak yeniden başladığında geçerli olur.", "Cirak&#39;ın varsayılanı",
		`<a href="/settings/keys" aria-current="page">Cirak&#39;ın ayarları</a>`, "Kaydet"} {
		if !strings.Contains(b, w) {
			t.Errorf("the Turkish page lacks %q", w)
		}
	}
	for _, en := range []string{"Change", "Save", "Seconds without", "takes effect", "Comes from"} {
		if strings.Contains(b, en) {
			t.Errorf("English %q on the Turkish page", en)
		}
	}
	words := skWords(t, b)
	if words["r.second_yes_needed"] == "" || strings.Contains(words["r.second_yes_needed"], "sign in") || words["saved"] == "" {
		t.Errorf("the script's words are not Turkish: %v", words)
	}
}

var skWordsAttr = regexp.MustCompile(`data-words="([^"]*)"`)

func skWords(t *testing.T, b string) map[string]string {
	t.Helper()
	m := skWordsAttr.FindStringSubmatch(b)
	if m == nil {
		t.Fatal("no words")
	}
	var w map[string]string
	if err := json.Unmarshal([]byte(html.UnescapeString(m[1])), &w); err != nil {
		t.Fatal(err)
	}
	return w
}

func TestTheScriptHasASentenceForEveryClosedRefusalAndTheSecondYesSaysWhatToSetUp(t *testing.T) {
	w := skWords(t, skPage(t, Options{SettingsList: fakeSettingsList{skRows}, SettingsChangeOn: changeOn}, ""))
	for _, code := range SettingsRefusalWords() {
		if w["r."+code] == "" {
			t.Errorf("no sentence for %s", code)
		}
	}
	for _, k := range []string{"saving", "saved", "nothing", "network", "unreachable", "refused"} {
		if w[k] == "" {
			t.Errorf("no word %s", k)
		}
	}
	if !strings.Contains(w["refused"], "{0}") || !strings.Contains(w["r.second_yes_needed"], "sign in once more") || !strings.Contains(w["r.second_yes_needed"], "settings file") {
		t.Errorf("%v", w)
	}
	if len(SettingsRefusalWords()) != 12 {
		t.Errorf("%d refusals: the Changer's eleven and the gate's body", len(SettingsRefusalWords()))
	}
}

func TestTheMenuAndTheSettingsListLeadToTheSettings(t *testing.T) {
	o := Options{SettingsList: fakeSettingsList{skRows}, SettingsChangeOn: changeOn}
	req := httptest.NewRequest(http.MethodGet, "/settings", nil)
	req.Header.Set(operatorHeader, "ada")
	rec := httptest.NewRecorder()
	NewHandlerOptions(&fakeSource{}, nil, o).ServeHTTP(rec, req)
	b := rec.Body.String()
	if !strings.Contains(b, `<a href="/settings/keys">Cirak&#39;s settings</a>`) || !strings.Contains(b, `<li id="set-keys"><a class="srow" href="/settings/keys" data-pane><span class="sname">Cirak&#39;s settings</span><span class="sval">4 can be changed</span>`) {
		t.Errorf("the settings page does not lead to the settings: %s", b)
	}
	o.SettingsChangeOn = nil
	rec = httptest.NewRecorder()
	NewHandlerOptions(&fakeSource{}, nil, o).ServeHTTP(rec, req)
	if !strings.Contains(rec.Body.String(), `<span class="sval">Shown, not changed here</span>`) {
		t.Error("without the socket the row says something else than that they are shown")
	}
	rec = httptest.NewRecorder()
	NewHandlerOptions(&fakeSource{}, nil, Options{}).ServeHTTP(rec, req)
	if strings.Contains(rec.Body.String(), "/settings/keys") {
		t.Error("a Bridge without the list leads to it")
	}
}

func TestEveryWordOfTheSettingsIsInBothLanguages(t *testing.T) {
	for _, key := range []string{"skeys.change", "skeys.newvalue", "skeys.when", "skeys.putback", "skeys.save", "skeys.on", "skeys.off", "skeys.unset", "skeys.oneperline", "side.keys"} {
		for _, l := range i18n.Languages {
			if l.T(key) == key {
				t.Errorf("%s has no %s", l, key)
			}
		}
	}
	if i18n.EN.T("skeys.change") == i18n.TR.T("skeys.change") {
		t.Error("the Change is not said in Turkish")
	}
}

// FIX-2958 (#2980, E's P2-1 in #2965): the row "Cirak's settings" of /settings is in the page's language, its name and each of its three values; no English is left in it in Turkish.
func TestTheSettingsRowOfSettingsSpeaksThePagesLanguage(t *testing.T) {
	row := func(tag string, o Options) string {
		req := httptest.NewRequest(http.MethodGet, "/settings", nil)
		req.Header.Set(operatorHeader, "ada")
		req.Header.Set(langHeader, tag)
		rec := httptest.NewRecorder()
		NewHandlerOptions(&fakeSource{}, nil, o).ServeHTTP(rec, req)
		return between(t, rec.Body.String(), `<li id="set-keys">`, `</li>`)
	}
	for _, c := range []struct {
		name   string
		o      Options
		en, tr string
	}{
		{"some", Options{SettingsList: fakeSettingsList{skRows}, SettingsChangeOn: changeOn}, "4 can be changed", "4 tanesi değiştirilebilir"},
		{"none now", Options{SettingsList: fakeSettingsList{nil}, SettingsChangeOn: changeOn}, "None can be changed now", "Şu an hiçbiri değiştirilemez"},
		{"shown", Options{SettingsList: fakeSettingsList{skRows}}, "Shown, not changed here", "Gösteriliyor, burada değiştirilmez"},
	} {
		en, tr := row("en", c.o), row("tr", c.o)
		if !strings.Contains(en, `<span class="sname">Cirak&#39;s settings</span><span class="sval">`+c.en+`</span>`) {
			t.Errorf("%s: the English row is %q", c.name, en)
		}
		if !strings.Contains(tr, `<span class="sname">Cirak&#39;ın ayarları</span><span class="sval">`+c.tr+`</span>`) {
			t.Errorf("%s: the Turkish row is %q", c.name, tr)
		}
		for _, english := range []string{"settings", "Shown", "changed", "None", "can be"} {
			if strings.Contains(strings.ReplaceAll(tr, "/settings/keys", ""), english) { // the address is no word of the page
				t.Errorf("%s: the Turkish row still says %q: %q", c.name, english, tr)
			}
		}
	}
}

// FIX-2958 (#2980, E's P3-1 in #2965): the text field takes 1024 bytes; a text value longer than that is offered no Change (the field would cut it and a save would write it cut), and the
// row says why, in the page's language. A value exactly at 1024 bytes keeps its Change and its whole value. The count of /settings agrees.
func TestATextValueLongerThanTheFieldIsOfferedNoChange(t *testing.T) {
	at, over := strings.Repeat("m", 1024), strings.Repeat("m", 1025)
	rows := []SettingsRow{
		{Key: "harness.claude.model", Value: over, Field: over, Source: "config file", State: "changeable", Kind: "text"},
		{Key: "harness.claude.lang", Value: "m…", Field: at, Source: "config file", State: "changeable", Kind: "text"},                          // the shown value is cut; the field starts with the whole one
		{Key: "harness.opencode.model", Value: "m…", Field: over, Source: "config file", State: "changeable", Kind: "text"},                     // the whole value decides, not the shown one
		{Key: "doctor.acknowledge", Value: over, Items: []string{over[:600], over[:500]}, Source: "overlay", State: "changeable", Kind: "list"}, // only a text has the field's size
	}
	o := Options{SettingsList: fakeSettingsList{rows}, SettingsChangeOn: changeOn}
	b := skPage(t, o, "")
	long, fits := between(t, b, `<li id="sk0">`, `</li>`), between(t, b, `<li id="sk1">`, `</li>`)
	if strings.Contains(long, "<form") || !strings.Contains(long, "Longer than the 1024 characters this page can take") {
		t.Errorf("the value over the field: %q", long)
	}
	if !strings.Contains(fits, `<form`) || !strings.Contains(fits, `maxlength="1024" value="`+at+`"`) || strings.Contains(fits, "Longer than") {
		t.Errorf("the value at the field's size: %q", fits)
	}
	if two := between(t, b, `<li id="sk2">`, `</li>`); strings.Contains(two, "<form") || !strings.Contains(two, "Longer than") {
		t.Errorf("a whole value over the field behind a short shown one: %q", two)
	}
	if list := between(t, b, `<li id="sk3">`, `</li>`); !strings.Contains(list, "<form") || strings.Contains(list, "Longer than") {
		t.Errorf("a long list: %q", list)
	}
	if off := skPage(t, Options{SettingsList: fakeSettingsList{rows}}, ""); strings.Contains(off, "Longer than") {
		t.Error("with no Change on the page at all, a row still says why it has none")
	}
	if tr := between(t, skPage(t, o, "tr"), `<li id="sk0">`, `</li>`); !strings.Contains(tr, "1024 karakterden uzun") || strings.Contains(tr, "Longer than") {
		t.Errorf("the Turkish row: %q", tr)
	}
	req := httptest.NewRequest(http.MethodGet, "/settings", nil)
	req.Header.Set(operatorHeader, "ada")
	rec := httptest.NewRecorder()
	NewHandlerOptions(&fakeSource{}, nil, o).ServeHTTP(rec, req)
	if !strings.Contains(rec.Body.String(), `<span class="sval">2 can be changed</span>`) {
		t.Error("/settings counts the value it offers no Change for")
	}
}

// LIVE-EYES-31 item 5 (#3040): with fifteen rows the list was a wall of "Can be changed here. Comes from: Cirak's default." and keys. The value stands beside the name; where it comes from and the key move under "Change"
// (a row with no Change keeps its line: it says why there is none); "Not set" says what then applies where the program knows it.
func TestWhereAValueComesFromAndItsKeyStandUnderChangeAndNotSetSaysWhatApplies(t *testing.T) {
	rows := []SettingsRow{
		{Key: "liveness.no_progress_s", Value: "120", Source: "default", State: "changeable", Kind: "int", Field: "120"},
		{Key: "server.read_only", Value: "", Source: "default", State: "changeable", Kind: "bool", Default: "0"},
		{Key: "liveness.tool_long_s", Value: "", Source: "default", State: "changeable", Kind: "int", Default: "600"},
		{Key: "x.y", Value: "", Source: "default", State: "changeable", Kind: "text"},
		{Key: "doctor.acknowledge", Value: "x", Source: "config file", State: "locked_by_operator"},
	}
	b := skPage(t, Options{SettingsList: fakeSettingsList{rows}, SettingsChangeOn: changeOn}, "")
	li := func(id string) string { return between(t, b, `<li id="`+id+`">`, "</li>") }
	one := li("sk0")
	sum := strings.Index(one, "<summary")
	for _, w := range []string{"Can be changed here. Comes from: Cirak&#39;s default.", "<code>liveness.no_progress_s</code>"} {
		if i := strings.Index(one, w); i < 0 || i < sum {
			t.Errorf("%q must stand under Change (at %d, the summary at %d): %s", w, i, sum, one)
		}
	}
	if strings.Contains(one[:sum], "snote") || !strings.Contains(one, `<span class="sval">120</span>`) {
		t.Errorf("the value stays beside the name and no line stands between the row and Change: %s", one)
	}
	if !strings.Contains(li("sk1"), `<span class="sval">Not set (Off, built in)</span>`) || !strings.Contains(li("sk2"), `<span class="sval">Not set (600, built in)</span>`) {
		t.Errorf("Not set must say what applies: %s %s", li("sk1"), li("sk2"))
	}
	if !strings.Contains(li("sk3"), `<span class="sval">Not set</span>`) {
		t.Errorf("a key with no known default says only Not set: %s", li("sk3"))
	}
	if lo := li("sk4"); !strings.Contains(lo, "Locked by the operator. Comes from: the settings file.") || !strings.Contains(lo, "<code>doctor.acknowledge</code>") {
		t.Errorf("a row with no Change keeps its line: %s", lo)
	}
}
