package dashboard

import (
	"strings"
	"testing"
	"time"

	"github.com/nevzatcirak/cirak/internal/i18n"
)

// CONSOLE-FIT-5 (D190): Settings as C-Settings: the yellow block of a Claude login that ends within 14 days, "On for cirak", the harnesses of the accounts, rows with a real value only.

func fit5Login(name string, exp time.Time) ProfileRow {
	return ProfileRow{Name: name, Secrets: []ProfileSecretRow{{Name: "github_token", Expires: exp.Add(-24 * 365 * time.Hour)}, {Name: "claude_oauth_token", Expires: exp}}}
}

func TestFit5TheClaudeLoginBlockSaysWhenAndWhatToDo(t *testing.T) {
	now := time.Date(2027, 1, 17, 10, 0, 0, 0, time.UTC)
	for _, c := range []struct {
		name       string
		m          ProfilesModel
		title, txt string
	}{
		{"nine days", ProfilesModel{Profiles: []ProfileRow{fit5Login("default", now.Add(9*24*time.Hour+time.Hour))}}, "The Claude login ends in 9 days", "Renew it before 26 January, or no agent can start."},
		{"tomorrow", ProfilesModel{Profiles: []ProfileRow{fit5Login("default", now.Add(30*time.Hour))}}, "The Claude login ends tomorrow", "Renew it before 18 January"},
		{"today", ProfilesModel{Profiles: []ProfileRow{fit5Login("default", now.Add(3*time.Hour))}}, "The Claude login ends today", "Renew it before 17 January"},
		{"fourteen days", ProfilesModel{Profiles: []ProfileRow{fit5Login("default", now.Add(14*24*time.Hour))}}, "The Claude login ends in 14 days", ""},
		{"ended", ProfilesModel{Profiles: []ProfileRow{fit5Login("default", now.Add(-time.Minute))}}, "The Claude login has ended", "Renew it, or no agent can start."},
		{"the login file", ProfilesModel{Profiles: []ProfileRow{{Name: "default", Secrets: []ProfileSecretRow{{Name: "claude_credentials", Expires: now.Add(48 * time.Hour)}}}}}, "The Claude login ends in 2 days", ""},
		{"two profiles: the first to end, named", ProfilesModel{Profiles: []ProfileRow{fit5Login("work", now.Add(10*24*time.Hour)), fit5Login("home", now.Add(5*24*time.Hour))}}, "The Claude login of home ends in 5 days", ""},
		{"two profiles, one login: no name", ProfilesModel{Profiles: []ProfileRow{{Name: "work"}, fit5Login("home", now.Add(5*24*time.Hour))}}, "The Claude login ends in 5 days", ""},
		{"two profiles, the other order", ProfilesModel{Profiles: []ProfileRow{fit5Login("home", now.Add(5*24*time.Hour)), fit5Login("work", now.Add(10*24*time.Hour))}}, "The Claude login of home ends in 5 days", ""},
		{"a login with no end after one with an end", ProfilesModel{Profiles: []ProfileRow{{Name: "default", Secrets: []ProfileSecretRow{{Name: "claude_oauth_token", Expires: now.Add(48 * time.Hour)}, {Name: "claude_credentials"}}}}}, "The Claude login ends in 2 days", ""},
	} {
		a := claudeLoginAlert(c.m, now, i18n.EN)
		if a == nil || a.Title != c.title || !strings.HasPrefix(a.Text, c.txt) || a.Href != profilesRoute {
			t.Errorf("%s: %+v", c.name, a)
		}
	}
	for name, m := range map[string]ProfilesModel{
		"fifteen days":  {Profiles: []ProfileRow{fit5Login("default", now.Add(15*24*time.Hour))}},
		"no end":        {Profiles: []ProfileRow{{Name: "default", Secrets: []ProfileSecretRow{{Name: "claude_oauth_token"}}}}},
		"another token": {Profiles: []ProfileRow{{Name: "default", Secrets: []ProfileSecretRow{{Name: "github_token", Expires: now.Add(time.Hour)}}}}},
		"no profile":    {},
	} {
		if a := claudeLoginAlert(m, now, i18n.EN); a != nil {
			t.Errorf("%s: %+v", name, a)
		}
	}
	// on the page: yellow, above the rows, the one thing to do
	h := NewHandlerOptions(NullSource{}, nil, Options{Now: func() time.Time { return now }, Profiles: &fakeProfiles{model: ProfilesModel{Profiles: []ProfileRow{fit5Login("default", now.Add(9*24*time.Hour+time.Hour))}}}})
	_, body := settingsGet(t, h, "/settings")
	want := `<div class="soon" role="status"><h2>The Claude login ends in 9 days</h2><p>Renew it before 26 January, or no agent can start.</p><p><a href="/profiles">Renew the login</a></p></div>`
	if !strings.Contains(body, want) || strings.Index(body, want) > strings.Index(body, `<ul class="srows">`) {
		t.Errorf("the block is not above the rows: %s", between(t, body, `<h1 id="h-main">Settings</h1>`, `</ul>`))
	}
	h = NewHandlerOptions(NullSource{}, nil, Options{Now: func() time.Time { return now }, Profiles: &fakeProfiles{model: ProfilesModel{Profiles: []ProfileRow{fit5Login("default", now.Add(20*24*time.Hour))}}}})
	if _, body := settingsGet(t, h, "/settings"); strings.Contains(body, `class="soon"`) {
		t.Error("a block for a login that ends in 20 days")
	}
}

