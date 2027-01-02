// Package workspace is ADR-038 slice W0: the Provider interface (section 4.1) and the host provider (section 4.2), which is today's
// behaviour behind the interface. A workspace is the unit of compute and storage one or more sessions run in; for the host provider the
// workspace is simply the lifecycle root's directory and nothing is created, started, stopped or removed.
//
// W0 is a refactor with no behaviour change: nothing imports this package yet (W1 wires it and adds the configuration keys), there is no
// Docker or Kubernetes code, and the only provider that can be selected is "host", which is also the default.
package workspace

import (
	"context"
	"crypto/rand"
	"encoding/base32"
	"fmt"
	"io"
	"strings"

	"github.com/nevzatcirak/cirak/internal/adapters/claudecode/runner"
	"github.com/nevzatcirak/cirak/internal/reasontext"
)

// DockerAPIVersion is the one Engine API version both Docker clients speak, the provider (internal/workspace/docker) and the image build (internal/workspace/imagebuild):
// v1.44, which Docker 25.0 and every later release answer (Docker 29.0 to 29.2 refuse every version below it; task #1755). There is no negotiation: the bodies the
// tests pin are the bodies of this version, and a daemon whose range does not include it is refused by name (ReasonDaemonAPITooOld, ReasonDaemonAPITooNew).
const DockerAPIVersion = "v1.44"

// DefaultKind is the provider used when none is configured (ADR-038 section 3, row 1; section 4.2).
const DefaultKind = "host"

// Status of a workspace (section 4.1). A host workspace is always running: the shared OpenCode server is not the Bridge's to stop.
type Status string

const (
	StatusCreating Status = "creating"
	StatusRunning  Status = "running"
	StatusStopped  Status = "stopped"
	StatusDormant  Status = "dormant"
	StatusDeleted  Status = "deleted"
	StatusFailed   Status = "failed"
	StatusUnknown  Status = "unknown"
)

// ID is "ws_" and 26 base32 characters (a-z, 2-7), random, chosen by the Bridge.
type ID string

// ValidID reports whether s has the shape of an ID.
func ValidID(s string) bool {
	if len(s) != 3+idChars || !strings.HasPrefix(s, "ws_") {
		return false
	}
	for _, c := range s[3:] {
		if !(c >= 'a' && c <= 'z' || c >= '2' && c <= '7') {
			return false
		}
	}
	return true
}

const (
	idBytes = 16
	idChars = 26 // 16 bytes in base32 without padding
)

var idEncoding = base32.StdEncoding.WithPadding(base32.NoPadding)

// NewID makes an ID from 16 bytes read from r (crypto/rand in production). A short read is an error: never a weak ID.
func NewID(r io.Reader) (ID, error) {
	var b [idBytes]byte
	if _, err := io.ReadFull(r, b[:]); err != nil {
		return "", &Error{Code: CodeUpstream, Reason: ReasonUnavailable}
	}
	return ID("ws_" + strings.ToLower(idEncoding.EncodeToString(b[:]))), nil
}

// RandomID is NewID over crypto/rand.
func RandomID() (ID, error) { return NewID(rand.Reader) }

// Spec is what a workspace is created from.
type Spec struct {
	ID       ID     // chosen by the Bridge
	Root     string // the lifecycle root path the sessions live under (a host path): absolute and clean
	Template string // a name from workspace.templates_file; empty for a host root (a root without a template stays host mode)
	Worker   string // optional: the ADR-035 worker the secrets belong to
	// Binding is ADR-022 A1 WP1: set when the workspace is the one of a cloned project (Root is then <projects.clone_root>/<Project>); the zero value for a configured templated root.
	Binding Binding
	// Limits is what the project asks for (LIMITS-1, ADR-022 A2 section 5.1): a zero field is the template's own value; the provider checks the rest against the template's ceiling.
	Limits Limits
	// Chosen is what Chat chose (RESOURCES-BY-JOB): kept in the record, so that the limits the workspace is brought to later stay its own under the ceiling. Limits already holds it.
	Chosen Choice
	// Owner is the person the workspace is made for (ADR-044 P2): empty is the fixed owner. Another person asking for the same workspace is a spec conflict.
	Owner string
}

