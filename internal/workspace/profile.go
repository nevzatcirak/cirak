package workspace

import (
	"context"
	"errors"
	"io"
	"regexp"
	"time"
)

// ADR-038 A2 HP2 (D90, D92): the harness profile a template names, as the provider sees it. The provider never sees a secret VALUE except through ProfileSource.OpenSecret,
// the one reader, whose result goes into a file of the workspace's private directory and nowhere else (never an argument, a label, an exec body or the Bridge's environment).

const (
	// DefaultProfile is the profile of a format-2 template that names none; it always exists and, empty, changes nothing.
	DefaultProfile = "default"
	// UntrustedTemplate is the template of A1 3.6; a profile with a secret is refused for it (D92.3).
	UntrustedTemplate = "untrusted"
)

var profileNamePattern = regexp.MustCompile(`^[a-z0-9-]{1,32}$`)

// ValidProfileName reports whether name has the shape of a profile name (the store's: [a-z0-9-], 1 to 32).
func ValidProfileName(name string) bool { return profileNamePattern.MatchString(name) }

// IsUntrusted reports whether a template is the `untrusted` one (A1 3.6): the one named untrusted.
func IsUntrusted(templateName string) bool { return templateName == UntrustedTemplate }

// ProfileName is the profile the template uses: the named one, or default.
func (t Template) ProfileName() string {
	if t.Profile == "" {
		return DefaultProfile
	}
	return t.Profile
}

// ErrProfileNotFound is what a ProfileSource returns for a profile that does not exist. The profile default always exists in the store; a source that has none for it may
// return this and the provider treats it as the empty profile.
var ErrProfileNotFound = errors.New("workspace: profile not found")

// ProfileSecret names one secret of a profile and its expiry. There is no value here.
type ProfileSecret struct {
	Name    string
	Expires time.Time // zero: none entered
}

// ProfileData is a profile as a render needs it: the non-secret fields, the version and the secrets' names.
type ProfileData struct {
	Name              string
	Version           int
	Model             string // the default Claude model: the one key of the closed list
	GitName, GitEmail string
	OpenCode          string          // the canonical OpenCode body (ADR-038 A2 HP4): references to secrets of this profile, never a value; empty: none
	Secrets           []ProfileSecret // sorted by name
}

// Empty reports whether rendering this profile adds nothing (the default of a fresh store): no model, no identity, no OpenCode body, no secret.
func (p ProfileData) Empty() bool {
	return p.Model == "" && p.GitName == "" && p.GitEmail == "" && p.OpenCode == "" && len(p.Secrets) == 0
}

// ProfileSource reads profiles for the provider. Profile returns ErrProfileNotFound for a name that does not exist. OpenSecret opens one secret's file for reading: it is the
// only way a secret's content leaves the store, the caller copies it into the workspace's render directory and closes it, and an expired or missing secret is the caller's refusal.
type ProfileSource interface {
	Profile(ctx context.Context, name string) (ProfileData, error)
	OpenSecret(ctx context.Context, profile, secret string) (io.ReadCloser, error)
}

// ProfileStale reports whether a workspace rendered at version recorded is behind the profile's current version: the console marks it, and a restart that can apply the
// whole profile clears the mark (A2 section 5, HP2).
func ProfileStale(recorded, current int) bool { return recorded > 0 && current > recorded }
