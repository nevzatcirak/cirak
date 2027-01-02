// Package reasontext puts the closed words of a workspace refusal in plain words for the person who reads a create_session or send_prompt answer (LIVE-1 of the rc.23 live test,
// task #2120): what happened, and what they can do about it, and who does it. A word without a sentence here was told as "<word>: the workspace could not be made or started", which
// says neither. Every sentence is fixed text; the only values in one are numbers and workspace labels of a Detail, and a label is checked against its pattern before it is told. Nothing
// of a daemon, a path or a source's text is ever in one. It imports nothing of Cirak, so the provider, the runner and the MCP tools can all use it.
package reasontext

import (
	"fmt"
	"regexp"
	"sort"
	"strings"
)

// Detail is what a refusal can say in numbers (ADR-022 A2 section 5.4): how much is in use, how much this workspace needs, and the bound. A nil Detail, or a zero field, leaves the
// numbers out of the sentence; the words and the way on stay.
type Detail struct {
	// workspace_host_full: the memory limits of the other running workspaces (Used), this one's (Own) and workspace.host_memory_mib (Bound), in MiB; Names are the running workspaces.
	// workspace_disk_full: the disk limits of the other workspaces that exist (Used), this one's (Own) and workspace.host_disk_gib (Bound), in GiB; Names are those workspaces.
	Used, Own, Bound int64
	Names            []string
	// workspace_quota: which bound refused. Count and Max for the number of workspaces (the lifecycle file's max_workspaces); FreeGiB and NeedGiB for the free space of the disk
	// that holds the state directory (the larger of 10 GiB and twice the workspace's disk); Max alone for the starts of the last hour (the lifecycle file's workspace_start_per_hour).
	Quota            string // "count", "free" or "starts"; "" when not known
	Count, Max       int
	FreeGiB, NeedGiB int64
	// ForStart says the free-space bound of a Quota "free" is the one of a Start of an existing workspace (START-SPACE), not the larger one of a Create.
	ForStart bool
	// workspace_memory_low (MEMORY-GATE, D224 (2)): which memory refused (Memory), what is free of it and what one run needs (FreeMiB, NeedMiB), and the agents of Cirak at work (Count:
	// on the host, or in the workspace for MemoryWorkspace). TotalMiB is the swap's size for MemorySwap; Own is the workspace's memory limit for MemoryWorkspace.
	Memory                     string
	FreeMiB, NeedMiB, TotalMiB int64
}

// The memory a workspace_memory_low refusal was made against.
const (
	MemoryHost      = "host"      // MemAvailable of the host is below what one run needs
	MemorySwap      = "swap"      // the host's swap is nearly full and its programs wait for memory (the pressure numbers)
	MemoryWorkspace = "workspace" // beside the runs already in it, the workspace's own limit leaves less than one run needs
)

// Quota kinds.
const (
	QuotaCount  = "count"
	QuotaFree   = "free"
	QuotaStarts = "starts" // the lifecycle manager's cap on starts per hour (FIX-2142, P2-2 of #2156)
)

// labelPattern is a workspace label: `<project>/<workspace>` of a project's workspace, or the workspace ID of any other (Label).
var labelPattern = regexp.MustCompile(`^([a-z0-9][a-z0-9._-]{0,63}/[a-z][a-z0-9-]{0,15}|ws_[a-z2-7]{26})$`)

// maxNames is the most labels a sentence names; the rest are counted.
const maxNames = 12

// Label is how a sentence names a workspace: the project and the workspace's name in it, or its ID when it is no project's (or the project's name is not one a sentence may tell).
func Label(project, name, id string) string {
	if project != "" {
		if name == "" {
			name = "main"
		}
		if l := project + "/" + name; labelPattern.MatchString(l) {
			return l
		}
	}
	return id
}

// namesText is the labels a sentence may tell, sorted, at most maxNames, and how many more there are; "none" when there is none.
func namesText(names []string) string {
	var ok []string
	for _, n := range names {
		if labelPattern.MatchString(n) {
			ok = append(ok, n)
		}
	}
	if len(ok) == 0 {
		return "none"
	}
	sort.Strings(ok)
	more := ""
	if len(ok) > maxNames {
		more = fmt.Sprintf(" and %d more", len(ok)-maxNames)
		ok = ok[:maxNames]
	}
	return strings.Join(ok, ", ") + more
}

