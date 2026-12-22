package main

import (
	"strings"
	"testing"
)

// Task #1529: the console's create form sends version 0 on the existing fields route. The store already reads expect 0 as "new only": a profile that exists is
// a 409 stale, never overwritten.
func TestTheFieldsRouteCreatesANamedProfileWithVersionZero(t *testing.T) {
	rig := newHPRig(t, "")
	body := `{"version":0,"description":"for reviews","model":"","git_name":"","git_email":""}`
	if w := rig.post("/profiles/review", body); w.Code != 200 || strings.TrimSpace(w.Body.String()) != `{"version":1}` {
		t.Fatalf("create: %d %s", w.Code, w.Body.String())
	}
	if w := rig.post("/profiles/review", body); w.Code != 409 || !strings.Contains(w.Body.String(), `"reason":"stale"`) {
		t.Errorf("a second create of the same name: %d %s", w.Code, w.Body.String())
	}
	p, err := rig.svc.store.Get("review")
	if err != nil || p.Version != 1 || p.Description != "for reviews" {
		t.Errorf("stored %+v %v", p, err)
	}
	// the default profile, absent, is created by version 0 too (and by version 1, as before)
	if w := rig.post("/profiles/default", body); w.Code != 200 {
		t.Errorf("default by version 0: %d %s", w.Code, w.Body.String())
	}
}
