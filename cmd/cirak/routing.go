package main

import (
	"context"
	"fmt"
	"sort"
	"strings"

	"github.com/nevzatcirak/cirak/internal/adapters/opencode"
	"github.com/nevzatcirak/cirak/internal/config"
	"github.com/nevzatcirak/cirak/internal/mcp"
)

// routingInventory is the credential-safe result of init's read-only /config, /config/providers and
// /agent reads (ADR-030 section 3.2). No provider key or options value is ever decoded or printed.
type routingInventory struct {
	Models          []string
	Agents          []routingAgent
	DefaultModel    string
	DefaultAgent    string
	ModelCosts      map[string]*opencode.ModelCost
	ModelsTruncated bool
}

type routingAgent struct {
	Name       string
	Mode       string
	Hidden     bool
	Permission map[string]string
}

// probeRouting is the test-friendly wrapper: no owner-recheck hook.
func probeRouting(ctx context.Context, baseURL, username, password string) routingInventory {
	out, _ := probeRoutingWith(ctx, baseURL, username, password, nil)
	return out
}

// probeRoutingWith reads /config, /config/providers and /agent. When a credential is present the
// caller's recheck hook runs immediately before every credential-bearing request, so a listener that
// changed hands cannot receive it (D40/#672). A recheck failure stops the reads and returns the
// partial inventory plus the error; read failures stay UNVERIFIED and are not errors here.
func probeRoutingWith(ctx context.Context, baseURL, username, password string, recheck func() error) (routingInventory, error) {
	var out routingInventory
	c, err := opencode.New(baseURL, username, password)
	if err != nil {
		return out, err
	}
	guarded := func() error {
		if (username != "" || password != "") && recheck != nil {
			return recheck()
		}
		return nil
	}
	if err := guarded(); err != nil {
		return out, err
	}
	if cfg, e := c.Config(ctx); e == nil {
		out.DefaultModel, out.DefaultAgent = strings.TrimSpace(cfg.Model), strings.TrimSpace(cfg.DefaultAgent)
	}
	if err := guarded(); err != nil {
		return out, err
	}
	out.ModelCosts = map[string]*opencode.ModelCost{}
	if providers, e := c.ConfigProviders(ctx); e == nil {
		for _, p := range providers.Providers {
			for id, m := range p.Models {
				mid := strings.TrimSpace(m.ID)
				if mid == "" {
					mid = id
				}
				if p.ID == "" || mid == "" {
					continue
				}
				key := p.ID + "/" + mid
				out.Models = append(out.Models, key)
				if cost := opencode.ProjectCost(m.Cost); cost != nil {
					out.ModelCosts[key] = cost
				}
			}
		}
	}
	if err := guarded(); err != nil {
		return out, err
	}
	if agents, e := c.AgentInfos(ctx); e == nil {
		for _, a := range agents {
			out.Agents = append(out.Agents, routingAgent{Name: a.Name, Mode: a.Mode, Hidden: a.Hidden, Permission: a.PermissionSummary()})
		}
	}
	sort.Strings(out.Models)
	if len(out.Models) > opencode.MaxModels {
		out.Models = out.Models[:opencode.MaxModels]
		out.ModelsTruncated = true
	}
	if out.DefaultAgent == "" {
		for _, a := range out.Agents {
			if !a.Hidden && (a.Mode == "primary" || a.Mode == "all") {
				out.DefaultAgent = a.Name
				break
			}
		}
	}
	return out, nil
}

