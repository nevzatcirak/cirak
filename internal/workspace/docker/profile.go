package docker

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/nevzatcirak/cirak/internal/ocrender"
	"github.com/nevzatcirak/cirak/internal/workspace"
)

// ADR-038 A2 HP2 (D90, D92): the harness profile render at workspace create and at restart. The values of a profile's secrets are copied from the store's one reader into
// 0600 files of the workspace's own private directory `<state>/<id>/profile/` and reach the container only as read-only binds: the secrets under /run/secrets/<name>, the rendered OpenCode configuration (a key inlined by value) at /home/ws/.config/opencode/opencode.json, the git identity at /home/ws/.gitconfig (a seeded Claude credentials file goes into the claude directory instead). Every process of the container user reads them, the editor's terminal included (ADR-038 A1 CS2). They are never in
// the create body's environment, command or labels, never in an exec, an argument, a log line or the Bridge's own environment. The template can only NAME a profile; a
// workspace has no override of its own (D92.2).

// ProfilesConfig is the provider's profile store and the switches of A2 section 5. A nil Config.Profiles means no profile: a template that names one is refused.
type ProfilesConfig struct {
	Source workspace.ProfileSource
	// SecretsGate must be true for a profile with a secret to be rendered at all: it stays false until the two probes of the W7 runbook (can the rootless container user read a
	// Bridge-owned file; what is the bind source when Cirak is itself a container) are answered. A profile with no secret is not affected.
	SecretsGate bool
	// SecretGroup picks the shape of a secret file: false is 0600 Bridge-owned, true is 0640 with the daemon's read entry. Neither is assumed to work: the W7 probe decides.
	SecretGroup bool
	// ClaudeAuthDefault lets the profile `default` carry Claude authentication. D92 item 1: it does not until `apiKeySource` and a completed worker-profile run are shown live,
	// so it stays false; every other profile may carry it.
	ClaudeAuthDefault bool
	WriteFile         func(path string, data []byte, perm os.FileMode) error // default OSWriteFile
	CreateFile        func(path string, data []byte, perm os.FileMode) error // default OSCreateFile: the Claude login seed is made only where no file is
	ReadFile          func(path string) ([]byte, error)                      // default OSReadFile
}

const (
	profileDirName = "profile"
	gitconfigName  = "gitconfig"
	// C #1520 finding 4: an OpenCode body must not name claude_oauth_token or claude_credentials as a provider key reference, or the value would be inlined into a
	// mounted file any process of the container reads. ocrender.ReservedSecretNames is the list that refuses it; TestTheClaudeLoginNamesOfHP3AreReservedAgainstOpenCodeBodies
	// pins that these two constants are in it (change both together).
	claudeTokenName = "claude_oauth_token" // option A (A2 2.3): bound read-only; the wrapper in the container reads it
	claudeCredsName = "claude_credentials" // option B: seeds the workspace's claude directory; never bound
	gitconfigTarget = "/home/ws/.gitconfig"
	// ADR-038 A2 HP4: the rendered OpenCode configuration. The name `opencode` in the file list stands for opencode.json of the profile directory; it can never be a secret's
	// name (checkProfile). UNVERIFIED: the path the pinned OpenCode reads its configuration from (W7); HP4 does not ship before it is shown.
	profOpenCodeName   = "opencode"
	profOpenCodeFile   = "opencode.json"
	profOpenCodeTarget = "/home/ws/.config/opencode/opencode.json"
	secretsTarget      = "/run/secrets/"
	maxSecretBytes     = 64 << 10
	maxProfileFiles    = 16 // the overlay record's bound: gitconfig and the secrets together
)

