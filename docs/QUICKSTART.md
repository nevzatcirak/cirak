# Quickstart: from nothing to a first conversation

This page takes you from installing Cirak to a first conversation with Claude, one step at a time. Every flag and every detail is in the [full reference](internal/QUICKSTART_REFERENCE.md).

**The main way is Docker.** Cirak itself in a container, with its agents in containers, is the way Cirak is meant to be run: see [Install](../README.md#install) in the README (no image is published yet, so it cannot be followed until one is). This page is the way **without containers**, on the computer itself. What is experimental, and off unless you switch it on, is listed under [Experimental, off by default](../README.md#experimental-off-by-default).

**On Windows**, use [Windows (WSL2)](#windows-wsl2) at the end: there is no native Windows build, everything runs inside WSL2.

## What you need

- Linux on x86-64 or ARM64 (macOS builds are experimental).
- **OpenCode** running as a server on your own machine, for example:

  ```sh
  opencode serve --hostname 127.0.0.1 --port 4096
  ```

  Cirak is tested with OpenCode 1.19.4. It never installs or starts OpenCode for you, and never answers OpenCode's permission questions for you.
- A Claude account that can add a custom connector.

## 1. Install

Until v0.1.0 there are only release candidates, so the first line asks GitHub for the newest release (`latest` skips release candidates); no version is written in this page.

```sh
TAG=$(curl -fsSL 'https://api.github.com/repos/nevzatcirak/cirak/releases?per_page=1' | grep -o '"tag_name": *"[^"]*"' | head -n 1 | cut -d'"' -f4)
[ -n "$TAG" ] || echo "could not read the newest release from GitHub (rate limit?): try again later" >&2
[ -n "$TAG" ] && curl -fsSL "https://github.com/nevzatcirak/cirak/releases/download/$TAG/install.sh" -o install.sh && sh install.sh --version "$TAG" && cirak version
```

The script checks the download's checksum (and its signature, when `cosign` is installed) before it installs anything, and puts `cirak` in `~/.local/bin`. From v0.1.0 on,
`brew install nevzatcirak/tap/cirak` and `npm install -g @nevzatcirak/cirak` work too.

## 2. Answer the questions

Go to the directory your agents should work in, and run:

```sh
cd ~/projects
cirak init
```

It finds your OpenCode server and asks:

1. `Workspace root [/home/you/projects]:` the one place agents may work. Press Enter for the current directory, or type another. Only sessions under it are visible to Claude:
   give it only directories you trust.
2. A setup summary (OpenCode, the root, the local port, where the configuration and the token go), then `Press Enter to accept, or type the name of a line to change`.
3. `Show the token now so you can paste it into Claude? [y/N]` Say no if someone can see your screen: it then says which file holds the token.

It writes a private configuration and a token file, valid for 7 days, and checks them; every line should say `ok`.

## 3. Start it

```sh
cirak start       # installs the user service if needed, and starts it
cirak status      # running or not, the token's expiry, what is in progress
```

`cirak stop` stops it, `cirak restart` applies a changed configuration, and `cirak uninstall` removes the service it wrote.

## 4. Connect Claude

Claude reaches Cirak from the internet, not from your browser, so Cirak needs a public HTTPS address of yours. Until it has one, `cirak connect` says so and shows the two ways:

- **Your own host name** with a certificate, in front of Cirak: [preparing a private HTTPS host](deploy/PRIVATE_HTTPS_PREPARATION.md).
- **To try it out**: `cirak connect --tunnel cloudflared` opens a temporary public address through Cloudflare. It is experimental: a third party sees every request, and the address changes each time.

Then:

```sh
cirak connect
```

It prints what Claude needs: the address (ending in `/mcp`) and the header `Authorization: Bearer <token>`. In Claude, open **Settings → Connectors → Add custom connector**, give it a name and that address, choose no sign-in, and add the header with your token. Turn the connector on in a chat with **+ → Connectors**.

Keep **approval for each call** on for the tools that send a prompt or stop one.

OAuth in place of the token is experimental and off by default: [OAuth](deploy/OAUTH.md) says what is missing.

## 5. The first conversation

Open the session you want in OpenCode (Cirak works on existing sessions), then ask Claude, one at a time:

1. *"List the Cirak sessions."* Check that the directory is the one you meant.
2. *"Read the last messages of that session."*
3. *"Send it this prompt: report your current directory and say OK."* Claude gets back an execution ID.
4. *"Tell me when that execution is finished, and show me the result."*
5. Send a second prompt to the same session: the agent remembers the first.

Answer the agent's permission questions in OpenCode itself; Cirak never approves them.

## 6. A first workspace in a container

So far the agents work in a directory of your computer. Cirak can also give each piece of work its own container, with its own files and a narrow network. Today that needs more
than this page: a rootless Docker daemon under a separate user, a templates file, and the volume of Cirak's parts made with `cirak workspace apps build`. The steps are in the
developer notes ([For developers](README.md#for-developers)). The Docker way (the README's Install) sets this up for you.

## 7. Keep it up to date

- **Upgrade** to a release candidate by naming it: `cirak upgrade --version v0.1.0-rc.N`, with the newest tag from the releases page; `--channel rc` works from rc.27 on. It checks the
  signed release before it replaces anything. Then remove the connector in Claude and add it again, so Claude sees the new tools.
- **The token expires.** `cirak status` shows when, and warns from 5 days before. `cirak token rotate` makes a new one valid for a week (`--valid-for` sets another lifetime, at most
  30 days); the old token stays valid until `cirak restart`, so restart when you are done (`cirak token rotate --restart` does both). Claude cannot edit a connector's header, so
  remove the connector and add it again with the new token.
- **Claude Code workers** next to OpenCode: `cirak worker add <name> --repo <owner/repo>` sets one up in one command; the reference says what it does.
- **The console** in your browser: [Console](deploy/CONSOLE.md).

## 8. When something is wrong

```sh
cirak doctor      # the one place to start: it says what is missing, and what to do
cirak status      # if Cirak stopped and you did not stop it, the "last stop" line says why
journalctl --user -u cirak.service --no-pager | tail -50   # what Cirak itself wrote
```

- **Claude does not see the connector's tools:** check that `cirak status` says it is running, that the address ends in `/mcp`, and that the token is the current one.
- **A session is missing:** its directory is not under the workspace root you chose. Run `cirak init --force` to choose again (it keeps a backup).
- **Cirak was stopped and stays down:** [docs/runbooks/bridge-down.md](https://github.com/nevzatcirak/cirak/blob/main/docs/runbooks/bridge-down.md) explains each "last stop" line.

## Windows (WSL2)

1. In PowerShell as administrator: `wsl --install -d Ubuntu`, and restart when asked.
2. In Ubuntu, install OpenCode 1.19.4:

   ```sh
   curl -fsSL https://opencode.ai/install | bash -s -- --version 1.19.4
   ```

3. In Ubuntu, follow this guide from step 1, with your projects in the Linux file system (for example `~/projects`), not under `/mnt/c`.
4. Without systemd in WSL2, `cirak start` says so and runs Cirak in the foreground; keep that window open. To turn systemd on, see the reference.

Reaching the dashboard from Windows, a reverse proxy and the known limits on WSL2 are in the [reference](internal/QUICKSTART_REFERENCE.md#windows-wsl2).