func (w *wizard) detectRouting() {
	if w.d.routing == nil || w.ocURL == "" {
		return
	}
	user, pw := w.ocUser, w.typedPw
	if pw == "" && w.ocPwFile != "" {
		p, err := readSecret(func(k string) string {
			if k == "OPENCODE_SERVER_PASSWORD_FILE" {
				return w.ocPwFile
			}
			return ""
		}, "OPENCODE_SERVER_PASSWORD")
		if err == nil {
			pw = p
		}
	}
	typed := w.typedPw != ""
	inv, rerr := w.d.routing(context.Background(), w.ocURL, user, pw, func() error { return w.recheckOwner(typed) })
	w.routingDetected = true
	var kept []string
	for _, m := range inv.Models {
		if config.ValidOpenCodeModel(m) == nil {
			kept = append(kept, m)
		} else {
			w.routingDroppedModels++
		}
	}
	inv.Models = kept
	var keptAgents []routingAgent
	for _, a := range inv.Agents {
		if config.ValidOpenCodeAgent(a.Name) == nil {
			keptAgents = append(keptAgents, a)
		} else {
			w.routingDroppedAgents++
		}
	}
	inv.Agents = keptAgents
	w.routing = inv
	var notes []string
	if rerr != nil {
		notes = append(notes, "the listener owner changed or a read was refused; no further credential was sent, so this inventory is UNVERIFIED")
	}
	if inv.ModelsTruncated {
		notes = append(notes, fmt.Sprintf("only the first %d models are shown", len(inv.Models)))
	}
	if w.routingDroppedModels > 0 {
		notes = append(notes, fmt.Sprintf("%d detected model ID(s) are outside the allowlist charset and were dropped", w.routingDroppedModels))
	}
	if w.routingDroppedAgents > 0 {
		notes = append(notes, fmt.Sprintf("%d detected agent name(s) are outside the allowlist charset and were dropped", w.routingDroppedAgents))
	}
	if inv.DefaultModel == "" {
		if len(inv.Models) > 0 {
			notes = append(notes, "the server has no global model; no model allowlist was written (supply CIRAK_OPENCODE_MODELS)")
		}
	} else if !containsString(inv.Models, inv.DefaultModel) {
		w.routingDefaultModelMissing = true
		notes = append(notes, fmt.Sprintf("default model %q is not in the live inventory; no model allowlist was written", inv.DefaultModel))
	}
	if inv.DefaultAgent == "" {
		if len(inv.Agents) > 0 {
			notes = append(notes, "the server has no default agent; no agent allowlist was written")
		}
	} else if !w.inventoryHasVisiblePrimary(inv, inv.DefaultAgent) {
		w.routingDefaultAgentMissing = true
		notes = append(notes, fmt.Sprintf("default agent %q is not a visible primary; no agent allowlist was written", inv.DefaultAgent))
	}
	w.routingNote = strings.Join(notes, "; ")
	if w.o.yes {
		w.printRoutingSummary()
	}
}

func (w *wizard) inventoryHasVisiblePrimary(inv routingInventory, name string) bool {
	for _, a := range inv.Agents {
		if a.Name == name && !a.Hidden && (a.Mode == "primary" || a.Mode == "all") {
			return true
		}
	}
	return false
}

// routingSummaryLines is the inventory + permission summary shown on the init screen (ADR-030 section
// 3.2): detected values only, never a written list. The same lines are printed under --yes.
func safeModelName(s string) string {
	if config.ValidOpenCodeModel(s) == nil {
		return s
	}
	return "(invalid model name dropped)"
}

func safeAgentName(s string) string {
	if config.ValidOpenCodeAgent(s) == nil {
		return s
	}
	return "(invalid agent name dropped)"
}

func (w *wizard) routingSummaryLines() []string {
	if !w.routingDetected {
		return nil
	}
	var lines []string
	var models []string
	switch {
	case w.routing.DefaultModel == "":
		models = append(models, "no global model")
	case w.routingDefaultModelMissing:
		models = append(models, fmt.Sprintf("default %s (missing from the live inventory; no model allowlist written)", safeModelName(w.routing.DefaultModel)))
	default:
		models = append(models, fmt.Sprintf("default %s (global model)", safeModelName(w.routing.DefaultModel)))
	}
	models = append(models, fmt.Sprintf("detected %d model(s)", len(w.routing.Models)))
	if w.routingDroppedModels > 0 {
		models = append(models, fmt.Sprintf("%d invalid ID(s) dropped", w.routingDroppedModels))
	}
	switch {
	case w.o.allDetected:
		models = append(models, "widening: all detected")
	case len(w.o.allowModels) > 0:
		models = append(models, fmt.Sprintf("widening: %d explicit", len(w.o.allowModels)))
	case w.modelChoice == "all":
		models = append(models, fmt.Sprintf("allowed: all %d detected", len(w.routing.Models)))
	case w.modelChoice == "list":
		models = append(models, fmt.Sprintf("allowed: %d chosen", len(w.modelList)))
	case len(w.routing.Models) > 1 && !w.routingDefaultModelMissing && w.routing.DefaultModel != "":
		models = append(models, "default only: Chat cannot route to the others; type `models` at the prompt to allow all or a list")
	}
	lines = append(lines, fmt.Sprintf("  %-12s %s", "models", strings.Join(models, "; ")))

	var agents []string
	switch {
	case w.routing.DefaultAgent == "":
		agents = append(agents, "no default agent")
	case w.routingDefaultAgentMissing:
		agents = append(agents, fmt.Sprintf("default %s (not a visible primary; no agent allowlist written)", safeAgentName(w.routing.DefaultAgent)))
	default:
		agents = append(agents, fmt.Sprintf("default %s", safeAgentName(w.routing.DefaultAgent)))
	}
	visible := 0
	for _, a := range w.routing.Agents {
		if !a.Hidden && (a.Mode == "primary" || a.Mode == "all") {
			visible++
		}
	}
	agents = append(agents, fmt.Sprintf("detected %d visible primary agent(s)", visible))
	if w.routingDroppedAgents > 0 {
		agents = append(agents, fmt.Sprintf("%d invalid name(s) dropped", w.routingDroppedAgents))
	}
	if w.o.allDetected {
		agents = append(agents, "widening: all detected")
	} else if len(w.o.allowAgents) > 0 {
		agents = append(agents, fmt.Sprintf("widening: %d explicit", len(w.o.allowAgents)))
	}
	lines = append(lines, fmt.Sprintf("  %-12s %s", "agents", strings.Join(agents, "; ")))

	var perms []string
	for _, a := range w.routing.Agents {
		if a.Hidden || (a.Mode != "primary" && a.Mode != "all") {
			continue
		}
		edit, bash := a.Permission["edit"], a.Permission["bash"]
		if edit == "" {
			edit = "unavailable"
		}
		if bash == "" {
			bash = "unavailable"
		}
		perms = append(perms, fmt.Sprintf("%s edit=%s bash=%s", safeAgentName(a.Name), edit, bash))
	}
	if len(perms) > 0 {
		lines = append(lines, fmt.Sprintf("  %-12s %s", "permissions", strings.Join(perms, "; ")))
	}
	if w.routingNote != "" {
		lines = append(lines, fmt.Sprintf("  %-12s %s", "note", w.routingNote))
	}
	return lines
}

