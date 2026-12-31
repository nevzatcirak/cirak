# Publishing an agent's branch

For the person who turns publishing on. What it does: an agent's commits in a **stopped** workspace go to the project's own GitHub repository as a branch the Bridge names itself
(`feat/cirak-<workspace>` for a workspace's only agent, `feat/cirak-<workspace>-<agent>` for one of several; the type can be `fix`, `docs`, `refactor`, `test`, `perf` or `chore` too; branches published before keep `cirak/<workspace>/<agent>`), and Chat may ask for a **draft pull request** for it. Never `main`, never by force, and **Cirak never merges**. The Bridge cannot check what this page asks you to do at GitHub; each step says so.

## 0. What the token can do, said plainly

The token is **your own account's** (a fine-grained token of ONE repository). GitHub cannot tell the token from you, so **whatever you may do in that repository, whoever holds the token may do**
within the permissions you give it. **Contents: write**, which the Bridge needs to push a branch, also lets the holder **create or move tags, create releases, push any other branch, and merge a
pull request** where no approval by another person is required. Cirak itself calls none of that; the token file is the risk, and the rulesets below narrow it:

| The ruleset | Stops the token from | Cannot stop |
|---|---|---|
| on `main` (section 1b) | pushing to or deleting `main`; merging without the checks that must pass | merging a pull request when **no other person** is required to approve (you cannot approve your own pull request, so with a second reviewer it does stop; alone it does not) |
| on tags (1c) | creating, moving or deleting a tag | you tagging a release: switch the ruleset to Disabled for that minute |
| on release branches (1d) | pushing to a branch that publishes or deploys | |

A rule with a **bypass list** lets the token through when you are on it: keep every bypass list **empty**.

## 1. At GitHub

**a. The token.** Settings, Developer settings, Personal access tokens, **Fine-grained tokens**, Generate new token.

| Field | Enter |
|---|---|
| Resource owner | the account or organisation that owns the repository (an organisation may have to allow fine-grained tokens, and may have to **approve** this one before it works) |
| Expiration | a custom date, **90 days or less**; the console asks for the same date and warns 14 days before |
| Repository access | **Only select repositories**: exactly **one**, the project's |
| Repository permissions | **Contents: Read and write**, **Pull requests: Read and write**; Metadata: Read-only is added by GitHub. **Nothing else, in particular not Workflows.** |

Copy the token once (`github_pat_...`). A classic token (`ghp_...`) reaches every repository of its owner: the console refuses it. The Bridge cannot see the token's scope or permissions, only the shape of the value and the date you type.

**b. Ruleset on `main`.** Settings, Rules, Rulesets, New ruleset, New branch ruleset: name `protect-main`, **Enforcement: Active**, **Bypass list: empty**, Target: default branch. Tick **Restrict deletions**, **Block force pushes**, **Require a pull request before merging** (1 approval if somebody else reviews) and **Require status checks to pass** with your CI's checks. Check it with the token: `git push origin HEAD:main` must be refused, and `PUT /repos/<owner>/<repo>/pulls/<n>/merge` on a test pull request that has no approval must be refused too (that is what proves the second reviewer).

**c. Ruleset on tags.** New tag ruleset, name `protect-tags`, Active, bypass empty, Target: all tags (`~ALL`) or `v*`; tick **Restrict creations**, **Restrict updates**, **Restrict deletions**.

**d. Ruleset on release branches.** New branch ruleset, `protect-release`, Active, bypass empty, Target: include by pattern each branch that publishes or deploys (`release/**`, `gh-pages`); tick **Restrict creations**, **Restrict updates**, **Restrict deletions**. If you instead target **all branches**, add the exclusions `feat/cirak-*`, `fix/cirak-*`, `docs/cirak-*`, `refactor/cirak-*`, `test/cirak-*`, `perf/cirak-*` and `chore/cirak-*` (the Bridge's branches now), and **`cirak/**`** while branches published before it live. Do not use `*/` as a shortcut: it would also exclude `release/cirak-x` from this ruleset.

**e. CI.** A pushed branch runs your CI **before a person has read it**. If workflows use secrets, put them in an **Environment** with **Required reviewers**. The Bridge never publishes a change of `.github/` or a CODEOWNERS file.

**Plans.** Rulesets and environments with required reviewers may need a paid plan for a **private** repository (GitHub's own pages say which; on GitHub Free they are for public repositories). If you cannot make these rules, do not turn publishing on for that repository. The Bridge cannot see whether a ruleset exists.

## 2. On the host and in the console

On the host, as the user that runs Cirak:

1. **The helper git runs** (mode 0700, yours):
   ```sh
   #!/bin/sh
   [ "$1" = get ] || exit 0
   cat >/dev/null
   [ -s /path/to/publish-token ] || exit 0
   printf 'username=x-access-token\npassword=%s\n' "$(cat /path/to/publish-token)"
   ```
2. **The configuration:** `publish.enabled = 1`, `publish.credential_file = /path/to/publish-token` (**not** `projects.credential_file`; the file need not exist yet, but **its directory must exist, be the service user's and not writable by others**: the form writes a temporary file there and renames it; `cirak doctor` says if not), `publish.credential_helper = /path/to/helper`, a lifecycle root with the mode `publish` on `projects.clone_root`, and `publish.accept_same_user = 1` **if a harness with a shell (Claude in `single_user` mode, any OpenCode) runs as the Bridge's own user** (`cirak doctor` says which). Restart the Bridge. It starts with no token yet; publishing says "not set up yet".

In the console, **Projects**:

3. **The Publishing card: the token.** Paste the token, give its expiry (`YYYY-MM-DD`, after today, within a year), **Save the token**. It is written to the file (mode 0600), never shown again, in no log. **Remove the token** deletes the file; the Bridge still starts, and publishing is "not set up yet" until you save one.
4. **Switch publishing on.** Where a harness shares the Bridge's user the page asks two things in words; tick **both** only if true: the token is a fine-grained token of **one** repository; `main` is protected by a ruleset.
5. **A project's page: Switch publishing on for this project.** Both switches are off until you do. A **private** repository needs nothing more (the Bridge asks GitHub, with the token, whether it is private); a **public** one, or one the Bridge could not read, needs the project's **public yes**.

**Check before you restart.** `cirak config check` runs the same rules the start does, so a configuration the Bridge would refuse is refused there first (a host script that swaps a configuration in only when `config check` passes then never swaps it in; check what yours does with a warning, exit 1): a lifecycle root without the mode `publish`, a missing credential file or helper, `publish.accept_same_user` missing where a harness shares the Bridge's user, a helper that others may write, the projects' own token file named as the publishing one, a bad `max_open_pull_requests`, and a `workspace.provider` that is not `docker` or a read-only process (no workspace runtime). It prints `ok`, a warning or `REFUSED` with the start's own sentence. The token file is the console's to write and never stops the Bridge, so a missing token is the normal state of a first setup and is an **ok** line (exit 0); a token file the Bridge will not use (a mode others can read, a link), an expired token and an unreadable switches file are **warnings**. A token that sat in a file others could read must be treated as leaked: revoke it at GitHub and save a new one. Nothing of the token is read or printed.

## 3. Try it once

1. In a **new** workspace of the project (not `main` made before agents could share one: that one is "layout 1", see below), let an agent commit a harmless file and **stop the workspace**.
2. In Chat: `publish_branch` with a `pull_request` title and body (`create_session{project}` tells `can_publish` first).
3. At GitHub: the branch `feat/cirak-<workspace>` (or `<type>/cirak-<workspace>-<agent>`) and a **draft** pull request. Commit again and publish again: the **same** branch moves on, the **same** pull request is found.
4. The project's page lists the publishes. **Forget this branch** makes the Bridge stop calling it its own; the branch at GitHub stays. Delete the test branch and close the pull request yourself.

## 4. What you see when something is wrong

| You get | It means, and what to do |
|---|---|
| `publish_no_credential`: "publishing is not set up yet ..." | no token, an empty file, or a file the Bridge will not use (a mode others can read, another owner, a link, a directory): the card and `cirak doctor` say which; save the token in the card, or for a link or a directory remove it on the host first. **None of these stops the Bridge from starting.** |
| `publish_credential_rejected`: "GitHub did not accept the publish token (wrong, revoked or expired) ..." | make a new token (section 1a) and save it |
| `publish_token_scope`: "GitHub does not let the publish token see this repository ..." | the token is for another repository, or the organisation has not approved it: check section 1a at GitHub |
| `publish_pr_refused`: "GitHub refused to open the pull request ..." | the token lacks **Pull requests: Read and write** (or the branch cannot be compared with the default branch): check the token's permissions |
| `publish_unreachable`: "GitHub could not be reached" | the network (the token is fine, GitHub answered a call with it) |
| `publish_public_repository` | the repository is public (or the Bridge could not read it): tick the project's public yes, or do not publish there |
| `publish_workspace_running`: "this workspace is running and could not be paused ..." | the Bridge pauses a running workspace for the seconds it reads the bundle and the answer says `workspace_paused_ms`; this word comes only when the daemon would not pause it (a rootless daemon without cgroup v2, or another publication holds the pause): stop it in the console (its work is kept) and publish again |
| (log) `workspace_unfreeze outcome=failed` | the daemon refused 150 unpauses (about five minutes) of a workspace the Bridge had paused for a bundle; the hold is dropped and the container may still be paused. Run `docker unpause cirak-ws-<id>` as the service user, or restart the Bridge: at its start it unpauses every paused workspace container that carries **its own** `cirak.bridge` label, **including one you paused by hand with `docker pause`** (FREEZE-60). |
| `publish_layout_old`: "... layout 1 ..." | a workspace made before agents could share one (your project's `main`, if old) cannot publish: make a new workspace and work there, or push by hand |
| `publish_workspace_gone`: "this workspace was removed ..." | nothing of it to publish; the branch it published stays at GitHub |
| `publish_workflow_change` / `publish_codeowners_change` | the branch changes `.github/` or a CODEOWNERS file: push that by hand |
| `publish_busy`: "this project is being published or removed; try again" | another publication or a removal is in progress: try again in a minute |
| `publish_remote_changed` | GitHub refused the push (a ruleset, **a token without Contents: Read and write**, a branch of yours called exactly `feat`) or the branch moved; nothing was forced |
| `publish_type_changed` | the branch is published under another type: leave `type` out, or give the one it has |
| `publish_name_clash` | the name that follows from this workspace and agent is another one's (`x-y` with `z`, and `x` with `y-z`): rename one |

For developers: the design and the exact words of every answer are listed in [docs/internal/PUBLISHING.md](../internal/PUBLISHING.md).

## Branch names and your rulesets

The Bridge's branches are `<type>/cirak-<workspace>[-<agent>]` now; those published before keep `cirak/<workspace>/<agent>`. **What to check at GitHub:** a ruleset, a branch protection pattern or a CI trigger that names `cirak/**` does not match the new ones. Add the seven exact patterns beside it, `feat/cirak-*`, `fix/cirak-*`, `docs/cirak-*`, `refactor/cirak-*`, `test/cirak-*`, `perf/cirak-*` and `chore/cirak-*`, and keep `cirak/**` while old branches live. A pattern that starts with a star and a slash would also cover branches of yours such as `release/cirak-x`, so the runbook does not use one. **The Bridge never touches a branch it did not make:** it knows its own by its record, not by the name, so a branch of yours called `feat/cirak-something` is not the Bridge's unless the record lists it. A branch of yours with the same name as the one it would make is refused (`publish_name_taken`) and nothing moves. After `cirak publish forget` the branch stays at GitHub, and a freed short name is then refused (`publish_name_taken`) to the other agent until a person deletes that branch. A branch called exactly `feat` (or `fix`, ...) on the remote blocks every `feat/...`: GitHub refuses the push (`publish_remote_changed`); rename it. **A type does not change** for a branch that is published (`publish_type_changed`): leave `type` out, or give the one it has. Two workspaces and agents whose names join into the same words (`x-y` and `z`, `x` and `y-z`) are `publish_name_clash`: rename one.