// Sentence is the plain words of a closed word: "<word>: <sentence>". It is "" for a word that has none here (the caller then keeps its own words).
func Sentence(word string, d *Detail) string {
	switch word {
	case "workspace_host_full":
		return word + ": " + hostFull(d)
	case "workspace_disk_full":
		return word + ": " + diskFull(d)
	case "workspace_quota":
		return word + ": " + quota(d)
	case "workspace_out_of_memory":
		return word + ": " + outOfMemory(d)
	case "workspace_memory_low":
		return word + ": " + memoryLow(d)
	}
	if s, ok := sentences[word]; ok {
		return word + ": " + s
	}
	return ""
}

// Has says whether a word has a sentence here.
func Has(word string) bool { return Sentence(word, nil) != "" }

// outOfMemory is the end of a run during which the workspace's container ran out of memory (ADR-022 A2 5.5, OOM-SENTENCE). With several agents in one container the kernel picks the
// process it ends, which may be a sibling's: the sentence speaks of the workspace, never of "your run". d.Own is the workspace's memory limit in MiB (0: not known).
func outOfMemory(d *Detail) string {
	s := "the workspace ran out of memory while this run was going"
	if d != nil && d.Own > 0 {
		s += fmt.Sprintf(" (its limit is %d MiB)", d.Own)
	}
	return s + ", and a process of it was ended, so this run did not finish. To go on: raise the project's memory in its settings (the Cirak console, on the project's page), or stop another workspace that is not needed, then send the prompt again"
}

// MemoryKilled is the note of a run in whose window the kernel ended a process of the workspace for memory (OUT-OF-MEMORY, task #2753, D219 (6)): "It ran out of memory (2 GB): ...",
// with the limit in GB when it is whole ones (0: not known, left out) and the way to the limit. It speaks of the workspace: with several agents the kernel picks the process.
func MemoryKilled(limitMiB int) string {
	s := "It ran out of memory"
	switch {
	case limitMiB > 0 && limitMiB%1024 == 0:
		s += fmt.Sprintf(" (%d GB)", limitMiB/1024)
	case limitMiB > 0:
		s += fmt.Sprintf(" (%d MiB)", limitMiB)
	}
	return s + ": the kernel ended a process of the workspace while this run was going (often a build or an install), so what that process was doing did not finish. To give the workspace more: raise the project's memory in its settings (the Cirak console, on the project's page, Limits), then run it again"
}

// memoryLow is a run refused because the memory free now cannot take it (MEMORY-GATE, D224 (2)): which memory, what is free of it, what a run needs and how many agents are at work.
// It is never a queue: the run did not start, and the person is told when to try again.
func memoryLow(d *Detail) string {
	const later = " To go on: try again when an agent has finished, or stop a workspace that is not needed (the Cirak console, on its page). Nothing was started"
	switch {
	case d != nil && d.Memory == MemoryHost && d.NeedMiB > 0:
		s := fmt.Sprintf("the server has %s of memory free, and a run needs %s; ", gbText(d.FreeMiB), gbText(d.NeedMiB))
		if d.Count < 1 {
			return s + "no agent of Cirak is at work, so the memory is held by other programs of the server. To go on: free memory on the server (the operator), or stop a workspace that is not needed (the Cirak console, on its page), then try again. Nothing was started"
		}
		return s + agentsText(d.Count) + " at work." + later
	case d != nil && d.Memory == MemorySwap && d.TotalMiB > 0:
		return fmt.Sprintf("the server is short of memory: its swap is nearly full (%s of %s free) and its programs are waiting for memory, so one more run would make that worse; %s at work.", gbText(d.FreeMiB), gbText(d.TotalMiB), agentsText(d.Count)) + later
	case d != nil && d.Memory == MemoryWorkspace && d.Own > 0 && d.NeedMiB > 0:
		return fmt.Sprintf("this workspace has %s of its %s of memory free, and one more run needs %s of it; %s at work in it. To go on: try again when one of them has finished, or raise the project's memory (the Cirak console, on the project's page), or split the project's agents over two workspaces. Nothing was started", gbText(d.FreeMiB), gbText(d.Own), gbText(d.NeedMiB), agentsText(d.Count))
	}
	return "the server has too little memory free for one more run (or the workspace, beside the runs already in it)." + later
}

