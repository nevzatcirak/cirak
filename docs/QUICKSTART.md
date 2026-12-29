# Quickstart: from nothing to a first conversation

This takes you through installing Cirak, its first start, connecting Claude and a first conversation, one step at a time. Every flag and every detail of each step is in the [full reference](internal/QUICKSTART_REFERENCE.md).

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

Until v0.1.0 there are only release candidates: take the newest tag from the [releases page](https://github.com/nevzatcirak/cirak/releases) and put it in both places.

```sh
curl -fsSL https://github.com/nevzatcirak/cirak/releases/download/v0.1.0-rc.26/install.sh -o install.sh
sh install.sh --version v0.1.0-rc.26
```

The script checks the download's checksum (and its signature, when `cosign` is installed) before it installs anything. From v0.1.0 on, `brew install nevzatcirak/tap/cirak` and `npm install -g @nevzatcirak/cirak` work too.

## 2. Write the configuration

Go to the directory your agents should work in, and run:

```sh
cd ~/projects
cirak init
```

It finds your OpenCode server, takes the current directory as the one place agents may work, picks a free local port, and shows a summary: press Enter to accept it. It writes a private configuration and a token file, and checks them. It shows the token only if you say yes; otherwise it tells you which file holds it.

Only sessions whose directory is under that place are visible to Claude. Give it only directories you trust.

## 3. Start it

```sh
cirak start       # installs the user service if needed, and starts it
cirak status      # running or not, the token's expiry, what is in progress
cirak doctor      # says what is missing, if anything is
```

`cirak stop` stops it, `cirak restart` applies a changed configuration, and `cirak uninstall` removes the service it wrote.

If Cirak is stopped and you did not stop it, `cirak status` and `cirak doctor` say why; [what each "last stop" line means](https://github.com/nevzatcirak/cirak/blob/main/docs/runbooks/bridge-down.md).

## 4. Connect Claude

Claude reaches Cirak from the internet, not from your browser, so Cirak needs an HTTPS address of yours. Two ways:

- **Your own host name** with a certificate, in front of Cirak: [preparing a private HTTPS host](deploy/PRIVATE_HTTPS_PREPARATION.md).
- **To try it out**: `cirak connect --tunnel cloudflared` opens a temporary public address through Cloudflare. It is experimental: a third party sees every request, and the address changes each time.

Then:

```sh
cirak connect
```

It prints what Claude needs: the address (ending in `/mcp`) and the header `Authorization: Bearer <token>`. In Claude, open **Settings → Connectors → Add custom connector**, give it a name and that address, choose no sign-in, and add the header with your token. Turn the connector on in a chat with **+ → Connectors**.

Keep **approval for each call** on for the tools that send a prompt or stop one.

You can connect with OAuth in place of the token too: [OAuth](deploy/OAUTH.md).

## 5. The first conversation

Open the session you want in OpenCode (Cirak works on existing sessions), then ask Claude, one at a time:

1. *"List the Cirak sessions."* Check that the directory is the one you meant.
2. *"Read the last messages of that session."*
3. *"Send it this prompt: report your current directory and say OK."* Claude gets back an execution ID.
4. *"Tell me when that execution is finished, and show me the result."*
5. Send a second prompt to the same session: the agent remembers the first.

Answer the agent's permission questions in OpenCode itself; Cirak never approves them.

## 6. Keep it running

- **The token expires.** `cirak status` shows when, and warns from 5 days before. `cirak token rotate` makes a new one valid for a week (`--valid-for` sets another lifetime, at most 30 days). Claude cannot edit a connector's header, so remove the connector and add it again with the new token.
- **Upgrade** with `cirak upgrade` (`--channel rc` for the newest release candidate). It checks the signed release before it replaces anything. Then reconnect the connector in Claude, so it sees the new tools.
- **Claude Code workers** next to OpenCode: `cirak worker add <name> --repo <owner/repo>` sets one up in one command; the reference says what it does.
- **The console** in your browser: [Console](deploy/CONSOLE.md).

## Windows (WSL2)

1. In PowerShell as administrator: `wsl --install -d Ubuntu`, and restart when asked.
2. In Ubuntu, install OpenCode 1.19.4:

   ```sh
   curl -fsSL https://opencode.ai/install | bash -s -- --version 1.19.4
   ```

3. In Ubuntu, follow this guide from step 1, with your projects in the Linux file system (for example `~/projects`), not under `/mnt/c`.
4. Without systemd in WSL2, `cirak start` says so and runs Cirak in the foreground; keep that window open. To turn systemd on, see the reference.

Reaching the dashboard from Windows, a reverse proxy and the known limits on WSL2 are in the [reference](internal/QUICKSTART_REFERENCE.md#windows-wsl2).
