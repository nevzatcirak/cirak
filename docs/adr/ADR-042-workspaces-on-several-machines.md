# ADR-042: Workspaces on several machines of the person, under one Cirak (D131)

Date: 2026-12-26. Status: **PROPOSED** (task #1937, MACHINES; a record only: **no code, nothing built**). It answers D131 (the maintainer, 26 Dec: "Cirak has one user today and will need several; one server will not
have the resources ... a person can use the server's share and also machines of their own ... design it for one user now, so that several users fit later") and his answers (the first machine is his **Mac**,
then **Windows**; everything is managed from the console and the person says there which machine is active; every person enters their own accounts), and it takes in D128 (agents of one project share a workspace and can be split),
D129 (limits per project) and D130 (a stack of several projects) as constraints. It changes **no D-item**; the questions for the maintainer are in section 12. Facts are marked **VERIFIED** (read in the code of
`main` `049da4a3`, or read on the page named, 2026-12-26) or **UNVERIFIED** (from memory, from a summary, or not tried). Nothing was run: no second machine, no daemon, no VM.

## 1. What this is, in one paragraph

A **machine** is a computer of the person that runs the same `cirak` binary in a second mode, `cirak machine join`. It dials **out** to the one Cirak over HTTPS (no open port at home, behind NAT and a VPN), pairs
once with a short-lived code shown in the console, then proves itself with its own revocable key, and runs a `workspace.Provider` (today the Docker provider) **locally**. A workspace lives on one machine for its
life. Cirak (the server) stays the only brain: the console, Chat, the registry, the audit, the secrets and the scheduler are central; the machine holds the containers, the repository's working files, the cache and the
parts. What crosses the link is a **closed set of provider calls and streams**: never a general shell, never the Docker socket. The server itself is the first machine (`server`), so one machine is today's
behaviour, unchanged.

## 2. Facts this rests on

