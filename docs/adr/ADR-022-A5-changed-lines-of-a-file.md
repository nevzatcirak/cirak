# ADR-022 Amendment A5: the changed lines of one file, read from GitHub when the person opens it (CHANGED-LINES-1)

Date: 2026-12-29. Status: **ACCEPTED and built**: way B by task #2551 (sections 1 to 4), way A by task #2573 (section 5). It carries out the maintainer's decision on the proposal of task #2541 (`docs/design/console-v4/fit/changed-lines-proposal.md`, D190): **GitHub first** (way B), **the agent's own copy in its container later, as its own task** (way A), **never the edits of the history store** (way C). It answers DQ-FIT3-1 (yes, the console may show the lines, by the rules below), DQ-FIT3-2 (B now, A later, C never), DQ-FIT3-3 (a secret-shaped value is hidden and the line says so) and DQ-FIT3-4 (the caps of ADR-023). It builds on A3 (publishing), A4 (merging from Chat, MRG-2's requests), ADR-023 (the dashboard's caps and redaction) and ADR-044 section 2 (the row `see: changes`). It changes no D-item.

## 1. What GitHub's documentation says, and what it does not

Read on 29 December 2026, REST API version 2022-11-28. Only what the pages state is written here as fact. What they do not state is marked so.

- **List pull request files** (`GET /repos/{owner}/{repo}/pulls/{pull_number}/files`, https://docs.github.com/en/rest/pulls/pulls?apiVersion=2022-11-28#list-pull-requests-files):
  - "Responses include a maximum of 3000 files."
  - "The paginated response returns 30 files per page by default." `per_page` is at most 100, and `page` picks the page.
  - The pages are linked by the `Link` header (https://docs.github.com/en/rest/using-the-rest-api/using-pagination-in-the-rest-api).
  - Each file has `filename`, `status` (`added`, `removed`, `modified`, `renamed`, `copied`, `changed`, `unchanged`), `additions`, `deletions`, `changes`, `previous_filename` and an **optional** `patch`.
  - **Not stated:** when `patch` is left out, and how long a patch may be. **Not stated:** which commit the list is of. It has no commit parameter: it is the pull request as it is when GitHub answers.
- **Get a commit** and **Compare two commits** (https://docs.github.com/en/rest/commits/commits?apiVersion=2022-11-28#get-a-commit, `#compare-two-commits`):
  - "Diffs with binary data will have no `patch` property."
  - Compare "includes up to 300 changed files for the entire comparison".
  - For a commit, "Larger diffs may time out and return a 5xx status code".
  - These pages are about the commit endpoints. This record applies their sentence on binary data to the pull request's list as a reading, **not as a documented fact**.
- **Nothing found:** no documented limit of lines or bytes per patch (the "20,000 lines" or "1 MB" figures seen elsewhere are not on these pages). The console therefore treats **any file without a patch** the same way: GitHub gives no lines for it. It says "a binary file, or a change too large for GitHub to show", because the documentation does not let it tell which.

## 2. What is built

**The route.** `GET /projects/{name}/{workspace}/{agent}/changes/{n}`, behind the gate.

- `{n}` is the file's place in the Changes tab's own list, the files of the agent's session model (ADR-041 T4). It is 0 to 49, decimal, with no sign and no leading zero.
- The path of the file is the list's. **A path never comes from the request**, and the gate passes no query to this route.
- The access row is **`see: changes`** (ADR-044 section 2, `internal/access` `RouteRows`).

**Only on a click.** The Changes tab itself carries no line of a change and reads nothing from GitHub. A file of the list is a link only where **a request to merge (MRG-2) waits for this agent** and the Bridge has the reader. Elsewhere the row stays text. A file opened where no request waits says "Open the file in VS Code".

**At the exact commit Merge would bring.** The commit is the waiting request's `head`, the one its Merge sends to GitHub as `sha`. The reader (`internal/publish/lines.go`) works in this order:

1. It reads the Bridge's own record of requests again: the request of this id must wait, for this workspace, agent and repository. It does not trust the console's copy.
2. It asks the credential helper for the project's publish token, for this read only, and wipes it after the read.
3. It reads the pull request. It must be open, not merged, with its head at the request's commit.
4. It reads one page of 100 files.
5. It reads the pull request again: its head must still be that commit.

Because GitHub's list names no commit (section 1), the two reads of the head around it are what pin the lines to the commit. A head that moved before or during the read shows no line ("The branch moved after the request was made").

The file is found by **exact equality** of `filename` with the list's path. The path is never put in a URL and never sent to GitHub. A path with a NUL, a line break, a leading `/`, or more than 4,096 bytes is refused before any call.

**One page.** Merge's own rule 7 reads the files in one page of 100, and a request is made only after it passed. So a waiting request never has more files than that. A `Link` to a next page is the word `lines_too_many_files`, never a second read.

**Not stored, not logged, not Chat's.**

- The page is `Cache-Control: no-store`, like every console page.
- The reader writes no file and no log line, and imports no logger (a test pins it). An error is a closed word, never a line of GitHub's answer.
- The reader is built by the Bridge for the console's project pages only. No MCP tool reaches it, and Chat keeps the counts it has.

**The caps of ADR-023** (DQ-FIT3-4):

- 256 KiB of patch per file, cut at the end of a line. The page then says "The rest of this file's changes, 41 KiB, is not shown".
- At most 5,000 lines shown.
- A line longer than 1,000 characters is cut with "…", and the page says how many were.
- One file per answer, so the 1 MiB per answer is never reached.

**A cut or binary file says so in one sentence.** No patch: "GitHub gives no lines for this file: a binary file, or a change too large for GitHub to show. Open it on GitHub." A NUL byte in the patch: "A binary file changed; no byte of it is shown." Each closed word of the reader has one sentence (`internal/dashboard/changedlines.go`). A word the console does not know reads as "GitHub could not be read just now".

**Secrets** (DQ-FIT3-3).

- The patch takes the transcript page's path: clean (control, direction and zero-width characters become `�`), then redact, then cap, then escape (`html/template`).
- The redaction runs over **the whole patch at once**: the dashboard's rules plus the e-mail rule. A value that runs across lines, such as a private key block, is therefore found. Each line it covers keeps its own `+`/`-` sign and shows `[redacted]`.
- The page says "3 lines hold a value that looks like a secret; it is hidden and shows as [redacted]. Open the file in VS Code to see it."
- Redaction is best effort (ADR-041 Q6): a secret no rule knows is shown.

**The look** (`C-Changes`):

- the file's name on a band;
- "As pushed, commit `0123456`, the one Merge brings";
- the lines in the mono font, tinted with the console's own approved tints (`--tint-ok` and `--tint-error`, light and dark). The `+`/`-` sign stays in the text, so colour is never the only cue;
- the other files below.

The lines scroll sideways inside their block (`white-space: pre`, `overflow-x: auto`) and the page does not. The block can be focused, so a keyboard scrolls it too. The request's Merge stays at the foot, beside the lines it brings.

## 3. What it costs and what it does not do

- **Calls.** One click is one run of the credential helper and three GitHub reads (the pull request, one page of files, the pull request), within the client's 20 s bound and against the token's rate limit. There is no cache: a second click reads again.
- **Who sees.** Today there is one person, the owner, so the row `see: changes` is the gate's yes.
  - ADR-044 makes the row `logged` for a manager and for the administrator. A line in the owner's History ("Elif Demir looked at Hopper's changes to listener.go") is written by the slice that brings a second person (P1).
  - Until then no relation other than the owner's can reach the route.
- **Not shown:**
  - a file the session's model did not count (a change made by a command), because the list has no row for it;
  - a file outside the agent's repository, which is in no pull request: the page says so and reads nothing;
  - work that is not published, and changes after the last push. That is way A, a later task.
- **Residual.** The lines are GitHub's answer about the person's own repository, read with a token the Bridge already uses for the same pull request. Nothing new is reached. An agent can write a hostile diff, and the tests use one: markup, terminal escapes, direction and zero-width characters, a line of 3,000 characters, a key across lines, and a file name with a line break.

## 4. Tests

- `internal/publish/lines_test.go`: the three calls and nothing else, and the path in no URL. Also:
  - no request, another agent, workspace, repository or id, or a path of a bad shape: no call;
  - a head that moved before or during the read, or a closed pull request;
  - no patch, a NUL, a file not in the pull request, a name with a line break;
  - the cut at a line within 256 KiB;
  - a next page, a 500, a bad answer, a 401, no token;
  - no logger.
- `internal/dashboard/changedlines_test.go`:
  - the tab links each file only where a request waits, and reads nothing;
  - the hostile diff is cleaned, redacted per line, cut and escaped;
  - each word has its sentence;
  - a file outside the repository;
  - the route takes only a place in the list.
- `internal/console/projects_agent_gate_test.go`: the gate's closed shape, and no query.

## 5. Way A: the agent's own copy, read inside its container (CHANGED-LINES-2, task #2573)

For work that is not published. **The same route, page, caps and cleaning as sections 2 and 3.**

**Which reader.**
- Where a request to merge waits for the agent, the page reads GitHub (way B), because those are the lines Merge brings.
- Elsewhere, when the Bridge has the docker provider, it reads the agent's own copy. The page then says "In the agent's own copy as it is now, not published; against commit `0123456`, where its work began". It never says "As pushed", and it offers no Merge.

**Inside the container, never on the host** (`internal/workspace/docker/lines.go`).
- Every call is a fixed argv run by exec in the workspace's own container, as its user, in the agent's directory (`/work` or `/work/<agent>`). Standard error is never read and there is no standard input.
- **A workspace that is not running is never started for a read.** The page says "The workspace is stopped. Start it to see the lines; opening a file never starts it." The provider inspects the container and stops there; no start call and no exec is made.

**The calls.** The Bridge waits at most 5 s for each, reads at most 256 KiB of output (cut at a line) and 4 KiB of the small answers. These bound the Bridge's wait, **not the process in the container**: whether Docker ends an exec's process when the Bridge closes the connection is not verified (FIX-2584 P3-2).
1. `git merge-base HEAD refs/remotes/origin/HEAD`: where the work began. The seed's clone keeps `origin/HEAD` at the commit the agent's branch was made at.
2. `git diff --no-ext-diff --no-textconv --no-color --no-renames --submodule=short <base> -- :(literal)<path>`: the working tree against that commit, so committed and uncommitted work both show.
3. Only when the diff is empty, `git ls-files -z -t --cached --others -- :(literal)<path>`. It says whether git tracks the file (no change) or lists it as untracked. A path it lists as neither is refused with the copy's "could not be read" words: a path through a link in a directory part (git never goes into a link), and a missing path (FIX-2584 P2-1).
4. Only for a file `ls-files` lists as untracked, exactly that path, `git diff --no-index --no-ext-diff --no-textconv --no-color -- /dev/null <path>`: the new file, all of it added.

**What a hostile repository cannot make git do.**
- Every call overrides on the command line:
  - `core.fsmonitor=false`;
  - `core.hooksPath=/dev/null`;
  - `diff.external=`;
  - `core.pager=cat` (with `--no-pager`);
  - `color.ui=false`;
  - `core.attributesFile=/dev/null`;
  - `diff.noprefix=false`, `diff.mnemonicPrefix=false`, `diff.relative=false`;
  - `core.quotePath=true`;
  - `diff.orderFile=/dev/null`;
  - `core.untrackedCache=false`.
- The environment is closed:
  - `GIT_CONFIG_NOSYSTEM=1` and `GIT_CONFIG_GLOBAL=/dev/null`;
  - `GIT_TERMINAL_PROMPT=0`;
  - `GIT_OPTIONAL_LOCKS=0`: no index write;
  - `GIT_ATTR_SOURCE=` the empty tree (git 2.42 and newer): the tree's `.gitattributes` names no textconv, no diff driver and no filter.
- The path is a literal pathspec after `--`: no glob and no magic. A path with a `.` or `..` part, a leading `/`, a NUL or a line break is refused before any call.
- A link is shown as a link (its target as text), never what it points to.

**What remains.**
- `.git/info/attributes` is still read, and so a filter named there with a program in the agent's `.git/config` would run when git compares a file whose stat data is stale (FIX-2814, A's P2-1 in #2827: in `diff-index -p`, in the list's `status` and `diff-index --numstat`, and in WORK-STATE's `status`). It is closed: every read first asks the config, with `git config -z --name-only --get-regexp '^filter\..*\.(clean|smudge|process)$'` (which runs no filter), for the NAMES of the filters, and every call of the read then carries `-c filter.<name>.<clean|smudge|process>=` for each (empty: no program). More than 16 keys, or a name that cannot be given on a command line (an `=`, a control character), and the read is not made: it says `lines_unavailable` (the work read answers nothing). The test `TestAgentLinesDoesNotRunAFilterOfTheAgentsOwnConfig` (and the list's and the work read's) pins that no program runs; it was the residual `TestAgentLinesResidualAFilterOfTheAgentsOwnInfoAttributesRuns` (FIX-2584 P3-1). What can still run is a program of a git older than 2.42 with a tree's own attributes; the Bridge stops waiting after 5 s and 256 KiB, but such a program may go on running in the container, under the container's own limits (P3-2).
- `core.bigFileThreshold` is fixed at git's default, 512m, on the command line. The agent's config can neither make every file look binary nor make git read a very large file whole (FIX-2584 P3-4).
- The untracked check and the `--no-index` read are two calls. An agent that swaps a directory for a link between them could still have its own file read. That is a file it can already read, shown on its own person's screen.
- The lines are what the agent's copy says, not proof of what a merge would bring: that is way B.
- A file the session model did not count still has no row.
- An image without git gives "The workspace's image has no git". `origin/HEAD` missing gives "Cirak cannot find the commit this agent's work began from".

**Who.** The same row, `see: changes`. The Bridge reads only a workspace whose record is bound to the asking project, with an id of its shape.

**Tests.** `internal/workspace/docker/lines_test.go` runs the **real git**, with the exact argv and environment the provider sends, through the fake daemon, on a hostile repository:
- what the repository names:
  - fsmonitor, hooks, external diff, a textconv and a diff driver command;
  - a pager, difftool, colour, noprefix and relative settings;
  - filters in `.gitattributes` and in the attributes file;
  - a link to `/etc/passwd`;
  - markup, terminal escapes and direction characters in the content;
- a **control**: a plain `git diff` on the same repository runs its fsmonitor, its diff driver command and its filter. The test therefore has teeth: dropping the fsmonitor override, the attribute source or the attributes file override each makes it fail;
- a binary file, a file without a change, a missing file, a glob in a name;
- no `origin/HEAD`, no git, the cut;
- the index untouched;
- a stopped workspace never started.

`internal/dashboard/changedlines_test.go` and `cmd/cirak/changedlines_test.go` cover the page and the project check.