func (w *wizard) printRoutingSummary() {
	for _, line := range w.routingSummaryLines() {
		w.say("%s", line)
	}
}

func (w *wizard) visiblePrimary(name string) (routingAgent, bool) {
	for _, a := range w.routing.Agents {
		if a.Name == name && !a.Hidden && (a.Mode == "primary" || a.Mode == "all") {
			return a, true
		}
	}
	return routingAgent{}, false
}

func uniqueStrings(in []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, s := range in {
		s = strings.TrimSpace(s)
		if s != "" && !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	return out
}

func (w *wizard) selectedModels() ([]string, error) {
	if len(w.routing.Models) == 0 {
		return nil, nil
	}
	var out []string
	explicit := len(w.o.allowModels) > 0
	switch {
	case w.modelChoice == "all" && !explicit:
		out = append(out, w.routing.Models...)
	case w.modelChoice == "list" && !explicit:
		out = append(out, w.modelList...)
	case w.o.allDetected:
		out = append(out, w.routing.Models...)
	case explicit:
		for _, v := range w.o.allowModels {
			for _, s := range uniqueStrings(strings.Split(v, ",")) {
				out = append(out, s)
			}
		}
	default:
		// Default-only: an unknown or invalid default is not an init failure; the summary says why
		// no model allowlist was written (ADR-030 section 3.2).
		if w.routing.DefaultModel == "" || w.routingDefaultModelMissing || !containsString(w.routing.Models, w.routing.DefaultModel) {
			return nil, nil
		}
		out = append(out, w.routing.DefaultModel)
	}
	out = uniqueStrings(out)
	if len(out) == 0 {
		return nil, nil
	}
	if err := config.ValidateOpenCodeModels(out); err != nil {
		return nil, fmt.Errorf("the selected OpenCode models: %w", err)
	}
	for _, want := range out {
		found := false
		for _, got := range w.routing.Models {
			if got == want {
				found = true
				break
			}
		}
		if !found {
			if explicit {
				return nil, fmt.Errorf("model %q is not in the detected OpenCode inventory; nothing was written", want)
			}
			return nil, nil
		}
	}
	// the default must be first (ADR-030 section 3.1)
	if w.routing.DefaultModel != "" && containsString(out, w.routing.DefaultModel) {
		out = moveFirst(out, w.routing.DefaultModel)
	}
	return out, nil
}

func (w *wizard) selectedAgents() ([]string, error) {
	var out []string
	switch {
	case w.o.allDetected:
		for _, a := range w.routing.Agents {
			if !a.Hidden && (a.Mode == "primary" || a.Mode == "all") {
				out = append(out, a.Name)
			}
		}
	case len(w.o.allowAgents) > 0:
		for _, v := range w.o.allowAgents {
			for _, s := range uniqueStrings(strings.Split(v, ",")) {
				if _, ok := w.visiblePrimary(s); !ok {
					return nil, fmt.Errorf("agent %q is not a detected visible primary agent; nothing was written", s)
				}
				out = append(out, s)
			}
		}
	default:
		if w.routing.DefaultAgent == "" || w.routingDefaultAgentMissing {
			return nil, nil
		}
		if _, ok := w.visiblePrimary(w.routing.DefaultAgent); !ok {
			return nil, nil
		}
		out = append(out, w.routing.DefaultAgent)
	}
	out = uniqueStrings(out)
	if len(out) == 0 {
		return nil, nil
	}
	if err := config.ValidateOpenCodeAgents(out); err != nil {
		return nil, fmt.Errorf("the selected OpenCode agents: %w", err)
	}
	if w.routing.DefaultAgent != "" && containsString(out, w.routing.DefaultAgent) {
		out = moveFirst(out, w.routing.DefaultAgent)
	}
	return out, nil
}

func (w *wizard) selectedAgentPermissions(agents []string) map[string]config.AgentPermission {
	out := map[string]config.AgentPermission{}
	for _, name := range agents {
		a, ok := w.visiblePrimary(name)
		if !ok {
			continue
		}
		p := config.AgentPermission{Edit: a.Permission["edit"], Bash: a.Permission["bash"]}
		if p.Edit != "" || p.Bash != "" {
			out[name] = p
		}
	}
	return out
}

func containsString(list []string, want string) bool {
	for _, s := range list {
		if s == want {
			return true
		}
	}
	return false
}

func moveFirst(list []string, first string) []string {
	out := []string{first}
	for _, s := range list {
		if s != first {
			out = append(out, s)
		}
	}
	return out
}

// routingConfig builds the S1 allowlist view for get_harness_capabilities from the effective env.
// An absent list stays nil/empty; S2 is where selection requires one.
func routingConfig(env func(string) string) (*mcp.RoutingConfig, error) {
	models := splitList(env("CIRAK_OPENCODE_MODELS"), ",")
	agents := splitList(env("CIRAK_OPENCODE_AGENTS"), ",")
	claudeModels := splitList(env("CIRAK_CLAUDE_MODELS"), ",")
	perms, err := config.ParseAgentPermissions(env("CIRAK_OPENCODE_AGENT_PERMISSIONS"))
	if err != nil {
		return nil, fmt.Errorf("harness.opencode.agent_permissions: %w", err)
	}
	if len(models) > 0 {
		if err := config.ValidateOpenCodeModels(models); err != nil {
			return nil, fmt.Errorf("harness.opencode.models: %w", err)
		}
	}
	if len(agents) > 0 {
		if err := config.ValidateOpenCodeAgents(agents); err != nil {
			return nil, fmt.Errorf("harness.opencode.agents: %w", err)
		}
	}
	if len(claudeModels) > 0 {
		if err := config.ValidateClaudeModels(claudeModels); err != nil {
			return nil, fmt.Errorf("harness.claude.models: %w", err)
		}
		if model := env("CIRAK_CLAUDE_MODEL"); model != "" && !contains(claudeModels, model) {
			return nil, fmt.Errorf("harness.claude.model must be one of harness.claude.models")
		}
	}
	if len(models) == 0 && len(agents) == 0 && len(claudeModels) == 0 && len(perms) == 0 {
		return nil, nil
	}
	return &mcp.RoutingConfig{
		AllowedModels: models, AllowedAgents: agents,
		DefaultModel: firstOrEmpty(models), DefaultAgent: firstOrEmpty(agents),
		AgentPermissions: permissionMap(perms),
		ClaudeModels:     claudeModels, ClaudeDefault: firstOrEmpty(claudeModels),
	}, nil
}

func firstOrEmpty(list []string) string {
	if len(list) == 0 {
		return ""
	}
	return list[0]
}

func permissionMap(in map[string]config.AgentPermission) map[string]map[string]string {
	out := map[string]map[string]string{}
	for name, p := range in {
		out[name] = map[string]string{"edit": p.Edit, "bash": p.Bash}
	}
	return out
}

// editModels is the `models` line of the init summary (R3-LIVE, #809 R3-3): default only (Enter), all detected, or a comma list
// of detected provider/model IDs. It changes the model allowlist only, never the agents. An unknown model is refused and the
// earlier choice stays.
func (w *wizard) editModels() error {
	if !w.routingDetected || len(w.routing.Models) < 2 {
		w.say("there are no detected models to choose from")
		return nil
	}
	if w.o.allDetected || len(w.o.allowModels) > 0 {
		// the explicit list of the command line wins over this choice (selectedModels): refuse the edit, never ignore it silently
		w.say("the model list comes from --all-detected / --allow-model on the command line and wins over this choice; rerun init without it to choose here (nothing changed)")
		return nil
	}
	v, err := w.ask(fmt.Sprintf("Allow which models? d = default only, a = all %d detected, or provider/model,provider/model", len(w.routing.Models)), "d")
	if err != nil {
		return err
	}
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "", "d", "default":
		w.modelChoice, w.modelList = "", nil
		return nil
	case "a", "all":
		w.modelChoice, w.modelList = "all", nil
		return nil
	}
	list := uniqueStrings(strings.Split(v, ","))
	for _, m := range list {
		if !containsString(w.routing.Models, m) {
			w.say("model %s is not in the detected inventory; unchanged", safeModelName(m))
			return nil
		}
	}
	if err := config.ValidateOpenCodeModels(list); err != nil {
		w.say("the chosen models: %v; unchanged", err)
		return nil
	}
	w.modelChoice, w.modelList = "list", list
	return nil
}