| # | Fact | Status |
|---|---|---|
| F1 | `workspace.Provider` has 10 methods: `Kind, Create, Start, Stop, Archive, Delete, Status, List, OpenCode, ClaudeSpawner` (`internal/workspace/workspace.go:125`). The Docker provider has more that the Bridge already calls beside them: `Attached, CacheState, ClearCache, CodeServer, ContainerUID, NeverStarted, HasReapWitness`. So **the interface is not the whole seam**: the seam is the interface plus those, plus what the Bridge does on its own host's files (F3). | **VERIFIED** (code) |
| F2 | The Bridge reaches a container only through the daemon's API and the **wrapper** `cirak-ws-run`, whose command lines are fixed: `run`, `relay <port>`, `listening`, `serve-code`, `idle`, `version`, `probe-sandbox`, `prepare-tools` (ADR-038 A3 UP1 chose "an exec-attach relay": the command is fixed, the port comes from a closed list, never from a caller). | **VERIFIED** (code, A3) |
| F3 | The Bridge also uses its **own filesystem**: `<state_dir>/<id>/{work, claude, cache}`, the seed marker, the per-workspace secrets, transcripts read from `claude/`, the project clones under `clone_root`, the seed copying a clone into `work/`, ACL entries between the Bridge's user and the daemon's (D103). All of that is "the same host" today. | **VERIFIED** (ADR-038 7.1, A2, ADR-022 A1, code) |
| F4 | The Docker provider **refuses** a daemon that is not rootless (`daemon_not_rootless`), a socket that is root's, `/var/run/docker.sock`, the Bridge's own, a link or reachable by others (`daemon_socket`), and an Engine API outside its supported window; the Bridge never gets the rootful daemon (D1 to D3, ADR-038 7.1: "Access to its socket is root-equivalent"). | **VERIFIED** (code, ADR-038) |
| F5 | The module has **three direct dependencies** (`jsonschema-go`, the MCP `go-sdk`, `x/sys`): no WebSocket, no multiplexer, no gRPC library. A link protocol on the standard library alone is HTTP/2 over TLS (`net/http`). | **VERIFIED** (`go.mod`) |
| F6 | ADR-038 9.2: Kubernetes (and by the same logic a second host) is built only on a demand trigger "(a) more than one host ... (b) multi-user ..." with preconditions, "the workspace agent exists", and a D-item. D131 is a **wish** of the maintainer, not a measured need (CPU or memory over the thresholds); it meets (b) as a direction. | **VERIFIED** (ADR-038 9.2) |
| F7 | A1 1.3 already designs a **dial-back** agent for the cluster case: the agent dials the Cirak service over "one authenticated, TLS-pinned connection", bound to **one workspace id by a per-workspace credential**, rate limited, every refused handshake audited; the Coder idea. This record reuses the pattern one level up (a machine, not a pod). | **VERIFIED** (A1 1.3) |
| F8 | **Anthropic, Consumer Terms** (effective Oct 8, 2025): "You may not share your Account login information, Anthropic API key, or Account credentials with anyone else" and "or make your Account available to anyone else."; "You are responsible for all activity occurring under your Account". | **VERIFIED** (page, whole text) |
| F9 | **Anthropic, Claude Code legal page** (no date on the page): "OAuth authentication is intended exclusively for purchasers of Claude Free, Pro, Max, Ultra, Team, and Enterprise subscription plans and is designed to support ordinary use of Claude Code and other native Anthropic applications."; "Anthropic does not permit third-party developers to offer Claude.ai login into their own applications, or to route requests through Free, Pro, Max, or Ultra plan credentials on behalf of their users."; "developers may not collect, store, or intermediate Claude.ai credentials or session tokens"; and "Nor does it prevent an end user from signing in to the unmodified Claude Code binary with their own Claude subscription"; "Advertised usage limits for Pro, Max, and Ultra plans assume ordinary, individual usage of Claude Code and the Agent SDK." Quotes are cut where the page continues; I am not a lawyer and this is not a legal reading. | **VERIFIED** (page, whole text) |
| F10 | **GitHub Terms of Service** (effective April 27, 2026): "Your login may only be used by one person — i.e., a single login may not be shared by multiple people."; machine accounts are permitted ("A machine account is used exclusively for performing automated tasks." "Multiple users may direct the actions of a machine account," but the owner is responsible), one free machine account per person. | **VERIFIED** (page) |
| F11 | **Docker Desktop** is free for personal use and small businesses (fewer than 250 employees and under $10 million revenue), and "requires a paid subscription for: Professional use in larger organizations ..."; **OrbStack** is "Always free for personal use", business and commercial use is paid ($8 per user per month on the pricing page; up to 5 devices per user); **Colima** is MIT licensed. The Docker Subscription Service Agreement, OrbStack's terms and Colima's LICENSE file were not read. | **VERIFIED** (pages: docs.docker.com/subscription/desktop-license, orbstack.dev/pricing and docs.orbstack.dev/licensing, the Colima repository page) |
| F12 | **GitHub's registration token** for a self-hosted runner: "The token expires after one hour." Just-in-time runner configs exist ("Generates a configuration that can be passed to the runner application at startup") with custom labels. That the runner **polls GitHub over HTTPS** (no inbound port) is **not on the page I read**. | token and JIT **VERIFIED** (REST page); polling **UNVERIFIED** (from memory) |
| F13 | **Coder**: "The provisioner daemon must authenticate with your Coder deployment." ("We recommend creating finely-scoped keys for provisioners." "We do not recommend using global pre-shared key (PSK)."); workspaces (agents) "connect to the control plane via its external address", "When possible, we establish direct connections between users and workspaces." and "When Network Address Translation (NAT) traversal fails, connections are relayed through the control plane."; it runs a built-in DERP relay. | **VERIFIED** (pages coder.com/docs/admin/provisioners and /networking) |
| F14 | **Docker over SSH**: "By default, Docker runs through a non-networked UNIX socket. It can also optionally communicate using SSH or a TLS (HTTPS) socket." The same page warns that holders of client TLS keys get "root access to the machine hosting the daemon". | **VERIFIED** (page); root-equivalence of the socket itself is ADR-038 7.1's statement |
| F15 | **Kubernetes Konnectivity** "provides a TCP level proxy for the control plane to cluster communication": that sentence reached me only in an extracted summary, and I could not confirm that its agents connect outward. | **UNVERIFIED** |
| F16 | `crypto/tls.ConnectionState.ExportKeyingMaterial(label, context, length)` exists ("exported key material as defined in RFC 5705"; an error without TLS 1.3 or the extended master secret). | **VERIFIED** (`go doc`, 2026-12-26; also in review #1962) |
| F17 | Mount defaults of the Mac VM tools, as **review #1962** reports them from the vendors' pages: Colima mounts the home directory writable by default (`mounts: null` turns it off); OrbStack exposes the Mac's files at `/mnt/mac` and `/Users` and no off-switch was found; Lima's default is not stated. | **UNVERIFIED** (a summary of a fetch, not re-read here) |

## 3. The machine agent (task item 1)

**Recommendation: the same `cirak` binary, `cirak machine join <server> --code <code>`, then `cirak machine run`.** It is not a second program: the provider code, the closed checks and the wrapper protocol are the ones
the server runs, so every check of the Docker provider (F4) is made **on the machine, by the machine's own copy of the code**, whatever the server sends.

- **Transport (F5): one HTTPS connection, HTTP/2, on port 443, opened by the machine.** The server's agent listener is a **separate** host name and port (not behind the console's login gate, which is a browser
  OAuth flow an agent cannot do), and it speaks only to machines: every request is authenticated by the machine's key before it is parsed. The machine opens (1) one long-lived **control stream** on which the
  server pushes commands as lines of JSON and the machine answers, with a heartbeat every 15 seconds; and (2) for each data stream the server needs (a run, a relay, a code-server, a log) a **new request that the
  machine itself starts** when the control stream says `attach <stream id>`: the classic reverse tunnel, with no library beyond `net/http` (HTTP/2 gives the multiplexing and the flow control). A VPN or a proxy
  that breaks a long HTTP/2 stream is met by reconnecting with backoff; whether every corporate proxy lets a full-duplex HTTP/2 request through is **UNVERIFIED** (a probe belongs to the first slice).
