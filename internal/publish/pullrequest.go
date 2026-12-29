package publish

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
)

// PUB-2 (ADR-022 A3 section 5): the steps of a publication's pull request. Before the push: the clone's default branch (the base, never Chat's), the branch's own open pull request, and the count
// of the open pull requests from Cirak; a failure of any of them refuses the publication with nothing moved. After the push: the pull request opened (or found), and when GitHub does not open it the
// answer says so beside the pushed branch.

// prPlan is what preparePR learned before the push.
type prPlan struct {
	base     string // the clone's default branch
	existing int    // the branch's open pull request, 0 for none
}

// defaultShape is a branch name the Bridge sends as the base: the shape git accepts for a plain branch, without the forms git refuses.
var defaultShape = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._/-]{0,199}$`)

func defaultBranch(ref string) (string, bool) {
	b, ok := strings.CutPrefix(ref, "refs/heads/")
	if !ok || !defaultShape.MatchString(b) || strings.Contains(b, "..") || strings.Contains(b, "//") || strings.HasSuffix(b, "/") || strings.HasSuffix(b, ".lock") || strings.HasSuffix(b, ".") {
		return "", false
	}
	return b, true
}

// preparePR reads the base from the Bridge's clone (its HEAD names the default branch it was cloned with), then asks GitHub, with the token read for these two calls only, for the branch's own open
// pull request and, when there is none, for the count against publish.max_open_pull_requests.
func (p *Publisher) preparePR(ctx context.Context, cfg Config, req Request, branch string, rec record) (prPlan, *Error) {
	var plan prPlan
	if err := checkClone(cfg.CloneRoot, req.Project, req.Remote); err != nil {
		return plan, fail(WordCloneUnsafe)
	}
	home, env, err := gitHome(cfg)
	if err != nil {
		return plan, fail(WordUnreachable)
	}
	defer os.RemoveAll(home)
	r, err := p.git.Run(ctx, GitSpec{Argv: GitArgv(filepath.Join(cfg.CloneRoot, req.Project, ".git"), false, req.Remote, cfg.Helper, "symbolic-ref", "-q", "HEAD"), Env: env, Dir: home})
	if err != nil || r.ExitCode != 0 {
		return plan, fail(WordCloneUnsafe)
	}
	base, ok := defaultBranch(strings.TrimSpace(string(r.Stdout)))
	if !ok {
		return plan, fail(WordCloneUnsafe)
	}
	plan.base = base
	tok, e := readToken(ctx, cfg, req.Remote, env, home)
	if e != nil {
		return plan, e
	}
	defer wipe(tok)
	n, w := p.gh.find(ctx, tok, req.Remote, branch)
	if w != "" {
		return plan, fail(w)
	}
	if n > 0 {
		plan.existing = n
		return plan, nil
	}
	c, complete, w := p.gh.countOpen(ctx, tok, req.Remote, rec.branches())
	if w != "" {
		return plan, fail(w)
	}
	if !complete || c >= cfg.MaxOpenPRs {
		return plan, fail(WordPRLimit)
	}
	return plan, nil
}

// openPR opens the pull request of the pushed branch (or returns the one found before the push), with the token read again for this call only, and records its number. It never fails the
// publication: GitHub's refusal is the result's word.
func (p *Publisher) openPR(ctx context.Context, cfg Config, req Request, branch string, plan prPlan) *PRResult {
	out := &PRResult{}
	n, existing := plan.existing, plan.existing > 0
	if !existing {
		home, env, err := gitHome(cfg)
		if err != nil {
			out.Word = WordUnreachable
			return out
		}
		defer os.RemoveAll(home)
		tok, e := readToken(ctx, cfg, req.Remote, env, home)
		if e != nil {
			out.Word = e.Word
			return out
		}
		defer wipe(tok)
		var w string
		n, w = p.gh.create(ctx, tok, req.Remote, branch, plan.base, req.PR.Title, req.PR.Body+footer(req.Workspace, req.Agent), req.PR.Draft)
		if w != "" {
			out.Word = w
			return out
		}
		if n == 0 { // 422: GitHub has one for this head already (another call opened it meanwhile), or refuses for a reason it does not say in a word the Bridge reads
			if n, w = p.gh.find(ctx, tok, req.Remote, branch); w != "" || n == 0 {
				out.Word = WordPRRefused
				if w != "" {
					out.Word = w
				}
				return out
			}
			existing = true
		}
		out.Draft = req.PR.Draft
	}
	out.Number, out.URL, out.Existing = n, prURL(req.Remote, n), existing
	if err := saveRecord(cfg.RegistryDir, req.Project, req.WorkspaceID, req.Workspace, req.Agent, func(e *entry) { e.PR, e.Draft = n, out.Draft; req.stamp(e) }, p.now()); err != nil {
		p.log.Warn("workspace_publish_record", "project", req.Project, "outcome", "failed:record") // the pull request is open: the next call finds it by its head
	}
	return out
}

// remoteTip is the commit of the branch on GitHub, "" when it does not exist.
func (p *Publisher) remoteTip(ctx context.Context, cfg Config, req Request, branch string) (string, *Error) {
	if err := checkClone(cfg.CloneRoot, req.Project, req.Remote); err != nil {
		return "", fail(WordCloneUnsafe)
	}
	home, env, err := gitHome(cfg)
	if err != nil {
		return "", fail(WordUnreachable)
	}
	defer os.RemoveAll(home)
	ls, err := p.git.Run(ctx, GitSpec{Argv: GitArgv(filepath.Join(cfg.CloneRoot, req.Project, ".git"), true, req.Remote, cfg.Helper, "ls-remote", "--refs", "--", req.Remote.URL(), "refs/heads/"+branch), Env: env, Dir: home})
	if err != nil || ls.ExitCode != 0 {
		return "", p.explain(ctx, cfg, req, WordUnreachable)
	}
	got := strings.TrimSpace(string(ls.Stdout))
	if got == "" {
		return "", nil
	}
	f := strings.Fields(got)
	if len(f) != 2 || f[1] != "refs/heads/"+branch || !oidShape.MatchString(f[0]) {
		return "", fail(WordNameTaken)
	}
	return f[0], nil
}

// hashes are the record's form of the idempotency_key and of the request it was used for (the first 8 bytes of each SHA-256, in hex): never the key itself.
func (q Request) hashes() (k, in string) {
	if q.Key == "" {
		return "", ""
	}
	ks := sha256.Sum256([]byte(q.Key))
	h := sha256.New()
	for _, f := range []string{q.Project, q.Workspace, q.Agent} {
		h.Write([]byte(f))
		h.Write([]byte{0})
	}
	if q.Type != "" { // D168: a type asked for is part of the request; none asked leaves every hash as it was
		h.Write([]byte("type\x00" + q.Type + "\x00"))
	}
	if q.PR != nil {
		for _, f := range []string{"pr", q.PR.Title, q.PR.Body, strconv.FormatBool(q.PR.Draft)} {
			h.Write([]byte(f))
			h.Write([]byte{0})
		}
	}
	return hex.EncodeToString(ks[:8]), hex.EncodeToString(h.Sum(nil)[:8])
}

// stamp puts the request's key in an entry it writes.
func (q Request) stamp(e *entry) {
	if k, in := q.hashes(); k != "" {
		e.Key, e.Input = k, in
	}
}