// agentsText is "no agent is", "1 agent is" or "3 agents are".
func agentsText(n int) string {
	switch {
	case n < 1:
		return "no agent is"
	case n == 1:
		return "1 agent is"
	}
	return fmt.Sprintf("%d agents are", n)
}

// gbText is an amount of MiB in the words of a person: "1 GB", "1.5 GB", "0.6 GB"; below 0.1 GB "less than 0.1 GB".
func gbText(mib int64) string {
	switch {
	case mib%1024 == 0:
		return fmt.Sprintf("%d GB", mib/1024)
	case mib*10 < 1024:
		return "less than 0.1 GB"
	}
	return fmt.Sprintf("%.1f GB", float64(mib)/1024)
}

func hostFull(d *Detail) string {
	s := "the host has no room for this workspace's memory"
	if d != nil && d.Bound > 0 && d.Own > 0 {
		s += fmt.Sprintf(": the running workspaces' memory limits come to %d MiB, this one needs %d MiB, and together that is over the host's bound of %d MiB (workspace.host_memory_mib)", d.Used, d.Own, d.Bound)
	} else {
		s += ": the memory limits of the running workspaces, with this one's, would pass the host's bound (workspace.host_memory_mib)"
	}
	if d != nil {
		s += ". Running now: " + namesText(d.Names)
	}
	return s + ". To go on: stop a workspace that is not needed (the Cirak console, on its page), or lower a project's memory limit (the Cirak console, on the project's page, next to its workspaces), or have the operator raise workspace.host_memory_mib. Nothing was made or started"
}

func diskFull(d *Detail) string {
	s := "the host has no room for this workspace's disk"
	if d != nil && d.Bound > 0 && d.Own > 0 {
		s += fmt.Sprintf(": the disk limits of the workspaces that exist come to %d GiB, this one needs %d GiB, and together that is over the host's bound of %d GiB (workspace.host_disk_gib)", d.Used, d.Own, d.Bound)
	} else {
		s += ": the disk limits of the workspaces that exist, with this one's, would pass the host's bound (workspace.host_disk_gib)"
	}
	if d != nil {
		s += ". The workspaces that exist: " + namesText(d.Names)
	}
	return s + ". To go on: delete a workspace you no longer need (export what you want first), or lower a project's disk limit (the Cirak console, on the project's page), or have the operator raise workspace.host_disk_gib. Nothing was made or started"
}

func quota(d *Detail) string {
	switch {
	case d != nil && d.Quota == QuotaCount && d.Max > 0:
		return fmt.Sprintf("this server already has %d workspaces, running and stopped, the most it has room for (the lifecycle file's max_workspaces is %d). This is the server's limit, not the project's own number of workspaces (that one is on the project's page in the Cirak console). To go on: remove a workspace you no longer need on the Cirak console's Workspaces page (export what you want first), or have the operator raise max_workspaces in the lifecycle file. Nothing was made", d.Count, d.Max)
	case d != nil && d.Quota == QuotaStarts:
		n := "as many workspaces as"
		if d.Max > 0 {
			n = fmt.Sprintf("%d workspaces, which is", d.Max)
		}
		return "too many workspaces were started in the last hour: " + n + " the most the lifecycle file's workspace_start_per_hour allows. To go on: try again later (a start counts for one hour), or have the operator raise workspace_start_per_hour. Nothing was started"
	case d != nil && d.Quota == QuotaFree && d.NeedGiB > 0 && d.ForStart:
		return fmt.Sprintf("the disk that holds the workspaces has %d GiB free, and a stopped workspace is started only with at least %d GiB free (workspace.start_min_free_gib: 2 GiB unless the operator set another). To go on: free space on that disk, or delete a workspace you no longer need. Nothing was started", d.FreeGiB, d.NeedGiB)
	case d != nil && d.Quota == QuotaFree && d.NeedGiB > 0:
		return fmt.Sprintf("the disk that holds the workspaces has %d GiB free, and a workspace is made or started only with at least %d GiB free (10 GiB, or twice the workspace's disk limit when that is more). To go on: free space on that disk, delete a workspace you no longer need, or lower the project's disk limit (the Cirak console, on the project's page). Nothing was made or started", d.FreeGiB, d.NeedGiB)
	}
	return "there is no room for this workspace: the number of workspaces is at the lifecycle file's max_workspaces, or the disk that holds them has too little free space (at least 10 GiB, or twice the workspace's disk limit). To go on: delete a workspace you no longer need, or free space on that disk, or have the operator raise the bound. Nothing was made or started"
}

