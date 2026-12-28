# Cirak

**Run your coding agents from a chat.** Cirak connects Claude to the agents that work on your own server. You say what you want in the conversation; Cirak opens a workspace, gives the job to an agent, follows it, and brings back the result as a pull request.

*Çırak* is Turkish for apprentice.

> **Status:** release candidate for v0.1. Used every day by its maintainer; details may still change before the first release.

## What you can do with it

- **Hand out work in plain words.** Start an agent, ask how it is going, read what it did, send it back with a correction, all in one conversation.
- **Keep every project in its own container.** Each workspace has the project's tools, its own limits, and a copy of the code for every agent, so agents do not step on each other.
- **Work with the agents you already use.** Claude Code and OpenCode, with your own accounts.
- **Get a pull request, not a pile of files.** Cirak publishes an agent's branch and opens a draft pull request. It never pushes to `main`.
- **See everything in the browser.** Sessions, changes, workspaces and settings in one console, on the phone too, with VS Code one click away.

## How it works

1. **Cirak runs on your machine**, a single program with no database.
2. **Claude connects to it** through a connector that you add once.
3. **You talk.** "Open a workspace for the login page and fix the redirect." Claude uses Cirak to do it and tells you when something needs your decision.

Your code, your logins and your sessions stay on your server.

## Install

You need Linux (x86-64 or ARM64). On Windows, use [WSL2](docs/QUICKSTART.md#windows-wsl2). macOS builds are experimental.

```sh
curl -fsSL https://github.com/nevzatcirak/cirak/releases/download/v0.1.0-rc.26/install.sh -o install.sh
sh install.sh --version v0.1.0-rc.26
```

The script checks what it downloads before it installs anything. From v0.1.0 on, these work as well:

```sh
brew install nevzatcirak/tap/cirak
npm install -g @nevzatcirak/cirak
```

<details>
<summary>Build from source</summary>

```sh
git clone https://github.com/nevzatcirak/cirak.git
cd cirak
go build -o cirak ./cmd/cirak
```

</details>

## First steps

```sh
cirak init      # answers a few questions and writes the configuration
cirak start     # starts Cirak
cirak doctor    # tells you what is missing, if anything is
cirak connect   # shows how to add the connector in Claude
```

Then ask Claude: *"Which sessions do you see in Cirak?"*

The [quickstart](docs/QUICKSTART.md) takes you through each step.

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

- Cirak listens only on your own machine until you decide otherwise, and nothing gets in without a login.
- Agents that may write files and run commands do so inside a container.
- Tokens are entered once and are never shown again, not in the console and not in the chat.
- Publishing is off until you switch it on, for each project. An agent never sees your GitHub token.

Found a security problem? Please report it privately, as [SECURITY.md](SECURITY.md) says.

## Help and contributing

Questions, bugs and ideas are welcome in the [issues](https://github.com/nevzatcirak/cirak/issues). For a larger change, please open an issue first. Cirak is maintained by one person, so answers can take a few days.

## License

[Apache 2.0](LICENSE)
