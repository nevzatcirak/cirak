package main

import (
	"strings"
	"testing"
)

// EXPERIMENTAL (#3150, D257): a person who meets an experimental command in the help reads the same word the README uses.
func TestTheHelpCallsTheExperimentalCommandsExperimental(t *testing.T) {
	// the first three are D257's ways after v0.1.0 (other machines, several users, OAuth); the others were called experimental before D257 and stay so until the Docker image is proven (a DESIGN-QUESTION of #3150)
	want := map[string]bool{"machine": false, "node": false, "oauth": false, "connect": false, "docker-filter": false, "container-init": false, "container-health": false}
	for _, c := range commandHelp {
		if _, ok := want[c.name]; ok {
			want[c.name] = strings.Contains(c.summary, "EXPERIMENTAL")
		} else if strings.Contains(c.summary, "EXPERIMENTAL") {
			t.Errorf("`cirak %s` is called EXPERIMENTAL: add it to this test and the README's list, or take the word out", c.name)
		}
	}
	for n, ok := range want {
		if !ok {
			t.Errorf("`cirak %s` is not called EXPERIMENTAL in the help", n)
		}
	}
}
