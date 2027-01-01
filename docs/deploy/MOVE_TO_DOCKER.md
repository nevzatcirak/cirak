# Moving from Cirak on the host to Cirak in Docker, on the same server (MOVE-PLAN, D258)

Status: a plan, **experimental, not supported, not shipped**. Nothing in it has been run on a server: it was written from the files of this repository (`deploy/cirak-container/first-install.sh`, the compose files, `scripts/ops/workspace-host.sh`) and from what the maintainer's desk knows of the machine. This repository is public, so the document has no address and no name of any host. Where it says "the old set" it means Cirak as it runs today: the Bridge and the console as systemd **user** units of one user, a rootless Docker daemon of a second user with its socket in `/run/cirak-ws-sock`, and the agents in workspaces. "The new set" is what `first-install.sh` makes. The one rule of the whole plan: **the old set is never deleted here.** It is stopped, moved aside and kept, so that every step has a way back.

What is known of the server (from the desk, not read by this plan): Linux on ARM64; Docker Swarm with Traefik holding ports 80 and 443; Cirak rc.32; OpenCode under its own user; a rootless daemon of its own user with the socket in `/run/cirak-ws-sock`; the parts (Cirak's wrapper and agent) in one directory of the old set; five workers' tmux sessions under the **same** user as the Bridge.

`scripts/ops/move-check.sh` is the reading half of this plan. It prints, for each point of the next part, `fits`, `note` or `BLOCKED`, and changes nothing (no sudo, no write, no service; docker only by `version`, `network ls` and `network inspect`). Run it as an ordinary user, first.

## What collides

`first-install.sh` is written for a host that has no Cirak. Point by point, what it does on this one:

| Point | What happens | `move-check.sh` |
|---|---|---|
| The socket directory | `first-install.sh` has `/run/cirak-ws-sock` fixed in it (no flag). It writes `/etc/tmpfiles.d/cirak-ws.conf` with `d /run/cirak-ws-sock 0750 <its user> <its user> -` and runs `systemd-tmpfiles --create` on it: **a `d` line sets the owner and the mode of a directory that is there.** With the old daemon running, that would hand the old daemon's directory to the new user and cut the old daemon off. Its own check (`[ -e cirak-ws.conf ]`) looks only at its own file, so it does not notice. | `socket-dir`, `tmpfiles` |
| Port 443 (and 80) | The new set publishes neither. Its Bridge has a private address inside the compose subnet, and only the console is published, on `127.0.0.1` and port 8444. Nothing collides; what is left is a **route**: Traefik has to send the Bridge's name to the new Bridge, and the console's name to the new console (step 7). | `ports` (443 and 80 are only read) |
| Names of users and directories | The new daemon's user is `cirakws` (`--daemon-user`), the state tree `/var/lib/cirak-data` (`--data`), the parts `/var/lib/cirak-data-parts/apps` (`--apps`), the record `.first-install-made` in the directory it is run in (`--dir`). The old set's names differ, but the user and the directories are **given by flags, so the old ones must be looked at** before the flags are chosen. `first-install.sh` never removes a user or a tree that has something in it. | `names` |
| Subordinate ids | A new user takes the next range of 65536 ids after the highest one in `/etc/subuid` and `/etc/subgid`. The old daemon's range is not touched. | `subids` |
| AppArmor | Only when the kernel restricts unprivileged user namespaces, and only if there is no profile for `rootlesskit` yet: one narrow profile, after one question. If the old set already has one, it is shared, and `undo` of the new set does **not** remove it. | `apparmor` |
| Memory and disk | Two sets at once: the old Bridge, console and agents keep running while the new images are pulled and a second rootless daemon starts. Defaults: 3072 MiB available, 20 GiB free on `/` and where the state tree goes (`--min-mem-mib`, `--min-disk-gib`). | `memory`, `disk` |
| The network range | Compose makes a network of `CIRAK_SUBNET` (default `10.30.0.0/24`), with `10.30.0.2` for the Bridge and `10.30.0.3` for the console. **A Swarm's overlay networks are cut out of a large private range by default, so the default subnet can already be taken.** The script reads every Docker network, route and address. | `network` |
| ARM64 | The trial of the first install ran on x86 only. The image is built as an index for amd64 and arm64 by its workflow, but **no part of this way (the image, the parts built for the release, the workspace image, the script) has been seen running on ARM64.** | `arch` (a `note`) |
| Tools | `sudo`, `setfacl`, `loginctl`, `systemctl`, Docker Engine 26 or later, `docker compose`. | `tools` |

## The order, and the way back after every step

The order keeps one thing true: **until step 4 the old set runs as it does today**, and after every step one line puts things back. Lines that need root are written with `sudo`; the person types them, a worker never does. `OLD` stands for the old daemon's user, `NEW` for `cirakws` (or the name given with `--daemon-user`).

### Step 1 — Read, and rehearse

Run `bash scripts/ops/move-check.sh`. Fix every `BLOCKED` with a flag or a value in `.env` (`--daemon-user`, `--data`, `--apps`, `--dir`, `CIRAK_SUBNET`, `CIRAK_CONSOLE_PORT`), except `socket-dir` and `tmpfiles`, which step 4 answers. Then run `first-install.sh` with `--dry-run`: it prints the plan and stops. Pin the image and the workspace image by digest and `cosign verify` them, on the way the release notes say. On ARM64, check that the image's index lists `linux/arm64` and that the workspace image does too, before anything else.

**Way back:** nothing was changed; there is nothing to go back to.

### Step 2 — Keep a copy of the old set

Stop no service. Make read-only copies, owned by the person, outside the old set's directories: the old state directory and the parts directory (`tar -C <dir> -czf`), the old configuration directory, the old units' files, and `/etc/tmpfiles.d/cirak-ws-sock.conf`. Write down, in the person's own notes and not in this repository, the old set's settings that step 5 has to set again (the principal, the organisations the projects may come from, the public origin). Check that each copy can be listed (`tar -tzf`).

**Way back:** nothing of the old set was changed; remove only the copies this step made, if they are not wanted.

### Step 3 — Separate the workers

Do this before the old set is touched (the part "The workers" says how and why): the workers get their own user, or, until the maintainer decides (DQ-MOVE-2), the rule that they never run anything from the old set's directories or under its user manager. Check that a worker's tmux is not inside one of the units that step 4 stops (`systemctl --user status` of the unit lists its processes).

**Way back:** the workers are started again under the user they had: `sudo -u <old worker user> tmux ...` as before; nothing of the old set was changed.

### Step 4 — Let go of `/run/cirak-ws-sock`

This is the one step that **stops** the old set, and it is done only when no agent is running and every agent's work is published or copied (the part "What comes along"). In this order: stop the old Bridge and console units (`systemctl --user stop`, as the old user, through its own manager; the old set's OpenCode on its own port is a separate unit and stays); stop the old rootless daemon's service and **disable** it (`systemctl --user --machine=OLD@.host disable --now docker.service`): a reboot must not start it again on the same path; **move the old tmpfiles file aside** (`sudo mv /etc/tmpfiles.d/cirak-ws-sock.conf /etc/tmpfiles.d/cirak-ws-sock.conf.moved`): `systemd-tmpfiles` reads the files of a directory in name order and, as its manual says, ignores a later line for a path that an earlier one has (not tried here: "Not known"), and `cirak-ws-sock.conf` sorts before `cirak-ws.conf`, so the old file would keep the directory at the next boot. Then check: the directory has no `docker.sock` in it, and `move-check.sh` says `fits` for `socket-dir` and `tmpfiles`. The old containers of the workspaces are stopped with the daemon; their files are in the old state directory, which is not touched.

