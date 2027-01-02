package config

// The class of every key (docs/SETTINGS-INVENTORY.md section 1, accepted by D202): what the console may change and what it must ask first. The class is data in the code, and a test
// refuses a schema key that has none, so a new key cannot arrive unclassified. Nothing here changes a value: it says what a change of the key is worth.

// Class is how a change of a key is let through.
type Class int

const (
	// ClassFree is taste and limits that only narrow. Every change still passes `config check`, is audited and takes a restart.
	ClassFree Class = iota + 1
	// ClassSecondYes is what widens (more projects, more agents, a longer run): the owner says yes a second time.
	ClassSecondYes
	// ClassSignIn5 is roots, addresses, places of keys and state, who may sign in, anything by which someone in the console could widen their own reach: a fresh sign-in and 5 minutes to keep it (D199).
	ClassSignIn5
)

// String is the words of the table.
func (c Class) String() string {
	switch c {
	case ClassFree:
		return "free"
	case ClassSecondYes:
		return "second yes"
	case ClassSignIn5:
		return "sign-in+5 min"
	}
	return "unclassified"
}

// KeyClass is the class of one key. Why is the table's reason for a doubtful key (the direction of the change decides: a change that only narrows is free, one that widens has the class of
// the key, D202). Closed is a key the console never changes whatever the class (FIX-2269, D202 DQ-SETTINGS-3): the overlay may not carry it, the operator's own file only.
type KeyClass struct {
	Class  Class
	Why    string
	Closed bool
}

// ClassOf is the class of a schema key, and false for a path that is not a key.
func ClassOf(path string) (KeyClass, bool) {
	c, ok := classes[path]
	return c, ok
}

// ConsoleMayChange says the console may write the key at all: it is a key, it has a class and it is not closed.
func ConsoleMayChange(path string) bool {
	c, ok := classes[path]
	return ok && !c.Closed
}

