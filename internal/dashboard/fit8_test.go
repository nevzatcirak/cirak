package dashboard

import (
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
)

// CONSOLE-FIT-8 (D194, task #2579): the header, the four places and every type size exactly as in the approved files. The table below is THE list: the numbers the desk measured in the approved
// HTML (Main, A-Desktop, C-Project, C-Settings, C-History, A-Agent, C-Changes), one row for each value, for the phone (the base rules and max-width 59.99rem) and the desktop (min-width 60rem).
// It replaces the old rule "one title size on every page" (#2531), which was the desk's mistake against the approved files. A later page that sets one of these values elsewhere is found by
// the two other tests, which ask the table: a raw px spacing and a letter-spacing are allowed only where this table has them.

const (
	fit8Base  = ""
	fit8Phone = "@media (max-width: 59.99rem) >> "
	fit8Desk  = "@media (min-width: 60rem) >> "
)

type fit8Row struct{ Media, Sel, Prop, Want, Of string }

var fit8Table = []fit8Row{
	// the header: Home only on a phone, "cirak" 19px / 700 / -0.02em; a desktop header is 12px 48px with 28px between items, "cirak" 22px
	{fit8Base, ".brand", "font-size", "1.1875rem", "Main: cirak 19px"},
	{fit8Base, ".brand", "line-height", "44px", "Main: cirak 44px high"},
	{fit8Base, ".brand", "letter-spacing", "-0.02em", "Main, A-Desktop: -0.02em"},
	{fit8Base, ".brand", "display", "none", "every page but Home has no cirak bar on a phone"},
	{fit8Base, "body:has(.home) .brand", "display", "inline", "Home shows it"},
	{fit8Base, "body:has(.home) .topbar .wrap", "padding-top", "14px", "Main: header padding 14px 20px 0"},
	{fit8Base, ".topbar", "border-bottom", "0", "Main: no line under the header on a phone"},
	{fit8Desk, ".brand", "font-size", "1.375rem", "A-Desktop: cirak 22px"},
	{fit8Desk, ".brand", "margin-inline-end", "28px", "A-Desktop: margin-right 28px, and 28px of gap"},
	{fit8Desk, ".topbar", "border-bottom", "1px solid var(--hairline)", "A-Desktop: a line under the header"},
	{fit8Desk, ".topbar .wrap, body:has(.home) .topbar .wrap", "padding-block", "12px", "A-Desktop: header padding 12px 48px"},
	{fit8Base, ".bar", "gap", "0 28px", "A-Desktop: 28px between the items"},
	{fit8Desk, ".bar", "gap", "8px 28px", "A-Desktop: gap 8px 28px"},
	{fit8Desk, ".bar > nav ul", "gap", "28px", "A-Desktop: items 28px apart"},
	{fit8Desk, ".bar > nav a", "line-height", "44px", "A-Desktop: items 44px high"},
	// the four places
	{fit8Base, ".bar > nav a", "line-height", "48px", "Main: four places 48px high"},
	{fit8Base, ".bar > nav a", "font-size", "1rem", "Main: 16px"},
	{fit8Base, ".bar > nav a", "padding", "0", "no extra padding"},
	{fit8Base, ".bar > nav li", "flex", "1 1 0", "four equal parts"},
	{fit8Phone, ".bar > nav", "padding", "6px 12px calc(14px + env(safe-area-inset-bottom))", "Main: nav padding 6px 12px 14px"},
	// titles
	{fit8Base, "h1", "font-size", "2rem", "C-Project, C-Settings, A-Agent: 32px"},
	{fit8Base, "h1", "line-height", "1.08", "1.08"},
	{fit8Base, "h1", "font-weight", "600", "600"},
	{fit8Base, "h1", "letter-spacing", "-0.03em", "-0.03em"},
	{fit8Base, "h1", "margin", "14px 0 18px", "Settings: 14px above; 18px under the header block"},
	{fit8Base, "h1 + .pj-sub", "margin", "-18px 0 18px", "the line under a title is close to it, then 18px"},
	{fit8Base, ".back + h1", "margin-top", "0", "C-Project: the title follows the back link"},
	{fit8Desk, "h1", "font-size", "2.5rem", "C-History: 40px"},
	{fit8Desk, "h1", "line-height", "1.05", "C-History: 1.05"},
	{fit8Base, ".home h1", "font-size", "2.125rem", "Main: 34px"},
	{fit8Base, ".home h1", "line-height", "1.08", "Main: 1.08"},
	{fit8Base, ".home h1", "margin", "0 0 18px", "Main: 18px under it"},
	{fit8Base, ".home h1", "max-width", "300px", "Main: 300px"},
	{fit8Desk, ".home h1", "font-size", "50px", "A-Desktop: 50px"},
	{fit8Desk, ".home h1", "line-height", "1.05", "A-Desktop: 1.05"},
	{fit8Desk, ".home h1", "letter-spacing", "-0.035em", "A-Desktop: -0.035em"},
	{fit8Desk, ".home h1", "margin-bottom", "28px", "A-Desktop: 28px under it"},
	{fit8Desk, ".home h1", "max-width", "440px", "A-Desktop: at most 440px wide"},
	// the back link, the titles of things, the headings of Home
	{fit8Base, ".back a", "font-size", "0.9375rem", "Back link 15px"},
	{fit8Base, ".back a", "font-weight", "500", "500"},
	{fit8Base, ".back a", "line-height", "44px", "44px"},
	{fit8Base, ".need-title", "font-size", "1.125rem", "Main: 18px"},
	{fit8Base, ".need-title", "font-weight", "600", "600"},
	{fit8Base, ".need-title", "letter-spacing", "-0.01em", "-0.01em"},
	{fit8Desk, ".need-title", "font-size", "21px", "A-Desktop: 21px"},
	{fit8Base, ".home-h", "font-size", "1rem", "Main: Working now 16px"},
	{fit8Base, ".home-h", "font-weight", "600", "600"},
	{fit8Base, ".home-h", "padding", "18px 0 2px", "Main: 18px 0 2px"},
	{fit8Desk, ".home-h", "font-size", "1.125rem", "A-Desktop: 18px"},
	{fit8Desk, ".home-h", "margin-bottom", "4px", "A-Desktop: 4px under the heading"},
	{fit8Desk, ".home-h", "color", "var(--text)", "A-Desktop: ink colour"},
	{fit8Base, ".ws-head h2", "font-size", "1.25rem", "C-Project: workspace name 20px"},
	{fit8Base, ".ws-head h2", "font-weight", "600", "600"},
	{fit8Base, ".ws-head h2", "letter-spacing", "-0.01em", "-0.01em"},
	// rows
	{fit8Base, ".arow", "min-height", "70px", "a row is at least 70px"},
	{fit8Base, ".arow", "gap", "14px", "14px between face and name"},
	{fit8Base, ".hrow", "min-height", "70px", "70px"},
	{fit8Base, ".hrow", "gap", "14px", "14px"},
	{fit8Base, ".srow", "min-height", "66px", "C-Settings: 66px"},
	{fit8Base, ".face", "width", "44px", "approved faces are 44px"},
	{fit8Base, ".face", "height", "44px", "44px"},
	{fit8Base, ".sval", "font-size", "0.9375rem", "the value at the right 15px"},
	{fit8Base, ".hrow-quiet, .hrow-when", "font-size", "0.9375rem", "the line under the name 15px"},
	{fit8Base, ".sname", "font-weight", "600", "name in a row 600"},
	// the page's side margin and the space under the header block
	{fit8Base, "body", "--side", "20px", "side margin 20px"},
	{fit8Desk, "body", "--side", "48px", "side margin 48px"},
	{fit8Base, ".wrap", "padding-inline", "var(--side)", "the page uses it"},
	{fit8Base, "main.wrap", "padding-block", "8px 24px", "a page starts 8px under the top (C-Project header padding 8px)"},
	{fit8Base, "main.wrap:has(.home)", "padding-top", "12px", "Main: main padding 12px 20px 0"},
	{fit8Desk, "main.wrap, main.wrap:has(.home)", "max-width", "1184px", "A-Desktop: content at most 1184px"},
	{fit8Desk, "main.wrap, main.wrap:has(.home)", "padding-block", "44px 48px", "A-Desktop: 44px under the header"},
	{fit8Desk, "main.wrap:has(.hist-top)", "padding-top", "36px", "C-History: 36px"},
	// an agent's page: the tinted block and the tabs run to the edges with the text at the side margin; its foot is the same
	{fit8Base, ".agent-top", "margin-inline", "calc(-1 * var(--side))", "A-Agent: header to the edges"},
	{fit8Base, ".agent-top", "padding", "0 var(--side) 18px", "A-Agent: padding 8px 20px 18px"},
	// G-Agent (AGENT-PAGE, D212) has no tabs: what it did is a row that opens, the changes a row
	{fit8Base, ".agent-why", "padding-top", "14px", "G-Agent: Why <name>? 14px under its line"},
	{fit8Base, ".agent-said p, .agent-why p", "margin", "4px 0 0", "G-Agent: the text 4px under its heading"},
	{fit8Base, ".arow .atext, .hrow-text, .hlane-who", "column-gap", "8px", "G-Project: the kind of work beside the name"},
	{"@media (max-width: 40rem) >> ", ".agent-acts", "padding", "14px var(--side) 20px", "A-Agent: footer padding 14px 20px 20px"},
}

