# ADR-038 Amendment A7: the end of a Claude run is proven from outside the container

Date: 2026-12-24. Status: **PROPOSED** (task #1757, the fix of the first live blocker; it changes no D-item; amended by task #1779 after reviews #1768 and #1769). It extends ADR-038 A2 (the Claude spawner in the container, the
reap guard of review #1171 F1 and #1173) and replaces nothing in it: the rule of #1173 stays (a run is proven reaped by something other than the wrapper's own word); this record
says what that something is in the running Bridge.

## 1. The problem

`docker.Config.ClaudeReapWitness` was never set by `openWorkspaceRuntime`. With no witness `execChild.Wait` returns `Exit{Unknown: true}` for every run, so the runner ends every
execution `UNKNOWN_OUTCOME` with the guard held, and `create_session` in a workspace cannot succeed. Every test that said otherwise set a witness of its own (the e2e rig: "nil sees
nothing left"), which production did not have.

## 2. The witness

One call, added to the engine allowlist as exactly that and nothing else:

    GET /containers/cirak-ws-{id}/top?ps_args=-eo pid,ppid,stat,nlwp,lstart

the daemon's own list of the container's processes. Nothing inside the container is asked: no exec, no file, no word of the wrapper. The harness container's name only (not the
proxy's), the method GET only, and the query must be exactly that one key with that one value (`topQueryOK`); anything else is refused before it is sent. The answer is read by its
titles (`PID`, `PPID`, `STAT`, `NLWP`, `STARTED`) and nothing else: another shape, a short row, a pid that is not a positive number, a repeated pid, a thread count that is not a whole number of 1 or more, an empty start or more than 4096 rows is an
error, and an error is "not proven". No command column is asked, so a process cannot choose how it is named.

## 3. The rule

A baseline of the list is taken when the run starts, before its exec is created (`reapSnapshot`). After the run ended (its exec no longer runs and the wrapper's marker said so),
every process of the list must be one of:

1. the container's first process (`State.Pid` of the container's inspect);
2. an exec that the Bridge itself started, that the container still lists and that its exec inspect says runs, with its pid from that answer: **its root process**, and, only when
   that exec is **a Claude run** (made by the Claude spawner, `ownAddRun`, the one place in the code that makes one), the tree below it (by parent pid, in the same list). Every other
   kind of exec (a relay, the agent, a probe, a connect shell, and what CS2 #1742 and A5 will start: code-server, OpenCode, ports) is a service exec: its root only, never a process it
   started later, because code-server and OpenCode run commands for any client on the container's loopback and a run that was steered there could have its daemon started under them.
   A new kind of exec is a service exec until someone calls `ownAddRun` for it on purpose; a test pins that the spawner is the only caller;
3. in the baseline: same pid and same start time, so it was already there when this run started and is not this run's;
4. a **lone zombie** (state `Z` **and** exactly one thread, both asked in the same call): it has ended, runs no code and only holds its pid, so it is left out of the decision (below). A `Z` row with more than one thread is **not** a lone zombie: it is a thread group whose leader ended while another thread still runs, and that process runs code (review #1789 P1).

**Anything else, above all what was reparented to the container's first process, is a leftover: not proven, guard held.** The look is repeated as asked below, and every doubt is
"not proven" (an error is not proven too):

- more than **64** execs of the Bridge to look at in one look (`maxOwnInspects`): not proven, by design, never a slow answer. **Read this before wiring A5 (ports) or the relays:** 64 is also `RelayCap`, the number of relay connections one workspace may hold (`upstream.go`), and every live relay is an own exec, so a workspace with 64 live relays plus a run ends that run's look as an error: the run is "not proven" with its guard held (closed, review #1789 P3-1). When relays are wired, either the cap of inspects is raised above `RelayCap` plus the runs, or relay execs are left out of the inspected set (their root is not needed to prove a run's end if they are never a home of the run's processes); that choice is A5's, with a test at its call. Only the Bridge's live execs are asked: a run's exec is
  dropped from the set when its wrapper ended, a relay's when it closed (the ended relays that stay "ours" for the human count are a different set and are not inspected);
- an own exec that runs but is not in the list (a run that starts at that moment, or one that ended in between), or an own exec whose pid or running state differs between before
  and after the list was read: not proven for that look, asked again, at most **4** looks 250 ms apart, then "not proven" (the race fails closed and is bounded);
- a daemon that cannot say the container's first pid or its execs, a first process that is not in its own list: error, not proven;
- a container that is `created` or `exited` has no process: proven; `dead`, `removing` and any state the Bridge does not know are an error, not proven;
- a run that started without a baseline (its snapshot failed): never proven.

The start time is part of a process's name, so a pid that was reused by a new process after the baseline is a new process, not the old one. Its resolution is **one second**
(`lstart`, from the host's `ps`): two processes started in the same second with the same pid would look alike, which needs a pid wrap inside one second; a clock step can also move a
baseline entry by a second, which reads "leftover" (closed).

## 4. What a hostile process can still do

`docker top` is the daemon reading the container's cgroup, not the container's `/proc` view, so `setsid`, a double fork, a new process group, a name that looks like the wrapper's
or a rename do not take a process out of the list: it stays there with its real parent (or the first process after reparenting) and is a leftover. That holds for a process that
**stays** in the list. It is not a proof against one that is built to be missing from it: the daemon makes its answer in two reads, not one picture (the bullet "The list is not one
atomic snapshot" below), and "proven" means "the daemon's best evidence shows nothing of the run left", not that nothing is left. What this rule is for is the ordinary leftover (a dev
server, `cmd &`, a daemonised tool, a forgotten `setsid`).

What it cannot do, said plainly:

- **A lookalike under an own exec's tree.** A process of the run that is a descendant of another live exec the Bridge started (a second run in the same workspace) is accepted as
  that exec's. The runs of one workspace are one trust domain (the same uid in the same container); the guard of the other run is held by that run's own proof when it ends.
- **Exit and come back.** A process that is gone at the look is not seen; one that is started later, by a leftover that was already refused, is in the same list. Nothing the Bridge
  does stops a process that was never there.
- **A lone zombie** is left out (a `Z` row with one thread). The container's first process is the template's idle command (`sleep infinity`), which never calls `wait`, so anything a run backgrounds that then ends
  stays in the list as a zombie for the life of the container; refusing on it bought nothing (a lone zombie runs no code) and made the common case (`cmd &`, `git gc --auto`, a stopped dev
  server) unprovable for good. The state comes in the same `top` call, so there is no second look to race. **Zombies are not free:** a zombie keeps its pid until it is reaped, so it
  counts against the container's `pids` limit (the template's, 1024 by default); a workspace that makes thousands of them reaches the limit, after which a `fork` in that container
  (a new run's wrapper included) fails with EAGAIN until the workspace is stopped and started. That is as it was before this witness (the idle command never reaped); the cure is an init
  that reaps (`Init: true` in the create body, Docker's own helper), which is **not** relied on here because its helper program is not known to be on the host: a DESIGN-QUESTION for
  the maintainer on the issue.
- **A zombie row with more than one thread is a leftover (review #1789 P1, confirmed live by the planner on procps-ng 4.0.4).** `ps -e` lists the thread-group leader only, and a
  leader whose main thread ended (a C program with `pthread_exit` in `main`) while a second thread sleeps shows as `Zl` with `NLWP` 2; its other threads run code and hold its sockets.
  Leaving every `Z` row out would have made such a process invisible. The rule is therefore: leave a row out **only** when its state starts with `Z` **and** its thread count is
  exactly 1; a `Z` row with two or more threads is a leftover, and a thread count of 0, below 0 or not a number is an error (not proven), never a pass. The test starts the test binary
  as a helper whose main thread ends with the exit system call while another thread runs, reads its real state and thread count from `/proc`, and holds them against the rule.
- **A stopped process is a leftover.** State `T` (or `t`) is not `Z`: a stopped process can be continued by any process of the same user, so it is never left out (a test pins it).
- **The list is not one atomic snapshot (review #1769 P1-1; decided by D116: (c) for rc.20).** The daemon reads the container's pid list and then runs `ps` for those pids as a second step, so a process that forks
  and exits faster than that gap, for ever, could be missing from every answer while its line of descent lives. The rule cannot see that; "never proven while a process of the run
  lives" holds for a process that stays, not for one that is built to hide in the gap. What would close it is a second, independent count (the cgroup's pids counter, `GET
  /containers/{id}/stats`, or a freeze of the container while it is read): not built; **D116** decides to state it for rc.20 (this text) and to build **(a), the cgroup's pid count (`pids_stats.current` of `GET /containers/{id}/stats`), as a follow-up slice after the first live run**, with the honest limit that it is probabilistic (the cgroup's own `cgroup.procs` would also do, but only the daemon's user reads it and it needs a helper). Until then "proven" is the best evidence the daemon gives, and this
  record does not call it a proof against a process written to evade the daemon's own two-step read.
- **Seen live (24 Dec, Docker 29.1.3 rootless, API 1.44 and 1.52, evidence on #1757):** the pids of `top` are the host's; the `Pid` of an exec inspect **is** the pid in `top`; a live
  exec's root has the shim as its parent and a finished exec's `setsid` leftover has the container's first process; the start column is one column with blanks in its value, which the
  five-column parse relies on. **Still UNVERIFIED:** the exact answer to `ps_args=-eo pid,ppid,stat,nlwp,lstart` (the `STAT` and `NLWP` columns and their titles; the planner has seen `nlwp` in the daemon host's own `ps`); if the daemon answers another shape,
  every run is "not proven" (closed) and the parse is the one place to change.

## 5. An ordinary leftover (a development server)

The run that left it is `UNKNOWN_OUTCOME` with its guard held (the person sees the execution as an unknown outcome and the session as not released). Later runs in the same
workspace are not held by it: it is in their baseline. To end the session's guard the person stops the workspace (or stops the server); a stop of the container proves the end.
What this slice does not do is release the held guard of the first run on that later proof: the runner's release needs a known exit (`releaseFactsLocked`), and a change there is a
runner decision. **Open for the maintainer (DESIGN-QUESTION on the issue):** release a held guard on a later stop-of-workspace proof, or keep it held until the Bridge restarts.

**Changed by D122 (task #1902, ADR-038 A8 section 6a) for a WORK run only.** A work run that left a process behind is proven ended, and its guard is released, when the wrapper reaped
the CLI itself and ended normally with its marker and the workspace agent then answers a fresh "none" for Claude holders of the run's directory; the result says how many processes
stayed (`left_processes`). Everything above stands for every other run (a read-only run, a host run, a work run without that proof): a leftover is not proven, the run is `UNKNOWN_OUTCOME` and its
guard stays held until the Bridge restarts. The wrapper no longer waits the whole group wait for a group that stays and never signals it.

## 6. Where it is

`internal/workspace/docker/reap.go` (rule), `engine.go` (the allowlist entry and `State.Pid`), `Config.ReapFromOutside` (set by `openWorkspaceRuntime`; a test's
`ClaudeReapWitness` still wins), `Provider.HasReapWitness`. Tests: `reap_test.go`, the allowlist test, the fake daemon's `top` (real child processes of the wrapper's execs found
by an environment marker), and `cmd/cirak/reapwitness_test.go` through `openWorkspaceRuntime` (create, two prompts, an interrupt, a leftover, and the pin that fails when the
runtime has no witness).
