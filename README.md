# Cirak

**Run your coding agents from a chat.** Cirak connects Claude to the agents that work on your own server. You say what you want in the conversation; Cirak opens a workspace, gives the job to an agent, follows it, and brings back the result as a pull request.

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/images/how-it-works-dark.svg">
  <img src="docs/images/how-it-works.svg" alt="You write to Claude. Cirak, on your own server, opens a workspace for each task and an agent works in it. The result comes back as a pull request that you say yes to." width="100%">
</picture>

*Çırak* is Turkish for apprentice.

> **Status:** release candidate for v0.1. Used every day by its maintainer; details may still change before the first release. The main way is Cirak in Docker, with its agents in containers running Claude Code, Chat and the console, for one person. Everything else is [experimental and off by default](#experimental-off-by-default).

## What you can do with it

- **Hand out work in plain words.** Start an agent, ask how it is going, read what it did, send it back with a correction, all in one conversation.
- **Keep every project in its own container**, once you choose the container runtime. Each workspace has the project's tools, its own limits, and a copy of the code for every agent, so agents do not step on each other.
- **Work with the agents you already use.** Claude Code and OpenCode, with your own accounts.
- **Get a pull request, not a pile of files.** When you ask, Cirak publishes an agent's work to a branch it names itself, like `feat/cirak-shop`, and opens a draft pull request. It never pushes to `main`.
- **Keep it yours.** Cirak is a single program on your own server, with no database. Your code, your logins and your sessions stay there.
- **See everything in the browser.** Sessions, changes, workspaces and settings in one console, on the phone too.

## Install

Docker is the main way to run Cirak; **no image is published yet** (the maintainer says when), so the steps below cannot be followed until one is. With a Docker Engine 26 or later and `docker compose`, three steps take you from nothing to a running Cirak. **Replace `TAG` with the release tag whose notes name your image** (a tag, never `main`: the files must be the ones the image was made with):

```sh
curl -fsSLO https://raw.githubusercontent.com/nevzatcirak/cirak/TAG/deploy/cirak-container/compose.filtered.yaml -O https://raw.githubusercontent.com/nevzatcirak/cirak/TAG/deploy/cirak-container/.env.example
cp .env.example .env && ${EDITOR:-vi} .env    # the image (pinned by digest), your address, your name, the GitHub organisations projects may come from
docker compose -f compose.filtered.yaml up -d
```

The first start writes the configuration, a connector token and a certificate once; `docker compose -f compose.filtered.yaml logs cirak-init` says what to do next. **The console** is on your own machine, `https://localhost` (port 443 of the host's loopback only: its gate takes a host name with no port; your browser warns once about the certificate the first start made): `docker compose -f compose.filtered.yaml logs cirak-console` shows the one-time setup code, and you set your own password with it. **With workspaces** (they need a rootless Docker daemon of their own, a state tree and a templates file) one script does the preparing, shows its plan and asks once, and can be run again; you download it beside the compose files, **read it**, and run it (nothing is piped into a shell):

```sh
curl -fsSLO https://raw.githubusercontent.com/nevzatcirak/cirak/TAG/deploy/cirak-container/compose.filtered.yaml -O https://raw.githubusercontent.com/nevzatcirak/cirak/TAG/deploy/cirak-container/compose.workspaces.yaml -O https://raw.githubusercontent.com/nevzatcirak/cirak/TAG/deploy/cirak-container/.env.example -O https://raw.githubusercontent.com/nevzatcirak/cirak/TAG/deploy/cirak-container/first-install.sh
bash first-install.sh --image IMAGE@sha256:... --workspace-image WORKSPACE_IMAGE@sha256:... --egress-proxy-image EGRESS_PROXY_IMAGE@sha256:... --orgs YOUR-GITHUB-NAME --name YOU    # read it first: less first-install.sh
```

The console is published on port 443 of the host's loopback by default (its gate takes a name with no port); a server whose proxy holds 443 gives another with `--console-port N` and puts its proxy in front. The script also pulls, as the daemon's user, the two images you named (`--workspace-image` and `--egress-proxy-image`: Cirak itself never pulls an image) and checks that each runs as a numeric user that is not root; and it writes one systemd drop-in that delegates the cgroup controllers `cpu cpuset io memory pids` to the users' service managers, **for the whole host**, because a rootless daemon refuses a workspace's CPU limit without it (the plan says so before you answer).

**Claude Code** is yours: Cirak never brings it and never holds a Claude login or token. To have the Claude Code adapter on, add `--claude-binary YOUR-COPY --claude-version X.Y.Z` (your own copy of the `claude` file and the version `YOUR-COPY --version` says) to that command: the copy goes into Cirak's parts as `bin/claude`, the template asks for it, and the Bridge runs the adapter in single-user mode with that command and pin. Without the two the Bridge refuses a session for Claude Code (`claude_off`). Signing in to Claude inside a workspace is not built yet: what this gives is a workspace that starts.

If the script stops with "docker-ce-rootless-extras has no installation candidate" (your Docker came from your distribution, or Docker's apt source is not set up), it has changed nothing and names three ways on; the usual one is to run the same command with `--add-docker-apt-source` at the end (it adds Docker's official apt source, a key and one file, and `bash first-install.sh undo` removes them while they are still what the script wrote). The key is fetched over https only and its fingerprint is printed, not pinned (Docker's install pages name none): compare it with Docker's page if you want to.

Read [Cirak in a container](docs/deploy/CIRAK_CONTAINER.md) first: what it is, what a broken Cirak can reach, how to **upgrade** (a new image; `cirak upgrade` inside a container says so) and the way back.

## Install on the host, without containers

You need Linux (x86-64 or ARM64). On Windows, use [WSL2](docs/QUICKSTART.md#windows-wsl2). macOS builds are experimental.

```sh
TAG=$(curl -fsSL 'https://api.github.com/repos/nevzatcirak/cirak/releases?per_page=1' | grep -o '"tag_name": *"[^"]*"' | head -n 1 | cut -d'"' -f4)
[ -n "$TAG" ] || echo "could not read the newest release from GitHub (rate limit?): try again later" >&2
[ -n "$TAG" ] && curl -fsSL "https://github.com/nevzatcirak/cirak/releases/download/$TAG/install.sh" -o install.sh && sh install.sh --version "$TAG"
```

The first line asks GitHub for the newest release (`latest` skips release candidates). From v0.1.0 on:

```sh
brew install nevzatcirak/tap/cirak
npm install -g @nevzatcirak/cirak
```

## First steps on the host

```sh
cirak init      # answers a few questions and writes the configuration
cirak start     # starts Cirak
cirak doctor    # tells you what is missing, if anything is
cirak connect   # shows how to add the connector in Claude
```

Then ask Claude: *"Which sessions do you see in Cirak?"*

The [quickstart](docs/QUICKSTART.md) takes you through each step.

## Experimental, off by default

These are built in part, are not the way Cirak is meant to be run today, and stay off until you switch them on. Each line says what is missing.

- **Kubernetes.** The manifests and the workspace provider exist and are tried against a test cluster, but Cirak itself has never run in one (the test uses a stand-in image), no image is published, and OpenCode sessions, the console's workspace pages, publishing and Archive and Delete are not built for it. [Cirak on Kubernetes](deploy/kubernetes/README.md)
- **Your other machines.** Workspaces on another computer of yours: the listener and the link are built and tried against fakes only; placing work on a machine and the machine's own run loop are not built. Off in every release. [Machines](docs/deploy/MACHINES.md)
- **Several users.** Cirak has one owner and refuses a second; who sees what for several people is designed, not built.
- **OAuth for the connector.** Works against a test server, never tried against claude.ai; there is no approval page in the console and no dynamic client registration. The connector's token does the same job. [OAuth](docs/deploy/OAUTH.md)
- **The editor in the browser.** A workspace's VS Code cannot open in a browser by any setting yet (three pieces are not built); a code-server of your own behind your proxy, and the attach extension, have not been tried against a live one. [The editor](docs/deploy/EDITOR_LIVE.md)

## Guides

| I want to | Read |
| --- | --- |
| install Cirak and have a first conversation | [Quickstart](docs/QUICKSTART.md) |
| reach the console from anywhere | [Console](docs/deploy/CONSOLE.md) |
| sign in with Keycloak | [Sign in with Keycloak](docs/deploy/LOGIN_KEYCLOAK.md) |
| let agents open pull requests | [Publishing](docs/deploy/PUBLISHING_RUNBOOK.md) |
| connect with OAuth in place of a token | [OAuth](docs/deploy/OAUTH.md) |
| see what changed | [Release notes](docs/RELEASE_NOTES.md) |

## Safety

- Cirak listens only on your own machine until you decide otherwise. Claude reaches it only with a token, and the console only through your sign-in (your reverse proxy's, or a provider such as Keycloak).
- With the container runtime, an agent writes files and runs commands in a container, not on your server.
- A token you paste into the console is never shown again, not on a page and not in the chat.
- Publishing is off until you switch it on, for each project. The token Cirak publishes with never enters a container. A GitHub login that you connect for an agent's own use does; the publishing guide says how to protect `main`.

Found a security problem? Please report it privately, as [SECURITY.md](SECURITY.md) says.

## Help and contributing

Questions, bugs and ideas are welcome in the [issues](https://github.com/nevzatcirak/cirak/issues). For a larger change, please open an issue first. Cirak is maintained by one person, so answers can take a few days.

## License

[Apache 2.0](LICENSE)