var classes = map[string]KeyClass{
	"server.listen":                            {Class: ClassSignIn5, Why: "Moving it off loopback exposes the Bridge; the listen check (ValidateListen) still decides."},
	"server.read_only":                         {Class: ClassFree, Why: "Only narrows. Turning it off again widens, so off needs the second yes."},
	"server.public_origin":                     {Class: ClassSignIn5, Why: "Decides who can reach it and what OAuth redirects accept."},
	"server.principal":                         {Class: ClassSignIn5, Why: "Names who is the owner."},
	"server.tls.cert_file":                     {Class: ClassSignIn5, Why: "A path to a file; wrong value stops the start."},
	"server.tls.key_file":                      {Class: ClassSignIn5, Why: "Where a key lies; D200(7) allows changing the place, never showing the value."},
	"auth.mode":                                {Class: ClassSignIn5, Why: "Decides who may sign in."},
	"auth.oauth_store":                         {Class: ClassSignIn5, Why: "A state path."},
	"token.file":                               {Class: ClassSignIn5, Why: "Where the key lies."},
	"token.credential":                         {Class: ClassSignIn5, Why: "Where the key lies."},
	"token.expires":                            {Class: ClassFree, Why: "A rotation deadline, not enforced; a later date widens nothing the lifetime limit does not bound."},
	"harness.opencode.url":                     {Class: ClassSignIn5, Why: "Points the Bridge at another process that then runs agents."},
	"harness.opencode.username":                {Class: ClassSignIn5, Why: "Part of the sign-in to OpenCode."},
	"harness.opencode.password_file":           {Class: ClassSignIn5, Why: "Where a secret lies."},
	"harness.opencode.password_credential":     {Class: ClassSignIn5, Why: "Where a secret lies."},
	"harness.opencode.models":                  {Class: ClassSecondYes, Why: "A longer list widens what agents may use (and spend)."},
	"harness.opencode.agents":                  {Class: ClassSecondYes, Why: "A longer list widens."},
	"harness.opencode.agent_permissions":       {Class: ClassSecondYes, Why: "Widening a permission is a second yes; narrowing is free. Mixed edits count as widening."},
	"harness.claude.models":                    {Class: ClassSecondYes, Why: "A longer list widens."},
	"harness.claude.command":                   {Class: ClassSignIn5, Why: "Decides which program runs as the Bridge's user."},
	"harness.claude.sessions_file":             {Class: ClassSignIn5, Why: "A state path."},
	"harness.claude.versions":                  {Class: ClassSecondYes, Why: "Wider range accepts more programs."},
	"harness.claude.history_dir":               {Class: ClassSignIn5, Why: "A state path; holds people's words."},
	"harness.claude.home":                      {Class: ClassSignIn5, Why: "Decides what it can read."},
	"harness.claude.model":                     {Class: ClassFree, Why: "Taste; must lie in harness.claude.models."},
	"harness.claude.lang":                      {Class: ClassFree, Why: ""},
	"harness.claude.mode":                      {Class: ClassSignIn5, Why: "single_user is much wider: the agent has the Bridge's own uid."},
	"harness.claude.path":                      {Class: ClassSignIn5, Why: "Folders agents may reach (D199)."},
	"harness.claude.deny_paths":                {Class: ClassFree, Why: "Adding narrows, removing widens: removal is a second yes. The built-in deny list (see floor) is not in this key and cannot be removed."},
	"harness.claude.worker_roots":              {Class: ClassSignIn5, Why: "Folders agents may reach."},
	"harness.claude.worker_egress":             {Class: ClassSecondYes, Why: "A longer list widens."},
	"harness.claude.worker_account_extensions": {Class: ClassSecondYes, Why: "Widens; also needs the extension approval."},
	"harness.claude.worker_mcp_deny":           {Class: ClassFree, Why: "Adding narrows; removing a name widens: second yes."},
	"acl.roots":                                {Class: ClassSignIn5, Why: "The central widening key; the floor applies."},
	"acl.sessions":                             {Class: ClassSecondYes, Why: "A longer list widens."},
	"writer.lock_dir":                          {Class: ClassSignIn5, Why: "State path."},
	"writer.admin_socket":                      {Class: ClassSignIn5, Why: "A socket path; whoever reaches it can release a guard."},
	"lifecycle.config_file":                    {Class: ClassSignIn5, Why: "Names the roots; the floor applies to what it names."},
	"overlay.dir":                              {Class: ClassSignIn5, Why: "State path."},
	"workspace.provider":                       {Class: ClassSignIn5, Why: "Moves agents between the host and containers."},
	"workspace.templates_file":                 {Class: ClassSignIn5, Why: "The templates carry the ceilings; a path swap swaps the ceilings."},
	"workspace.state_dir":                      {Class: ClassSignIn5, Why: "State path."},
	"workspace.artifact_dir":                   {Class: ClassSignIn5, Why: "State path."},
	"workspace.docker.host":                    {Class: ClassSignIn5, Why: "A different daemon is a different trust."},
	"workspace.docker.state_volume":            {Class: ClassSignIn5, Why: "State place."},
	"workspace.docker.apps_volume":             {Class: ClassSignIn5, Why: "State place."},
	"workspace.docker.daemon_uid":              {Class: ClassSignIn5, Why: "The operator's word about the daemon; a wrong value breaks a check."},
	"workspace.docker.uid_map":                 {Class: ClassSignIn5, Why: "The operator's word about the daemon's user map; a wrong one is refused by the proof on the first workspace."},
	"workspace.docker.mode":                    {Class: ClassSignIn5, Why: "Changes the daemon trust model."},
	"workspace.apps_dir":                       {Class: ClassSignIn5, Why: "State path."},
	"workspace.egress_proxy_image":             {Class: ClassSignIn5, Why: "Changes the program that filters network access."},
	"workspace.kubernetes.parts_image":         {Class: ClassSignIn5, Why: "Decides the programs that run beside an agent's work."},
	"workspace.kubernetes.parts_copy":          {Class: ClassSignIn5, Why: "How those programs reach the pod."},
	"workspace.kubernetes.storage_class":       {Class: ClassSignIn5, Why: "Where the agents' files are kept."},
	"workspace.kubernetes.runtime_class":       {Class: ClassSignIn5, Why: "Decides how a pod is kept apart from its node."},
	"workspace.default_template":               {Class: ClassSecondYes, Why: "Decides the ceilings and image of agent workspaces."},
	"workspace.code_server_exec_relay":         {Class: ClassSecondYes, Why: "Opens an editor into a running workspace."},
	"workspace.opencode_in_workspaces":         {Class: ClassSecondYes, Why: "Lets a model server run in a workspace, with its provider keys."},
	"workspace.start_min_free_gib":             {Class: ClassFree, Why: "Raising it only refuses more; lowering it lets a start into a fuller disk: second yes under 2."},
	"workspace.host_disk_gib":                  {Class: ClassSecondYes, Why: "Higher widens."},
	"workspace.host_memory_mib":                {Class: ClassSecondYes, Why: "Higher widens."},
	"workspace.profile_secrets":                {Class: ClassSecondYes, Why: "Opens secrets into workspaces; the runbook probes come first."},
	"workspace.registry_allow":                 {Class: ClassSecondYes, Why: "A longer list widens."},
	"workspace.own_registries":                 {Class: ClassSignIn5, Why: "Names where credentials lie."},
	"permission.relay":                         {Class: ClassSecondYes, Why: "Any value other than reject_only lets Chat approve."},
	"permission.incarnation":                   {Class: ClassSecondYes, Why: "On widens."},
	"dashboard.socket":                         {Class: ClassSignIn5, Why: "Socket path."},
	"dashboard.addr":                           {Class: ClassSignIn5, Why: "Address."},
	"dashboard.redact_extra":                   {Class: ClassFree, Why: "Only narrows what is shown."},
	"console.listen":                           {Class: ClassSignIn5, Why: "Address of the console itself; changing it can lock the owner out."},
	"console.tls_cert":                         {Class: ClassSignIn5, Why: ""},
	"console.tls_key":                          {Class: ClassSignIn5, Why: ""},
	"console.socket":                           {Class: ClassSignIn5, Why: "Each write socket is a write path of the Bridge; its place is a reach key."},
	"console.projects_socket":                  {Class: ClassSignIn5, Why: "Each write socket is a write path of the Bridge; its place is a reach key."},
	"console.extensions_socket":                {Class: ClassSignIn5, Why: "Each write socket is a write path of the Bridge; its place is a reach key."},
	"console.profiles_socket":                  {Class: ClassSignIn5, Why: "Each write socket is a write path of the Bridge; its place is a reach key."},
	"console.github_client_id":                 {Class: ClassFree, Why: "Not a secret; a wrong id breaks only the GitHub connect."},
	"console.workers_socket":                   {Class: ClassSignIn5, Why: "Each write socket is a write path of the Bridge; its place is a reach key."},
	"console.login_socket":                     {Class: ClassSignIn5, Why: "Each write socket is a write path of the Bridge; its place is a reach key."},
	"console.workspaces_socket":                {Class: ClassSignIn5, Why: "Each write socket is a write path of the Bridge; its place is a reach key."},
	"console.hosts":                            {Class: ClassSignIn5, Why: "Decides which names are accepted (Host check)."},
	"console.gate_secret_file":                 {Class: ClassSignIn5, Why: "Where a secret lies."},
	"console.allowed_identities":               {Class: ClassSignIn5, Why: "Who may sign in."},
	"console.login":                            {Class: ClassSignIn5, Why: "Who may sign in. Today changed in the console as a state (login_state_file), with a shell code."},
	"console.login_providers":                  {Class: ClassSignIn5, Why: "Who may sign in."},
	"console.login_settings_file":              {Class: ClassSignIn5, Why: "State path."},
	"settings.dir":                             {Class: ClassSignIn5, Why: "Never settable from the console: where the console's own settings file lives. The owner's own config only.", Closed: true},
	"console.settings_socket":                  {Class: ClassSignIn5, Why: "Never settable from the console: the socket by which the console changes settings. The owner's own config only.", Closed: true},
	"console.locked_keys":                      {Class: ClassSignIn5, Why: "Never settable from the console: the operator's list of keys the console may not change.", Closed: true},
	"console.login_allow_private_issuer":       {Class: ClassSignIn5, Why: "Never settable from the console (FIX-2269): the owner's own config only. A key by which the console could widen its own reach.", Closed: true},
	"console.trusted_proxies":                  {Class: ClassSignIn5, Why: "A listed proxy chooses the client address the failure count uses."},
	"console.password_dir":                     {Class: ClassSignIn5, Why: ""},
	"console.login_state_file":                 {Class: ClassSignIn5, Why: ""},
	"console.agent_workspaces":                 {Class: ClassFree, Why: "Display."},
	"console.code_url":                         {Class: ClassSignIn5, Why: "A link the console hands out."},
	"console.code_hosts":                       {Class: ClassSignIn5, Why: "A longer list widens where the link goes."},
	"machines.listen":                          {Class: ClassSignIn5, Why: ""},
	"machines.registry_file":                   {Class: ClassSignIn5, Why: "Names who is let in."},
	"machines.server_key_file":                 {Class: ClassSignIn5, Why: ""},
	"machines.host":                            {Class: ClassSignIn5, Why: ""},
	"machines.pair_socket":                     {Class: ClassSignIn5, Why: ""},
	"server.role":                              {Class: ClassSignIn5, Why: "Changes what the process is."},
	"node.listen":                              {Class: ClassSignIn5, Why: ""},
	"node.state_dir":                           {Class: ClassSignIn5, Why: ""},
	"doctor.acknowledge":                       {Class: ClassFree, Why: "Only quiets a warning; never a refusal."},
	"projects.remote_allow":                    {Class: ClassSecondYes, Why: "More organisations = more projects. The first example of D199."},
	"projects.clone_root":                      {Class: ClassSignIn5, Why: "Folders agents may reach."},
	"projects.registry_dir":                    {Class: ClassSignIn5, Why: "State path."},
	"projects.default_harnesses":               {Class: ClassSecondYes, Why: "More harnesses = more agents."},
	"projects.credential_file":                 {Class: ClassSignIn5, Why: "Where a secret lies."},
	"projects.max_projects":                    {Class: ClassSecondYes, Why: "More widens; a lower value is free."},
	"projects.onboard_per_hour":                {Class: ClassSecondYes, Why: "Higher widens."},
	"projects.credential_helper":               {Class: ClassSignIn5, Why: "Decides which program is run for git."},
	"projects.clone_max_bytes":                 {Class: ClassSecondYes, Why: "Higher widens."},
	"projects.clone_timeout_s":                 {Class: ClassSecondYes, Why: "Higher widens."},
	"projects.trust_project_config":            {Class: ClassSecondYes, Why: "Trusting a project's config lets the repository set what its agents may do."},
	"publish.enabled":                          {Class: ClassSecondYes, Why: "Has its own console switch today (publish_switches.json); the key is the file's floor."},
	"publish.credential_file":                  {Class: ClassSignIn5, Why: "The console form writes the value there (D151)."},
	"publish.credential_helper":                {Class: ClassSignIn5, Why: ""},
	"publish.max_bundle_bytes":                 {Class: ClassSecondYes, Why: "Higher widens."},
	"publish.max_commits":                      {Class: ClassSecondYes, Why: "Higher widens."},
	"publish.max_per_hour":                     {Class: ClassSecondYes, Why: "Higher widens."},
	"publish.max_object_bytes":                 {Class: ClassSecondYes, Why: "Higher widens."},
	"publish.accept_same_user":                 {Class: ClassSecondYes, Why: "Weakens a protection; also needs the two statements of D155/D156."},
	"publish.max_open_pull_requests":           {Class: ClassSecondYes, Why: "Higher widens."},
	"limits.token_max_lifetime":                {Class: ClassSecondYes, Why: "Longer widens."},
	"limits.claude_max_turns":                  {Class: ClassSecondYes, Why: "More widens."},
	"limits.claude_max_budget_usd":             {Class: ClassSecondYes, Why: "More widens."},
	"limits.claude_run_max":                    {Class: ClassSecondYes, Why: "Longer widens."},
	"limits.claude_worker_max_turns":           {Class: ClassSecondYes, Why: "More widens."},
	"limits.claude_worker_run_max":             {Class: ClassSecondYes, Why: "Longer widens."},
	"limits.claude_worker_max_budget_usd":      {Class: ClassSecondYes, Why: "More widens."},
	"limits.claude_worker_min_free":            {Class: ClassFree, Why: "Raising only refuses more; lowering is second yes."},
	"liveness.no_progress_s":                   {Class: ClassFree, Why: "Taste; the code keeps bounds."},
	"liveness.tool_long_s":                     {Class: ClassFree, Why: "Taste."},
	"liveness.monitor_max_s":                   {Class: ClassFree, Why: "Taste."},
}
