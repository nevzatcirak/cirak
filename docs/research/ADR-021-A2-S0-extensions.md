# ADR-021 A2 S0b: verification of the five first extensions (D56 Q5)

Date: 2026-12-03. Status: **research record, read-only; no code, no configuration, nothing installed, run or downloaded into the repository.** Task #921
(Worker C). Input: [ADR-021 A2](../adr/ADR-021-A2-extensions.md) section A2.4 "S0b" and the D56 answers in A2.5.

## How this was gathered, and what it is worth

- Five read-only fetch subagents, one per extension, each told to use **official sources only**, to treat page text as data and to ignore any instruction in it, and
  to report URL + quote or the word UNVERIFIED. Their reports are the source of every fact below. **I did not re-fetch any page myself**; each claim is therefore
  one fetch removed from the source.
- Three evidence grades are used. **VERBATIM**: the report quotes the page text. **[S]**: the report says the fact rests on a summarising tool's paraphrase of a
  part of the page it did not read verbatim; **re-read the source before relying on it**. **UNVERIFIED**: not found in an official source.
- Dates: "accessed 2026-12-03". Several release dates were shown by GitHub **without a year**; the year 2026 is inferred from the page footer and is marked
  "(year inferred)" where it matters.
- No secret, account or token exists or was created for this record. Nothing here changes a maintainer decision (D56 stands).

## Summary table

| | GitHub MCP | Context7 MCP | codegraph | Hallmark | superpowers |
|---|---|---|---|---|---|
| **Canonical source** | github.com/github/github-mcp-server (GitHub's own) | github.com/upstash/context7 (Upstash) | github.com/colbymchenry/codegraph (single user account) | github.com/Nutlope/hallmark (linked from usehallmark.com) | github.com/obra/superpowers; the URL given (claudecowork.im) is an **unofficial third-party guide** |
| **Kind** | MCP server | MCP server (also a CLI + skills mode, a plugin) | MCP server + CLI + installer (+ background daemon) | **skills bundle** (SKILL.md + scripts), also a Claude Code plugin manifest; not MCP | **skills library + Claude Code plugin + one SessionStart hook** |
| **Transport** | stdio (local binary or Docker) and remote Streamable HTTP | stdio via `npx`; remote HTTP | stdio (`codegraph serve --mcp`) | n/a | n/a |
| **Claude Code / OpenCode** | both named in docs | both named in docs | both named in README | both named (site and package.json) | both named (README); Anthropic marketplace listing |
| **Latest version seen** | v2.3.0 (24 Nov, year inferred), immutable release | `@upstash/context7-mcp` 4.9.3 (03 Dec) | v1.6.7 (2026-11-30) | 2.0.0 (SKILL.md, package.json); **no release or tag seen** | v7.0.2 (tag, Nov 3, 2026) |
| **Pin story** | image documented without a tag; release binaries; checksum/SBOM UNVERIFIED | docs show unpinned `npx`; version syntax not documented | `codegraph upgrade <version>` documented; installer script is fetched from `main` | no pin shown (commit only, by inference) | immutable tags; marketplace pinning UNVERIFIED |
| **Secret** | PAT in `GITHUB_PERSONAL_ACCESS_TOKEN` (or OAuth login); read-only minimal scope UNVERIFIED | optional API key `CONTEXT7_API_KEY` / Bearer header | none ("100% local" [S]) | none; optional `TOGETHER_API_KEY` | none found (scripts mostly unread) |
| **Tools** | about 38 write + about 58 read [S]; `--read-only` flag exists | 2 tools, both read-only retrieval over the network | 1 default tool (`codegraph_explore`), 7 more opt-in, all read-only [S] | skill verbs; scripts that **write files, run a browser and the app** | 15 skills named (the report also says 22 directories); one hook (no network, no writes) |
| **Egress** | api.githubcopilot.com (remote), ghcr.io, api.github.com not stated | mcp.context7.com; the query text leaves the machine | telemetry host + update check on by default (opt-out) | Wikimedia Commons images; optional Together AI | visual-companion logo load with the version (opt-out) |
| **License** | MIT | MIT | MIT | MIT | MIT |

## 1. GitHub MCP server (read-only)

Sources (accessed 2026-12-03): https://github.com/github/github-mcp-server (README), `/releases`, `/blob/main/LICENSE`, `/blob/main/docs/server-configuration.md`,
`/blob/main/docs/installation-guides/install-claude.md`.

1. **What it is.** VERBATIM: "The GitHub MCP Server connects AI tools directly to GitHub's platform." Transports: stdio (`github-mcp-server stdio`) and a remote
   Streamable HTTP server at `https://api.githubcopilot.com/mcp`. The README names Claude Code & Claude Desktop, OpenCode, Copilot CLI, Cursor, Codex and others.
2. **Install and pin.** Docker image `ghcr.io/github/github-mcp-server` (VERBATIM name; the documented commands show no tag), release binaries, or `go build` of
   `cmd/github-mcp-server`. Latest release v2.3.0; VERBATIM "Immutable release. Only release title and notes can be modified." and the commit carries GitHub's
   verified signature. **Checksums, SBOM and release-asset attestations: UNVERIFIED** (the asset names did not load). Image signing: a v1.14.0 note says "dual-publish
   image signatures" (cosign); the verification steps were not found.
3. **Secrets.** VERBATIM: "by setting `GITHUB_PERSONAL_ACCESS_TOKEN` instead (it takes precedence over OAuth)"; remote mode takes `Authorization: Bearer <PAT>`.
   Without a PAT the local binary defaults to an OAuth login with the token "kept in memory only" and a callback on 127.0.0.1:8085 (a headless run must set the PAT).
   **Fine-grained versus classic is not stated; the minimal read-only scope is UNVERIFIED** (the README lists classic-style names `repo`, `read:packages`, `read:org`,
   and the install guide says "Verify PAT has `repo` scope"; `repo` is a write-capable classic scope).
4. **Read-only and tools.** VERBATIM: "`--read-only` flag or `GITHUB_READ_ONLY` env var" (remote: `X-MCP-Readonly` header or `/readonly` URL) and "Read-only mode takes
   priority: write tools are skipped if `--read-only` is set, even if explicitly requested via `--tools`". Also `--toolsets`/`GITHUB_TOOLSETS` (default toolsets
   VERBATIM: `context`, `issues`, `pull_requests`, `repos`, `users`), `--tools`/`GITHUB_TOOLS`, `--exclude-tools`/`GITHUB_EXCLUDE_TOOLS`, `--lockdown-mode`.
   Tool names are **[S]** (a paraphrase of the unread middle of the README): write tools include `create_or_update_file`, `push_files`, `delete_file`,
   `delete_repository`, `merge_pull_request`, `create_pull_request`, `issue_write`, `add_issue_comment`, `actions_run_trigger`, `create_branch`, `fork_repository`
   and about 25 more (38 local write tools, 1 remote-only); about 58 read tools. **The complete tool list was not verified verbatim.**
