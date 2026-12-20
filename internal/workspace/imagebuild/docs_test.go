package imagebuild

import (
	"os"
	"strings"
	"testing"
)

// The ADR records what T2 built, what stays UNVERIFIED and what is open.
func TestADR038A1RecordsTheBuildStepAsBuiltAndWhatStaysUnverified(t *testing.T) {
	b, err := os.ReadFile("../../../docs/adr/ADR-038-A1-deployment-and-toolchain.md")
	if err != nil {
		t.Fatal(err)
	}
	s := string(b)
	i := strings.Index(s, "## As built: T2, the build step against the fake daemon (task #1376")
	if i < 0 {
		t.Fatal("ADR-038 A1 lacks the T2 as-built block")
	}
	blk := s[i:]
	for _, want := range []string{"**Everything is tested against a fake Docker Engine", "nothing pushes", "`ErrNothingToBuild`", "`ErrFeaturesNotBuilt`", "`O_NOFOLLOW`", "`.env.*`", "**refuses the whole copy**",
		"hard link", "The cache key now covers the build context", "`CacheKey(inputHash, contextDigest)`", "verified by an inspect", "`POST /build`", "`GET /images/sha256:<64 hex>/json`", "`memswap`", "X-Registry-Config is never sent",
		"`docker.Engine` is **unchanged**", "`networkmode=none`", "`BaseHosts`", "**exactly once**", "`ErrDigest`", "is not shown** and is not claimed", "BuildKit", "DESIGN-QUESTION"} {
		if !strings.Contains(blk, want) {
			t.Errorf("the T2 block lacks %q", want)
		}
	}
	// the slice table still says the build does not ship until a live check
	if !strings.Contains(s, "the build does not ship until a W7-style live check shows it") {
		t.Error("the T2 row no longer says the build does not ship until a live check")
	}
}
