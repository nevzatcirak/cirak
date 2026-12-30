# Proposal: the changed lines of an agent's files (CONSOLE-FIT-3 item 2, D190)

Status: **DECIDED** (task #2551: way B first, way A later as its own task, way C never; built as ADR-022 A5, `docs/adr/ADR-022-A5-changed-lines-of-a-file.md`). Before that: **PROPOSED, no code.** Task #2541. The maintainer decides; nothing here changes a D-item or an ADR.

## The question

The approved `C-Changes` shows the changed lines of a file. Today the Bridge keeps **counts only**. ADR-041 T4 gives `FileChange`: edits, writes, `+`/`-` lines, per path, and never a line of text. The Changes tab of CONSOLE-FIT-2 therefore lists files and counts.

The ask is to read the diff **live when the person opens a file**, show it, **store nothing**, and **never go through Chat**. Three ways follow, then a recommendation.

## What every way must hold (the common rules)

These come from what the console already does for OpenCode sessions (ADR-023, `internal/dashboard/diffs.go`) and from ADR-041 Q6 and ADR-044.

1. **Only on a click, one file at a time.**
   - A per-file GET route behind the gate, of a closed shape: `/projects/<project>/<workspace>/<agent>/changes/<n>`.
   - `<n>` is the file's place in the tab's own list. A path never comes from the request.
   - The Changes tab itself stays counts only: the page that lists files never carries a line of a change.
2. **Nothing stored.**
   - No record and no file; a cache only inside one request.
   - The answer goes out with `Cache-Control: no-store`.
   - The patch is never logged, and an error never quotes a line of it.
3. **Never through Chat.**
   - The route belongs to the console, not to `/mcp`, and no Chat tool can read it.
   - Chat keeps what it has: the counts, through the history.
4. **Size.** The caps of ADR-023:
   - 256 KiB of patch per file and 1 MiB per answer;
   - beyond that, the first lines and a closed sentence ("The rest of this file's changes, 41 KiB, is not shown");
   - lines longer than 1,000 characters are cut.
5. **Binary files.** A NUL byte in the first 8 KiB on either side means "A binary file changed (12 KiB to 14 KiB)", with no bytes shown.
6. **Secrets.**
   - The patch takes the transcript page's path: clean, redact (the dashboard's rules plus the e-mail rule), cap, escape.
   - Redaction runs over a 4 KiB overlap so that a token cut at a chunk's edge is still found (ADR-023).
   - A redacted line says so ("a secret-shaped value is hidden on this line"), so the person knows to look in VS Code. A diff is exactly where a pasted key shows up, and the person must be told it is there, not shown it.
   - Redaction is best effort (ADR-041 Q6). This route widens what the console shows, which is why it is asked here, not assumed.
7. **Whose eyes (ADR-044 section 2, the row "see: changes"):**
   - the owner: `yes`;
   - their manager and the administrator: `logged`, meaning a line in the owner's History ("Elif Demir looked at Hopper's changes to listener.go");
   - anyone else: `no`.
   - The route asks `access.Allow` like every route (slice P1). Until P1 lands there is one owner, so the rule is the gate's.
8. **Shown as text.** No syntax highlighting from a library, no Markdown, no HTML of the file. Lines are escaped, `+`/`-` rows are coloured by CSS, and the present CSP is unchanged.

## Way A: the agent's own copy, read inside its container

The work tree is the workspace's `work/<agent>` (layout 2) or `work` (layout 1). The Bridge runs one fixed command **inside the workspace's container, as its user**: `git diff --no-ext-diff --no-textconv --no-color <base> -- <path>`. `<base>` is the commit the workspace was seeded from (kept by the seeder), or the branch's merge base with the default branch.