// fit8Value is the declared value of prop in the last rule of the sheet (in the given media) whose selector list has sel.
func fit8Value(css, media, sel, prop string) (string, bool) {
	ws := regexp.MustCompile(`\s+`)
	val, found := "", false
	for _, r := range flatRules(css) {
		if !strings.HasPrefix(r.Sel, media) || (media == fit8Base && strings.Contains(r.Sel, ">>")) {
			continue
		}
		list := ws.ReplaceAllString(strings.TrimPrefix(r.Sel, media), " ")
		if list != sel {
			ok := false
			for _, one := range strings.Split(list, ",") {
				if strings.TrimSpace(one) == sel {
					ok = true
				}
			}
			if !ok {
				continue
			}
		}
		for _, decl := range strings.Split(r.Body, ";") {
			p, v, ok := strings.Cut(decl, ":")
			if ok && strings.TrimSpace(p) == prop {
				val, found = strings.TrimSpace(v), true
			}
		}
	}
	return val, found
}

// fit8Allows says the table has exactly this declaration for this rule (the raw px of the spacing test and the letter-spacing of the typography test are allowed only here).
func fit8Allows(rule, prop, val string) bool {
	ws := regexp.MustCompile(`\s+`)
	rule = ws.ReplaceAllString(rule, " ")
	for _, r := range fit8Table {
		if r.Prop == prop && strings.TrimSpace(val) == r.Want && (rule == r.Media+r.Sel || strings.HasSuffix(rule, " >> "+r.Sel) && strings.HasPrefix(rule, strings.TrimSuffix(r.Media, " >> "))) {
			return true
		}
	}
	return false
}

