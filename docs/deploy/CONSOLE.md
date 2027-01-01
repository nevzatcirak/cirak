# The console: Cirak in your browser, from anywhere

The console shows your sessions, what the agents changed, your workspaces and projects, and the settings, behind a sign-in. It runs on your own server; your reverse proxy puts it on a private host name of yours.

This guide is the way through it, one step at a time. The full reference (every key, the proxy's exact flags, the checks to run after) is the [operator's runbook](../internal/CONSOLE.md).

## What you need

- Cirak running as a service (the [quickstart](../QUICKSTART.md)).
- A reverse proxy you control (the runbook's example is Traefik) with a sign-in in front of it: **oauth2-proxy** with your GitHub account, or a provider of your own such as Keycloak.
- **MFA on your GitHub account.** Cirak cannot check it; the sign-in is the only door, so turn it on.
- A host name for the console (for example `console.example.org`), its DNS, and a certificate for the console's own address.

## 1. Let the Bridge open its page socket

In Cirak's configuration, set where the Bridge serves its pages:

| Key | Example |
| --- | --- |
| `dashboard.socket` | `/run/user/1000/cirak/dashboard.sock` |

Its directory must be yours with mode `0700` (`install -d -m 700 /run/user/1000/cirak`); Cirak refuses any other. Restart Cirak (`cirak restart`). The pages, and the forms of the console, are served only on that socket.

## 2. Make the console's shared secret

The proxy proves itself to the console with a secret only the two of them know.

```sh
umask 077
openssl rand -hex 32 > ~/.config/cirak/console-gate.secret
```

The file must be yours, mode `0600`, in directories nobody else can write. Give the same value to the proxy (step 4); never put it in a configuration file, a chat or an issue.

## 3. Configure and start the console

The console is its own process, `cirak console serve`, of the same program. Its keys:

| Key | What to put |
| --- | --- |
| `console.listen` | the private address and port the proxy reaches, for example `10.0.0.5:8443` (no wildcard, no public address) |
| `console.tls_cert`, `console.tls_key` | the certificate and key of that address |
| `console.socket` | the same path as `dashboard.socket` |
| `console.hosts` | the host name, for example `console.example.org` |
| `console.gate_secret_file` | the file of step 2 |
| `console.allowed_identities` | exactly one person: `[{"user":"<your GitHub login>","email":"<your verified e-mail>"}]` |

Run `cirak console serve` as a user service of its own next to Cirak's (for example `cirak-console.service`). It refuses to start, and says why, when a key is missing or a file is not private.

Let it come back by itself: put `Restart=always` and `RestartSec=5` in its `[Service]` section (and `StartLimitIntervalSec=300`, `StartLimitBurst=10` in `[Unit]`, so a console that cannot start is not tried forever). `systemctl --user stop` still stops it and keeps it stopped. `cirak status` and `cirak doctor` say whether an installed and enabled `cirak-console.service` runs, and `cirak restart` (which `cirak upgrade` also runs) starts it when it is down; with nothing installed they say nothing about it. Three things to know:

- The name is fixed: only `cirak-console.service` is looked at. A console unit with another name gets no line and is not started.
- A console that you stopped on purpose with `systemctl --user stop` is still installed and enabled, so it is reported as not running and `cirak restart` starts it. Disable it as well (`systemctl --user disable cirak-console.service`) if it is meant to stay off.
- After the start limit above the unit is `failed` and a plain `start` is refused. `cirak restart` runs `systemctl --user reset-failed cirak-console.service` first and says so; by hand, run that command and then `systemctl --user start cirak-console.service`. While the manager waits to start it again (`Restart=always`) `cirak status` says `console: restarting`.

## 4. Put the console behind the sign-in

At the proxy:

1. A router for `console.example.org` to the console's address, over HTTPS, checking the console's certificate.
2. **oauth2-proxy** in front of it (forward-auth), with a cookie for that host only, which passes your GitHub login and e-mail to the console.
3. The proxy adds the header `X-Cirak-Console-Gate` with the secret of step 2, only on that router.
4. No logging of request bodies in front of the console: the forms carry settings and, once, a secret.

Claude's own address (`/mcp`) keeps its token and gets no sign-in in front of it.

## 5. Open it

Open `https://console.example.org`. You sign in with GitHub, and the Overview shows your sessions. Anybody else who signs in is refused, and so is a request that did not come through your proxy.

When it does not open, the console's own log (`journalctl --user -u cirak-console`) says which check refused it.

## More

- **Sign in with your own provider** (for example Keycloak) beside or in place of GitHub: [Sign in with Keycloak](LOGIN_KEYCLOAK.md).
- **"Open in VS Code"** next to a session: set `console.code_url` to your code-server's address (the runbook says how to keep it behind the same sign-in).
- **Projects, workspaces and agents** from the console: each has a socket key of its own (`console.projects_socket`, `console.workspaces_socket`, ...). They are listed in the runbook; without them the console only reads.
- **After an upgrade** restart the console's unit too: replacing the program does not restart it.
