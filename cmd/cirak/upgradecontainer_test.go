package main

import (
	"bytes"
	"context"
	"strings"
	"testing"
)

// DOCKER-4 (task #2569, ADR-038 A17 7): `cirak upgrade` inside a container does not replace the binary of a read-only image (it would fail, or worse, succeed into a layer the next
// start throws away): it says what to do instead and changes nothing. The image sets CIRAK_IN_CONTAINER=1; nothing else decides it (no guess from the file system).
func TestUpgradeInsideAContainerSaysWhatToDoInsteadAndTouchesNothing(t *testing.T) {
	for _, args := range [][]string{nil, {"--check"}, {"--dry-run"}, {"--tag", "v0.3.0"}, {"--if-idle"}} {
		var out, errb bytes.Buffer
		fetched, stopped := false, false
		d := upgradeDeps{
			getenv: func(k string) string {
				if k == "CIRAK_IN_CONTAINER" {
					return "1"
				}
				return ""
			},
			stdout: &out, stderr: &errb,
			fetch: func(_ context.Context, _, _, _ string) ([]byte, error) { fetched = true; return nil, nil },
			stop:  func(context.Context) error { stopped = true; return nil },
		}
		code := runUpgrade(args, d)
		all := out.String() + errb.String()
		if code != 1 {
			t.Errorf("%v: exit %d, want 1 (nothing was done)\n%s", args, code, all)
		}
		for _, want := range []string{"container", "docker compose pull", "CIRAK_IMAGE", "volumes", "The way back"} {
			if !strings.Contains(all, want) {
				t.Errorf("%v: the answer lacks %q:\n%s", args, want, all)
			}
		}
		if fetched || stopped {
			t.Errorf("%v: a download or a stop was made in a container", args)
		}
	}
	// outside a container (the variable absent or not "1") nothing changes: the ordinary flags are still parsed
	for _, v := range []string{"", "0", "yes", "true"} {
		var out, errb bytes.Buffer
		d := upgradeDeps{getenv: func(k string) string {
			if k == "CIRAK_IN_CONTAINER" {
				return v
			}
			return ""
		}, stdout: &out, stderr: &errb}
		if code := runUpgrade([]string{"--no-such-flag"}, d); code != 2 {
			t.Errorf("CIRAK_IN_CONTAINER=%q: exit %d, want the flag error 2", v, code)
		}
	}
}
