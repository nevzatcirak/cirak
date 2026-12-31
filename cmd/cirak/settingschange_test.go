package main

import (
	"context"
	"reflect"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/nevzatcirak/cirak/internal/config"
	"github.com/nevzatcirak/cirak/internal/dashboard"
	"github.com/nevzatcirak/cirak/internal/i18n"
)

// SETTINGS-S5 (task #2941): the page's words are tied to the core's: a sentence for every refusal the Changer can give (and the gate's word for a body of another shape), plain words for every
// key of the free class in both languages, and the sentence of what opens more for exactly the keys where one direction widens.
func TestThePageHasASentenceForEveryRefusalOfTheChanger(t *testing.T) {
	core := []string{config.ChangeUnknownKey, config.ChangeClosed, config.ChangeSecondYes, config.ChangePinned, config.ChangeLocked, config.ChangeInvalid, config.ChangeUnchanged, config.ChangeRestartDue,
		config.ChangeNoDir, config.ChangeWriteFailed, config.ChangeReadFailed, "json"}
	got := dashboard.SettingsRefusalWords()
	sort.Strings(core)
	sort.Strings(got)
	if !reflect.DeepEqual(got, core) {
		t.Errorf("page %v, core %v", got, core)
	}
}

func TestEveryFreeKeyIsSaidInPlainWordsInBothLanguages(t *testing.T) {
	dir := map[string]bool{}
	for _, k := range config.FreeKeysWithADirection {
		dir[k] = true
	}
	n := 0
	for _, k := range config.Keys {
		c, ok := config.ClassOf(k.Path)
		if !ok || c.Closed || c.Class != config.ClassFree {
			continue
		}
		n++
		w := strings.ReplaceAll(k.Path, ".", "_")
		for _, l := range i18n.Languages {
			for _, fam := range []string{"skeys.name.", "skeys.what."} {
				if l.T(fam+w) == fam+w || (l == i18n.TR && i18n.TR.T(fam+w) == i18n.EN.T(fam+w)) {
					t.Errorf("%s: no %s%s in %s", k.Path, fam, w, l)
				}
			}
			if got := l.T("skeys.wider."+w) != "skeys.wider."+w; got != dir[k.Path] {
				t.Errorf("%s (%s): a sentence of what opens more %v, a direction %v", k.Path, l, got, dir[k.Path])
			}
		}
	}
	if n != 15 {
		t.Errorf("%d free keys", n)
	}
}

func TestTheRowsCarryTheKindTheWholeValueAndTheEntries(t *testing.T) {
	prev := settingsChanger
	defer func() { settingsChanger = prev }()
	long := strings.Repeat("m", 300)
	res, err := config.Resolve(config.Input{Env: func(n string) string {
		switch n {
		case "CIRAK_CLAUDE_MODEL":
			return long
		case "CIRAK_DOCTOR_ACKNOWLEDGE":
			return "a,b"
		case "CIRAK_DASHBOARD_REDACT_EXTRA":
			return `["x y","z"]`
		case "CIRAK_CLAUDE_DENY_PATHS":
			return "/srv/a:/srv/b"
		}
		return ""
	}})
	if err != nil {
		t.Fatal(err)
	}
	settingsChanger = settingsChangerFromEnv(func(string) string { return "" }, res, time.Now())
	got := map[string]dashboard.SettingsRow{}
	for _, r := range settingsListSource().SettingsRows(context.Background()) {
		got[r.Key] = r
	}
	for key, want := range map[string]string{"server.read_only": "bool", "liveness.tool_long_s": "int", "harness.claude.model": "text", "doctor.acknowledge": "list", "token.expires": "text"} {
		if got[key].Kind != want {
			t.Errorf("%s: kind %q, want %s", key, got[key].Kind, want)
		}
	}
	if m := got["harness.claude.model"]; m.Field != long || len(m.Value) >= len(long) {
		t.Errorf("the field starts with the whole value, the list shows it cut: %d %d", len(m.Field), len(m.Value))
	}
	for key, want := range map[string][]string{"doctor.acknowledge": {"a", "b"}, "dashboard.redact_extra": {"x y", "z"}, "harness.claude.deny_paths": {"/srv/a", "/srv/b"}, "harness.claude.worker_mcp_deny": nil} {
		if r := got[key]; !reflect.DeepEqual(r.Items, want) && !(want == nil && len(r.Items) > 0) {
			t.Errorf("%s: items %q", key, r.Items)
		}
		if r := got[key]; r.Field != "" {
			t.Errorf("%s: a list's field is its entries, not a text: %q", key, r.Field)
		}
	}
}

func TestTheChangeIsOnOnlyOnceTheSettingsSocketIsOpen(t *testing.T) {
	defer settingsWriteOn.Store(false)
	settingsWriteOn.Store(false)
	if settingsChangeOn() {
		t.Error("on before the socket opened")
	}
	settingsWriteOn.Store(true)
	if !settingsChangeOn() {
		t.Error("off with the socket open")
	}
}
