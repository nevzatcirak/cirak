package main

import (
	"context"
	"reflect"
	"sort"
	"testing"
	"time"

	"github.com/nevzatcirak/cirak/internal/config"
	"github.com/nevzatcirak/cirak/internal/dashboard"
)

// SETTINGS-S4: the page has a sentence for every state the core can give, and for none it cannot.
func TestThePageHasASentenceForEveryStateOfTheCore(t *testing.T) {
	core := []string{config.StateChangeable, config.StateSetAtStart, config.StateLocked, config.StateRestartDue, config.StateNoSettingsOn}
	sort.Strings(core)
	if got := dashboard.SettingsStateWords(); !reflect.DeepEqual(got, core) {
		t.Errorf("page %v, core %v", got, core)
	}
}

func TestTheDashboardListIsTheRowsOfTheSameChangerAndEmptyWithoutOne(t *testing.T) {
	prev := settingsChanger
	defer func() { settingsChanger = prev }()
	settingsChanger = nil
	if rows := settingsListSource().SettingsRows(context.Background()); len(rows) != 0 {
		t.Errorf("no changer: %v", rows)
	}
	res, err := config.Resolve(config.Input{Env: func(n string) string {
		if n == "CIRAK_LIVENESS_TOOL_LONG_S" {
			return "700"
		}
		return ""
	}})
	if err != nil {
		t.Fatal(err)
	}
	settingsChanger = settingsChangerFromEnv(func(string) string { return "" }, res, time.Now())
	rows := settingsListSource().SettingsRows(context.Background())
	if len(rows) != 15 {
		t.Fatalf("%d rows", len(rows))
	}
	for _, r := range rows {
		if r.Key == "liveness.tool_long_s" && r.State != config.StateSetAtStart {
			t.Errorf("pinned key: %+v", r)
		}
		if r.State == config.StateChangeable {
			t.Errorf("without settings.dir nothing is changeable: %+v", r)
		}
		// LIVE-EYES-31 item 5 (#3040): a row says what applies when it is not set, from the key's documented default, and never for a secret
		if k, ok := settingsKeyOf(r.Key); ok && r.Default != k.Default || ok && k.Secret && r.Default != "" {
			t.Errorf("the default of %s is %q, the key's is %q (secret %v)", r.Key, r.Default, k.Default, k.Secret)
		}
	}
	withDefault := 0
	for _, r := range rows {
		if r.Default != "" {
			withDefault++
		}
	}
	if withDefault == 0 {
		t.Error("no row carries a default: the page cannot say what applies to a key that is not set")
	}
}

// FIX-3052 (#3060, B's P3-2 of #3057): a secret key says nothing of a default, whatever the schema holds for it; and no secret key of the schema has one to begin with.
func TestASecretKeyHasNoDefaultInTheListAndTheSchemaHoldsNone(t *testing.T) {
	if got := settingsDefaultOf(config.Key{Path: "x.secret", Secret: true, Default: "hunter2"}); got != "" {
		t.Errorf("a secret key's default reached the list: %q", got)
	}
	if got := settingsDefaultOf(config.Key{Path: "x.plain", Default: "600"}); got != "600" {
		t.Errorf("a plain key's default is %q, want 600", got)
	}
	for _, k := range config.Keys {
		if k.Secret && k.Default != "" {
			t.Errorf("the secret key %s has a default (%q): a default is documentation, and a secret is shown only as set or unset", k.Path, k.Default)
		}
	}
}