func TestFit5TheAccountsRowSaysTheHarnessesNotTheProfiles(t *testing.T) {
	cl := ProfileRow{Name: "a", Secrets: []ProfileSecretRow{{Name: "claude_credentials"}}}
	oc := ProfileRow{Name: "b", OpenCode: "{}"}
	none := ProfileRow{Name: "c", Secrets: []ProfileSecretRow{{Name: "github_token"}}}
	for want, ps := range map[string][]ProfileRow{"Claude, OpenCode": {cl, oc}, "Claude": {cl, none}, "OpenCode": {oc}, "None yet": {none}} {
		if got := accountHarnesses(ProfilesModel{Profiles: ps}, i18n.EN); got != want {
			t.Errorf("%v: %q, want %q", ps, got, want)
		}
	}
	if accountHarnesses(ProfilesModel{}, i18n.EN) != "None yet" {
		t.Error("no profile")
	}
}

func TestFit5PublishingSaysForWhichProjects(t *testing.T) {
	row := func(name string, on bool) ProjectPageRow { return ProjectPageRow{Name: name, PublishOn: on} }
	for want, rows := range map[string][]ProjectPageRow{
		"On for cirak":           {row("cirak", true), row("api", false)},
		"On for api, cirak":      {row("api", true), row("cirak", true)},
		"On for 4 projects":      {row("a", true), row("b", true), row("c", true), row("d", true)},
		"On, for no project yet": {row("cirak", false)},
	} {
		if got := publishingOnFor(rows, i18n.EN); got != want {
			t.Errorf("%q, want %q", got, want)
		}
	}
	if got := publishingOnFor([]ProjectPageRow{row("<x>", true)}, i18n.EN); got != "On, for no project yet" {
		t.Errorf("a name not of a project's shape: %q", got)
	}
}

func TestFit5NoRowWithoutAValue(t *testing.T) {
	for _, w := range []string{"No data from the Bridge", "Could not be read just now", "Not read yet, version 1", ""} {
		if healthRead(w) {
			t.Errorf("%q is shown as a reading", w)
		}
	}
	for _, w := range []string{"All good", "All good, version 1.2.3", "A harness is unreachable", "A harness is not read yet, version 1"} {
		if !healthRead(w) {
			t.Errorf("%q is not shown", w)
		}
	}
	_, body := settingsGet(t, settingsHandler(), "/settings")
	for _, gone := range []string{notShownYet, "Not read yet", "No data from the Bridge"} {
		if strings.Contains(body, gone) {
			t.Errorf("a row says %q", gone)
		}
	}
}
