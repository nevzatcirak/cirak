# Publishing an agent's branch: the maintainer's steps (ADR-022 A3, rc.25)

This is the short page for the person who turns publishing on. What it does: an agent's commits in a **stopped** workspace go to the project's own GitHub repository as a branch the Bridge names itself
(`cirak/<workspace>/<agent>`), and Chat may ask for a **draft pull request** for it. Never `main`, never by force, and **the merge stays yours**. The record of the design is
`docs/adr/ADR-022-A3-publishing-an-agents-branch.md` (PROPOSED); the keys are in `docs/CONTRACTS.md`. The Bridge cannot check most of what this page asks you to do at GitHub; each step says so.

## 1. Make the token at GitHub (fine-grained, one repository)

GitHub, your account, **Settings, Developer settings, Personal access tokens, Fine-grained tokens, Generate new token**.

| Field | Enter |
|---|---|
| Token name | `cirak-publish-<repository>` (any name you will recognise) |
| Resource owner | the account or organisation that owns the repository (an organisation may need to allow fine-grained tokens first) |
| Expiration | **a custom date, 90 days or less.** The console asks for the same date. Nothing happens at the date except that GitHub refuses the token; the console and `cirak doctor` warn 14 days before. |
| Repository access | **Only select repositories**, and choose **exactly one**: the project's repository. Never "All repositories" and never "Public repositories". |
| Repository permissions | **Contents: Read and write** (to push the branch) and **Pull requests: Read and write** (to open and find the draft pull request). **Metadata: Read-only** is added by GitHub. |
| Everything else | **No access.** In particular **not Workflows** (the Bridge never publishes a change of `.github/`), not Administration, not Actions, not Secrets, not Environments. |
| Account permissions | none |

Copy the token once (`github_pat_...`). A **classic** token (`ghp_...`) reaches every repository of its owner: the console refuses it and so should you.

What the Bridge cannot verify: that the token is of one repository, that it has only these permissions, and when it really expires. It sees the shape of the value and the date you type.

## 2. The ruleset on `main`, step by step

A token that can write branches can write **every** branch of its repository, not only `cirak/...`; the ruleset is what keeps `main` out of its reach. Do it before the first publication.

1. The repository, **Settings, Rules, Rulesets, New ruleset, New branch ruleset**.
2. **Ruleset name:** `protect-main`. **Enforcement status:** **Active** (not Evaluate, not Disabled).
3. **Bypass list:** leave it **empty**. Do not add yourself, the repository role Admin, or the token's owner: a token acts as its owner, and a bypass would let it through.
4. **Target branches, Add target, Include default branch** (or **Include by pattern** `main`).
5. **Branch rules**, tick: **Restrict deletions**, **Block force pushes**, **Require a pull request before merging** (required approvals: 1 if somebody else reviews, else 0; **Allow merge methods** as you like), and, if the repository has CI that decides, **Require status checks to pass** with its checks.
6. Do **not** tick "Restrict creations" or "Restrict updates" on branches other than `main`: the Bridge creates `cirak/...` branches.
7. **Create.** Then check it: with the token, `git push origin HEAD:main` from any clone must be refused by GitHub. (The Bridge never tries; this is your check, not its.)

What the Bridge cannot verify: that this ruleset exists and is active.

**CI on a published branch (D152).** A branch pushed by the Bridge runs the repository's CI **before a person has read it**. If the workflows use secrets, put those secrets in an **Environment** (Settings, Environments) with **Required reviewers**, and have the jobs name that environment: GitHub then waits for you. Do this first. Workflow files themselves are never published by the Bridge.

**A public repository** needs its own explicit yes in the console (step 3): anything pushed is read by everybody at once, and its CI may run for forks too.

## 3. What to enter where

On the host, as the user that runs Cirak (once):