func TestFit8EveryApprovedNumberIsInTheStylesheet(t *testing.T) {
	css := v3CSS(t)
	for _, r := range fit8Table {
		got, ok := fit8Value(css, r.Media, r.Sel, r.Prop)
		if !ok {
			t.Errorf("%s%s { %s } is missing (%s)", r.Media, r.Sel, r.Prop, r.Of)
			continue
		}
		if got != r.Want {
			t.Errorf("%s%s { %s: %s }, the approved file has %s (%s)", r.Media, r.Sel, r.Prop, got, r.Want, r.Of)
		}
	}
	if len(fit8Table) < 60 {
		t.Errorf("the table holds %d numbers; the desk's list has more", len(fit8Table))
	}
}

// The phone of every page but Home has no "cirak" bar: the bar of the places is at the bottom and the header holds nothing else (Main has the wordmark and "All projects", every other
// screen starts with its back link or its title).
func TestFit8OnlyHomeShowsTheWordmarkOnAPhoneAndTheChipsStandInTheFlow(t *testing.T) {
	css := v3CSS(t)
	if v, _ := fit8Value(css, fit8Base, ".bar", "min-height"); v != "0" {
		t.Errorf(".bar min-height = %q: the header of a phone page must not keep a bar's height", v)
	}
	for _, p := range []string{"/settings", "/history", "/projects"} {
		body := fitGetPage(t, p)
		if !strings.Contains(body, `<span class="brand">cirak</span>`) {
			t.Errorf("%s: the wordmark is not in the page at all (a desktop shows it)", p)
		}
		if strings.Contains(body, `class="home`) {
			t.Errorf("%s is marked as Home", p)
		}
	}
	if body := fitGetPage(t, "/"); !strings.Contains(body, "home") {
		t.Error("Home lost its marker")
	}
}

func fitGetPage(t *testing.T, path string) string {
	t.Helper()
	return fitGet(fitHandler(), path)
}

// "Everything since the Bridge started" stands at the foot of History only when it has something (executions, repositories or agents); an empty fold was a heading with nothing under it.
func TestFit8TheFootOfHistoryIsThereOnlyWhenItHasSomething(t *testing.T) {
	get := func(src Source) string {
		h := NewHandlerOptions(src, nil, Options{History: &fakeHistory{}})
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest("GET", "/history", nil))
		return w.Body.String()
	}
	if b := get(&fakeSource{}); strings.Contains(b, "Everything since the Bridge started") {
		t.Error("an empty Bridge has the fold at the foot of History")
	}
	if b := fitGetPage(t, "/history"); !strings.Contains(b, "Everything since the Bridge started") {
		t.Error("a Bridge with executions lost the fold")
	}
}

// "What Cirak checks" and "Decline" are one quiet line under the buttons, on Home and on the Changes tab: one wrapper holds both.
func TestFit8WhatCirakChecksAndDeclineAreOneQuietLine(t *testing.T) {
	for _, p := range []string{"/"} {
		b := fitGetPage(t, p)
		i := strings.Index(b, `<div class="need-quiet">`)
		if i < 0 {
			t.Fatalf("%s has no quiet line", p)
		}
		j := strings.Index(b[i:], "</div>")
		line := b[i : i+j]
		if !strings.Contains(line, "What Cirak checks") || !strings.Contains(line, `data-merge="decline"`) {
			t.Errorf("%s: the quiet line is %q", p, line)
		}
		if strings.Count(b, `data-merge="decline"`) != strings.Count(b, `<div class="need-quiet">`) {
			t.Errorf("%s: a Decline stands outside the quiet line", p)
		}
	}
	if v, ok := fit8Value(v3CSS(t), fit8Base, ".need-quiet", "display"); !ok || v != "flex" {
		t.Errorf(".need-quiet display = %q", v)
	}
}
