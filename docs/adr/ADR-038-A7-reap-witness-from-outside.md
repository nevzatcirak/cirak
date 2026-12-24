# ADR-038 Amendment A7: the end of a Claude run is proven from outside the container

Date: 2026-12-24. Status: **PROPOSED** (task #1757, the fix of the first live blocker; it changes no D-item). It extends ADR-038 A2 (the Claude spawner in the container, the
reap guard of review #1171 F1 and #1173) and replaces nothing in it: the rule of #1173 stays (a run is proven reaped by something other than the wrapper's own word); this record
says what that something is in the running Bridge.

## 1. The problem

`docker.Config.ClaudeReapWitness` was never set by `openWorkspaceRuntime`. With no witness `execChild.Wait` returns `Exit{Unknown: true}` for every run, so the runner ends every
execution `UNKNOWN_OUTCOME` with the guard held, and `create_session` in a workspace cannot succeed. Every test that said otherwise set a witness of its own (the e2e rig: "nil sees
nothing left"), which production did not have.

## 2. The witness

One call, added to the engine allowlist as exactly that and nothing else:

    GET /containers/cirak-ws-{id}/top?ps_args=-eo pid,ppid,lstart

the daemon's own list of the container's processes. Nothing inside the container is asked: no exec, no file, no word of the wrapper. The harness container's name only (not the
proxy's), the method GET only, and the query must be exactly that one key with that one value (`topQueryOK`); anything else is refused before it is sent. The answer is read by its
titles (`PID`, `PPID`, `STARTED`) and nothing else: another shape, a short row, a pid that is not a positive number, a repeated pid, an empty start or more than 4096 rows is an
error, and an error is "not proven". No command column is asked, so a process cannot choose how it is named.

## 3. The rule

A baseline of the list is taken when the run starts, before its exec is created (`reapSnapshot`). After the run ended (its exec no longer runs and the wrapper's marker said so),
every process of the list must be one of:

1. the container's first process (`State.Pid` of the container's inspect);
2. in the tree (by parent pid, in the same list) of an exec that the Bridge itself started, that the container still lists, and that `GET /exec/{id}/json` says runs, with its pid
   from that answer: another run, a relay, code-server, the agent;
3. in the baseline: same pid and same start time, so it was already there when this run started and is not this run's.

**Anything else, above all what was reparented to the container's first process, is a leftover: not proven, guard held.** The look is repeated as asked below, and every doubt is
"not proven" (an error is not proven too):

- an own exec that runs but is not in the list (a run that starts at that moment, or one that ended in between), or an own exec whose pid or running state differs between before
  and after the list was read: not proven for that look, asked again, at most **4** looks 250 ms apart, then "not proven" (the race fails closed and is bounded);
- a daemon that cannot say the container's first pid or its execs, a first process that is not in its own list: error, not proven;
- a container that is not running has no process: proven;
- a run that started without a baseline (its snapshot failed): never proven.

The start time is part of a process's name, so a pid that was reused by a new process after the baseline is a new process, not the old one.

## 4. What a hostile process can still do

`docker top` is the daemon reading the container's cgroup, not the container's `/proc` view, so a process cannot hide from it by `setsid`, a double fork, a new process group, a
name that looks like the wrapper's or a rename: it stays in the list with its real parent (or the first process after reparenting) and is a leftover. A process of the run that
keeps living is therefore never "proven"; that is the one thing this rule is for.

What it cannot do, said plainly:

- **A lookalike under an own exec's tree.** A process of the run that is a descendant of another live exec the Bridge started (a second run in the same workspace) is accepted as
  that exec's. The runs of one workspace are one trust domain (the same uid in the same container); the guard of the other run is held by that run's own proof when it ends.
- **Exit and come back.** A process that is gone at the look is not seen; one that is started later, by a leftover that was already refused, is in the same list. Nothing the Bridge
  does stops a process that was never there.
- **A zombie** the container's first process does not reap stays in the list: "not proven" (conservative; it clears when the container's init reaps it or the workspace stops).
- **UNVERIFIED (live evidence is asked from the maintainer, on the issue):** that on the rootless daemon the pids of `top` and the `Pid` of `GET /exec/{id}/json` are one pid
  space. If they are not, an own exec is "not in the list" at every look and every run is "not proven": the failure is closed, not open. The next best then is the cgroup's own pid
  list (`cgroup.procs`), which only the daemon's user reads; reading it means a helper of the daemon's user and is not built here.

## 5. An ordinary leftover (a development server)

The run that left it is `UNKNOWN_OUTCOME` with its guard held (the person sees the execution as an unknown outcome and the session as not released). Later runs in the same
workspace are not held by it: it is in their baseline. To end the session's guard the person stops the workspace (or stops the server); a stop of the container proves the end.
What this slice does not do is release the held guard of the first run on that later proof: the runner's release needs a known exit (`releaseFactsLocked`), and a change there is a
runner decision. **Open for the maintainer (DESIGN-QUESTION on the issue):** release a held guard on a later stop-of-workspace proof, or keep it held until the Bridge restarts.

## 6. Where it is

`internal/workspace/docker/reap.go` (rule), `engine.go` (the allowlist entry and `State.Pid`), `Config.ReapFromOutside` (set by `openWorkspaceRuntime`; a test's
`ClaudeReapWitness` still wins), `Provider.HasReapWitness`. Tests: `reap_test.go`, the allowlist test, the fake daemon's `top` (real child processes of the wrapper's execs found
by an environment marker), and `cmd/cirak/reapwitness_test.go` through `openWorkspaceRuntime` (create, two prompts, an interrupt, a leftover, and the pin that fails when the
runtime has no witness).