// Workspace is a created workspace.
type Workspace struct {
	ID       ID
	Root     string
	Template string
	Worker   string
	Kind     string
	Status   Status
	// Orphaned is true for a container that carries this Bridge's labels but is unknown to workspaces.json (ADR-038 7.3): reported, never deleted.
	Orphaned bool
	// Binding is the project the workspace is bound to (ADR-022 A1 WP1); the zero value when it is the workspace of a configured templated root.
	Binding Binding
}

// Endpoint is where a workspace's OpenCode server is reached: the URL and a REFERENCE to its credential (a name or a file path),
// never the secret itself.
type Endpoint struct {
	URL        string
	Credential string
}

// String is the endpoint's text form: the URL and the credential reference.
func (e Endpoint) String() string { return e.URL + " (credential: " + e.Credential + ")" }

// Receipt is what Archive returns for one workspace; Delete accepts only a receipt that Archive returned for the same ID.
type Receipt struct {
	ID       ID
	Kind     string
	Exported bool // the artifacts were exported and verified (section 6.3); the host provider exports nothing in W0
	// Ref names the export the receipt stands for (W6): `<timestamp>:<manifest SHA-256>`, the record's own Receipt. Delete re-verifies that export; a receipt without it is no receipt.
	Ref string
}

// ArtifactSink receives the artifacts of an Archive (section 6.3). The host provider does not call it in W0.
type ArtifactSink interface {
	Put(ctx context.Context, id ID, name string, data io.Reader) (digest string, err error)
}

// Provider is ADR-038 section 4.1.
type Provider interface {
	Kind() string // "host", "docker" or "kubernetes"

	// Create makes the workspace for a lifecycle root and a template. Idempotent by ID: a second call with the same ID and spec
	// returns the existing workspace; with a different spec it refuses. It never starts a harness.
	Create(ctx context.Context, spec Spec) (Workspace, error)
	Start(ctx context.Context, id ID) error
	Stop(ctx context.Context, id ID) error // compute stops; storage stays

	// Archive exports the workspace's artifacts into sink, verifies the export, then removes compute and leaves storage.
	Archive(ctx context.Context, id ID, sink ArtifactSink) (Receipt, error)
	// Delete accepts only a receipt Archive returned for this ID; storage is removed; never a host-mode directory.
	Delete(ctx context.Context, id ID, r Receipt) error

	Status(ctx context.Context, id ID) (Status, error)
	List(ctx context.Context) ([]Workspace, error) // only workspaces this Bridge labelled

	// Harness access.
	OpenCode(ctx context.Context, id ID) (Endpoint, error)
	ClaudeSpawner(id ID) (runner.Spawner, error)
}

