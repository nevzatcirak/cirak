// Package release holds the client half of ADR-032 S3 (item 2b): it verifies a
// Sigstore bundle over checksums.txt in-process against an embedded trust root
// (the Fulcio root and its intermediate are compiled into the binary; an upgrade
// fetches nothing beyond the fixed release URL) and extracts the single `cirak`
// member of a release archive safely. Nothing here downloads, signs, publishes or
// contacts a network.
package release

import (
	"regexp"
	"strings"
	"time"
)

const (
	// DefaultBase is the fixed release base; `cirak upgrade` fetches only this
	// repository's releases over https (ADR-032 item 2 step 1).
	DefaultBase = "https://github.com/nevzatcirak/cirak/releases"

	// IdentityPattern pins the certificate identity to the release workflow's
	// path and the refs/tags/v* ref, not the repository alone (ADR-032 item 2 step 2).
	// It is kept byte-identical to the identity_re of install.sh (the parity test enforces this).
	IdentityPattern = `^https://github\.com/nevzatcirak/cirak/\.github/workflows/release\.yml@refs/tags/v`

	// Issuer is the OIDC issuer the release workflow's certificate must name.
	Issuer = "https://token.actions.githubusercontent.com"

	// ArchiveName is the archive of one platform (no version: the tag is the download path).
	ArchiveName = "cirak_%s_%s.tar.gz"

	// ChecksumsName is the checksums file of the release layout.
	ChecksumsName = "checksums.txt"

	// BundleName is the Sigstore bundle of checksums.txt.
	BundleName = "checksums.txt.sigstore.json"
)

// IdentityRegexp is the compiled identity pin of the release workflow.
var IdentityRegexp = regexp.MustCompile(IdentityPattern)

// Verified is the result of a successful Verify: the pieces the positive line
// prints. It never holds a token, a key or a secret.
type Verified struct {
	Identity string // the certificate identity that matched the pin
	Issuer   string // the issuer the certificate named
	Digest   string // "SHA2_256"
	// SignedAt is the tlog entry's integrated time: when the release was signed.
	SignedAt time.Time
}

// Tag is the release tag the verified identity names (the part after refs/tags/), "" when it names none.
func (v *Verified) Tag() string {
	i := strings.LastIndex(v.Identity, "refs/tags/")
	if i < 0 {
		return ""
	}
	return v.Identity[i+len("refs/tags/"):]
}