**Way back:** one command: `sudo mv /etc/tmpfiles.d/cirak-ws-sock.conf.moved /etc/tmpfiles.d/cirak-ws-sock.conf && sudo systemd-tmpfiles --create /etc/tmpfiles.d/cirak-ws-sock.conf && sudo systemctl --user --machine=OLD@.host enable --now docker.service && sudo systemctl --user --machine=OLD@.host start cirak.service cirak-console.service` (the unit names are the old set's own; write them in the notes of step 2). If the new set is already there (step 5), run its way back first.

### Step 5 — Make the new set beside the old

Run `first-install.sh` with the flags of step 1, in a directory of its own (`--dir`), **not** in the old set's directories. It shows its plan, asks once, and records what it made in `.first-install-made`. Its first start writes the configuration and a new connector token into volumes (`cirak-config`, `cirak-token`); the token is never printed. The console prints no password either: its one-time setup code is in the log of `cirak-console`, and the person sets a password with it. Check with the person's own eyes: the Bridge answers on its private address from the host, the console answers on `127.0.0.1` and its port, a first workspace starts and stops. The old set's Bridge and console stay stopped, and nothing is routed to the new one yet.

**Way back:** one command: `cd <the --dir> && bash first-install.sh undo` (it removes exactly what it made, after one question; never a package, never a user that existed, never a tree with something in it), then `docker compose -f compose.filtered.yaml -f compose.workspaces.yaml down` **before** it if the stack is running; then step 4's way back. The volumes of the compose project are removed only by the person, with `docker compose ... down -v`.

### Step 6 — Carry over what is carried over

Only the items marked "carried" in the next part: projects are onboarded again, each agent's unpublished work is published or copied in, the person types the publishing key. Every item lists how long the person is without it.

**Way back:** nothing is deleted from the old set in this step (carrying is copying or publishing). Remove what this step made in the new set: the workspaces and the projects of the new set, through its console.

### Step 7 — Move the route

Point Traefik's route of the Bridge's name to the new Bridge (a private TLS backend: `docs/deploy/TRAEFIK_PRIVATE_BACKEND.md`), and of the console's name to the new console. Because the connector's address is the public origin and its token is new, **the connector stops working at this step until the person has put the new token in it** (the connector is out of this plan: the person does it, and the token is read by the person from the new set's volume, never copied through a worker). If a second name can be had, try the new set under it first (`CIRAK_PUBLIC_ORIGIN` in `.env`) and move the real name when it works. Swarm services and a compose network do not see each other by default; whether Traefik reaches `10.30.0.2:8443` from its overlay network is not known (below).

**Way back:** one command: put the old route file back (`cp <the copy of step 2> <the route>`; Traefik's file provider reads it without a restart) and start the old Bridge and console (the last half of step 4's line). The old connector token is then valid again.

### Step 8 — Keep both for a time, and decide

For a time the person chooses (not fixed here) the old set stays stopped, disabled and complete, and the new one runs. The old set is **never deleted** by this plan; removing it is a separate decision of the maintainer, after the new set has been through at least one upgrade (`first-install.sh upgrade`) and one restart of the server.

**Way back:** step 7's, then step 4's.

## What comes along

"Carried": copied or published so that it is there in the new set. "Made again": the new set makes its own, the person sets what is needed. "Left behind": stays on the old set, readable only there. "Without" is how long the person has no such thing; **no time was measured**, the words say where it starts and ends.

| Item | What happens | Without it |
|---|---|---|
| Projects (the registry, the clones) | **Made again.** A clone is a copy of a repository on GitHub, so each project is onboarded again in the new set, from the organisations `--orgs` allows. Nothing is copied from the old registry. | From step 4 (no Bridge) until each project is onboarded in step 6: a few minutes per project. |
| Agents and their work | **Carried, by publishing.** Each agent has its own copy of the repository on its own branch. Before step 4, each agent's branch is published (or its last commits copied with `git bundle`); an agent that has unpublished work is not stopped. An agent itself (its workspace, its session) is made again in the new set on that branch. | From step 4 until the agent is made again in step 6. |
| Conversation history and session records | **Left behind**, readable on the old set only; the new set starts empty. Whether a record can be read by the new set is not known. | For good, in the new set. |
| Archives (exported sessions) | **Left behind** by default; **carried** by copying the old artifact directory into the new one's, only when both sets are the same release, and not tried. | From step 4 until the copy (or for good). |
| Settings (the configuration) | **Made again.** `container-init` writes the new configuration from `.env`; a file of the old set is not read, not copied, not compared by a script. The person sets: the principal, the organisations, the public origin, the templates file. | None after step 5. |
| The publishing key | **Made again, by the person.** Only the person types a key: this plan and `move-check.sh` never read, copy or print one, and the old key stays where it is (so the way back keeps publishing). | From step 5 until the person has typed it in the new set. |
| The connector's address and token | The **address** is carried by the route (step 7). The **token** is made again: the new set makes its own at its first start and never prints it; the person reads it from the new set's volume and puts it in the connector. | From step 7 until the person has changed the token in the connector. |
| The console's sign-in | **Made again.** The new console starts with a one-time setup code (in its log) and a password the person sets; the old console's sign-in is not carried. Whether the old sign-in's other ways (a provider's) can be had in the container is not known. | From step 4 until the person sets the password in step 5. |
| The parts (Cirak's wrapper and agent) | **Made again** by the new image for its own release (`cirak workspace apps build --without-claude`, inside `first-install.sh`); it checks the release's signature and checksum before it writes a byte. The old parts are not reused. | None after step 5. |

## The workers

The five workers run as the same user as the old Bridge: they can reach everything that user can, the old daemon's socket included (the old socket's list gives the Bridge's user `rw`), and the Bridge's runtime directory. An incident of this kind is what D253 is about. The new set is built so that this stops being true of it, and one decision remains for the maintainer.

What the new set already does: the Bridge, the console and the filter run in containers as their own numeric users (65532 and 65533), with no host user; their sockets are in Docker **volumes**, not in a directory of the host's user; the rootless daemon belongs to `cirakws` and `/run/cirak-ws-sock` is `0750` for it, so a worker that runs as another user gets `EACCES` on it, and a test that tries to replace a socket there fails instead of succeeding; the state tree is `0710` for 65532 with one access entry for the daemon's user. A bare `cirak serve` on the host can no longer replace "the live Bridge's sockets" (incident #2315): the live Bridge's sockets are not in the host's filesystem.

What to propose (DQ-MOVE-2): **the workers get a user of their own** (`cirak-work`, with its own home, no linger for any Cirak unit, not in the `docker` group, no access entry on any path of the new set), and their workspaces under `/opt/cirak/workspace/workers` are handed to it. Until that is decided: (1) the workers never start a unit, never run `docker compose`, never open `.env` or the volumes of the new set; (2) every run of a binary is `env -i` with a sandbox `HOME` and `XDG_RUNTIME_DIR`, as the tasks already say; (3) the old user's manager is not the workers' manager (step 3's check).

## What this does not do

It does not touch the host: no service is stopped, no file written, no package installed by anything in this repository; the person runs every command above. It does not delete the old set, does not read any configuration, credential or provider file, does not change Traefik, DNS, the firewall or the connector, and does not move the workers. `move-check.sh` is tested against a fake host (a temporary tree and stub commands); it has **not** been run against a real one.

## Not known

- ARM64: whether the image, the parts of the release, the workspace image and `first-install.sh` work there. The trial has only run on x86.
- Whether Traefik in a Swarm reaches `10.30.0.2:8443` on a compose bridge network (the routing and isolation rules of the two are Docker's, and not tried). The plan may need the proxy on the host's network, or a published loopback port.
- What `systemd-tmpfiles` does here with two lines for one path: the manual was read, the server was not tried.
- Whether two rootless daemons (two users) can run at once on one host. `first-install.sh` cannot start the second one on another path (DQ-MOVE-1), so the plan runs them one after the other.
- Whether the new set can read the old set's conversation history or its archives.
- Whether the console's other ways to sign in exist in the container.
- How long each "without" lasts.

## Decisions for the maintainer

- **DQ-MOVE-1.** Add `--socket-dir` (and a tmpfiles file named from it) to `first-install.sh`, so that both sets can run at the same time and step 4 is not a stop of the old set? It would change a script that is not this plan's; without it, the move is one after the other.
- **DQ-MOVE-2.** A user of their own for the five workers (as above)?