var (
	profModelRe  = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:\[\]-]{0,63}$`)
	profSecretRe = regexp.MustCompile(`^[a-z0-9_]{1,32}$`)
	profEmailRe  = regexp.MustCompile(`^[^\s@"\\]{1,64}@[^\s@"\\]{1,190}$`)
)

func profileRefusal(reason string) error {
	return &workspace.Error{Code: workspace.CodeForbidden, Reason: reason}
}
func profileInvalid() error {
	return &workspace.Error{Code: workspace.CodeInvalid, Reason: workspace.ReasonProfileInvalid}
}

// identityText accepts a git name: printable, no quote, no backslash, no control character, no line break, 1 to 100 bytes.
func identityText(s string) bool {
	if s == "" || len(s) > 100 {
		return false
	}
	for _, r := range s {
		if r < 0x20 || r == 0x7f || r == '"' || r == '\\' || r == 0x2028 || r == 0x2029 || r == 0x85 {
			return false
		}
	}
	return true
}

// checkProfile is what the render accepts of a profile; it re-validates what the store validated, because the render writes these fields into files a harness reads.
func checkProfile(d workspace.ProfileData) error {
	if d.Version < 1 || d.Version > 1<<30 {
		return profileInvalid()
	}
	if d.Model != "" && !profModelRe.MatchString(d.Model) {
		return profileInvalid()
	}
	if d.GitName != "" && !identityText(d.GitName) {
		return profileInvalid()
	}
	if d.GitEmail != "" && !profEmailRe.MatchString(d.GitEmail) {
		return profileInvalid()
	}
	if len(d.Secrets) > maxProfileFiles-1 {
		return profileInvalid()
	}
	for i, s := range d.Secrets {
		if !profSecretRe.MatchString(s.Name) || s.Name == profOpenCodeName || s.Name == gitconfigName || (i > 0 && d.Secrets[i-1].Name >= s.Name) {
			return profileInvalid()
		}
	}
	if d.OpenCode != "" {
		if _, err := profileBody(d); err != nil {
			return profileInvalid()
		}
	}
	return nil
}

// openCodeBody is the body of a profile as the render takes it: it must be exactly the canonical form of a body that passes the closed schema (a render never trusts a
// hand-made string, whatever store it came from).
func profileBody(d workspace.ProfileData) (*ocrender.Body, error) {
	b, err := ocrender.Decode([]byte(d.OpenCode))
	if err != nil {
		return nil, err
	}
	c, err := b.Canonical()
	if err != nil || string(c) != d.OpenCode {
		return nil, ocrender.ErrSchema
	}
	return b, nil
}

// bodyRefs are the names of the secrets the profile's body refers to (none without a body; a body that fails the check has been refused by checkProfile before).
func bodyRefs(d workspace.ProfileData) []string {
	if d.OpenCode == "" {
		return nil
	}
	b, err := profileBody(d)
	if err != nil {
		return nil
	}
	return b.SecretRefs()
}

// checkBodyRefs refuses a body that refers to a secret the profile does not hold.
func checkBodyRefs(d workspace.ProfileData) error {
	for _, ref := range bodyRefs(d) {
		found := false
		for _, s := range d.Secrets {
			if s.Name == ref {
				found = true
			}
		}
		if !found {
			return profileRefusal(workspace.ReasonSecretMissing)
		}
	}
	return nil
}

// profileFiles are the names of the files the profile renders, sorted: gitconfig when there is an identity, and one per secret.
func profileFiles(d workspace.ProfileData) []string {
	var out []string
	if d.GitName != "" || d.GitEmail != "" {
		out = append(out, gitconfigName)
	}
	if d.OpenCode != "" {
		out = append(out, profOpenCodeName)
	}
	for _, s := range d.Secrets {
		out = append(out, s.Name)
	}
	sort.Strings(out)
	return out
}

func gitconfigText(d workspace.ProfileData) []byte {
	if d.GitName == "" && d.GitEmail == "" {
		return nil
	}
	var b strings.Builder
	b.WriteString("[user]\n")
	if d.GitName != "" {
		b.WriteString("\tname = \"" + d.GitName + "\"\n")
	}
	if d.GitEmail != "" {
		b.WriteString("\temail = \"" + d.GitEmail + "\"\n")
	}
	return []byte(b.String())
}

func expired(now time.Time, s workspace.ProfileSecret) bool {
	return !s.Expires.IsZero() && !now.Before(s.Expires)
}

// resolveProfile reads a profile; the default profile that the store has not made yet is the empty one.
func (p *Provider) resolveProfile(ctx context.Context, name string) (workspace.ProfileData, error) {
	d, err := p.cfg.Profiles.Source.Profile(ctx, name)
	switch {
	case errors.Is(err, workspace.ErrProfileNotFound):
		if name == workspace.DefaultProfile {
			return workspace.ProfileData{Name: name, Version: 1}, nil
		}
		return workspace.ProfileData{}, profileRefusal(workspace.ReasonProfileMissing)
	case err != nil:
		return workspace.ProfileData{}, fail(err)
	}
	return d, checkProfile(d)
}

// profilePlan is a profile that passed every check of create: nothing has been written yet.
type profilePlan struct {
	data  workspace.ProfileData
	files []string
}

// checkClaude is the rule of HP3 for a profile's Claude authentication: the two options are one or the other, and the profile `default` carries neither until the switch.
func (p *Provider) checkClaude(d workspace.ProfileData) error {
	var tok, cred bool
	for _, s := range d.Secrets {
		tok = tok || s.Name == claudeTokenName
		cred = cred || s.Name == claudeCredsName
	}
	switch {
	case tok && cred:
		return profileInvalid()
	case (tok || cred) && d.Name == workspace.DefaultProfile && !p.cfg.Profiles.ClaudeAuthDefault:
		return profileRefusal(workspace.ReasonClaudeAuthDefault)
	}
	return nil
}

// planProfile is every refusal of a create that names a profile, before the daemon or the disk is touched. nil, nil: the template uses no profile. A template of a format 1
// file has none at all, whatever the provider's store holds (A2: only a format 2 template without the field uses `default`; review #1505 P2-1).
func (p *Provider) planProfile(ctx context.Context, tplName string, tpl workspace.Template) (*profilePlan, error) {
	if p.cfg.Templates.FormatVersion() < 2 {
		return nil, nil
	}
	if p.cfg.Profiles == nil {
		if tpl.Profile == "" {
			return nil, nil
		}
		return nil, profileRefusal(workspace.ReasonProfileMissing)
	}
	d, err := p.resolveProfile(ctx, tpl.ProfileName())
	if err != nil {
		return nil, err
	}
	if err := checkBodyRefs(d); err != nil {
		return nil, err
	}
	if err := p.checkClaude(d); err != nil {
		return nil, err
	}
	if err := p.checkSecrets(tplName, d, nil); err != nil {
		return nil, err
	}
	return &profilePlan{data: d, files: profileFiles(d)}, nil
}

// checkSecrets: the untrusted template never holds a profile with a secret (D92.3), a secret needs the gate, and a secret past its expiry is a closed refusal. bound is the
// set of secret names a restart needs (nil: every secret of the profile); a name in it that the profile no longer has is refused as missing.
func (p *Provider) checkSecrets(tplName string, d workspace.ProfileData, bound []string) error {
	if workspace.IsUntrusted(tplName) && len(d.Secrets) > 0 {
		return profileRefusal(workspace.ReasonProfileUntrusted)
	}
	need := d.Secrets
	if bound != nil {
		need = nil
		for _, n := range bound {
			var found *workspace.ProfileSecret
			for i := range d.Secrets {
				if d.Secrets[i].Name == n {
					found = &d.Secrets[i]
				}
			}
			if found == nil {
				return profileRefusal(workspace.ReasonSecretMissing)
			}
			need = append(need, *found)
		}
	}
	if len(need) == 0 {
		return nil
	}
	if !p.cfg.Profiles.SecretsGate {
		return profileRefusal(workspace.ReasonProfileSecrets)
	}
	now := p.cfg.Now()
	for _, s := range need {
		if expired(now, s) {
			return profileRefusal(workspace.ReasonSecretExpired)
		}
	}
	return nil
}

// privateDir makes (or verifies) a directory of the Bridge that the daemon may only search (W7-ACL, D103): 0710, its own, exactly the daemon's `--x` entry, never a link. What is in it
// keeps its own shape: a secret is 0600 (the daemon reads it only through its own entry when the gate is open, see daemonFile).
func (p *Provider) privateDir(path string) error {
	fs := p.cfg.FS
	i, err := fs.Lstat(path)
	if err != nil {
		if fs.Mkdir(path, 0o700) != nil || fs.SetACL(path, false, TraverseACL(p.daemonUID)) != nil {
			return refuseOwnership()
		}
		i, err = fs.Lstat(path)
	}
	if err != nil || !pinned(i, p.cfg.BridgeUID, 0o710, TraverseACL(p.daemonUID), nil) {
		return refuseOwnership()
	}
	return nil
}

// groupShape gives a file the container user's read entry (0640): exactly `<its mapped uid>:r--`, nobody else named (CONTAINER-UID, #1763: the daemon is not named on a file).
func (p *Provider) groupShape(path string, c uint32) error { return p.containerFile(path, c, false) }

// containerFile gives a file of the Bridge the container user's entry, read (0640) or read and write (0660), and checks the file is then exactly that.
func (p *Provider) containerFile(path string, c uint32, write bool) error {
	want, perm := FileACL(c, write), os.FileMode(0o640)
	if write {
		perm = 0o660
	}
	if p.cfg.FS.SetACL(path, false, want) != nil || !pinnedFile(p.cfg.FS, path, p.cfg.BridgeUID, perm, want) {
		return refuseOwnership()
	}
	return nil
}

// renderFiles writes the named files of d into `<state>/<id>/profile/`: the git identity and the secrets' values. The gitconfig of a profile that has no identity (any more) is written empty, because its mount exists; a secret the profile does not have is refused earlier (checkSecrets), never skipped here.
func (p *Provider) renderFiles(ctx context.Context, id workspace.ID, d workspace.ProfileData, names []string, seed bool) error {
	pc := p.cfg.Profiles
	root := filepath.Join(p.cfg.StateDir, string(id), profileDirName)
	if len(names) == 0 {
		return nil
	}
	cuid, err := p.containerUIDFor(ctx, id) // the files are for the container's own user (CONTAINER-UID, #1763)
	if err != nil {
		return err
	}
	if err := p.privateDir(root); err != nil {
		return err
	}
	sdir := filepath.Join(root, "secrets")
	for _, n := range names {
		path := filepath.Join(sdir, n)
		if n == gitconfigName {
			path = filepath.Join(root, gitconfigName)
			if pc.WriteFile(path, gitconfigText(d), 0o600) != nil {
				return unavailable()
			}
			if err := p.groupShape(path, cuid); err != nil {
				return err
			}
			continue
		}
		if n == profOpenCodeName {
			if err := p.renderOpenCode(ctx, filepath.Join(root, profOpenCodeFile), d, cuid); err != nil {
				return err
			}
			continue
		}
		if n == claudeCredsName { // option B: seed the workspace's claude directory once, at create (the CLI may refresh it; a restart never writes it again)
			if !seed {
				continue
			}
			val, err := p.readSecret(ctx, d.Name, n)
			if err != nil {
				return err
			}
			seedPath := filepath.Join(p.cfg.StateDir, string(id), "claude", ".credentials.json")
			werr := pc.CreateFile(seedPath, val, 0o600)
			clear(val)
			if werr != nil {
				return unavailable()
			}
			if pc.SecretGroup { // the CLI in the container may write it: the daemon's entry, rw, 0660 (UNVERIFIED shape, the W7 probe)
				if err := p.containerFile(seedPath, cuid, true); err != nil {
					return err
				}
			}
			continue // never return here: the files that sort after the seed are rendered too
		}
		if err := p.privateDir(sdir); err != nil {
			return err
		}
		val, err := p.readSecret(ctx, d.Name, n)
		if err != nil {
			return err
		}
		werr := pc.WriteFile(path, val, 0o600)
		clear(val)
		if werr != nil {
			return unavailable()
		}
		if pc.SecretGroup {
			if err := p.groupShape(path, cuid); err != nil {
				return err
			}
		}
	}
	return nil
}

// renderOpenCode writes the profile's OpenCode configuration: the body with each reference replaced by the value the one reader gives, into a 0600 file of the workspace's
// private directory (the same shape as a secret file). A profile that has no body any more gets an empty configuration, because its mount exists. The rendered bytes are the
// only place a key is inlined; they are cleared after the write.
func (p *Provider) renderOpenCode(ctx context.Context, path string, d workspace.ProfileData, cuid uint32) error {
	pc := p.cfg.Profiles
	data := []byte("{}\n")
	if d.OpenCode != "" {
		b, err := profileBody(d)
		if err != nil {
			return profileInvalid()
		}
		data, err = ocrender.Render(b, func(ref string) (string, error) {
			v, err := p.readSecret(ctx, d.Name, ref)
			if err != nil {
				return "", err
			}
			s := string(v)
			clear(v)
			return s, nil
		})
		switch {
		case errors.Is(err, ocrender.ErrMissingSecret):
			return profileRefusal(workspace.ReasonSecretMissing)
		case err != nil:
			return profileInvalid()
		}
	}
	werr := pc.WriteFile(path, data, 0o600)
	clear(data)
	if werr != nil {
		return unavailable()
	}
	if pc.SecretGroup {
		return p.groupShape(path, cuid)
	}
	return nil
}

// readSecret is the one place the provider takes a secret's value out of the store.
func (p *Provider) readSecret(ctx context.Context, profile, name string) ([]byte, error) {
	rc, err := p.cfg.Profiles.Source.OpenSecret(ctx, profile, name)
	if err != nil {
		return nil, unavailable()
	}
	defer rc.Close()
	b, err := io.ReadAll(io.LimitReader(rc, maxSecretBytes+1))
	if err != nil || len(b) == 0 || len(b) > maxSecretBytes {
		clear(b)
		return nil, unavailable()
	}
	return b, nil
}

// ensureModel puts the profile's model into the pinned settings.json when the file has none, and returns the model the file has afterwards. A key the file already has wins:
// the pinned value is never changed, and no other key is added or removed. A file that is not a JSON object is refused and left as it is.
func (p *Provider) ensureModel(ctx context.Context, id workspace.ID, model string) (string, error) {
	pc := p.cfg.Profiles
	path := p.pinSrc(filepath.Join(p.cfg.StateDir, string(id), "claude", "settings.json"))
	raw, err := pc.ReadFile(path)
	if err != nil {
		return "", unavailable()
	}
	doc := map[string]json.RawMessage{}
	if len(strings.TrimSpace(string(raw))) > 0 {
		if json.Unmarshal(raw, &doc) != nil || doc == nil {
			return "", profileInvalid()
		}
	}
	if cur, ok := doc["model"]; ok {
		var s string
		if json.Unmarshal(cur, &s) != nil {
			return "", nil
		}
		return s, nil
	}
	m, _ := json.Marshal(model)
	doc["model"] = m
	out, err := json.Marshal(doc)
	if err != nil {
		return "", unavailable()
	}
	if pc.WriteFile(path, append(out, '\n'), 0o640) != nil {
		return "", unavailable()
	}
	cuid, err := p.containerUIDFor(ctx, id)
	if err != nil {
		return "", err
	}
	if err := p.groupShape(path, cuid); err != nil {
		return "", err
	}
	return model, nil
}

// renderProfile is the render of a create: the files, then the model.
func (p *Provider) renderProfile(ctx context.Context, id workspace.ID, plan *profilePlan) error {
	if err := p.renderFiles(ctx, id, plan.data, plan.files, true); err != nil {
		return err
	}
	if plan.data.Model != "" {
		if _, err := p.ensureModel(ctx, id, plan.data.Model); err != nil {
			return err
		}
	}
	return nil
}

// profileMounts are the read-only binds of the rendered files; every source is inside the workspace's directory and none is in work/ or claude/.
func profileMounts(stateDir string, id workspace.ID, files []string) []mount {
	root := filepath.Join(stateDir, string(id), profileDirName)
	var m []mount
	for _, n := range files {
		if n == claudeCredsName {
			continue // seeded into the claude directory, never bound
		}
		if n == gitconfigName {
			m = append(m, mount{Type: "bind", Source: filepath.Join(root, gitconfigName), Target: gitconfigTarget, ReadOnly: true})
			continue
		}
		if n == profOpenCodeName {
			m = append(m, mount{Type: "bind", Source: filepath.Join(root, profOpenCodeFile), Target: profOpenCodeTarget, ReadOnly: true})
			continue
		}
		m = append(m, mount{Type: "bind", Source: filepath.Join(root, "secrets", n), Target: secretsTarget + n, ReadOnly: true})
	}
	return m
}

// refreshProfile is the render of a restart: the files the container was created with get the profile's current content, and the recorded version moves up only when the
// whole profile is applied (the same file names, and the model in the settings). A profile that is gone, a secret that is gone or expired, or a profile that now breaks the
// untrusted rule refuses the start before anything runs.
func (p *Provider) refreshProfile(ctx context.Context, r *workspace.Record) error {
	if r.Profile == "" {
		return nil
	}
	if p.cfg.Profiles == nil {
		return profileRefusal(workspace.ReasonProfileMissing)
	}
	d, err := p.resolveProfile(ctx, r.Profile)
	if err != nil {
		return err
	}
	if err := p.checkClaude(d); err != nil {
		return err
	}
	var bound []string
	hasBody := false
	for _, n := range r.ProfileFiles {
		switch n {
		case gitconfigName:
		case profOpenCodeName:
			hasBody = true
		default:
			bound = append(bound, n)
		}
	}
	if hasBody {
		// the keys the body refers to are needed too, and held to the same refusals (gone, expired, the gate, untrusted)
		for _, ref := range bodyRefs(d) {
			if !containsString(bound, ref) {
				bound = append(bound, ref)
			}
		}
		sort.Strings(bound)
	}
	if bound == nil {
		bound = []string{}
	}
	if err := p.checkSecrets(r.Template, d, bound); err != nil {
		return err
	}
	if err := p.renderFiles(ctx, r.ID, d, r.ProfileFiles, false); err != nil {
		return err
	}
	modelOK := true
	if d.Model != "" {
		got, err := p.ensureModel(ctx, r.ID, d.Model)
		if err != nil {
			return err
		}
		modelOK = got == d.Model
	}
	if equalStrings(profileFiles(d), r.ProfileFiles) && modelOK {
		r.ProfileVersion = d.Version
	}
	return nil
}

func containsString(l []string, s string) bool {
	for _, x := range l {
		if x == s {
			return true
		}
	}
	return false
}

func equalStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}
