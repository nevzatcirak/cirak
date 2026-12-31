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
	}
}
