package releasecheck

import "testing"

// A throw-away test for MRG-0 (ADR-022 A4, 11.1): it must fail. Never merged.
func TestThisPullRequestIsRedOnPurpose(t *testing.T) { t.Fatal("red on purpose") }