// Error codes and closed reasons (section 4.1: a provider error never carries a daemon's or a check's own text).
const (
	CodeForbidden = "FORBIDDEN"
	CodeInvalid   = "INVALID_INPUT"
	CodeUpstream  = "UPSTREAM_FAILURE"

	ReasonHostWorkspace   = "host_workspace"     // Delete of a host workspace: refused always
	ReasonNotBuilt        = "provider_not_built" // docker and kubernetes are named by the ADR and not built yet
	ReasonInvalidSpec     = "invalid_spec"
	ReasonRootNotAdmitted = "root_not_admitted"
	ReasonSpecConflict    = "spec_conflict"
	ReasonUnavailable     = "workspace_unavailable"
	ReasonQuota           = "workspace_quota"
	ReasonUnknown         = "workspace_unknown"
	// ADR-038 W2 (section 7): the Docker provider's closed reasons. The daemon's own text is never one of them.
	ReasonDaemonSocket      = "daemon_socket"            // the socket is the rootful one, root's, the Bridge's own, a link, reachable by others (7.1)
	ReasonDaemonNotRootless = "daemon_not_rootless"      // the daemon does not report a rootless engine
	ReasonDaemonUnreachable = "daemon_unreachable"       // the filter answered, but could not ask the daemon behind it (TRIAL-FIX-4): not "is not rootless", which is a different fact
	ReasonDaemonAPITooOld   = "daemon_api_too_old"       // the daemon's newest Engine API is older than DockerAPIVersion (Docker 24 and older; task #1755)
	ReasonDaemonAPITooNew   = "daemon_api_too_new"       // the daemon's oldest Engine API is newer than DockerAPIVersion (a Docker that dropped it)
	ReasonAppsVolume        = "apps_volume"              // the volume of Cirak's parts is missing, is not the template's pin, is not a clean tree, or the template asks for an app it cannot have (VP1)
	ReasonContainerExited   = "container_exited"         // the workspace's container ended right after it started (IDLE-MAIN): its main process is not the one the provider names, or it was stopped from outside; never the daemon's text
	ReasonWrapperOld        = "wrapper_old"              // the volume's wrapper is older than the provider (it has no `idle`): rebuild the volume and pin it again (IDLE-MAIN, ADR-038 7.3)
	ReasonWorkOff           = "workspace_work_off"       // a run that may write and run commands in a workspace that was not made with those rights (WS-WRITE, D119): never widened after the fact
	ReasonWorkProxy         = "workspace_work_proxy"     // such a run in a workspace with no running egress proxy of its own
	ReasonWorkBody          = "workspace_work_body"      // such a run in a container that is not the pinned one (capabilities, no-new-privileges, user, network, mounts, command)
	ReasonWorkOld           = "workspace_work_old"       // such a run in a container that another release of Cirak made (an earlier parts folder, /tmp or git configuration): nothing runs in it, and the message says whose it is (WS-UPGRADE, ADR-038 A14)
	ReasonCacheFull         = "workspace_cache_full"     // the workspace's download cache (HOME-CACHE, D124) has reached its limit: stop it and clear the cache, nothing is deleted by itself
	ReasonAppCannotRun      = "app_cannot_run"           // an app of the template does not run from the volume in this workspace's image: refused at start, nothing is installed into the image (VP1)
	ReasonProfileMissing    = "profile_missing"          // the template names a profile that does not exist (HP2), or the provider has no profile store
	ReasonProfileUntrusted  = "profile_untrusted"        // the untrusted template and a profile that holds a secret (D92.3)
	ReasonSecretExpired     = "secret_expired"           // a secret of the profile is past its expiry (A2 2.4): a closed refusal, never a half-start
	ReasonProfileSecrets    = "profile_secrets"          // a profile with a secret and the gate of A2 section 5 not open (the probes of the W7 runbook are not shown)
	ReasonClaudeAuthDefault = "claude_auth_default"      // the default profile with Claude authentication before the live checks (D92 item 1, HP3)
	ReasonProfileInvalid    = "profile_invalid"          // a field of the profile is outside what the render accepts
	ReasonSecretMissing     = "secret_missing"           // a secret the workspace was rendered with is no longer in its profile (restart, HP2)
	ReasonImage             = "workspace_image"          // the image is not in the daemon (the Bridge never pulls)
	ReasonFilterRefused     = "workspace_filter_refused" // the filter between Cirak and the container daemon refused a call (TRIAL-FIX-9): not "could not reach the daemon", which is another fact; its own log names the rule
	ReasonImageRoot         = "workspace_image_root"     // the image is there and would run as root, as no declared user or as a name (TRIAL-FIX-7): not "is missing", which is a different fact for a person
	ReasonOwnership         = "workspace_ownership"      // the directories of a workspace are not as 7.1 pins them (also: made before CONTAINER-UID, whose lists lack the container uid: delete it and create it again)
	ReasonUIDMap            = "workspace_uid_map"        // the container's own uid cannot be told from the daemon's map, or is one the plane refuses (CONTAINER-UID, #1763)
	ReasonSessionUnknown    = "session_unknown"          // no running workspace listed this session (4.3)
	ReasonSessionAmbiguous  = "session_ambiguous"        // two workspaces listed the same session ID: routed to neither
	// ADR-038 A1 AG1 (D86 item 2 DQ1): the workspace agent's holder scan before a Claude start
	ReasonSessionHeld = "workspace_session_held" // the agent found an interactive claude that holds the session's directory or one around it
	// SHARE-1 (ADR-022 A2, task #2012): several agents in one workspace
	ReasonRunsFull = "workspace_runs_full" // the workspace already runs max_runs agents at once: refused, not queued (DQ-3)
	// ReasonMemoryLow (MEMORY-GATE, D224 (2), task #2774): the memory free now cannot take one more run (the host's MemAvailable, its swap while programs wait for memory, or the
	// workspace's own limit beside its other runs): refused with the numbers, not queued.
	ReasonMemoryLow = "workspace_memory_low"
	// ReasonOutOfMemory is the error of a run during which the workspace's container ran out of memory (ADR-022 A2 5.5, OOM-SENTENCE): never a refusal, always a run's end.
	ReasonOutOfMemory = "workspace_out_of_memory"
	ReasonAgentExists = "workspace_agent_exists" // the agent's name is taken in the workspace
	ReasonAgentBranch = "workspace_agent_branch" // cirak/<agent> cannot be made (the repository's own branch is named `cirak`)
	ReasonAgentLayout = "workspace_agent_layout" // the workspace has the layout 1 (made before A2): it has the one agent main, and a second agent needs a new workspace
	ReasonAgentName   = "workspace_agent_name"   // not an agent's name
	// AGENT-ARCHIVE (ADR-022 A2 6, task #2264): the archive of one agent of a workspace
	ReasonAgentRunning   = "workspace_agent_running"     // a run of the agent holds a slot: its directory is not exported or removed under it
	ReasonAgentArchiving = "workspace_agent_archiving"   // a run in the directory of an agent being archived: refused until the archive ends
	ReasonAgentUnknown   = "workspace_agent_unknown"     // the workspace has no agent of that name (no repository at work/<agent>)
	ReasonNotStopped     = "workspace_not_stopped"       // FIX-2270: an agent is archived only in a stopped workspace (every agent shares its container and /work)
	ReasonAgentChanged   = "workspace_agent_changed"     // FIX-2270: the agent's tree changed after its export: nothing is removed
	ReasonAgentNested    = "workspace_agent_nested_repo" // FIX-2270: the agent's tree holds a repository of its own, whose work the export does not keep
	ReasonAgentAnswer    = "workspace_agent_answer"      // the agent did not answer, answered malformed, stale or replayed, or could not complete its scan: refused (fail closed)
	// W6 (delete, section 6.2): every refusal is one of these
	ReasonDeleteOff        = "workspace_delete_off"        // the operator has not turned delete on (the default)
	ReasonExportOff        = "workspace_export_off"        // removal needs the export and the archive of the sessions wired, and one of them is not (WS-DELETE, ADR-038 A14)
	ReasonExportOverBound  = "workspace_export_over_bound" // the export would be over artifact_max_bytes: nothing is removed, the workspace stays stopped (WS-DELETE)
	ReasonReceipt          = "workspace_receipt"           // no receipt, or one that is not this workspace's dormant export
	ReasonNotDormant       = "workspace_not_dormant"       // only a dormant workspace whose compute is down is deleted
	ReasonExportUnverified = "workspace_export_unverified" // the export does not re-verify (hashes, sizes, modes, owner)
	// FIX-OLD-REMOVE (#2760): the step of a removal that failed, said as itself (the person was told "the daemon did not answer" for all of them). Nothing was deleted in any of them.
	ReasonExportFailed = "export_failed" // the export of the workspace could not be made: nothing was archived or deleted
	// FIX-NO-REPO-REMOVE (#2812): an export that could not be made says which part failed, in a closed word (the person and the journal had to guess it from outside); nothing was deleted in any of them
	ReasonExportRepository    = "export_failed_repository"        // the git steps of a repository of the work tree failed
	ReasonExportFiles         = "export_failed_files"             // the files of the work tree that no repository holds could not be read
	ReasonExportTranscripts   = "export_failed_transcripts"       // the transcripts of the workspace's sessions could not be read
	ReasonExportWriting       = "export_failed_writing"           // the export could not be written (the helper's lists, or the artifact directory)
	ReasonArchiveFailed       = "archive_failed"                  // the sessions could not be archived: the export is kept, nothing was deleted
	ReasonRecordFailed        = "record_failed"                   // the record of the workspace could not be written: the export is kept, nothing was deleted
	ReasonStashes             = "workspace_has_stashes"           // the export says stashes: never deleted automatically, reported
	ReasonStorage             = "workspace_storage"               // the workspace directory could not be removed
	ReasonHostFull            = "workspace_host_full"             // the memory limits of the running workspaces, with this one's, would pass workspace.host_memory_mib (LIMITS-1, ADR-022 A2 section 5.4)
	ReasonDiskFull            = "workspace_disk_full"             // the disk_gib of the workspaces that are not deleted, with this one's, would pass workspace.host_disk_gib (SPLIT-1, ADR-022 A2 section 5.4)
	ReasonLimits              = "workspace_limits"                // a project's limits are over the template's ceiling or not whole numbers (LIMITS-1)
	ReasonSessionsNotArchived = "workspace_sessions_not_archived" // a session of the workspace is not archived (6.2)
	ReasonBusy                = "workspace_busy"                  // an execution, a guard, an attached human or unreadable evidence holds the workspace (6.1)
	ReasonInUse               = "workspace_in_use"                // STOP-BTN: a run, a submit, a wait for approval, a guard or an unknown end of the Bridges own is in the workspace: Stop anyway never stops it
	// WIRE-1b (task #1528, D95 item 3): OpenCode in a docker workspace has no upstream yet: a closed reason of its own, not "not built"
	ReasonOpenCodeNotWired = "workspace_opencode_not_wired"
	// ADR-038 A3 UP2: a workspace already holds the most relay connections it may (64); the Upstream over the exec relay is refused for the next one
	ReasonRelayBusy = "workspace_relay_busy"
	// ADR-038 A1 CS2: code-server could not be started in the workspace (the wrapper refused, exited or did not answer in time), or the start is still the one that failed; the
	// next connection tries again
	ReasonCodeStart = "workspace_code_server_start"
	// WIRE-1a (task #1508): a run whose directory is inside the state directory but is not a workspace's work directory is never started on the host
	ReasonPath = "workspace_path"
	// ADR-038 A6 TF1a: the workspace's egress proxy could not be started, so nothing of the workspace is (D106: the harness has no other way out)
	ReasonProxy = "workspace_proxy"
	// ReasonNoModelHost (OC-C1): the workspace's egress proxy would have an empty allow list: the template has no `egress` and the profile holds no key of a provider the Bridge knows a host of.
	ReasonNoModelHost = "workspace_no_model_host"
)

// Error is a provider error: a code and a closed reason.
type Error struct {
	Code   string
	Reason string
	// Detail is the numbers of a workspace_host_full, workspace_disk_full or workspace_quota refusal (LIVE-1, task #2120), for the sentence a person reads; nil for every other.
	Detail *reasontext.Detail
}

func (e *Error) Error() string { return fmt.Sprintf("workspace: %s %s", e.Code, e.Reason) }

// New selects the provider named kind: "" is the default, "host". "docker" and "kubernetes" are not built (ADR-038 W2 and later);
// any other word is not a kind. host configures the host provider.
func New(kind string, host HostConfig) (Provider, error) {
	switch kind {
	case "", DefaultKind:
		return newHostProvider(host), nil
	case "docker", "kubernetes":
		return nil, &Error{Code: CodeForbidden, Reason: ReasonNotBuilt}
	}
	return nil, &Error{Code: CodeInvalid, Reason: ReasonInvalidSpec}
}