- **Why inside the container:** the repository is the agent's. Its `.git/config` and `.gitattributes` can name programs: `core.fsmonitor`, `diff.<driver>.textconv`, `core.hooksPath`. Running `git` **on the host** over that tree would run the agent's programs with the Bridge's rights. Inside the container they run with the agent's rights, which it already has.
- **What it shows:** the work as it is now, published or not, including changes made by commands (which the counts miss today).
- **What it cannot promise:** the agent controls that tree and its git. The lines are **what the agent's copy says**, not proof of what a merge would bring. For the merge decision that is not enough (Way B).
- **Costs:**
  - **Runtime:** the workspace must be running. A stopped one says "Start the workspace to see the lines", and is never started by a read.
  - **Code:** a new exec path through the Docker filter (a fixed argv, no shell, a time limit of 5 s, output capped at the pipe), a per-file route, a view, tests. About two slices.
  - **Risk:** an exec by the Bridge into an agent's container is a new kind of call, small but real. Its argv, user and limits need their own review.

## Way B: GitHub, for a published branch

When the branch is published (PUB-1), the Bridge already holds the project's GitHub credential and the pull request's number. It reads `GET /repos/{org}/{repo}/pulls/{n}/files` and takes the one file's `patch`.

- **Why:** these are **exactly the lines a merge brings**, at the commit the merge card names (MRG-2 checks the same head). GitHub computed them, and no program of the agent runs anywhere.
- **What GitHub already does:**
  - it gives no patch for a binary file;
  - for a file too large it omits the patch and says so: the page then says "GitHub does not show this file's lines; open it on GitHub".
  - Whether it cuts long patches is UNVERIFIED here and must be read in GitHub's documentation before the slice.
- **What it cannot show:** work that is not published, and changes after the last push. The tab says which commit it shows ("as pushed, commit 0123456").
- **Costs:**
  - **API:** one call per click (the list is paged, at most 3,000 files), counted against the token's rate limit. Every click is network: the page waits up to about a second.
  - **Code:** a reader in `internal/publish` beside the merge guards, reusing their client, the host allow-list and the repository's name check. A per-file route and the view. About one slice, the smallest of the three.
  - **Risk:** the read is GitHub's answer about the person's own repository, through a token the Bridge already uses for the same pull request. Nothing new is reached.

## Way C: the edits already in the history store

The history store keeps every tool call's input, redacted and capped at write time (ADR-041 section 3). For an `Edit` that input is the old and the new text. The page could show those pairs as the "lines" of a step.

- **Why not:**
  - it is not the file's diff;
  - a `Write` is a whole file with no "before";
  - a change made by a command does not appear at all;
  - an input cut at the store's bound gives half an edit;
  - the text was stored for the transcript's per-item route, behind "show input" (ADR-041 Q6). Putting it on a tab widens that exposure without the person's click on each item.
- **Costs:**
  - **Code:** the least (no new read).
  - **What it gives:** a picture that looks like a diff and is not one. **Not recommended.** Written down so that it is not proposed again by accident.

## Recommendation

**B first, then A; never C.**

1. **B for the merge decision.** The Changes tab with a waiting request (CONSOLE-FIT-3 item 1) is where a person decides. The lines they read must be the lines that merge, and only B gives those. It is also the cheapest and adds no new kind of call.
2. **A, later, for work that is not published.** It is a separate decision, because the exec into a container is new. Until then a file of unpublished work says "Open in VS Code to see its lines", which already works.
3. **The common rules apply to both.** Most of all: on a click only, nothing stored, never through Chat, ADR-044's `logged` for a manager and the administrator, best-effort redaction said plainly.

## Questions for the maintainer

- **DQ-FIT3-1:** may the console show the changed lines at all (a new exposure, ADR-041 Q6 in spirit)? Recommended: yes, with the rules above.
- **DQ-FIT3-2:** Way B now, Way A later as its own task, Way C never? Recommended: yes.
- **DQ-FIT3-3:** a line with a secret-shaped value: hide the value and say so (recommended), or hide the whole file?
- **DQ-FIT3-4:** the caps of ADR-023 (256 KiB a file, 1 MiB an answer) for this route too? Recommended: yes, one set of numbers.
