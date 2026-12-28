# ADR-042 A2: A second computer joins from a page, not from a terminal (the node form; D180 and D181)

Date: 2026-12-28. Status: **PROPOSED** (task #2372, NODE-1; a record and its slices: **no product code**, nothing of it is built). It amends ADR-042 (workspaces on several machines) and takes in D180 and D181 of the maintainer
(28 December, on #117). It changes **no D-item**; the questions that are his are in section 8, each with a recommendation. Facts are marked **VERIFIED** (read in the code of `main` `d72842b4`, or run as a test) or **UNVERIFIED** (from
memory, from a summary, or not tried). Nothing was run on a second computer: no node, no page, no Docker.

**What D180 and D181 decided (his words, shortened):** Cirak runs in a Docker container and the agents in containers (first); Kubernetes second; a direct install on the computer last. **Another computer runs Cirak in a "node" form:**
no user login, a page reachable from that computer only, a password set at the first start, where one says which main Cirak it joins. A machine that stays away is **removed**; work is placed by the machine's resources and use; all of it
before v0.1.0. **D181:** (1) the time after which a machine that stays away is removed is **chosen for each machine** (30 days is what the choice starts with; "never" is one of the choices); (2) the node's first page asks a **one-time setup
code**; (3) the first Kubernetes version is small: **one Cirak, one cluster** (not touched here); (4) the screens E-* (PR #2353, `docs/design/console-v4/E-*.html`) are **approved**, with the choice of (1) added.

## 0. What is built today, and what this record adds to it (VERIFIED, `main` `d72842b4`)

- **Built:** the protocol of M1.1 (`internal/machine`): the control stream, the closed calls and the `run` stream **over loopback only**; the heartbeat every 15 seconds and a session that is silent for 45 seconds is closed
  (`proto.go`: `HeartbeatEvery`, `HeartbeatLimit`); pairing M1.2a (`cirak machine join <host> --code --server-key`, the fingerprint checked before anything derived from the code is sent, the last approval by name and full
  fingerprint, D163 and D164); on the Bridge the pair socket and `cirak machine code|pending|approve|deny|revoke` (M1.2b, PR #2308, not merged at the time of writing). The registry entry is `id`, `name`, `public_key`, `owner`.
- **Not built, and this record depends on it:** `cirak machine run` is not built (the machine side of a session: the dial loop and the answers to the calls); the join is refused unless the address is loopback (`ErrNotLoopback`: an SSH
  tunnel with `--dial`); the listener the internet can reach (D160, section 14.6 of ADR-042) is design only; the **heartbeat carries nothing**: the frame validator accepts a heartbeat with no field but its type, so what placement
  needs (section 4) is a **new closed frame or field**; `away` and `offline` as states exist in ADR-042 section 5 as words and a 10-minute rule, **not in code** (the session only ends at 45 seconds of silence); there is no `last_seen`
  in the registry; no node form, no page on the machine, no password, no removal of a machine that stays away, no placement. `TestTheNodeRecordRestsOnTheNumbersThatAreBuilt` holds the record to the first two of these facts.
- **Nothing of ADR-042 section 3 is weakened by this record:** the pairing, the pinned server key, the closed set of frames, the machine's own policy as the ceiling, the container-only rule and the rootless-daemon check stay as they are.

## 1. The node form: one image, one setting, one page

**The form.** The same image and the same binary. **One setting** makes the process a node: `server.role: node` (`CIRAK_ROLE=node`; the default is `main`, and a configuration without the key is today's Cirak, byte for byte).
A node **has no user login, no console of agents, no Chat endpoint, no `/mcp`, no OAuth and no dashboard of sessions**: in the node role the start refuses (and `cirak config check` says, naming the key) every key of the main
form (`auth.*`, `console.*`, `dashboard.*`, `publish.*`, `projects.*`, the `machines.*` keys of the **server** side) and opens exactly two things: the **machine's side of ADR-042** (the dial, the closed calls, the run stream; the
provider is the Docker provider, and its own checks are unchanged) and **one page** (below). Agents, projects, logins and secrets are managed in the main Cirak; the page says so (E-Running).

**The page: this computer only.**
- It listens on `node.listen`, whose default is `127.0.0.1:<port>`. **Outside a container** a non-loopback address is refused at the start. **In a container** the process must listen on the container's own address for a published
  port to reach it, so the rule moves to the person's run line: the image's documented line publishes it as **`127.0.0.1:<port>:<port>`** and no other way (compose and `docker run` examples carry exactly that). **A person who uses Docker Desktop's buttons and no command line** gets the same run: the image's port field is set with the host address `127.0.0.1` (the box beside the port; the guide shows the screen), and the setup code is found in words: **Docker Desktop, Containers, this container, Logs** (the line that starts with "Setup code"); `cirak node code` is the second way, for a person with a terminal. N7 pins a run path with no command line, and a test fails if the guide's first run needs one.
- **A person who publishes it wider** (`-p 8080:8080`, `0.0.0.0`) is met by the **Host header**: the page serves only a request whose `Host` is `localhost`, `127.0.0.1` or `[::1]` (**any port**: `-p 127.0.0.1:9000:8080` and `ssh -L 9000:...` give `localhost:9000`, so the port cannot be checked), and answers every other host with one
  fixed page and a status 421 that says in plain words: "This page opens only on the computer it runs on. It was reached as <the host, escaped>. Publish its port as 127.0.0.1:<port>." and writes an audit line (**at most one audit line a minute**, with the count of the requests since the last one, as ADR-042 14.4 does per machine: a neighbour cannot fill the log). **Said plainly:
  the Host header stops a browser on another computer that is told a LAN address, and it stops DNS rebinding; it does not stop a person on the network who forges `Host: localhost` with a tool.** What stops them is the next
  paragraph, not the header. **Docker Engine older than 28.0.0 does not keep even the `127.0.0.1:` wall:** the Docker documentation (its page on port publishing, read on 2026-12-28 by review #2403 through a fetch agent) says releases before 28.0.0 let hosts on the same layer-2 segment reach ports published to `127.0.0.1`; on such a daemon the setup code, the password and the lockout stand alone. `cirak node doctor` checks the daemon's version and the page says it (DQ-N9). See DQ-N2.
- **Before the first password** the only things served are the setup page and its form. **A one-time setup code** (D181 2) stands before it: the node prints it in its log when it starts without a password, and `cirak node code` (on
  the computer, as the same user, reading a file of mode 0600 in the state directory) prints it again; without it, the first visitor would own the machine. The code is **100 bits** (20 characters of base32, copied from the log, shown
  in groups of four), good until used or until the process ends (a new start without a password makes a new code), **used once** (a compare-and-delete under one lock), and **five wrong tries burn it and print a new one in the
  log** (a page cannot ask for more than five tries per code, whoever asks).
- **The password:** at least 12 characters (the screen says so), asked twice, never shown back; kept as a salted, slow hash in `node.json` in the state directory (0600 in a 0700 directory, the same checks as the machine's key file).
  Hashing: DQ-N6.
- **Lockout:** every request comes from loopback, so the lockout cannot be per address: it is **per node**. Five wrong passwords in ten minutes close the login for **15 minutes, then 30, then 60 (the cap)**; a right password resets
  the count; each wrong try waits at least one second before it answers; the login page says "locked until <time>". Only a request that **passed the Host, Origin and CSRF checks and has the shape of a login** counts as a try: a request those checks refuse (a forged Host, another page's POST) never counts, so a web page or a neighbour that cannot pass them cannot lock the owner out. A neighbour who can pass them (a forged `Host` on the LAN, or a Docker older than 28) still can, and **then the reset is the owner's way out**: `cirak node password reset` **deletes the password** and ends every session (the owner sets a new one with a new setup code); the machine's key, name and join stay. A lockout never blocks the **local reset**. See DQ-N2.
- **Reset by a local command:** `cirak node password reset` (on the computer, same user; in a container `docker exec`) deletes the hash, ends every session, and makes a new setup code. It touches nothing else: the machine's key,
  its name and its join stay.
- **Sessions:** a 256-bit random token in a cookie `HttpOnly; SameSite=Strict; Path=/` (no `__Host-` prefix: it needs `Secure`, and some browsers refuse `Secure` cookies on plain `http://localhost`; UNVERIFIED for each browser);
  idle 30 minutes, 12 hours at most, kept in memory only, so a restart signs everyone out; a "Sign out" on every page. Cookies are not separated by port, so a program of the computer on another port of `localhost` (a dev server) **receives the node's session cookie and can set its own**: the CSRF token (in the form, not in the cookie) and the Origin check keep it from using the page, but the cookie is not private from every program on `localhost`. N2 tests `__Host-` with `Secure` on the browsers the desk names (some accept `Secure` on `localhost`, UNVERIFIED for Safari) and keeps the prefix where they do.
- **Defence against another web page in the same browser (CSRF) and rebinding:** (1) the **Host allowlist** above on **every** request, before the route is chosen; (2) a state-changing request is `POST` only, with a **per-session
  CSRF token** in the form (not a cookie value read by script), and an `Origin` header that equals the page's own origin (a missing `Origin` on a POST is refused; `Sec-Fetch-Site`, when the browser sends it, must be `same-origin`);
  (3) **no CORS headers at all**, no `OPTIONS` answer, no JSONP, no cross-origin read of anything; (4) `X-Frame-Options: DENY` and `Content-Security-Policy: default-src 'none'; style-src 'self'; script-src 'self'; form-action 'self';
  frame-ancestors 'none'`; `Cache-Control: no-store`; `Referrer-Policy: no-referrer`; (5) no page reflects a request value without escaping, and the 421 page escapes the host it names; (6) the setup and login forms are
  the same for a right and a wrong code or password (one sentence, same timing class). Another page in the same browser can fire a request at `127.0.0.1:<port>`, and this is what makes it useless.
- **Other users of the same computer** reach loopback too. The setup code lives in a 0600 file and in the log of the one process; the page is useless to them without the password. **A machine shared with others is not the node's
  setting**, and the page's first screen says "Only you use this computer?" in its own words (UNVERIFIED as copy: the desk's).
- **A computer without a screen:** no page is needed. The way is **SSH and the command**: `ssh -L 8080:127.0.0.1:8080 user@computer` and the page opens on the laptop's own `localhost:8080` (the Host header is then `localhost`: allowed),
  or `cirak machine join` of M1.2a on the computer itself. **Everything the page can do has a command** (`cirak node password reset`, `cirak node code`, `cirak machine join`, `cirak node status`, `cirak node accept always|idle|never`,
  `cirak node share --memory 8GiB --cpus 2`, `cirak node disconnect`); the page never does something only it can.

## 2. The join text: the same words on both pages

- **One text.** The main Cirak's console (Settings, Machines, Add a machine) makes it, the person copies it, and the node's page (E-Where) takes it pasted: `<host> <the server key's fingerprint in groups of four> code <the code in
  groups of four>` (E-Where's example: `nodes.example.com 4F1C 9A27 E0B3 58D6 code H7QX-2MKD-93TB-VW5C`). It is **the content of the join command of D163 and D164**: the host, `--server-key`, `--code`. **The screen shows four groups
  of the fingerprint; the text carries all 64 hex characters** (the screen's example is shortened for reading: the machine checks the whole fingerprint, D163, and `ShortFingerprint` is only what two people compare, D164). A text
  of a shorter fingerprint is refused with a sentence. The parser takes the text with any spaces, line breaks, case and dashes, and also a whole `cirak machine join ...` line; it refuses anything else with one sentence.
- **The same sentences.** The refusals of `cirak machine join` today live in `cmd/cirak/machinejoin.go` (a map from the error to a sentence). The page uses **the same map, not a copy**: it moves to `internal/machine` (or a package
  both import) in slice N3, and a test compares the two pages' answers for every error, so a word cannot change on one only.
- **The approval stays in the main Cirak** (D163, D164): the node's page waits (E-Wait: "Say yes in your main Cirak") and **cannot approve itself**; the owner names the machine and carries the full fingerprint of the key shown to them.
  E-Wait's four **words** ("copper, lantern, seven, harbour") are a second way to compare the two pages: DQ-N5.
- **Today the join is loopback only** (`ErrNotLoopback`, VERIFIED): until D160's listener is built and probed on the maintainer's server (ADR-042 14.6), the page's Connect button works against an address of the loopback (an SSH
  tunnel) and says so when the host is not; the page does not weaken the rule and does not add a listener mode. N3 is tested on loopback; the first real second computer waits for the listener.

## 3. Away, removal and the way back

**States** (ADR-042 section 5, now with the numbers D180 asks for, and the node's own word for each): `connected`; **away 45 seconds** with no heartbeat (the session is already closed at 45 seconds, VERIFIED; the state is new);
**offline 10 minutes** (not built: recorded in section 5, the sweep that writes it is slice N5); `paused` (the owner's ceiling); `left` (the owner pressed Disconnect on the node, below); `removed`.

**Removal after a set time (D181 1).** The time is **chosen for each machine**: **7 days, 30 days, 90 days, or never** (E-Machine's four buttons), and a machine that joins **starts at 30 days**. It is a field of the machine's registry
entry (`remove_after_days`, `0` is never), changed in the console or by `cirak machine away-limit <name> 7|30|90|never`, never by the machine.
- **The clock counts the main Cirak's own running time only.** A main Cirak that was stopped for a week has not seen the machine away for a week: the entry holds `away_s`, which a sweep (every 5 minutes while the Bridge runs)
  adds to while the machine is not connected, and which a connection sets to zero. A restart loses at most five minutes. (DQ-N7.)
- **A notice from day 7, "keep it".** From **7 days before** the removal (for a 7-day machine, from half of it: 3.5 days) the console shows the notice on Home and on the machine ("In 24 days. You are told a week before.";
  E-Machines/E-Machine) and Chat's tool answers carry one closed reason, `machine_removal_soon`, with the machine's name and the days left; one audit line, `machine.removal_notice`, is written when the notice starts, and no other
  channel exists (no e-mail, no push: nothing is sent out of the console). **Keep it** starts the clock again from now with the same choice (it does not change the choice to never: that is a setting).
- **What the notice says about work that is not published.** ADR-042 section 5 says what a machine away leaves: its workspaces are `unreachable`, never `stopped`. The notice adds what the server **last knew**: for each agent on that
  machine, the count of files changed and of commits not on a published branch (E-Machine: "Popper changed 2 files that are not published. They stay on that computer, also after it is removed."). That count comes in a **new closed
  report frame** from the machine's agent (section 4: numbers only, never a name of a file, a path or a line of code), every 5 minutes and at the end of a run, kept on the server as a few bytes per agent with the time it was
  written. The notice says its age ("as of 3 days ago") and says plainly **"it cannot be fetched from here"**: the main Cirak cannot go and look, because the machine dials out.
- **Removal revokes the key and forgets the placement; it deletes nothing on that computer.** Concretely: the key leaves the registry (the machine's open connection, if any, is closed); no new workspace is placed there; its
  workspaces' **records stay**, marked `machine_removed`, so that nothing is lost on the server's side and the machine can come back to them; **the machine's own state directories, containers and files are not touched**: no
  frame can ask for it, and a removal is not a frame at all. One audit line, `machine.removed` (with `reason=away_limit` or `reason=owner`), and the console's "Remove now" does the same at once.
- **The machine dials out, so the main Cirak cannot go and look.** What the node does when it is away: it **tries again by itself with growing pauses**: 15 seconds, doubling to a cap of **10 minutes**, each pause with a random
  spread of a fifth; it never gives up and never floods (at most one attempt in flight); the page (E-Running) says "Not connected to <host> since <time>; trying again at <time>".
- **The way back: "wants to come back".** After a removal the main Cirak keeps a **tombstone**: the machine's id, name, public key's fingerprint and the time, for **180 days** (proposed). A connect signed by a tombstoned key,
  proven as always, is answered with the closed reason `machine_removed` (given **only after the signature proves the key**, like `address_waiting`, so a stranger learns nothing), and makes **one waiting entry** "<name> wants to come
  back" (the machine's short fingerprint, how long it was away, the last known unpublished work) in the approval list (one per tombstone, at most 8 tombstones, the 30-second back-off of 14.4). **The owner answers yes with the
  machine's name and full fingerprint, as for a new machine (D164)**; then the key is back in the registry, the workspaces' records are `unreachable` until the machine reports, and ADR-042 section 5's reconcile runs ("a workspace the
  server has forgotten is reported and left alone"). A refusal ends the entry for 24 hours. A key that is **not** in the registry and **not** a tombstone gets `unpaired_refused` and no entry, **exactly as D160 says**: the tombstone
  is the only place where a machine appears in the list without a code, and it is a machine this owner already approved once. **This is a departure the maintainer must accept: DQ-N1.** The node's page shows "Removed by the main
  Cirak. It is asking to come back; it works after your yes there." (E-Machines' sentence: "A removed machine can come back: it asks again, and works after your yes."). After 180 days the tombstone goes, and a new join text is the
  way.
- **Two removals: "Remove now" and "Remove and forget" (E-Machine gets a second button).** *Remove now* is what the time limit does, and what a person wants for a computer that is only away: it revokes the key and leaves the tombstone, so the machine can ask to come back. **A stolen or lost computer wants *Remove and forget*:** it revokes the key and leaves **no tombstone**, so nothing of that key appears in the approval list again; its connect gets `unpaired_refused` and no entry, exactly like a stranger's (D160), and a person who changes their mind pairs the computer again with a new join text. The notice before a limit removal names both buttons and says which one a stolen computer wants. Neither deletes anything on the computer. See DQ-N1.
- **Disconnect on the node** (E-Running): the node sends one closed `bye` frame, closes the link and stops dialing; the main Cirak shows **`left`** ("disconnected by its owner at <time>") and not an alarm; its identity stays, so
  **Connect** again needs no new text; the removal clock runs as for a machine that is away (a person who disconnects and forgets gets the same notice).
- **What happens to the agents' unpublished work, said once.** Nothing is deleted by Cirak at any step. The containers on the node go on under **the machine's own** lifecycle rules (ADR-042 section 5 "Who keeps time": the idle stop
  runs on the machine); a run that was in the middle is recorded by the server as UNKNOWN_OUTCOME and its session's guard applies. After removal the files stay on the computer **until its owner deletes them**, and the page and the
  console both say so in the words of E-Machines ("Files that were not published stay on that computer until its owner deletes them"). **The person is told BEFORE removal** by the notice above, every time the console is opened
  within the last 7 days, with the last known count.

## 4. Placement

**What the machine reports** (a new **closed** frame, `load`, in place of today's empty heartbeat payload: **UNBUILT**; at most 1 KiB, every 15 seconds with the heartbeat; the server **clamps and validates every number** and ignores
what is out of range; the machine's lie only changes the placement on that machine, whose owner it is, and the thief of a key is section 14.5's problem):
`memory_total`, `memory_available` (bytes), `cpu_cores`, `cpu_used` (the whole computer's processor use over the last 15 seconds as a fraction of its cores, from the operating system's counters: the same unit and the same 15 seconds as `agents_cpu`), `agents_cpu` (the share of the cores the agents' containers used in the last 15 seconds, from the provider's own container
statistics), `agents_memory` (bytes), `disk_free` (the state directory's file system), `arch` (`amd64` or `arm64`; also in `hello`: it decides which image digest the machine may run), `agents_running`, `docker` (`ok`,
`rootful_refused`, `down`; the provider's own check, unchanged), `power` (`mains`, `battery` or unknown; battery percentage when known), `accept` (the owner's choice: `always`, `idle`, `never`; E-Running's "Take new work"), and
`share` (the owner's ceiling: memory, cores, disk, number of workspaces; ADR-042 section 8). Nothing else: no process list, no host name, no path. **`memory_available` of a machine that is not the owner's (a share) is a claim the server cannot check:** a machine that reports more than it has is found only by a failed start; the clamp is to `memory_total` and to the share's ceiling, nothing more, and a machine that is not the owner's never receives a project's first copy by placement alone (the `not_allowed` limit: the owner names it).

**First the limits (a machine that fails one is out), in this order, and the reason is the word of the first that fails** (the closed reasons the console and Chat show):
1. `away` / `offline` / `left` (not `connected`); 2. `removed` or `suspended`; 3. `not_allowed` (the project or the owner does not allow this machine: ADR-042 section 4's default and labels; "the owner's or a share": the machine is
   the owner's, or the owner gave a share of it); 4. `paused` (`accept` is `never`, or on battery with the "only on mains" rule, or a quiet hour); 5. `arch` (the project's image has no digest for the machine's architecture);
   6. `no_room_memory`, `no_room_disk`, `share_full` (the sum of the workspaces' limits plus the new one does not fit the share, section 8 of ADR-042); 7. `busy` (below).

**"Busy".** The machine is busy when the load of the computer **minus the agents' own** is high: `busy = max(0, cpu_used − agents_cpu)`, proposed: **busy at 0.80 or more for three samples in a row (45 seconds), free again at 0.60 or less for
four**, so that it does not flap. It is the person's own use of the computer (a game, a build) that makes it busy, **not Cirak's agents**: a machine with two agents at full speed is "busy" only by what is not them, and "Its
agent goes on" (E-Machines): a busy machine takes **no new work**; **work that runs is never moved or stopped**. **What cannot be seen from inside a container or Docker Desktop's virtual machine (UNVERIFIED, from memory, not
tried): `/proc/loadavg` and `/proc/meminfo` in a container describe the host kernel (Linux), not the container's limit, unless the daemon says otherwise; on Docker Desktop (Mac, Windows) the "host" the container sees is the Linux
virtual machine Docker Desktop runs, so the Mac's or Windows' own programs, memory and battery are **invisible**: the node can only judge the VM's load and the memory given to the VM.** The node says so on its page ("On this
setup Cirak cannot see what the rest of this computer is doing: set what it may use by hand"), reports `power` as unknown and `busy` only from the VM, and the share set by the owner is then the real control.

**Then the order** among the machines that passed: (1) the one that **already has the project's copy** (the machine's `cache.state`, ADR-042 section 4: a delivered repository bundle of the project's clone is there, so a new
workspace starts without a new transfer), (2) the one with the **most room** (the largest free memory of its share), (3) ties by name. The server itself is a machine in the same ranking. **No job moves while it runs**: a
workspace lives on its machine for its life (ADR-042 section 4), and the rules above decide only where a **new** workspace or agent goes; a machine that turns busy, away or paused takes no more and loses nothing.

**A wait has a plain reason.** When no machine passes, the call is **not held open and not queued**: it answers `waiting_for_machine` with, for each machine, its one reason word and a sentence of closed words ("MacBook is busy; Office
PC has no room for memory"), and `retry_after_s`. The console's Machines page shows the same words continuously in the column "New work" (E-Machines: "No, it is busy. Its agent goes on."), and Chat gets them in the answer, so a
person is never left with a spinner. (DQ-N3.)

## 5. Attacks and what stops them (the page, then the link)

| Attack | What stops it | Where it is tested |
| --- | --- | --- |
| A web page in the same browser posts to `127.0.0.1:<port>` | no CORS, `Origin` and `Sec-Fetch-Site` checks, CSRF token, `SameSite=Strict`, POST only | N1, N2 |
| DNS rebinding (a host name that resolves to 127.0.0.1) | Host allowlist before routing | N1 |
| The first visitor sets the password | the setup code; nothing else is served before it | N2 |
| Brute force of the code or the password | 100-bit code with five tries; per-node lockout 15/30/60 minutes; 1 s per wrong try | N2 |
| A published-wider port | 421 page by Host; the run line publishes `127.0.0.1:`; the code and the password stand behind it (a forged `Host` on the LAN is NOT stopped by the header, and on Docker older than 28.0.0 even `127.0.0.1:` is reachable from the same network segment: the doctor checks the version; DQ-N2, DQ-N9) | N1, N7 |
| The lockout used against the owner | only a request that passed the Host, Origin and CSRF checks counts; the local reset is the way out | N2 |
| A page that frames the node (clickjacking) | `X-Frame-Options`, `frame-ancestors 'none'` | N1 |
| A fake main Cirak | the fingerprint is checked before anything derived from the code is sent (D163), unchanged | N3 |
| A stolen computer asks to come back | "Remove and forget" leaves no tombstone | N5 |
| A stranger asks to come back | a signature of a tombstoned key is needed; entries are capped; the owner names the machine and the full fingerprint | N5 |
| A machine that lies in `load` | clamped; it only changes the placement on itself | N4, N6 |
| A node that never leaves a stale password | `cirak node password reset` is local only | N2 |

## 6. Limitations of this record

Nothing was run: no node, no second computer, no browser, no Docker. The browser behaviours named (`Secure` cookies on `localhost`, `Sec-Fetch-Site`, private-network access) are UNVERIFIED and each belongs to a test of N1 or N2
with the browsers the desk names. The host-side facts about `/proc` in containers and Docker Desktop are from memory (UNVERIFIED). Every number marked proposed (the code's 100 bits and five tries, the lockout steps, 12 hours and
30 minutes of session, the 5-minute sweep, the 180-day tombstone, 0.80 and 0.60 busy) is this record's own and has no source. The screens E-* were read as text (the pages' words), not seen. Read again by review #2403 on official pages through a fetch agent: the signature of `crypto/pbkdf2` and that Docker Desktop runs the engine in a Linux virtual machine are VERIFIED; the cookie scope across ports and that `http://localhost` counts as a trustworthy URL for `Sec-Fetch-Site` came from a summary of the page and stay UNVERIFIED; `/proc/loadavg` in a container stays UNVERIFIED.

## 7. Slices, smallest useful first, each with its tests

Each slice has two reviews and the usual gates. **N3 and N4 need the machine's `run` loop (`cirak machine run`), which is not built; N5's console page needs PR #2353's design and the console of v4.**

- **N0: the role.** `server.role` (`main` by default) in the schema; in the node role the start refuses the main keys and opens neither the Bridge's listeners nor the sockets; `cirak config check` says it. **Tests:** a main
  configuration is byte for byte today's (golden); every key of the main form is refused in the node role (one case per key of a closed list taken from the schema, so a new key must be put in a list); the node role opens no
  socket of the Bridge.
- **N1: the page's shell.** The loopback listener, the Host allowlist, the 421 page and its audit line, the headers, the CSRF and Origin rules, no CORS, 404 for every other path. **Tests:** rebinding (a Host of another name on
  every route), a cross-origin POST with and without a token, an `Origin` missing, framing, a reflected host escaped, a port published wider (simulated by a Host of a LAN address), no CORS header and no `OPTIONS` answer; the
  non-loopback address refused outside a container; a Host with any port is allowed; the 421 audit line is rate-limited (a flood writes one line a minute with a count).
- **N2: the setup code, the password, the lockout, the reset, the sessions.** **Tests:** the first visitor without the code gets nothing; the code is used once and five wrong tries burn it; the password's length; the hash is
  salted and the file is 0600 in a 0700 directory (a looser file is refused); the lockout steps 15/30/60 and the reset of the count; the one-second wait; the local reset (a locked node is reset; the machine's key is untouched);
  the session's idle and absolute limits; a restart signs out; the same sentence and timing class for a right or a wrong code; a request the Host, Origin or CSRF checks refuse never counts toward the lockout (a flood of them does not lock the owner out); `__Host-` with `Secure` on each browser the desk names.
- **N3: connect from the page.** The join text parser; the page's Connect, wait and result screens with the same sentences as the command (the map moved to one place); the waiting words/fingerprint; the identity written only after
  the approval (M1.2a's rules). **Tests:** the text in every spacing, case and dash, and as a whole command; a short fingerprint refused; every error of `machine join` gives the same sentence on the page and in the command; a fake
  server of another key gets nothing but the machine's own nonce; a non-loopback host is refused with the sentence.
- **N4: the machine's `run` loop and the report.** `cirak machine run` (the dial with the growing pauses and the spread), the `load` and `report` frames and `bye`, the machine's `machine.json` share and `accept`, the states
  `away` and `left`. **Tests:** the pauses and their cap; the frames' validator (a closed set: an unknown field closes the connection, a number out of range is clamped by the server); `accept never` makes `paused`; a reconnect
  after a kill reconciles as section 5 of ADR-042 says; `bye` gives `left`, a silence gives `away` at 45 seconds.
- **N5: the main side: away clock, notice, removal, the way back.** The registry fields (`away_s`, `remove_after_days`, tombstones), the sweep, the notice and its closed reason, the removal (nothing sent to the machine), "wants to
  come back". **Tests:** the clock does not count the Bridge's own downtime; 7/30/90/never; the notice at day 7 and at half of 7; Keep it; removal revokes the key and keeps the records marked; the tombstone answers only after a
  proof; a key that is no tombstone gets no entry (D160's rule is pinned); the caps; the full fingerprint is needed to say yes; 180 days end the tombstone; "Remove and forget" leaves no tombstone and the key's connect gets `unpaired_refused` and no entry.
- **N6: placement.** The rules of section 4 as one function of the machines' reports. **Tests:** a table over every limit in its order and its reason word; the order (the project's copy, then room, then name); hysteresis; busy
  from the computer's use minus the agents' own, never negative; nothing moves a running workspace; `waiting_for_machine` and its words; a lying report is clamped.
- **N7: the image, the run line, the doctor and the guide.** The node image's documented line with `127.0.0.1:`; `cirak node doctor` (rootless daemon, **Docker Engine older than 28.0.0**, Docker Desktop's VM, what cannot be seen); the user guide, with a run path that needs **no command line** (Docker Desktop's port field set to `127.0.0.1`, and where the setup code is: Containers, this container, Logs). **Tests:** the
  documents say the same numbers as the code; the doctor's closed sentences (a daemon older than 28.0.0 is refused with a sentence, DQ-N9); a guide pin of the run line and of the no-command-line path.

## 8. DESIGN-QUESTIONs, in plain words

- **DQ-N1: may a removed machine ask to come back without a new code?** D160 says an unpaired machine is refused at once and never appears in the approval list; E-Machines says a removed one "asks again". Section 3's answer
  is a **tombstone** of 180 days: only the key the owner already approved, proven by its signature, makes one entry; every other key gets D160's refusal. *Recommendation:* yes, with the tombstone; the alternative (a new join text after
  every removal) loses the machine's workspaces' link and makes "Remove after 7 days" costly for a laptop. **A stolen computer must not keep a door that asks for 180 days:** E-Machine gets a second button, **Remove and forget** (no tombstone, the key is a stranger's again), and the notice says which one a stolen computer wants; "Remove now" and the limit keep the tombstone. It is the maintainer's.
- **DQ-N2: is the Host header enough for a node in a container?** It stops browsers and rebinding, not a person on the network who forges it. *Recommendation:* the Host allowlist, the run line that publishes `127.0.0.1:` only,
  `cirak node doctor` that says it, and the setup code and password behind it; and say the residual in the guide ("anyone who can reach the port still needs the code and the password"). A stronger rule (a secret in the URL,
  or a token printed with the code) costs the "open the page, type the password" simplicity. **On Docker Engine older than 28.0.0 the residual is wider, not only a forged header: a neighbour on the same network segment reaches even a `127.0.0.1:` port (DQ-N9).** **The same residual has a second face, the lockout:** whoever can pass the Host, Origin and CSRF checks (a forged `Host` on the LAN, a daemon older than 28) can keep the owner out at the 60-minute cap, and the owner's way in is `cirak node password reset`, which deletes the password; the guide says so. It is the maintainer's.
- **DQ-N3: when no machine fits, queue or answer at once?** *Recommendation:* answer at once with `waiting_for_machine` and the reasons (no queue, no hidden state); a queue that places work later makes a run start when nobody
  is looking. It is the maintainer's.
- **DQ-N4: Docker Desktop (Mac, Windows) as a node.** The provider refuses a rootful daemon (ADR-042 DQ-2, DQ-A3: still open). *Recommendation:* do not relax; on a Mac or Windows the node runs **inside a Linux VM** (Colima, Lima,
  WSL2) with a rootless Docker, as ADR-042 section 7 says, and the node page then sees that VM's resources only. D180 names "Docker Desktop's virtual machine" as a limit of "busy", not as a supported daemon: this record says
  what cannot be seen and leaves the daemon rule as it is. It is the maintainer's.
- **DQ-N5: E-Wait shows four words; D164 and M1.2a show 12 hex digits.** *Recommendation:* both stay, as two renderings of the **same 48 bits** (four words of a 4096-word fixed list, plain English, no homophones, in the repository),
  the hex on the command line and the words on the pages; the approval still carries the whole fingerprint (D164). The word list is the desk's to choose. It is the maintainer's.
- **DQ-N6: how is the password hashed?** The module has no `x/crypto` (VERIFIED: `go.mod` holds the MCP SDK, a schema library and `x/sys`). *Recommendation:* the standard library's `crypto/pbkdf2` (Go 1.24 and later; **VERIFIED** on pkg.go.dev by review #2403: `func Key[Hash hash.Hash](h func() Hash, password string, salt []byte, iter, keyLength int) ([]byte, error)`; UNVERIFIED: the
  iteration count to use, which the slice's RED test pins) with HMAC-SHA-256 and a high count, **now**, and say it is not memory-hard; an `x/crypto/argon2` dependency is a later
  decision. A password on a loopback page with a lockout and a local reset is not a remote login. It is the maintainer's.
- **DQ-N7: the away clock counts only while the main Cirak runs.** *Recommendation:* yes (`away_s`), so that a week of downtime of the main Cirak does not remove every machine.
- **DQ-N8: the notice's time for a 7-day machine.** "A week before" does not fit a seven-day choice. *Recommendation:* the notice starts at the smaller of 7 days and half of the choice (3.5 days), once, and "Keep it" restarts the
  clock. It is the desk's.

- **DQ-N9: Docker Engine older than 28.0.0 as a node daemon (C's DQ-R2393-1).** Before 28.0.0, hosts on the same layer-2 segment can reach a port published to `127.0.0.1` (the Docker documentation, as review #2403 read it); the run line is then not a wall, and the setup code, password and lockout are alone. Refuse such a daemon, or accept it with the setup code as the only wall? *Recommendation:* refuse in `cirak node doctor` (it says the version it found and what to do) and say it on the page; do not start the node's page on it unless the person sets a named key that says they accept it. It is the maintainer's; **this record does not decide it.**

Kubernetes (D181 3, "one Cirak, one cluster") and the direct install as the last way are **not touched** here; the node form is one more way to run the same binary and does not change them.
