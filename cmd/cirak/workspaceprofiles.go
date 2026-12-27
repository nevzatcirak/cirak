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
	// profileSecretGroup is the shape of a rendered profile file: 0640 with exactly the daemon's read entry (`cirak-ws:r--`, W7-ACL, D103), the same entry the workspace's pinned
	// settings (PinDirs) and the gitconfig always get. UNVERIFIED for a secret: the W7 probe decides it, and no secret is rendered until workspace.profile_secrets is 1 (D98).
	profileSecretGroup = true
)

// profileSecretsKey is the key that opens the secrets gate (SECRETS-KEY, task #1592, D98): off unless the operator sets it, docker provider only.
const profileSecretsKey = "workspace.profile_secrets"

// workspaceProfilesConfig is the provider's profile switches over the store of the state directory (<state>/profiles, the directory the console's profile socket writes).
func workspaceProfilesConfig(stateDir string, gateOpen bool) *docker.ProfilesConfig {
	return &docker.ProfilesConfig{
		Source:      profilesrc.New(&profiles.Store{Dir: filepath.Join(stateDir, "profiles")}),
		SecretsGate: gateOpen,
		SecretGroup: profileSecretGroup,
	}
}

// secretsGateWords is what a person is told when a profile with a secret is refused: it names the gate, says why it is closed and what to do.
const secretsGateWords = "this profile has a secret (a token, a login or an OpenCode key) and the profile secrets gate is closed: " + profileSecretsKey + " is 0 (the default). Turn it on (1) only after the two live checks of ADR-038 W7 have passed on this host (can the container user read a file of the Bridge; what the bind source is when Cirak is itself a container). A profile without a secret works. Nothing was created"

// workspaceReasonWords puts a workspace refusal in plain words for status, the console and doctor. Every other error keeps its own text.
func workspaceReasonWords(err error) string {
	var we *workspace.Error
	if !errors.As(err, &we) {
		return err.Error()
	}
	switch we.Reason {
	case workspace.ReasonProfileSecrets:
		return secretsGateWords
	case workspace.ReasonHostFull:
		return "the host has no room for this workspace's memory (the memory limits of the running workspaces, with this one's, would pass workspace.host_memory_mib): stop another workspace or lower a project's memory limit"
	case workspace.ReasonDiskFull:
		return "the host has no room for this workspace's disk (the disk limits of the workspaces that exist, with this one's, would pass workspace.host_disk_gib): delete a workspace you no longer need or lower a project's disk limit"
	case workspace.ReasonLimits:
		return "the project's limits are over what its template allows: lower the value in the project's settings, or ask the operator to raise the template's ceiling"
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
func checkWorkspaceProfiles(rep *report, env func(string) string, ts *workspace.Templates, gateOpen bool) {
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
		if len(p.Secrets) > 0 && !gateOpen {
			rep.warn("workspace template %q uses the profile %q, which has %d secret(s): the profile secrets gate is closed (%s is 0), so a workspace of it is refused (profile_secrets) until the two live checks of ADR-038 W7 have passed and the key is 1", n, pn, len(p.Secrets), profileSecretsKey)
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

// profileSecretsGateLines says whether the secrets gate is open, and while it is open names the two probes that must have passed: the HP3 and HP4 secrets reach a container only
// when the answers of the W7 runbook are known (A2 section 5).
func profileSecretsGateLines(rep *report, open bool) {
	if !open {
		rep.ok("%s is 0: the profile secrets gate is closed (a profile with a secret is refused)", profileSecretsKey)
		return
	}
	rep.warn("%s is 1: the profile secrets gate is OPEN. It is right only if two live checks of the W7 runbook (ADR-038-W7-live-check) have passed on this host: (1) the container user can read a secret file of the Bridge in the shape SecretGroup selects; (2) the bind source is the host path when Cirak itself runs in a container", profileSecretsKey)
}