1. **An empty token file of mode 0600** (the console's form can only *replace* it; a Bridge with `publish.enabled` and no file does not start):
   `install -m 600 /dev/null /path/to/publish-token`
2. **The helper git runs** (mode 0700, yours; it prints nothing else and logs nothing):
   ```sh
   #!/bin/sh
   [ "$1" = get ] || exit 0
   cat >/dev/null
   printf 'username=x-access-token\npassword=%s\n' "$(cat /path/to/publish-token)"
   ```
3. **The configuration** (`docs/CONTRACTS.md` has the table): `publish.enabled = 1`, `publish.credential_file = /path/to/publish-token` (not `projects.credential_file`), `publish.credential_helper = /path/to/helper`, a lifecycle root with the mode `publish` on `projects.clone_root`, and **`publish.accept_same_user = 1` if a harness with a shell (Claude in `single_user` mode, any OpenCode) runs as the Bridge's own user.** `cirak doctor` says which holds. Restart the Bridge.

In the console, **Projects**:

4. **Publishing card (the list page): the token form.** Paste the token, give its expiry date (`YYYY-MM-DD`, after today, within a year), **Save the token**. The value is written to the file, is never shown again, and is in no log. **Remove the token** empties the use of it.
5. **The operator's switch: Switch publishing on.** Where a harness shares the Bridge's user the page asks two things in words, and you tick **both** only if they are true: the token is a fine-grained token of **one** repository; `main` is protected by a ruleset. The Bridge cannot verify either.
6. **A project's page: Switch publishing on for this project.** Both switches are off until you do this. **Tick the public yes** for the project: until the Bridge can read a repository's visibility every repository counts as "may be public", private ones too.

Switching off is one click each, with no statement.

## 4. Try it once

1. In a **new** workspace of the project (layout 2, the one with agents), let an agent commit a harmless file, and **stop the workspace** (the helper reads a tree that must not change under it; a running one answers `publish_busy`).
2. In Chat: `publish_branch` for the project, the workspace and the agent, with a `pull_request` title and body. `create_session{project}` tells `can_publish` first.
3. At GitHub: the branch `cirak/<workspace>/<agent>` exists, and a **draft** pull request from it to the default branch. Look at what CI did with it.
4. Commit again and publish again: the **same** branch moves on and the **same** pull request is found, none is made twice. A change of `.github/` or a `CODEOWNERS` file is refused (`publish_protected` or `publish_workflow_change`) and nothing is pushed.
5. The project's page lists the last publishes. **Forget this branch** (or `cirak publish forget <project> <workspace> <agent>`, run when nothing is publishing) makes the Bridge stop calling it its own; **the branch at GitHub stays**, and a new publication under that name is refused until you delete it there.
6. When done: delete the test branch at GitHub, merge or close the draft pull request yourself.

If something refuses, the answer carries a word (`publish_off`, `publish_project_off`, `publish_public_repository`, `publish_no_credential`, `publish_busy`, `publish_not_found`, ...) and a sentence; the words are in `docs/CONTRACTS.md`. The findings of the end-to-end case (WALK-25) that a person is likely to meet are in the next section.

## 5. Where the parts do not fit yet (found by the end-to-end case, WALK-25)

The case ran in real Docker with a local bare repository and a fake GitHub (CI, task #2184). Everything in sections 3 and 4 worked as written; these are the places a person will notice, with the sentence they get. None was changed by the case; they are listed in the report as follow-ups.

| You do | You get | What it means |
|---|---|---|
| Start with `publish.enabled` before the token file exists | the Bridge does not start: `publish: projects.credential_file cannot be inspected` | The file is **`publish.credential_file`**, not `projects.credential_file` (the message names the wrong key). Make the empty file first (section 3, step 1); the form can only replace it. |
| Turn the project's switch on | `publish_public_repository`: "this repository is public, or the Bridge cannot tell whether it is; the project's switch must say yes to publishing there" | Until the Bridge can read the repository's visibility, **every** repository counts as "cannot tell", a private one too. Tick the yes. |
| Publish from a workspace that is **running** | `publish_busy`: "this project is being published or removed; try again" | Trying again does not help: **stop the workspace first** (the bundle is made from a stopped tree). The sentence does not say so. |
| Publish from a workspace made **before layout 2** (the old shape, one agent, `/work` is the repository) | `publish_not_found`: "this project, workspace or agent does not exist" | It exists; it has no per-agent checkout the bundle can read. Make a new workspace and publish from there. |
| Publish a branch that changes a `CODEOWNERS` file | `publish_workflow_change`: "this branch changes the repository's CI workflows ..." | Refused correctly (the whole of `.github/` and the CODEOWNERS files are), but the sentence speaks of workflows. |
| Publish from a workspace that was **removed** | `publish_no_commits`: "nothing new on the agent's branch" | It does not say the workspace is gone. The branch at GitHub is still there, and so is the record until you **Forget this branch**. |
