package mcp

import (
	"context"

	"github.com/nevzatcirak/cirak/internal/adapters/opencode"
	"github.com/nevzatcirak/cirak/internal/execution"
	"github.com/nevzatcirak/cirak/internal/lifecycle"
)

// runOpenCodeAgent is create_session{project, harness: opencode} on a project's workspace (OC-C2, ADR-038 A19 part 4, D266 (c)). The order and the reasons:
//  1. the root is the project's admitted binding (checked by createCall above); the hourly cap is read before anything is made;
//  2. the agent's OWN workspace is made and started (its own copy of the repository, a craft name): a refusal of the source is a closed refusal, nothing else was started, the key is free;
//  3. the client of that workspace's OpenCode (a refusal is the same: the workspace is there but has no OpenCode to talk to, said in a closed word);
//  4. the one POST /session, made by THAT server for the agent's directory in the container; from the POST on, no failure is retried (the outcome is unknown, the same key never POSTs again);
//  5. the answer is verified (a valid id, the directory asked for) and told in the terms of a project: no host path.
func (c *CreateConfig) runOpenCodeAgent(ctx context.Context, s *Server, root *lifecycle.Root, a args, keyHash string, rec *createRecord) (any, error) {
	refuse := func(err error) (any, error) {
		c.reg.abandon(keyHash, rec, err)
		return nil, err
	}
	ev := createEv(ctx)
	ow, ok := c.ws.(OpenCodeAgentWorkspaces)
	if !ok {
		return refuse(execution.Fail("FORBIDDEN", "workspace_opencode_not_wired: this bridge makes no OpenCode agent in a workspace"))
	}
	if !root.Allows(lifecycle.ModeCreate) {
		return refuse(execution.Fail("FORBIDDEN", "the root does not allow create_session"))
	}
	if !root.Bound {
		if err := c.auth.CheckRoot(ctx, root.Path); err != nil {
			return refuse(authRefusal(err))
		}
	}
	ev.rootMax, ev.totalMax, ev.hourMax = root.MaxSessions, c.cfg.MaxTotalSessions, c.cfg.CreatePerHour
	ev.hour, ev.hourKnown = c.reg.postsInWindow(c.now()), true
	if ev.hour >= c.cfg.CreatePerHour {
		return refuse(sessionLimit("create_per_hour reached; retry after the window"))
	}
	if a.ShortJob != "" {
		ctx = WithShortJob(ctx, a.ShortJob)
	}
	ctx = WithAgentTitle(ctx, a.Title) // the craft of the list by the title's plain words, as for a Claude agent (D169)
	if a.Resources != nil {
		ctx = WithResources(ctx, *a.Resources)
	}
	agent, wsID, view, err := ow.ProjectOpenCodeAgent(ctx, root.Path, a.Subdirectory)
	if err != nil {
		return refuse(s.workspaceRefusal(ctx, err))
	}
	client, err := ow.OpenCodeClient(ctx, wsID)
	if err != nil {
		return refuse(s.workspaceRefusal(ctx, err))
	}
	select {
	case c.sem <- struct{}{}:
		defer func() { <-c.sem }()
	case <-ctx.Done():
		return refuse(&execution.Error{Code: "UPSTREAM_TIMEOUT", Message: "another create_session is in progress; retry", Retryable: true})
	}
	if ev.hour = c.reg.postsInWindow(c.now()); ev.hour >= c.cfg.CreatePerHour { // under the slot: the cap holds under concurrency
		return refuse(sessionLimit("create_per_hour reached; retry after the window"))
	}
	meta := map[string]string{"hb_origin": "bridge", "hb_key": keyHash[:16]}
	pctx, cancel := context.WithTimeout(ctx, createNativeBound())
	defer cancel()
	c.reg.notePost(c.now())
	ev.posted = true
	ev.hour++
	sess, perr := client.CreateSession(pctx, view.Dir, a.Title, meta)
	if createAfterPostHook != nil {
		createAfterPostHook()
	}
	if perr != nil {
		if opencode.IsDefiniteRefusal(perr) {
			return refuse(execution.Fail("UPSTREAM_FAILURE", "the OpenCode of the agent's workspace refused the create"))
		}
		ev.counted = false
		e := unknownOutcome("the create in the agent's workspace did not complete or its answer was lost; the session may exist: find it through the catalog (hb_key "+meta["hb_key"]+"); it is not retried", false)
		c.reg.finish(keyHash, rec, nil, e)
		return nil, e
	}
	if !opencode.ValidID(sess.ID, "ses") {
		ev.counted = false
		e := unknownOutcome("the answer of the agent's OpenCode carried no valid session ID; the session may exist: find it through the catalog (hb_key "+meta["hb_key"]+")", false)
		c.reg.finish(keyHash, rec, nil, e)
		return nil, e
	}
	ev.sessionID = "opencode:" + sess.ID
	if sess.Directory != view.Dir {
		ev.counted = false
		e := unknownOutcome("the created session's directory differs from the agent's directory in its workspace; the session is not used: find it through the catalog (hb_key "+meta["hb_key"]+")", false)
		c.reg.finish(keyHash, rec, nil, e)
		return nil, e
	}
	ev.counted = false
	out := &CreateOutput{SessionID: ev.sessionID, Directory: a.Subdirectory, Title: sess.Title, ShortJob: a.ShortJob, Created: true}
	out.Workspace = workspaceInfoOf(wsID, view)
	if a.Agent == "" && agent != "" {
		out.Workspace.NameNote = nameNote(agent) // D169: what the Bridge chose, and that Chat may choose
	}
	out.TitleNote = titleNote(a, out)
	if a.Model != "" { // part 1 keeps no model for the agent (the prompt is part 2): the answer says so, and the model was checked against the allowlist before anything was made
		out.ModelNote = "the model is not kept for this session yet: name model in each prompt"
	}
	ev.created = true
	c.reg.finish(keyHash, rec, out, nil)
	return *out, nil
}