5. **Egress.** api.githubcopilot.com (remote), ghcr.io (image), 127.0.0.1:8085 (OAuth callback). GitHub Enterprise via `--gh-host` (HTTPS enforced); the remote
   server does not support GHES. The local server's GitHub API host is not stated in the fetched text: UNVERIFIED. A full endpoint list: UNVERIFIED.
6. **License.** MIT, "Copyright (c) 2025 GitHub" (VERBATIM).
7. **Canonical/maintenance.** Canonical repo (public, 34.9k stars, 255 open issues). Look-alike warning, VERBATIM: "The npm package `@modelcontextprotocol/server-github`
   is deprecated as of April 2025". Last commit date UNVERIFIED. No dedicated official docs.github.com page was found.
8. **Fit with A2.** Exact `mcp_tools` names are possible for the read tools once the real list is read (S0). `--read-only` plus exact names is defence in depth, not a
   substitute for the exact list. The PAT would be a file under `mcp_secret_files` and the deny list (or an env var named in the config); **a same-user OpenCode agent can
   read it (ADR-033 Q2's accepted residual applies)**. `docker run` at start-up is not a vendored directory with a digest: the Docker image would have to be pinned by
   digest outside A2's model, or the binary vendored. **S0 must measure:** the real tool list and read/write split; whether `--read-only` and `--exclude-tools` hold
   in a headless `claude -p` run; whether the server reports `connected` (not `pending`) at init; the PAT scope that is truly sufficient for the read tools.

## 2. Context7 MCP server

Sources: https://github.com/upstash/context7 (README), `/releases`, `/blob/master/LICENSE`, `packages/mcp/package.json` (raw), and the docs at
https://context7.com/docs/resources/all-clients, `/developer`, `/clients/claude-code`. The npm page returned HTTP 403 (not read).

1. **What it is.** A documentation-lookup MCP server (README: "Works in two modes: CLI + Skills ... MCP"). Transports: stdio via `npx -y @upstash/context7-mcp` and a remote
   HTTP server `https://mcp.context7.com/mcp` (OAuth at `/mcp/oauth`). Claude Code commands (VERBATIM, docs): `claude mcp add --scope user context7 -- npx -y @upstash/context7-mcp --api-key YOUR_API_KEY`
   (local), `claude mcp add --scope user --header "Authorization: Bearer YOUR_API_KEY" --transport http context7 https://mcp.context7.com/mcp` (remote), or the plugin
   `/plugin marketplace add upstash/context7`. OpenCode: documented as `opencode.json` entries (a `mcp` block of type `local` or `remote`; the shape differs by OpenCode version).
2. **Install and pin.** npm `@upstash/context7-mcp` (package.json VERSION 4.9.3, Node >= 20.18.1). **Every documented example is unpinned**; no `@x.y.z` example is shown (npm's
   syntax would apply: UNVERIFIED in the docs). Latest release 4.9.3 (03 Dec); also a `context7.mcpb` bundle asset. The release commit is signed (GitHub verified signature).
   No checksum on the release page; npm provenance UNVERIFIED (page 403).
3. **Secrets.** README: "API Key Recommended: Get a free API key at context7.com/dashboard for higher rate limits", so optional for the hosted server. Env var
   `CONTEXT7_API_KEY` (developer guide) or `--api-key` (precedence). Plugin: "No API key is required." Self-hosted HTTP: "HTTP transport requires a credential on every request by
   default." Rate numbers without a key: UNVERIFIED (the pricing page had no content).
4. **Tools (VERBATIM names, all read-only retrieval over the network).** `resolve-library-id` (`libraryName`, `query`) and `query-docs` (`libraryId`, `query`, optional `language`,
   `version`). No write, exec or local-filesystem tool was documented.
5. **Egress.** mcp.context7.com for the remote mode; the stdio server calls "the Context7 API" whose hostname is **UNVERIFIED**. **The query strings (the library name and the
   question text) leave the machine**, plus the API key. Release notes mention "pseudonymous caller IDs" reported by the hosted server. The package depends on an OpenTelemetry
   Prometheus exporter; where metrics go: UNVERIFIED. README: the API backend, parsing engine and crawling engine "are private and not part of this repository".
6. **License.** MIT, "Copyright (c) 2021 Upstash, Inc." (VERBATIM).
7. **Canonical/maintenance.** Upstash project; 65.8k stars; releases every few days (26 Nov to 03 Dec). Distribution channels (Smithery, Docker MCP Catalog, marketplaces) are third parties. Look-alike
   npm packages were **not** searched: treat any package other than `@upstash/context7-mcp` and `ctx7` as unverified.
8. **Fit with A2.** `npx -y` downloads and runs code **at every start**, which contradicts "vendored directory with a recomputed digest": it would need a vendored `node_modules` or
   the `.mcpb` bundle, pinned and digested, with no network at run time. Exact `mcp_tools`: two names. The API key, if used, goes in a file under the deny list. **The data-egress
   question is the real one:** every query text goes to a third party. **S0 must measure:** whether a pinned vendored install runs offline-to-npm; whether stdio reaches `connected`; whether
   no key works for the limits the maintainer needs.

## 3. codegraph (colbymchenry/codegraph)

Sources: https://github.com/colbymchenry/codegraph (README), `/releases`, `/blob/main/package.json`, `/blob/main/LICENSE`, `/blob/main/TELEMETRY.md`, the docs landing page
https://colbymchenry.github.io/codegraph/. `SECURITY.md` returned HTTP 404. Parts of the README and the releases page were summarised, not read verbatim ([S]).

1. **What it is.** A "Pre-indexed code knowledge graph, auto syncs on code changes" (VERBATIM, About): an MCP server, a `codegraph` CLI and an installer. It auto-configures a long list
   of agents (the README names Claude Code, Codex CLI, opencode, Cursor and many more). A Claude Code **plugin or skills bundle: UNVERIFIED** (the README does not mention one).
2. **Install and pin.** npm `@colbymchenry/codegraph` (`npm i -g ...`), or `curl -fsSL https://raw.githubusercontent.com/colbymchenry/codegraph/main/install.sh | sh` / `irm .../install.ps1 | iex`
   (VERBATIM; **the installer is fetched from the `main` branch, not a tag**). "CodeGraph bundles its own runtime." Pinning: VERBATIM "`codegraph upgrade <version>` to pin one". Latest v1.6.7
   (changelog "[1.6.7] - 2026-11-30"; one report summary disagreed, the verbatim page text wins). Provenance claims: README badges "npm provenance" and "Attested builds"; a "Verified releases"
   section recommends `npm audit signatures` and `gh attestation verify` ([S]; **not read verbatim**). package.json: no `postinstall`; a `preuninstall` script.
3. **Secrets.** README: "100% local"; "No API keys. No external services." ([S]). No account. A hosted "CodeGraph platform" is a waitlist only.
4. **Tools and writes.** Default tool `codegraph_explore`; off by default and enabled through `CODEGRAPH_MCP_TOOLS`: `codegraph_node`, `codegraph_search`, `codegraph_callers`,
   `codegraph_callees`, `codegraph_impact`, `codegraph_files`, `codegraph_status` (all read-only; **list is [S]**). **Writes:** it creates `.codegraph/` in each project (a SQLite index and
   `daemon.log`); a **background daemon watches the project and updates the graph on every file change**; the **installer edits agent configuration outside the repository**
   (`~/.claude.json`, and per [S] `~/.claude/settings.json` and a CLAUDE.md section). Whether it ever runs project code: UNVERIFIED (docs describe static tree-sitter parsing; WASM parsers are bundled).
5. **Egress.** **Telemetry is opt-out**: VERBATIM "Events POST to `telemetry.getcodegraph.com`" with a random machine ID in `~/.codegraph/telemetry.json`; off by `codegraph telemetry off`,
   `CODEGRAPH_TELEMETRY=0`, `DO_NOT_TRACK=1`, or `--no-telemetry` on `serve --mcp`. A daily update check against GitHub (off with `CODEGRAPH_NO_UPDATE_CHECK=1`). TELEMETRY.md says no source
   code, names, queries or IPs are collected.
6. **License.** MIT, "Copyright (c) 2026 Colby Mchenry" (VERBATIM).
7. **Provenance flags.** Owner is a **user account, not an organisation**; 79.5k stars; 2,087 commits; very frequent releases (three in two days); several external contributors; **no SECURITY policy
   file (404)**; repository creation date and last commit date UNVERIFIED. Official domains seen: colbymchenry.github.io/codegraph, getcodegraph.com.
8. **Fit with A2.** The **installer and the daemon do not fit "no side effects outside the staging copy"**: A2 would have to vendor the binary or package without running `codegraph install`, run
   `serve --mcp --no-telemetry`, and decide where `.codegraph/` may be written (a per-run index inside the lifecycle root is a write into the working tree). Exact `mcp_tools`: one name by default.
   No secret. **S0 must measure:** the real tool list; that `--no-telemetry`, `DO_NOT_TRACK` and `CODEGRAPH_NO_UPDATE_CHECK` actually silence all egress (a socket log under the operator's eye); where the
   daemon and index live; that the index opens read-only.

## 4. Hallmark

Sources: https://www.usehallmark.com/, https://github.com/Nutlope/hallmark (repo, `LICENSE`, `skills/hallmark/SKILL.md`, `package.json`). **Not read:** `scripts/*.mjs`, `references/`,
`.claude-plugin/`. Anything depending on those is UNVERIFIED.

1. **What it is.** An agent **skill bundle** (SKILL.md plus `references/` and `scripts/`), not an MCP server and not a standalone CLI. VERBATIM (About): "Anti-AI-slop design skill for Claude Code,
   Cursor, and Codex." It also has a plugin manifest: "/plugin marketplace add nutlope/hallmark, then /plugin install hallmark@hallmark". `sloplint` is a script: `node skills/hallmark/scripts/sloplint.mjs <file-or-dir> --render`.
   Harnesses: Claude Code, Codex, Cursor, OpenCode.
2. **Install and pin.** `npx skills add nutlope/hallmark -g` (VERBATIM), per-harness `--agent claude-code|opencode|...`, the plugin route, or `node skills/hallmark/scripts/install.mjs`. Needs Node 18+;
   browser checks need `puppeteer-core` and Chrome. **No version, tag or commit appears in the install command; the Releases section was empty.** Pinning (other than a commit) and any checksum: UNVERIFIED.
3. **Secrets.** Site FAQ: "No. Photographs come from its own library of openly licensed pictures. An image key is optional." SKILL.md names `TOGETHER_API_KEY` for an optional comp step (README: "Powered by Together
   AI"). No account. Telemetry in the scripts: UNVERIFIED.
4. **What it exposes.** Verbs `/hallmark <prompt>`, `redesign <path>`, `audit <path>`; scripts `theme.mjs`, `sloplint.mjs`, `capture.mjs`, `install.mjs`, `install-hook.mjs` (the last **modifies the Claude Code hook
   configuration**). Classification from descriptions (scripts unread): `audit` and static `sloplint` report only; a build **writes HTML/CSS and a `.hallmark/` directory** into the project; `redesign` rewrites pages;
   `sloplint --render` and `capture.mjs` **drive a browser and run the application**. SKILL.md also mentions optional `mcp__inspo__*` tools.
5. **Egress.** Install pulls from GitHub; the photo library lists photographs on Wikimedia Commons (so images are fetched at use time; mechanism UNVERIFIED); optional Together AI call; phone-home/telemetry: UNVERIFIED.
6. **License.** MIT, "Copyright (c) 2026 Hallmark contributors" (VERBATIM); site: "Free and open source, MIT."
7. **Provenance.** Site: "Created by Hassan and Youssef"; README: "Made by Together AI"; owner on GitHub is the user `Nutlope`; repo shows 66.2k stars; last update date UNVERIFIED; no npm or marketplace page linked from the site.
8. **Fit with A2.** It is **not an MCP server**: it needs the plugin kind (`.claude-plugin/` exists, unread) or a third kind. Its value depends on running scripts (browser, dev server, file writes); the **single-user
   Claude profile has no shell tool** (ADR-033 section 5), so the scripted part could not run and what remains is instructions (inference, **UNVERIFIED**: S0 must confirm which Hallmark verbs work without Bash).
   Pinning would be a vendored commit with a recomputed digest (no tags exist).

## 5. superpowers skills

Sources: the URL given, https://claudecowork.im/resources/superpowers, and the upstream https://github.com/obra/superpowers (README, `.claude-plugin/plugin.json`, `/tags`, `hooks/`, `skills/`), plus
https://claude.com/plugins/superpowers. **Not read:** the SKILL.md bodies, `hooks/run-hook.cmd`, `scripts/`, `index.js`, `package.json`, `.opencode/INSTALL.md`, the marketplace repository.

1. **Aggregator versus canonical.** claudecowork.im is **not official**: its footer says "This is an unofficial guide. Claude Cowork is a product of Anthropic." and "We are not affiliated with, endorsed by,
   or connected to Anthropic in any way." The operator is not named. The canonical upstream is **https://github.com/obra/superpowers** (author Jesse Vincent, "and the rest of the folks at Prime Radiant"). An
   official listing exists at https://claude.com/plugins/superpowers ("Anthropic verified"; source link to obra/superpowers). The aggregator shows facts that **do not match upstream** (245.3K stars versus 332k;
   a `/execute-plan` command versus the skill name `executing-plans`) and install commands (`npx skills add obra/superpowers ...`, copying SKILL.md files by hand) that appear in neither the README nor the marketplace page.
2. **What it is.** A skills library, a Claude Code plugin (`.claude-plugin/plugin.json`) and **one SessionStart hook** (`hooks/hooks.json`, matcher `startup|clear|compact`, `bash`). Slash commands, agents and MCP
   configuration were **not seen** (the claude.com page mentions commands and a `code-reviewer` agent: UNVERIFIED). Harnesses: Claude Code, OpenCode, Codex, Gemini CLI, Cursor and about a dozen more. Install
   (VERBATIM, not run): `/plugin install superpowers@claude-plugins-official`; or `/plugin marketplace add obra/superpowers-marketplace` then `/plugin install superpowers@superpowers-marketplace`; OpenCode: "Fetch and follow
   instructions from https://raw.githubusercontent.com/obra/superpowers/refs/heads/main/.opencode/INSTALL.md" (an agent-executed fetch of a `main`-branch file).
3. **Pin.** Tags `v7.0.2` (Nov 3, 2026), `v7.0.1`, `v7.0.0`; VERBATIM: "This tag is bound to an immutable release and cannot be reused."; zip and tar.gz archives; plugin.json version 7.0.2. Checksums or signatures:
   UNVERIFIED. Pinning inside a marketplace install: UNVERIFIED (the README gives only update commands).
4. **Shipped items.** The report lists 15 skill names (brainstorming, systematic-debugging, test-driven-development, writing-plans, executing-plans, using-git-worktrees, requesting-code-review, subagent-driven-development,
   dispatching-parallel-agents, finishing-a-development-branch, receiving-code-review, verification-before-completion, writing-skills, using-superpowers, diagnosing-superpowers) while also saying the directory holds 22;
   **the discrepancy is unresolved**. `hooks/session-start` was read in full: it prints the plugin's own `using-superpowers` SKILL.md as additional context, runs no network call and writes no file. The README says
   `diagnosing-superpowers` "reads the session transcript" and can package a scrubbed bundle or file an issue. Whether any other skill ships a script or tells the agent to run commands: **UNVERIFIED** (bodies unread).
5. **Secrets.** None required in anything read; scripts other than the hook were unread.
6. **Egress.** The hook makes no call. README "Visual companion telemetry": the brainstorming visual companion loads a logo from the vendor's website with the version in the request; opt-out with
   `SUPERPOWERS_DISABLE_TELEMETRY` (it also honours `DISABLE_TELEMETRY` and `CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC`).
7. **License and maintenance.** MIT. Latest tag Nov 3, 2026; 687 commits; 332.2k stars; 216 open issues and 173 open PRs; last commit date UNVERIFIED. Similar names (obra/superpowers-marketplace, prime-radiant-inc/superpowers-evals) exist; other look-alikes were not checked.
8. **Fit with A2.** Natural form: a **vendored plugin directory at the `v7.0.2` tag with a recomputed digest** (the existing plugin kind), no MCP, no secrets. Two open interactions for S0: A2's S0(c) asks whether `disableAllHooks` stops plugin hooks, and the
   SessionStart hook is what bootstraps the methodology, so disabling hooks may disable the product (UNVERIFIED); and the aggregator install paths must not be used.

## Cross-cutting findings

1. **Most documented install paths are unpinned or fetch live code**: unpinned Docker image, `npx -y` at every start, `curl | sh` from `main`, a marketplace install, an agent told to fetch a `main`-branch file. A2's model (vendored directory, recomputed digest, per-run staging) needs
   each to be turned into a vendored, pinned artefact first; **none of the five documents that path for its own distribution**.
2. **Data leaves the machine in four places by default**: Context7 queries, codegraph telemetry and update check, superpowers' logo request, Hallmark's Wikimedia fetches. Each has a documented or probable opt-out except Context7's query text, which is the product.
3. **Two sources are not what the maintainer's list suggests**: the superpowers URL is an unofficial aggregator with wrong details; codegraph is a single-account project with no security policy file.
4. **Write capability is not where A2's `trust: write` question looked**: GitHub MCP has a real read-only switch; the write risks are in codegraph (config files, `.codegraph/`, a daemon) and Hallmark (scripts that write and run apps).

## Open questions for the maintainer (five)

1. **Pinning rule.** A2 needs a pinned artefact for each. Do you accept "vendored copy at an immutable tag or commit, digest recomputed, no run-time download" as the only form (for `npx`, Docker and marketplace installs too), or is a Docker image digest or an exact npm version enough for some?
2. **Data egress.** Context7 sends query text to a third party and codegraph defaults to telemetry plus an update check. Accept them with the documented opt-outs set (and S0 proving the silence), or exclude them?
3. **GitHub credential.** Fine-grained or classic PAT (the docs do not say which scope is the minimum for the read tools), remote or local server, and do you accept that a same-user OpenCode agent can read the file (the ADR-033 Q2 residual)?
4. **Skills and hooks.** Hallmark and superpowers are skills bundles with plugin manifests (and, for superpowers, a hook). Vendor them as plugin directories under the existing kind, or add a third kind; and is a plugin SessionStart hook acceptable given A2's `disableAllHooks` stance?
5. **codegraph's side effects.** Its installer edits agent configuration, a background daemon watches files, and it writes `.codegraph/` into the project. Accept only a vendored binary with no `install` step, `--no-telemetry`, and a stated index location, or drop it from the first round?

## Limitations

Second-hand: every fact is a subagent's report of a page, not my own fetch; [S] items are paraphrases of unread page parts. No page was fetched for the unread files named above (scripts, SKILL.md bodies, `.claude-plugin/`, Hallmark and
superpowers hooks beyond `session-start`). The npm pages could not be fetched (HTTP 403). Release dates without a year are inferred. Nothing was installed or run, so none of ADR-021 A2's S0 items (a) to (g) was measured for any extension.
