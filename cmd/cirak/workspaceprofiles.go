package main

import (
	"errors"
	"path/filepath"
	"sort"

	"github.com/nevzatcirak/cirak/internal/profiles"
	"github.com/nevzatcirak/cirak/internal/workspace"
	"github.com/nevzatcirak/cirak/internal/workspace/docker"
	"github.com/nevzatcirak/cirak/internal/workspace/profilesrc"
)

// WIRE-1p (task #1586, ADR-038 A2 HP2 to HP4, D90, D92, D95 item 4): the running Docker provider gets the harness profile store. A profile without a secret (model, git identity,
// an OpenCode body without a key reference) is rendered at create and re-rendered at restart; the stale marker and the version show as HP2 built them. In its own file so that the
// edit of the runtime is one line.

const (
	// profileSecretGroup is the shape of a rendered profile file: 0640 with the dedicated group `cirak-wsx`, the same group the workspace's own directories are pinned with
	// (PinDirs) and the gitconfig is always given. UNVERIFIED for a secret: the W7 probe decides it, and no secret is rendered until the gate below opens.
	profileSecretGroup = true
	// profileSecretsGate is DESIGN-QUESTION 1 of #1586: how the gate opens after the two W7 probes is not decided, so it stays false here and in every build. A profile with a
	// secret is refused `profile_secrets`; the words for it are workspaceReasonWords.
	profileSecretsGate = false
)

// workspaceProfilesConfig is the provider's profile switches over the store of the state directory (<state>/profiles, the directory the console's profile socket writes).
func workspaceProfilesConfig(stateDir string) *docker.ProfilesConfig {
	return &docker.ProfilesConfig{
		Source:      profilesrc.New(&profiles.Store{Dir: filepath.Join(stateDir, "profiles")}),
		SecretsGate: profileSecretsGate,
		SecretGroup: profileSecretGroup,
	}
}

// secretsGateWords is what a person is told when a profile with a secret is refused: it names the gate, says why it is closed and what to do.
const secretsGateWords = "this profile has a secret (a token, a login or an OpenCode key) and the profile secrets gate is closed: no secret is put into a workspace until the two live checks of ADR-038 W7 are answered (can the container user read a file of the Bridge; what the bind source is when Cirak is itself a container). A profile without a secret works. Nothing was created"

// workspaceReasonWords puts a workspace refusal in plain words for status, the console and doctor. Every other error keeps its own text.
func workspaceReasonWords(err error) string {
	var we *workspace.Error
	if !errors.As(err, &we) {
		return err.Error()
	}
	switch we.Reason {
	case workspace.ReasonProfileSecrets:
		return secretsGateWords
	case workspace.ReasonProfileMissing:
		return "the template names a harness profile that does not exist in the profile store (or the Bridge has no profile store): make the profile in the console, or name another one in the template"
	}
	return err.Error()
}

// wordedError is a workspace error with its plain words: errors.As still finds the *workspace.Error under it, and Error() is the sentence a person reads.
type wordedError struct {
	err   error
	words string
}

func (e *wordedError) Error() string { return e.words }
func (e *wordedError) Unwrap() error { return e.err }

// withReasonWords wraps an error whose reason has plain words and leaves any other as it is.
func withReasonWords(err error) error {
	if err == nil {
		return nil
	}
	if w := workspaceReasonWords(err); w != err.Error() {
		return &wordedError{err: err, words: w}
	}
	return err
}

// checkWorkspaceProfiles is the profile line of `cirak config check` and `cirak doctor` for a docker provider: a template that names a profile the store does not have (every
// create of it would be refused), and a template whose profile has a secret while the gate is closed. Names and counts only, never a value. An unusable store is the HP1
// section's finding (checkProfiles), not repeated here.
func checkWorkspaceProfiles(rep *report, env func(string) string, ts *workspace.Templates) {
	if ts == nil {
		return
	}
	dir := profilesStoreDir(env)
	if dir == "" {
		return
	}
	ps, err := (&profiles.Store{Dir: dir}).ListIfExists()
	if err != nil {
		return
	}
	have := map[string]profiles.Profile{}
	for _, p := range ps {
		have[p.Name] = p
	}
	names := ts.Names()
	sort.Strings(names)
	for _, n := range names {
		t, _ := ts.Lookup(n)
		pn := t.ProfileName()
		p, ok := have[pn]
		if !ok && pn == workspace.DefaultProfile {
			continue // the profile default always exists, empty until it is changed
		}
		if !ok {
			rep.warn("workspace template %q names the profile %q, which does not exist: a workspace of it is refused (profile_missing) until the profile is made in the console", n, pn)
			continue
		}
		if len(p.Secrets) > 0 && !profileSecretsGate {
			rep.warn("workspace template %q uses the profile %q, which has %d secret(s): the profile secrets gate is closed, so a workspace of it is refused (profile_secrets) until the two live checks of ADR-038 W7 are answered", n, pn, len(p.Secrets))
		}
	}
}

// attachWorkspaces gives the console's profile page the workspace records of the runtime (HP2: the workspaces rendered from a profile, with the version each has). Safe on nil.
func (s *profilesService) attachWorkspaces(r *workspaceRuntime) {
	if s == nil || r == nil || r.store == nil {
		return
	}
	s.workspaces = r.store.WorkspaceRecords
}
