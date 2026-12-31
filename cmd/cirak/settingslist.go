package main

import (
	"context"
	"sync/atomic"

	"github.com/nevzatcirak/cirak/internal/config"
	"github.com/nevzatcirak/cirak/internal/dashboard"
)

// settingsChanger is the Changer of this start, set by main before the dashboard opens (nil in every other process and in tests: the list is then empty).
var settingsChanger *config.Changer

var settingsListCalls atomic.Int64

// settingsListSource gives the dashboard the read-only list of the free keys (SETTINGS-S4): the same rows the settings socket's GET answers, and nothing that changes anything.
func settingsListSource() dashboard.SettingsListSource {
	return settingsListFunc(func(context.Context) []dashboard.SettingsRow {
		settingsListCalls.Add(1)
		if settingsChanger == nil {
			return nil
		}
		var out []dashboard.SettingsRow
		for _, r := range settingsChanger.List() {
			out = append(out, dashboard.SettingsRow{Key: r.Key, Value: r.Value, Source: r.Source, State: r.State})
		}
		return out
	})
}

type settingsListFunc func(context.Context) []dashboard.SettingsRow

func (f settingsListFunc) SettingsRows(ctx context.Context) []dashboard.SettingsRow { return f(ctx) }