// Words are the closed words that have a sentence here, sorted: those of the sentences map and the five that carry numbers.
func Words() []string {
	out := []string{"workspace_disk_full", "workspace_host_full", "workspace_memory_low", "workspace_out_of_memory", "workspace_quota"}
	for w := range sentences {
		out = append(out, w)
	}
	sort.Strings(out)
	return out
}

// sentences are the fixed sentences of every other word a create_session or a send_prompt can answer. The keys are pinned against the closed words of the workspace provider, the
// project binding and the ensurer by a test in cmd/cirak (a new word without a sentence fails it).
var sentences = map[string]string{
	// the lifecycle manager (internal/workspace/wslife; FIX-2142, P2-1 of #2156). No tool of this release wakes a dormant workspace, so the sentence names none.
	"workspace_dormant":    "the workspace is dormant: it was put away after it went unused for the lifecycle file's dormant_after_days, its container is down and its files are kept, so a prompt cannot start it. This release has no way for a session to wake it; ask the operator. Nothing was started",
	"workspace_not_seeded": "the project's files are still being copied into this workspace (or Cirak could not read whether the copy finished), so it was not started. Try again in a few minutes, when the copy is done; if it keeps happening, ask the operator to check the workspace. Nothing was started",
	// the workspace provider (internal/workspace)
	"provider_not_built":           "the kind of workspace this Bridge is configured for is not built in this release, so no workspace can be made. The operator configures a provider this release has (docker or host)",
	"invalid_spec":                 "the workspace this asks for is not one Cirak can make (a template, a root or a subdirectory it does not accept). Check the project, workspace and agent names, or open the project from list_catalog",
	"root_not_admitted":            "this directory is not one a workspace may be made for. Open a project from list_catalog's projects, or ask the operator to configure the root",
	"spec_conflict":                "a workspace for this directory already exists with other settings (another template). Open it as it is, or delete it in the Cirak console and open the project again",
	"workspace_unavailable":        "Cirak could not reach the container daemon, or could not read its own workspace records, just now, so nothing was made or started. Try again in a minute; if it keeps failing, the operator runs `cirak doctor` and checks the container daemon",
	"workspace_unknown":            "Cirak does not know this workspace (it was deleted, or never made). Open the project again: a new workspace is made for it",
	"daemon_socket":                "the container daemon is not the private one Cirak needs, so nothing was started. The operator checks the deployment (docs/runbooks/ADR-038-A1-docker-live-check.md)",
	"daemon_not_rootless":          "the container daemon is not the private (rootless) one Cirak needs, so nothing was started. The operator checks the deployment (docs/runbooks/ADR-038-A1-docker-live-check.md)",
	"daemon_unreachable":           "the socket Cirak talks to answered, but the container daemon behind it could not be asked (the filter could not reach it), so nothing was started. The operator checks that the rootless daemon runs and that the filter's user can open its socket (the filter's log says which)",
	"daemon_api_too_old":           "the container daemon is older than this release of Cirak can talk to, so nothing was started. The operator updates the container daemon",
	"daemon_api_too_new":           "the container daemon no longer speaks the version this release of Cirak talks, so nothing was started. The operator updates Cirak",
	"apps_volume":                  "the volume with Cirak's parts is missing or is not the pinned one, so the workspace was not started. The operator runs `cirak workspace apps build` and pins it once",
	"container_exited":             "the workspace's container ended right after it started, so nothing ran. Stop the workspace and start it again once (the Cirak console, on its page); if it ends again, the operator checks the worker image and the parts volume (docs/runbooks/ADR-038-W7-live-check.md 3.1)",
	"wrapper_old":                  "the parts volume holds an older wrapper than this release needs, so the workspace was not started. The operator rebuilds the volume, pins it again and makes the workspace again (docs/runbooks/ADR-038-A1-docker-live-check.md 3.1)",
	"workspace_work_off":           "this run may write files and run commands, but the workspace was made without those rights, and rights are never widened after the fact. Use a template with work rights for a new workspace, or send a read-only request",
	"workspace_work_proxy":         "the workspace's own network proxy is not running, so no run that writes may start in it. Stop the workspace and start it again (the Cirak console, on its page)",
	"workspace_cache_full":         "the workspace's download cache is full. Stop the workspace, then clear its downloads (the Clear downloads button on its page in the Cirak console); nothing else is removed",
	"app_cannot_run":               "a Cirak part does not run in this workspace's image, so it was not started. Pick a template with the standard worker image, or have the operator rebuild the image (deploy/cirak-worker/README.md)",
	"profile_missing":              "the harness profile this workspace's template names does not exist. Make the profile in the Cirak console (Profiles), or pick another template",
	"profile_untrusted":            "an untrusted template may not use a profile that holds a key. Pick a profile without one, or a trusted template",
	"secret_expired":               "a key of the workspace's profile is out of date. Set it again in the Cirak console (Profiles), then try again",
	"secret_missing":               "a key the workspace was made with is no longer in its profile. Set it again in the Cirak console (Profiles), then restart the workspace",
	"profile_secrets":              "keys in workspaces are not switched on yet, and this profile has one. The operator turns workspace.profile_secrets on once the live checks have passed; a profile without a key works now",
	"claude_auth_default":          "keys in workspaces are not switched on yet, and the default profile holds a Claude login. The operator turns workspace.profile_secrets on once the live checks have passed",
	"profile_invalid":              "a setting of the workspace's profile is outside what a workspace accepts. Fix it in the Cirak console (Profiles), then try again",
	"workspace_image":              "the worker image, or the egress proxy image, is not in the container daemon, so nothing was started (Cirak never pulls one). The operator pulls it as the daemon's user, by the digest the configuration names (the first-install script does it), or builds it once (deploy/cirak-worker/README.md)",
	"workspace_filter_refused":     "the filter between Cirak and the container daemon refused the call, so nothing was started (the filter's own log names the rule: docker compose logs cirak-filter). The daemon itself was not the problem",
	"workspace_image_root":         "the worker image, or the egress proxy image, is in the container daemon, but it would run as root or as no numeric user, so nothing was started. The operator builds it with a numeric non-root USER (deploy/cirak-worker/README.md)",
	"workspace_ownership":          "the folders of this workspace are not owned the way Cirak expects, so it was not started. The operator checks the state directory (docs/runbooks/ADR-038-A1-docker-live-check.md); a workspace made before CONTAINER-UID is deleted and made again",
	"workspace_uid_map":            "the container's own user cannot be told from the container daemon's user map, so the workspace was not started. The operator checks the daemon's subordinate id ranges (docs/runbooks/ADR-038-A1-docker-live-check.md); where the map is stated in the configuration (workspace.docker.uid_map, Cirak in a container), it is not the one the daemon uses: state the lines of its /proc/<pid>/uid_map again and then delete this workspace and make it again (its folders were made for the uid the wrong statement gave, and are not mended)",
	"session_unknown":              "no running workspace knows this session. Send it again (a stopped workspace is started first), or list the sessions again: it may have been archived",
	"session_ambiguous":            "two workspaces list this session, so Cirak sends it to neither. The operator looks at the two workspaces in the Cirak console",
	"workspace_session_held":       "an interactive claude in the workspace holds this session's directory, so this run did not start. Close that claude (or wait for it to end), then send again",
	"workspace_agent_exists":       "an agent of that name already exists in this workspace. Pick another agent name",
	"workspace_agent_branch":       "the agent's branch cirak/<agent> cannot be made, because the repository has a branch named cirak of its own. Rename that branch in the repository, or open the project without an agent name",
	"workspace_agent_name":         "not an agent's name: an agent's name is 1 to 16 characters, a lowercase letter first, then lowercase letters, digits or -",
	"workspace_agent_running":      "that agent is working now. Wait for its run to end, or stop it, then archive the agent",
	"workspace_agent_archiving":    "that agent is being archived: its work is being exported and its directory removed, so nothing new starts there. Use another agent of the workspace",
	"workspace_agent_unknown":      "the workspace has no agent of that name. Look at the workspace's page for its agents",
	"workspace_not_stopped":        "the workspace is running. An agent is archived only in a stopped workspace, because every agent of it can write in the others' directories. Stop the workspace, then archive the agent",
	"workspace_receipt":            "the export this asks for is not the one Cirak can trust now: an agent's archive uses only the export it made itself, at most 30 minutes old, and a delete only the workspace's own dormant export. Nothing was removed (every export is kept). Archive the agent again, or export the workspace again, then go on",
	"workspace_agent_changed":      "the agent's directory changed after its work was exported, so nothing was removed (the export is kept). Archive the agent again",
	"workspace_agent_nested_repo":  "the agent's directory holds a repository of its own, whose work the archive would not keep, so nothing was removed. Move that work into the agent's own repository or out of the workspace, then archive the agent again",
	"workspace_agent_answer":       "the workspace's agent did not answer its check properly in time, so nothing was started (Cirak fails closed). Try again; if it keeps happening, stop the workspace and start it again",
	"workspace_sizes_unavailable":  "this Bridge cannot size a workspace by resources (no projects registry or templates are wired to it). Open the project without resources: the workspace gets the project's values",
	"workspace_limits":             "the project's limits are over what its template allows, or not whole numbers. Lower the value on the project's page in the Cirak console, or ask the operator to raise the template's ceiling",
	"workspace_storage":            "Cirak could not make or copy the workspace's files on the host: most often the disk has too little free space for another agent's copy of the project. Free space on the disk or delete a workspace you no longer need, then try again; the Bridge's log names the cause",
	"workspace_busy":               "an agent is still working in this workspace. Wait for it, or stop that run first",
	"workspace_in_use":             "Cirak's own work is still in this workspace (a run, a prompt being sent, a wait for an approval, or a run whose end is not known), so even Stop anyway does not stop it. Wait for it to end, or interrupt that run, then stop the workspace again",
	"workspace_opencode_not_wired": "OpenCode does not run in a workspace yet. Use the harness claudecode for a project",
	"workspace_relay_busy":         "the workspace already holds the most connections it may (64). Close one, or try again later",
	"workspace_code_server_start":  "code-server could not be started in the workspace. The next connection tries again; if it keeps failing, stop the workspace and start it again",
	"workspace_path":               "this directory is inside Cirak's own state directory but is no workspace's work directory, so nothing runs there. Open the project instead",
	"workspace_no_model_host":      "the workspace could reach no model, so nothing was started: its template names no host in egress and its profile holds no key of a provider whose host Cirak knows (anthropic, openai, openrouter, google, deepseek, opencode, opencode-go). Set a key on the profile page, or name the host in the template's egress",
	"workspace_proxy":              "the workspace's network proxy could not be started, so nothing of the workspace was. Try again; if it keeps failing, the operator restarts Cirak",
	// the project binding (internal/wsbind)
	"project_name":           "not a project's name. Use a name from list_catalog's projects",
	"project_unknown":        "no project of that name is registered. Use a name from list_catalog's projects, or add the project in the Cirak console",
	"project_state":          "the project is not cloned: it is being cloned, its clone failed, or it is paused. Look at it in the Cirak console (Projects) and try again once it is cloned",
	"project_remote":         "the project's remote is not one projects.remote_allow allows. The operator allows it, or the project is removed",
	"project_remote_changed": "the project's remote is not the one its workspace was made from, so the workspace is not opened. Delete the workspace in the Cirak console (export what you want first), then open the project again",
	"project_clone_root":     "projects.clone_root is not the safe directory it must be (the service user's own, not a link). The operator fixes it; `cirak doctor` names what is wrong",
	"project_root_unsafe":    "the project's directory is missing, a link, not a directory or not the service user's. Clone the project again in the Cirak console",
	"root_replaced":          "the project's directory is not the one its workspace was made from (it was deleted and cloned again, or replaced). Delete the workspace in the Cirak console (export what you want first), then open the project again",
	"project_root":           "the workspace's record does not point at the project's directory. Delete the workspace in the Cirak console, then open the project again",
	"project_not_live":       "the project's workspace is deleted or failed. Delete it in the Cirak console if it is still listed, then open the project again: a new one is made",
	"project_unavailable":    "Cirak could not read its project registry or its workspace records just now. Try again in a minute; if it keeps failing, the operator runs `cirak doctor`",
	// the ensurer (cmd/cirak)
	"seeder_not_wired":    "this Bridge cannot fill a new workspace with the project (git is missing, or the container provider is not wired), so none is made. The operator runs `cirak doctor`",
	"workspace_not_bound": "the project has no workspace yet and none can be made: workspace.default_template is not set. The operator sets it",
	"workspace_name":      "not a workspace's name: 1 to 16 characters, a lowercase letter first, then lowercase letters, digits or -; a workspace is named only with a project",
}