- **Pairing, once.** The console (owner signed in) makes a **one-time code** and prints one line for the machine, `cirak machine join <server> --code <code> --server-key <fingerprint>`. The code is **40 bits at least**,
  valid 10 minutes, bound to the owner who made it, and **consumed atomically** (a compare-and-delete under one lock: two joins at the same moment, one wins). A wrong proof does not consume it but counts: **five wrong
  proofs for one code, or ten a minute from one address, burn it** (review #1962 P3-1). `cirak machine join` generates an Ed25519 key pair on the machine and **checks that the server's key is the one named by the
  fingerprint, as a proof of possession and not a look at a public key** (review #1987 P2-1: a public key can be shown by anyone, a fake server can present the real server's): the machine sends a fresh nonce of its own, the server signs a **transcript**, not the bare nonce (below), with the key the fingerprint names, and the machine verifies the signature under a key whose fingerprint is the one in the join command; **only then sends anything derived from the code**: the public key and a proof built from the code (an HMAC of a nonce and the public key under the code). The server answers with its own key, which the machine keeps pinned.
  **The signature covers a transcript (review #2002 P2-1).** A signed bare nonce can be relayed: a fake server forwards the machine's nonce to the real server over a connection of its own, takes the signature and the real public key back and hands both to the machine, which then sends the code-derived HMAC to the fake (the offline oracle again), and the real server has been a signing oracle for chosen bytes. So the server signs a **transcript**, not the bare nonce: a fixed label, `cirak-machine-join-v1`, the machine's nonce, and what ties it to this connection, which is **either** the host name the machine dialed (the server refuses a name that is not its own, and the machine puts the name it typed into the transcript it verifies) **or** the TLS exporter of the machine's own session (`ExportKeyingMaterial`, F16; a relay's session has another exporter). Both are options (the choice belongs to the first slice and to DQ-R2's answer); either closes the relay, and the label stops the signature from being used for anything else.
  **Why the fingerprint (P2-1).** A short code used as an HMAC key is an *offline oracle*: a machine pointed at a **fake server** (a mistyped or phished host name) hands the fake the nonce, the public key and the HMAC,
  and the 2^40 possible codes can be tried offline (a few hundred cores, minutes: an **UNVERIFIED** estimate; one core did 271 000 HMAC-SHA256 a second in review #1962's measurement); the code is then spent on the real
  server inside its 10 minutes and the attacker's key is paired as a machine of the owner. The machine learns nothing it can reuse from a fake server, but **the code is what leaks**, so the machine must know the server
  before it sends anything derived from the code. The options: **(a) a code of 128 bits or more**, copied and never typed (the join line carries it); **(b) the fingerprint in the join command**, checked first, **acceptable only with the transcript signature above** (one
  line, keeps the short code); **(c) a password-authenticated key exchange** (not in the standard library; F5: three direct dependencies). **Recommendation: (b)**, with (a) whenever the person copies anyway (the
  console may print a longer code; 40 bits is a floor). The choice is **DQ-R2**, the maintainer's (how a machine is admitted is his): this record **does not present it as decided**. After pairing the machine
  connects with a signature over a fresh server nonce, the server's pinned key and the TLS channel binding (next item), and the server looks the key up. Nothing secret is stored on the machine except its own private
  key (a 0600 file under its state directory; on a Mac the Keychain is the better home: **UNVERIFIED**). The code, not the key, is the only thing that ever travels the other way.
- **The listener and the channel binding (P2-2).** The agent listener is **the Bridge's own TLS endpoint, with no terminating proxy in front of it** (no reverse proxy, no tunnel that terminates TLS, no TLS-inspecting
  corporate proxy); its host name and certificate are an **operator task**, and whether to open it at all is **DQ-R1**. The signature of each connect covers the channel binding (`ExportKeyingMaterial` of
  `crypto/tls`, RFC 5705; it exists, checked with `go doc`), so that no other TLS session can sit in the middle. Two ends with a terminator between them have different exporters and every connection is refused: the
  rule is **fail closed**, and the person sees a **closed reason** in `cirak machine run`, `channel_binding_mismatch` ("a proxy that terminates TLS stands between this machine and the server; use a direct listener, or
  the operator sets `machines.channel_binding: off`"). **Behind a terminator the operator may turn the binding off** (`machines.channel_binding: off`, an explicit key of the server, **never a silent fallback and never a
  machine's choice**): the signature then covers the server nonce and the server key pinned at pairing only, which still stops a stranger and a replay, **but the terminator is trusted with the whole link, the Claude token frame included**: without the binding the handshake signatures do not tie the later frames to the connection, so whoever terminates the TLS can relay the handshake and then send frames as the server (a `run`, the token frame with it) or as the machine, all inside the closed set and the machine's ceiling. Two ways to close it, written as **options, not decided** (part of DQ-R1): **refuse the token frame while the binding is off** (a run then has no token and the person is told), or **a per-frame MAC key derived from the handshake** (both keys and both nonces), so that a relay cannot inject.
- **Before the key is known (P3-2).** At most 8 connections per address, a handshake and first-request timeout of 10 seconds, a header of 8 KiB and a body of at most 4 KiB for a join and 1 KiB for a connect;
  **nothing else is read or allocated for an unauthenticated peer**; every refused handshake is a rate-limited audit line.
- **Data streams are bound to the session (P3-3).** The id in `attach <stream id>` is **unguessable (128 bits), single use and bound to the authenticated control session** that was told it; the request that
  uses it must carry the machine's signature too, and the server checks that the id was issued to that session for a workspace of `workspace id -> machine id` for that machine; otherwise it is refused and audited.
- **Key theft and rotation (P3-4).** A stolen key file (a Time Machine copy, a program running as the owner) is a machine identity until revoked. The rule is **one live control connection per machine key**: a second
  connection with the same key is refused and written as an alert (`machine_key_second_connection`, shown in the console); a rotation is accepted only over the live connection and is an audit line the console shows;
  a thief who rotates the key away leaves the real machine refused as `unknown key`, which the owner sees as the same alert: revoke and pair again. **The first connection wins**: a thief who connects while the real machine sleeps locks it out until the owner revokes and pairs again; it is chosen over "the last wins" because a thief would then evict the owner at will.
- **Revocable, rotating.** The console lists machines (name, labels, owner, last seen, key fingerprint, version) and **revokes** one: the key is deleted, the control stream closed, every grant of secrets to it
  removed. The key rotates over the link every 30 days (the machine proposes a new public key signed by the old one). An unknown key, a bad signature and a repeated nonce are audited and refused with no detail.
- **What crosses the link: a closed set, by name.** Control stream (JSON, at most 64 KiB a message): `hello`, `heartbeat`, `workspace.create` (the structured `Spec` of section 3's last paragraph), `start`, `stop`, `status`, `list`,
  `archive` (an export streamed back), `delete` (with the receipt), `cache.state`, `cache.clear`, `attached`, `never_started`, `seed`, `transcript.admit`, `holders` and `transcript.read` (section 5, P3-6). Data streams, **one kind per wrapper command**: `run` (the
  Claude run), `relay <port>` (the port from the rule), `listening`, `serve-code`, `prepare-tools`, `version`. The machine **builds the command line itself** from the structured fields (the id of the workspace,
  the number of the port, the deadline); it never takes an argv, a path, an image name outside its policy, a mount or an environment variable from the link. **There is no frame that means "run this
  command", no file read or write by path, no Docker API call, and the Docker socket is never exposed, forwarded or mentioned on the link.** A frame outside the list closes the connection and is audited.
- **The machine's own policy is the ceiling.** A file the owner writes **on the machine** (`machine.json`: allowed registries and image digests, the largest memory, CPUs, disk, workspaces, the widest egress
  list it will pass to its proxy, whether `rights: work` is allowed at all, whether ports and code-server may be opened) caps what the server can ask. The console shows the ceiling and can ask for less, never more.
- **What a compromised central Cirak can do to a machine.** It can ask for anything the closed set and the machine's policy allow: create and run workspaces from digest-pinned images the machine's registry list
  allows, send a `run` (so: code runs **inside a container** of that machine, as on the server today, with the egress the machine's ceiling allows), read what the machine streams back (the repository in
  its workspaces, the secrets it granted to them), and stop or delete **workspaces** (their state directory). It **cannot** reach the machine's host files outside its state directory (**on Linux, and in a VM with no host mounts, which the agent enforces on a Mac: section 7**), its other processes, its
  network (the container's egress is the proxy's list), the Docker socket, other users' data on the machine, or anything that needs a frame outside the list. Honest residual: the container boundary is the
  boundary, exactly as on the server (ADR-038 10.5), and a Mac's container shares the owner's own computer, so the ceiling matters more there.
- **What a compromised machine can do to Cirak and to other machines.** It is authenticated as **that machine only**: every frame is checked against the table `workspace id -> machine id` (a machine cannot name,
  attach to or answer for a workspace of another machine); it can lie about status, transcripts and port lists, withhold results and flood, so every message from a machine is **untrusted data** (rendered as
  workspace output is today, bounded by size and rate per machine, the console shows machine text only as text); it can read everything it was granted (tokens of the profiles allowed to it, the repositories
  seeded onto it), and nothing it was **not** sent: central keeps no secret on the link that a machine can use to reach another machine, and **the server never forwards a request from one machine to another**.
  It cannot reach the server's state, its clones or its other secrets. The server can always revoke it.

**The structured Spec.** What the server sends to create a workspace is the `Spec` (`ID`, `Root`, `Template`, `Worker`, `Binding`, F1's code) **plus the resolved template as data** (image digest, limits, egress list, rights,
lifecycle). The machine re-validates it with the same code as today (F4 and the closed checks: digest-pinned image, pinned work body, no `CLAUDE_CODE_SUBPROCESS_ENV_SCRUB`, the cache environment) **and then**
against its own ceiling. Templates stay central, so the operator edits one file. **`Spec.Root` stays the server's path** (the lifecycle root is the key the sessions are filed under, today `<clone_root>/<project>`); the machine never receives a path to use, only the id, and its `work/` is its own.

**Images and the parts volume (P3-5).** The Bridge never pulls an image (ADR-038), and **no pull frame exists**: the machine pulls **by digest** from the registries of its own `machine.json` with its own daemon (its own act, under its
own policy), and builds the parts volume (the wrapper, the agent, the Claude CLI) on the machine from the release assets of the **same version as the server**, as `cirak workspace apps build --from-release` does, pinned by digest
in the Spec. A digest the machine does not have and may not pull is `image_missing`, and the person sees it. M1 uses an image that is already on the machine; the apps build is M2.

**Transcripts and `claude/` (P3-6).** `claude/` (config and transcripts) lives **on the machine**, with the workspace. The checks the server makes on its own files (F3: the resume's admitted transcript, the holder
scan) become **questions the agent answers**, with the same code on its own files: `transcript.admit <session>`, `holders <workspace>` (beside `never_started` and `attached`), and the history views are a bounded
`transcript.read` stream on demand; the server keeps only the overlay labels, the records and the audit. **The server trusts the machine's answer to `transcript.admit`**: the Claude runs on the machine, which could write any transcript it likes anyway.

## 4. Where a workspace lives (item 2)

- **One machine for its life.** The workspace record gains `machine` (absent means `server`). The cache (`HOME-CACHE`), the parts volume and the working files are that machine's. The id does not change.
- **Choosing the machine.** (1) **By name** (`machine: mac`), (2) **by label** (`mac`, `arm64`, `big`, `home`: a label is a word the owner puts on a machine; `arm64` and `amd64` are set by the machine itself and
  decide which image digest it can run), (3) **automatic**: among the machines that fit the labels asked, are `connected`, and have room in their share (section 8), take the one with the most free memory,
  ties by name. **A project has a default** (`machine` or a label set) that the console shows and the person can change; the person also says in the console **which machine is active** (D131): the active machine is what
  is used when nothing else is said, and Chat is told the active one. A new workspace of a project goes where the project's default says; a person can override in the console, and Chat may pick only
  among the machines the owner allowed for Chat (a template-like list), never by a path or an address.
- **D128 (agents share one workspace, can be split).** Splitting is "a second workspace of the same project"; each lives on **one** machine; two groups may be on two machines. Several agents in one workspace
  are on one machine by definition.
- **Moving a workspace** is not a feature: it is "push the branch, open a new workspace on another machine" (the repository is the unit that moves, not a container). The record of the old one stays until it is
  deleted. An uncommitted working tree does not move; the console says so before the new one is opened.
- **Repository delivery (section 12, DQ-4).** The server's clone and the seed live on the server (F3). **Recommendation: the server streams a `git bundle` of the clone's default branch** (bounded by the same
  `clone_max_bytes`) over a data stream, and the machine unbundles it into `work/` with the seed's own hardening (a fresh `git init`, `--no-local` equivalents, no hook, no submodule, the marker, the start guard). The
  machine then needs **no GitHub login**, and the server's refresh (ADR-033 A1) stays the only fetch. The alternative, the machine cloning from GitHub with a login stored on it, adds a credential on every machine. The bundle is data a compromised server chose (P3-7): the agent unpacks it with the seed's whole hardening list unchanged (a fresh `git init`, `protocol.allow=never`, `core.hooksPath=/dev/null`, `transfer.fsckObjects`, no filter, no submodule, no symlink out of the tree), in a case-sensitive file system.

## 5. A machine that sleeps or goes away (item 3)

- **States shown** (a machine, then its workspaces): `connected`; `away` (no heartbeat for 45 seconds: a laptop that closed its lid, a network that dropped); `offline` (away for 10 minutes or the key revoked);
  `paused` (the owner's ceiling says no: on battery, a quiet hour). A workspace on a machine that is not `connected` shows `unreachable` with the machine's name and `last seen`: **not** `stopped`
  (the server does not know). Tools and Chat get one closed reason, `machine_away` or `machine_offline`, and a sentence built from closed words: "The machine mac was last seen 12 minutes ago; its workspaces
  cannot be reached until it is back." Nothing is started on another machine on the person's behalf: moving is the person's act (section 4).
- **A run in the middle.** A run is one data stream whose end is a marker with the child's exit (the wrapper's protocol). If the link breaks, the server records the run as **UNKNOWN_OUTCOME** (the existing
  concept: no marker arrived) and the session's **guard** applies (no new run in that session until the outcome is settled). The machine keeps the run's output in a bounded file (at most 8 MiB, deleted after
  settling); when it reconnects, the server asks `resume <run id> since <byte offset>`; if the wrapper's marker is there the server settles the outcome to the real one and shows the missing text, and if the
  child died with the machine (a restart) the marker is absent and the machine says `gone`. The run's own deadline is the wrapper's, on the machine's clock: a machine that slept past it ends the run when it wakes
  (the marker says so).
- **Who keeps time.** The idle clock, the idle stop and the lifecycle rules (ADR-038 6) of a workspace on a machine are run **by the machine's agent** from the lifecycle fields of the Spec, so they go on while the
  link is down; the server reads the result when the link returns.
- **When it is back:** the agent reports its workspaces and runs (`hello` carries a digest of its list); the server reconciles exactly as it reconciles the local daemon at start (ADR-038 `List` is "only
  workspaces this Bridge labelled"). A workspace the server has forgotten is reported and left alone, never deleted by the machine.
- **A machine away for a long time** changes nothing by itself. The console offers "forget this machine" (revoke) and says what is left on it (the state directories, which only its owner can delete).

## 6. Secrets (item 4)

- **Grants.** In the console the owner says, **per profile**, which machines may receive it. The default is the server only. The profile's **Claude token goes only to machines allowed for that profile**, and only
  **by frame at the moment a run starts: the token is in the first frame of the `run` data stream, never a control call** (there is no `secrets.grant` frame; the grant is the console's setting on the server that decides whether the server may send it) (the "token by frame" layer TH2 of ADR-038 A9, which is **proposed**, PR #1867 is open, and not a bind of a token file): the agent holds it **in memory** for that run, hands it to the wrapper in the
  exec's own stream, and drops it; it is **never written to the machine's disk** by Cirak. The GitHub login (`gh_dir`) and any other secret follow the same rule when a slice needs them (the first slice has
  none: `can_push` is false today).
- **Revoking.** Revoking a machine or a grant stops new frames at once; because nothing was written, there is nothing for Cirak to wipe except the workspaces' files, which stay on the machine until their owner
  deletes them (said so in the console). A token that was in a running child's memory stays there until the run ends: **a revoked machine's current run is ended by the server (the stream closed)**, and the person
  is told to rotate the token if the machine was lost.
- **Not shared between persons** (section 9): a grant names a profile of the same owner.

## 7. Platforms (item 5)

The honest list of what **our provider assumes** (F3, F4): a **rootless Linux daemon under its own user**, owned and private socket, named **ACL entries** between the Bridge's user and the daemon's user for the bind
mounts (D103), sub-uids for the container's user (`ContainerUID`), a `tmpfs` of 1 GiB at `/tmp`, a read-only root, dropped capabilities, the cache directory bind-mounted, the apps volume built from a release, an egress
proxy container on an internal network, and the disk watermark. None of that exists on macOS or Windows natively: Docker Desktop's daemon runs as root inside a VM (so `daemon_not_rootless` refuses it), and bind
mounts from the host go through a file-sharing layer that maps ownership differently and is slow for trees of many small files (**UNVERIFIED** from memory, not measured).

**Recommendation: the machine agent always runs on Linux.** Natively on a Linux computer; **inside a Linux virtual machine on macOS with no host mounts** (the VM's own disk holds the state, so no file-sharing layer is involved and the
provider's assumptions hold unchanged: **a requirement, not a default**, next paragraph); **inside a WSL2 distribution on Windows** (the same). The platform-specific part is then a small launcher (`cirak machine vm up` for Colima or Lima, and for OrbStack only after an off-switch is found, a
documented WSL2 setup), not a change of the provider. The agent in the VM runs the **Linux** build (arm64 on an Apple-silicon Mac, so the image digests are the arm64 ones of ADR-038 A11; amd64 on Intel and on most
Windows). **UNVERIFIED, to be probed in the macOS slice:** rootless Docker with systemd inside a Colima or Lima Linux machine (OrbStack only after an off-switch is found); that the VM's resource ceiling (set in the VM) is what `machine.json` must stay
under; and that the "only on mains" rule (section 8) needs a small helper **on the host** (macOS `pmset`, a Windows call) that tells the agent in the VM, which a VM alone cannot see.

**No host mounts is a requirement (P2-3).** Review #1962 (a fetch agent reading the vendors' pages; **not re-read here**) reports that **Colima mounts the Mac's home directory into the VM, writable, by default**
(`mounts: null` turns it off) and that **OrbStack** gives its Linux machines the Mac's files at `/mnt/mac` and `/Users`, with **no way to switch it off found**; **Lima's default is not stated**. A container escape, or the agent itself,
in a VM that shares the Mac's files sees the owner's `~/.ssh` and browser profiles, and D131's first machine is the Mac: "no file-sharing layer" is therefore **not** what these tools give by default. So: (1) `cirak machine vm up` creates the VM
**with no host mounts** (and refuses a VM it did not create); (2) the agent **refuses to start**, with the closed reason `host_mount_visible`, if a Mac path is visible inside it (`/Users`, `/mnt/mac`, `/Volumes`, or a
mount whose file system is a host share: virtiofs, 9p, sshfs); (3) this is **an M3 probe** (section 11) and a test of the check against a fake mount table; (4) until an OrbStack off-switch is found, **OrbStack is not a
supported Mac VM** for the agent (**UNVERIFIED**). The container boundary is then the only line inside the VM, as on the server.

Licence facts that bear on this (F11): Docker Desktop is free for personal use and for small businesses and paid for professional use in larger organisations; OrbStack is free for personal use and paid for
commercial use; Colima is MIT. For a person's own Mac the order of ease is Colima or Lima (OrbStack only after an off-switch is found: section 7's requirement of no host mounts decides, not the licence); the choice and its fee are the owner's, and the record names none as required.

## 8. Limits (D129) and the stack (D130) (item 6)

- **A share per machine, set by its owner.** `machine.json` holds a share: memory, CPUs, disk, number of workspaces, and rules such as "only when on mains" and quiet hours ("at most 8 GB, only when on mains").
  The agent reports **used and free** against the share in every heartbeat (and its power state, through the host helper of section 7). The scheduler places a workspace only where **the sum of the workspaces'
  limits plus the new one fits the share**; a workspace's own limits come from D129 (the project's values inside the template's ceiling). The share is a ceiling on the machine's side (section 3), so
  the server cannot ask for more than the owner allowed. The disk watermark of ADR-038 (10 GiB free) is the machine's own rule on that machine.
- **When the rule turns false** (the Mac goes on battery): the machine becomes `paused`: no new workspace or run starts; what runs is **not killed** by the agent (the person chose a rule about starting); the
  console says why. Whether a running workspace should be stopped on battery is the owner's setting, off by default.
- **A stack stays on one machine** with the workspaces that take part in it (D130): they share a Docker network of one daemon. The stack's machine is chosen with its first member; a workspace that wants to join
  from another machine is refused with a closed reason; a stack whose machine is away is `unreachable` as a whole. Nothing else of D130's design is touched here.

## 9. The seam for several users, without building it (item 7)

- **An owner on every record from the first slice.** Today there is one fixed owner. Slice **M0** (no machine, no link) adds an **`owner`** field, with one fixed value for everything that exists, to: the **machine**,
  the **project**, the **profile**, the **workspace** record, the **session** record and every **audit line** (`owner=`). Absence in an old record means that fixed owner. Every lookup is by id **and owner** from
  that slice on (a function `OwnerOf` that returns the constant), so the second person is a change of the constant's source and not a hunt through the code. M0 is mechanical and has its own review.
- **The server as a machine with a share per person.** The `server` machine gets one **share per owner** (memory, CPUs, disk, workspaces); an owner's own machines have their whole capacity as their share.
  The scheduler's rule of section 8 is then the same rule everywhere.
- **Each person brings their own Claude login (F8, F9, D131).** Consumer Terms: "You may not share your Account login information ... or make your Account available to anyone else." The Claude Code
  page: OAuth is for "ordinary use", and Anthropic does not permit developers "to route requests through Free, Pro, Max, or Ultra plan credentials on behalf of their users" or to "collect, store, or intermediate
  Claude.ai credentials or session tokens"; it does not prevent "an end user from signing in to the unmodified Claude Code binary with their own Claude subscription". **What this means for Cirak
  (not a legal reading):** one person using their **own** token on **their own** server and machines is the case the pages allow (the token is theirs, the binary is Anthropic's, unmodified). A Cirak that
  holds **several persons' tokens** on an operator's server is the case that touches "collect, store, or intermediate", and one shared token for several persons is forbidden by the first sentence. Therefore:
  per-person tokens only, **never** a token used on another person's behalf, and a **reading by a lawyer of the maintainer's choice before any second person's token is stored** (DQ-3). The documented
  alternative for products is an API key per person from the Console; its cost model differs from a subscription. GitHub (F10) is the same shape: a login is for one person; a machine account
  is allowed for automation, and "Multiple users may direct the actions of a machine account", so a shared push identity is possible but loses the audit of who pushed: **recommendation: a login per person**.
- **What must be true before a second person is let in; until then Cirak refuses:**
  1. **Isolation.** Today one rootless daemon user (`cirak-ws`) holds every workspace, so a container escape sees every workspace of every owner (ADR-038 10.5). A second owner needs **one daemon user (or one VM) per owner**, with its own state directory, socket, ACL entries and egress proxy network; and no host-mode harness (ADR-038 7.1).
  2. **Quota.** The share per owner of section 9 is enforced for compute, disk and number of workspaces, and the disk watermark per owner.
  3. **Identity.** Every console request and every Chat tool call carries the person (OAuth per person, D132 and ADR-039; the ws gate cookie names the person); every MCP tool filters by owner; the pairing code and the machine are bound to their owner.
  4. **Audit.** `owner=` on every line, no cross-owner read of any record, transcript or journal view.
  5. **Secrets.** A profile belongs to one owner; a grant to a machine names a profile of the same owner (section 6); the egress and port-public settings per owner.
  The refusal is code in M0: a configuration with more than one identity for the workspace plane, a pairing code made by a second identity, or a template that names a second owner is **refused at start and
  by `cirak config check`**, with a closed reason (`owners_not_supported`), until the five conditions are shown, each by a test, and the maintainer records a D-item.

## 10. Compared honestly with the ready ways (item 8)

| Way | What it gives | Why it is not the answer | What we borrow |
|---|---|---|---|
| **A Docker context over SSH** (F14) | The server's Docker client talks to the daemon of another computer, no new code. | Needs an **inbound** SSH port at home (NAT, VPN: the exact thing D131 rules out), and it hands the central Cirak **the Docker socket** of the machine, which is root-equivalent (F4, ADR-038 7.1): the opposite of "never the socket". One daemon user also means no per-machine ceiling the owner controls. | Nothing but the idea of a remote daemon; it stays a fallback only for a LAN host the operator trusts, and is not built. |
| **Kubernetes with nodes at home** | A mature scheduler with quotas, labels and a state model. | The control plane must reach each node's kubelet (logs, exec, ports) unless a tunnel is added (Konnectivity, **UNVERIFIED** F15); a cluster is a heavy thing to run on a person's Mac and Windows computer; ADR-038 9.2 says not now. | Labels and resource requests as the vocabulary of section 4 and 8; the outward-dialled tunnel idea. |
| **GitHub's self-hosted runner** | The model people know: register a computer with a short-lived token (**one hour**, F12), give it labels, jobs are routed by label, runners can be just-in-time. It is outbound only (**UNVERIFIED** on the page I read). | Its unit is a short job, not a long-lived interactive workspace with ports, code-server and a session; the runner executes with the runner's user and no container boundary of its own. | The one-time registration token, **labels**, **just-in-time** thinking, and "the machine pulls, the server never connects in". |
| **Coder's provisioners and agents** (F13) | The closest in shape: an agent that **connects out to the control plane**, per-purpose keys instead of a global pre-shared key, direct peer paths with a relay when NAT fails. | Its agent and provisioner split, its Terraform provisioning and its peer-to-peer (DERP) layer are a product of their own; Cirak needs one outward HTTPS connection, not a mesh. | **Dial-back** (also A1 1.3), **finely scoped keys, never a global secret**, and the relay-through-the-control-plane idea for ports (the browser never connects to the home machine). |

## 11. Slices, smallest useful first, and what is built when (item 9)

ADR-038 9.2 says a second host is built on a **measured** demand; F6: D131 is a wish and a direction, so **nothing is built before the maintainer records the D-item** the threshold asks for, and this record
is the design that makes the first slice small. The planner's guess for the first slice, "one second Linux machine, joined by hand, same user, templated root only", is right in size; two changes:

- **M0 (no link): the owner seam** of section 9 (the field, the lookup function, the refusal). Mechanical, reviewed alone, useful even if no machine ever exists. It also adds `machine` to the workspace record, always `server`.
- **M1: one second Linux machine, tested on the server itself.** `cirak machine join` and `run` with the pairing, the key, the control stream, the closed set of **control calls only** (`create`, `start`, `stop`, `status`,
  `list`, `delete`) and **one data stream kind, `run`**; the machine is the **same Linux host** under another user in the test (so the whole protocol is tested with two processes and a loopback
  address), and then a real second Linux computer by hand. Same user, **project form only** (the seed by bundle), since a "root" is a path on the server and a machine has none. No ports, no code-server,
  no secrets frame beyond the one token by frame. Probe: a full-duplex HTTP/2 stream through a VPN and an ordinary proxy.
- **M2: the rest of the streams** (`relay`, `listening`, `serve-code`, ports through the console, `prepare-tools`), the away/offline states, resume of a run, the share and the scheduler's rule.
- **M3: the Mac** (a Linux VM with no host mounts, section 7), the launcher, the host helper for "only on mains", the probes of section 7 and the `host_mount_visible` check. **M4: Windows through WSL2.**
- **M5 (not before the five conditions of section 9):** a second person.

Each slice has two reviews and the usual gates; M1 is the first that writes product code.

## 12. DESIGN-QUESTIONs, in plain words

- **DQ-1: Mac first, or Linux first?** The maintainer's first machine is the Mac (D131). The protocol (pairing, keys, streams, resume) is the same either way and is easiest to test on Linux, even on the
  server itself, before the Mac's VM questions come in. *Recommendation:* M1 on Linux (a test, then by hand), the Mac as M3, so that the first real Mac run uses a protocol that already works. If the maintainer prefers the Mac in the very first slice, M3's probes move into M1 and it becomes larger.
- **DQ-2: on a Mac, may our daemon check be relaxed, or must the agent run in a Linux VM with a rootless Docker?** Docker Desktop runs its daemon as root, so our provider refuses it today (F4). *Recommendation:* keep the check, run the agent in a Linux VM (Colima or Lima; OrbStack only after an off-switch is found) and say so in the guide; no relaxing.
- **DQ-3: who reads Anthropic's terms before a second person's token is stored?** F8 and F9 allow one person's own token on their own machines, and are against one shared token; whether a Cirak that stores several persons' tokens "collects, stores or intermediates" credentials in the sense of the Claude Code page is a legal question I cannot answer. *Recommendation:* get a reading from a lawyer the maintainer trusts before M5; until then Cirak refuses a second person (section 9).
- **DQ-R1: may Cirak open a second internet-facing listener, on its own host name and port, for the machines?** Without it no machine can dial in. It means a certificate, a firewall or tunnel rule, and a new thing anyone on the internet can talk to (it speaks only to paired keys, and nothing is parsed before the key is known). The first lines of section 3 assumed it; it is the maintainer's to decide (D19: network exposure and authentication). *Recommendation:* yes, after M1 has shown the pre-authentication limits of section 3 hold, with the Bridge's own TLS endpoint and no terminating proxy; if not, no machine joins.
- **DQ-R2: how must a person prove it is their Cirak when pairing?** Section 3's options: (a) a code of 128 bits or more, copied; (b) the server key's fingerprint in the join command, checked first; (c) a password-authenticated key exchange. *Recommendation:* (b), with (a) when the person copies anyway; **(b) is acceptable only with the transcript signature** of section 3. It is the maintainer's: it is how his machines are admitted. This record does not present it as decided.
- **DQ-4: how does the repository get to a machine?** (a) The server sends a bundle of the clone; the machine has no GitHub login. (b) The machine clones from GitHub itself with a login stored on it. *Recommendation:* (a).

**Limitations of this record:** no code was read for what a Mac's file sharing does to the provider (only its assumptions listed from the code); no VM, daemon or second computer was run; F12's polling, F15, the VM rootless claims and the proxy probe are UNVERIFIED and each has its probe in a slice; the licence pages' agreements (Docker's, OrbStack's terms) were not read; the legal pages were read as of 2026-12-26 and can change; none of this is legal advice.

## 13. As built: M0 (task #2192)

The record stays **PROPOSED** and no D-item changes. M0 is built as sections 9 and 11 say, with no machine and no link; `docs/CONTRACTS.md` has the contract under "ADR-042 M0".

- **The owner.** The fixed owner is the constant `default` in `internal/owner`, and `OwnerOf` returns it for any subject.
- **The records.** The workspace, project, profile and session records (the archive entry of `overlay.json`) gain an optional `owner`. Absent is `default`, and it is never written, so every file keeps rc.24's bytes and rc.24 reads it unchanged. A second owner is refused with `owners_not_supported`.
- **The machine.** The workspace record gains `machine`, absent being `server`, never written; another value is refused.
- **Audit lines.** Every line of the audit writer, and every audit line that names a principal, carries `owner=`.
- **Templates.** A format 2 template that names a second owner refuses the templates file at start and in `cirak config check`.
- **Not built.** A machine record and a pairing code do not exist before M1, so neither has an owner yet. "More than one identity for the workspace plane" was not made a refusal: today's several console login identities are one person's logins, and refusing them would change behaviour for one user (DESIGN-QUESTION in the report of task #2192).

