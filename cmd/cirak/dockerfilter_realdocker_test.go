//go:build linux

package main

import (
	"testing"
)

// DOCKER-1 (task #2418, ADR-038 A17): the whole path of a workspace against the runner's REAL daemon, with the provider's socket being the production filter's. It is the test of the record's
// first claim in the one place a fake cannot: that every call the real provider makes to a real daemon is one the filter admits, and that what it admits is enough. Like every
// REAL-DOCKER test it runs only on a GitHub-hosted runner (never on a worker's host); the filter's own rules are tested without a daemon in internal/workspace/docker.
func TestRealDockerTheWholePathOfAWorkspaceThroughTheFilter(t *testing.T) {
	realThroughFilter, realFilter = true, nil
	t.Cleanup(func() { realThroughFilter, realFilter = false, nil })
	t.Cleanup(func() {
		if t.Failed() && realFilter != nil {
			t.Logf("the filter refused: %v", realFilter.Refused())
		}
	})
	TestRealDockerTheWholePathOfAWorkspace(t)
	if realFilter == nil {
		t.Skip("the rig did not start (the gate skipped it)")
	}
	if ref := realFilter.Refused(); len(ref) != 0 {
		t.Errorf("the filter refused calls of the real provider: %v", ref)
	}
	if realFilter.AdmittedCount() < 10 {
		t.Errorf("the filter admitted only %d calls: the provider did not go through it", realFilter.AdmittedCount())
	}
}
