package mcp

import (
	"context"
	"log"
	"time"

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
	held := c.heldAgent(keyHash) // FIX-3248: this key failed half way before: its workspace is taken again, never a second one
	agent, wsID, view, err := ow.ProjectOpenCodeAgent(ctx, root.Path, a.Subdirectory, held)
	if err != nil {
		c.holdAgent(keyHash, "") // a workspace that cannot be taken again ends the hold: the next try is fresh
		return refuse(s.workspaceRefusal(ctx, err))
	}
	// every failure below, before the native create, stops the workspace (it holds no session) and binds it to the key: nothing keeps running, and the same key takes it again
	fail := func(err error) (any, error) {
		sctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
		defer cancel()
		if serr := ow.StopOpenCodeAgent(sctx, wsID); serr != nil {
			log.Printf("create_session: the workspace of a failed OpenCode agent could not be stopped")
		}
		c.holdAgent(keyHash, agent)
		return refuse(err)
	}
	client, err := ow.OpenCodeClient(ctx, wsID)
	if err != nil {
		return fail(s.workspaceRefusal(ctx, err))
	}
	select {
	case c.sem <- struct{}{}:
		defer func() { <-c.sem }()
	case <-ctx.Done():
		return fail(&execution.Error{Code: "UPSTREAM_TIMEOUT", Message: "another create_session is in progress; retry", Retryable: true})
	}
	if ev.hour = c.reg.postsInWindow(c.now()); ev.hour >= c.cfg.CreatePerHour { // under the slot: the cap holds under concurrency
		return fail(sessionLimit("create_per_hour reached; retry after the window"))
	}
	meta := map[string]string{"hb_origin": "bridge", "hb_key": keyHash[:16]}
	pctx, cancel := context.WithTimeout(ctx, createNativeBound())
	defer cancel()
	posted := c.now()
	c.reg.notePost(posted)
	ev.posted = true
	ev.hour++
	sess, perr := client.CreateSession(pctx, view.Dir, a.Title, meta)
	if createAfterPostHook != nil {
		createAfterPostHook()
	}
	where := "the workspace " + agent + " (" + wsID + ") keeps running: "
	if perr != nil {
		if opencode.IsDefiniteRefusal(perr) {
			ev.posted = false // nothing exists: the hourly unit is not spent
			c.reg.unnotePost(posted)
			return fail(execution.Fail("UPSTREAM_FAILURE", "the OpenCode of the agent's workspace refused the create"))
		}
		ev.counted = false
		e := unknownOutcome(where+"the create in it did not complete or its answer was lost; the session may exist: find it through the catalog (hb_key "+meta["hb_key"]+"); it is not retried", false)
		c.holdAgent(keyHash, "")
		c.reg.finish(keyHash, rec, nil, e)
		return nil, e
	}
	if !opencode.ValidID(sess.ID, "ses") {
		ev.counted = false
		e := unknownOutcome(where+"the answer of its OpenCode carried no valid session ID; the session may exist: find it through the catalog (hb_key "+meta["hb_key"]+")", false)
		c.holdAgent(keyHash, "")
		c.reg.finish(keyHash, rec, nil, e)
		return nil, e
	}
	ev.sessionID = "opencode:" + sess.ID
	if sess.Directory != view.Dir {
		ev.counted = false
		e := unknownOutcome(where+"the created session's directory differs from the agent's directory in it; the session is not used: find it through the catalog (hb_key "+meta["hb_key"]+")", false)
		c.holdAgent(keyHash, "")
		c.reg.finish(keyHash, rec, nil, e)
		return nil, e
	}
	ev.counted = false
	c.holdAgent(keyHash, "")
	out := &CreateOutput{SessionID: ev.sessionID, Directory: a.Subdirectory, Title: sess.Title, ShortJob: a.ShortJob, Created: true}
	out.Note = "the session exists in its own workspace; prompts, results and questions through this Bridge come with the next part of the work (ADR-038 A19 part 4)"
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

// heldAgent is the agent whose workspace the key took before (FIX-3248), "" when none.
func (c *CreateConfig) heldAgent(keyHash string) string {
	c.ocMu.Lock()
	defer c.ocMu.Unlock()
	return c.ocHeld[keyHash]
}

// holdAgent binds the key to the agent (name != "") or ends the binding.
func (c *CreateConfig) holdAgent(keyHash, name string) {
	c.ocMu.Lock()
	defer c.ocMu.Unlock()
	if name == "" {
		delete(c.ocHeld, keyHash)
		return
	}
	if c.ocHeld == nil {
		c.ocHeld = map[string]string{}
	}
	if len(c.ocHeld) >= 256 { // a bound: a stopped workspace of an old key is the person's to remove
		for k := range c.ocHeld {
			delete(c.ocHeld, k)
			break
		}
	}
	c.ocHeld[keyHash] = name
}
