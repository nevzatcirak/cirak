package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// R649-FIX-2 (#659, review #657): an owner that cannot be verified is never auto-selected (ADR-029 B), and the
// OpenCode signature is a real OpenCode answer, not any 200.

// ---- P2-1: no auto-selection of an unverified owner ----

func TestFix2UnknownOwnerSingleCandidateIsNotAutoSelectedWithYes(t *testing.T) {
	h := newIH(t)
	h.owner = map[int]ownerState{4096: ownerUnknown} // reachable, valid shape (the default fake answers Reachable)
	if code := h.init(h.s2yes()...); code != 1 {
		t.Fatalf("exit %d: %s", code, h.all())
	}
	if !strings.Contains(h.errb.String(), "not selected automatically") || !strings.Contains(h.errb.String(), "--opencode-url") {
		t.Errorf("the refusal must say why and what to do: %q", h.errb.String())
	}
	noCreds(t, h)
	h.nothingWritten()
}

func TestFix2UnknownOwnerInteractiveNeedsATypedURLNotJustEnter(t *testing.T) {
	h := newIH(t)
	ws := h.dir("ws", 0o755)
	h.tty = true
	h.owner = map[int]ownerState{4096: ownerUnknown}
	// Enter on the URL prompt is refused and re-asked; the exact URL typed is the explicit choice
	h.stdin = strings.Join([]string{ws, "", "http://127.0.0.1:4096", ""}, "\n") + "\n"
	if code := h.init(); code != 0 {
		t.Fatalf("exit %d: %s", code, h.all())
	}
	if !strings.Contains(h.out.String(), "not selected automatically") {
		t.Errorf("the interview must say the server is not selected automatically: %s", h.out.String())
	}
	if !strings.Contains(readF(t, h.cfgPathDefault()), `"url": "http://127.0.0.1:4096"`) {
		t.Errorf("the typed URL is not in the config")
	}
	if !strings.Contains(s2Summary(h), "explicit, owner not verified") {
		t.Errorf("the summary must say the choice was explicit and unverified:\n%s", s2Summary(h))
	}
}

func TestFix2UnknownOwnerEnterOnlyNeverSelectsIt(t *testing.T) {
	h := newIH(t)
	ws := h.dir("ws", 0o755)
	h.tty = true
	h.owner = map[int]ownerState{4096: ownerUnknown}
	h.stdin = strings.Join([]string{ws, "", "", "", ""}, "\n") + "\n"
	if code := h.init(); code == 0 {
		t.Fatalf("pressing Enter selected an unverified server: %s", h.all())
	}
	for _, p := range []string{h.cfgPathDefault()} {
		if exists(p) {
			t.Errorf("%s was written", p)
		}
	}
}

func TestFix2OnlyAnOwnedCandidateIsAutoSelectedAmongMixedOwners(t *testing.T) {
	h := newIH(t)
	h.owner = map[int]ownerState{4096: ownerUnknown, 4097: ownerSame}
	if code := h.init(h.s2yes()...); code != 0 {
		t.Fatalf("exit %d: %s", code, h.all())
	}
	if !strings.Contains(h.configJSON(), `"url": "http://127.0.0.1:4097"`) {
		t.Errorf("the owned server must be the one selected: %s", h.configJSON())
	}
	if !strings.Contains(h.out.String(), "owner could not be verified") {
		t.Errorf("the unverified server must be reported: %s", h.out.String())
	}
}

// ---- P3-2: the OpenCode signature is a real answer ----

type fakeOC struct {
	status, session string // bodies; "" means 404
	code            int    // 0: 200
}

func (f fakeOC) handler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if f.code != 0 {
			w.WriteHeader(f.code)
			return
		}
		body := ""
		switch r.URL.Path {
		case "/session/status":
			body = f.status
		case "/session":
			body = f.session
		}
		if body == "" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(body))
	})
}

func TestFix2SignatureNeedsARealOpenCodeAnswer(t *testing.T) {
	for _, c := range []struct {
		name string
		oc   fakeOC
		want openCodeProbe
	}{
		{"an idle OpenCode answers {} and []", fakeOC{status: `{}`, session: `[]`}, openCodeProbe{Reachable: true}},
		{"a busy OpenCode", fakeOC{status: `{"ses_abcdefghijklmnopqrstuvwxyz":{"type":"busy"}}`, session: `[{"id":"ses_abcdefghijklmnopqrstuvwxyz","directory":"/x"}]`}, openCodeProbe{Reachable: true}},
		{"any service that answers 200 {} to everything", fakeOC{status: `{}`, session: `{}`}, openCodeProbe{}},
		{"a service that answers 200 [] to everything", fakeOC{status: `[]`, session: `[]`}, openCodeProbe{}},
		{"a status entry without a type", fakeOC{status: `{"ses_abcdefghijklmnopqrstuvwxyz":{}}`, session: `[]`}, openCodeProbe{}},
		{"a status key that is not a session ID", fakeOC{status: `{"hello":{"type":"busy"}}`, session: `[]`}, openCodeProbe{}},
		{"a session list entry that is not a session", fakeOC{status: `{}`, session: `[{"id":"hello"}]`}, openCodeProbe{}},
		{"a status without a session list", fakeOC{status: `{}`}, openCodeProbe{}},
		{"401 asks for credentials", fakeOC{code: 401}, openCodeProbe{Unauthorized: true}},
		{"404 is nothing", fakeOC{code: 404}, openCodeProbe{}},
	} {
		t.Run(c.name, func(t *testing.T) {
			ts := httptest.NewServer(c.oc.handler())
			defer ts.Close()
			if got := probeOpenCode(context.Background(), ts.URL, "", ""); got != c.want {
				t.Errorf("got %+v, want %+v", got, c.want)
			}
		})
	}
}
