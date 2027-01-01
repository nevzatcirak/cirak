package main

import (
	"context"
	"encoding/json"
	"os"
	"strings"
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
			row := dashboard.SettingsRow{Key: r.Key, Value: r.Value, Source: r.Source, State: r.State}
			if k, ok := settingsKeyOf(r.Key); ok {
				row.Default = settingsDefaultOf(k) // "Not set" says what then applies (LIVE-EYES-31 item 5)
			}
			if k, ok := settingsKeyOf(r.Key); ok && !k.Secret && !k.URL && settingsChanger.Eff != nil { // SETTINGS-S5: the Change's field starts with the whole value (the list shows it cut)
				row.Kind = settingsKinds[k.Kind]
				full := settingsChanger.Eff(k.Env)
				if k.Kind == config.List {
					row.Items = settingsItems(k, full)
				} else {
					row.Field = full
				}
			}
			out = append(out, row)
		}
		return out
	})
}

// settingsDefaultOf is what the list may say applies to a key that is not set: the key's documented default, and never anything for a secret (FIX-3052, #3060: a secret is only ever shown as set or unset).
func settingsDefaultOf(k config.Key) string {
	if k.Secret {
		return ""
	}
	return k.Default
}

// settingsWriteOn is set once the settings socket is open (SETTINGS-S5): only then does the page offer a Change.
var settingsWriteOn atomic.Bool

func settingsChangeOn() bool { return settingsWriteOn.Load() }

// settingsKinds are the kinds of a value as the page's Change takes them.
var settingsKinds = map[config.Kind]string{config.String: "text", config.Bool: "bool", config.Int: "int", config.List: "list"}

func settingsKeyOf(path string) (config.Key, bool) {
	for _, k := range config.Keys {
		if k.Path == path {
			return k, true
		}
	}
	return config.Key{}, false
}

// settingsItems are the entries of a list in its environment form: a JSON array, or the separator of its kind.
func settingsItems(k config.Key, v string) []string {
	if v == "" {
		return nil
	}
	if k.List == config.JSONArray {
		var out []string
		if json.Unmarshal([]byte(v), &out) != nil {
			return nil
		}
		return out
	}
	sep := ","
	if k.List == config.PathList {
		sep = string(os.PathListSeparator)
	}
	return strings.Split(v, sep)
}

type settingsListFunc func(context.Context) []dashboard.SettingsRow

func (f settingsListFunc) SettingsRows(ctx context.Context) []dashboard.SettingsRow { return f(ctx) }
