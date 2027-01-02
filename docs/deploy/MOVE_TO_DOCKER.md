# Moving from Cirak on the host to Cirak in Docker, on the same server (MOVE-PLAN, D258)

The main way to run Cirak from v0.1.0 on. Until v0.1.0 is out it is being finished: expect changes.

> **In plain words.** At the end you have Cirak in Docker on this server, and the old Cirak stopped, disabled and kept whole beside it. **Nothing is deleted, by any step.**
> Steps 1 to 3: you are not without Cirak; only the five workers pause in step 3 (not measured).
> Step 4: you are without Cirak from the moment the old Bridge is stopped until step 5 has started the new one (not measured).
> Step 5: still without it until the new Bridge answers and you have set the console's password (not measured).
> Steps 6 and 7: agents are back one by one as you make them again (not measured); the connector is out from the route switch until you put the new token in it (not measured).
> Step 8: you are not without Cirak. Every step has one line that puts things back, and it works from any line of the step.
> Nothing here has been run on a server: read it, do not trust it.

Status: a plan for the main way (from v0.1.0 on; until then it is being finished: expect changes), **not yet run**. Nothing in it has been run on a server: it was written from the files of this repository (`deploy/cirak-container/first-install.sh`, the compose files, `scripts/ops/workspace-host.sh`) and from what the maintainer's desk knows of the machine. This repository is public, so the document has no address and no name of any host. Where it says "the old set" it means Cirak as it runs today: the Bridge and the console as systemd **user** units of one user, a rootless Docker daemon of a second user with its socket in `/run/cirak-ws-sock`, and the agents in workspaces. "The new set" is what `first-install.sh` makes. The one rule of the whole plan: **the old set is never deleted here.** It is stopped, moved aside and kept, so that every step has a way back.

What is known of the server (from the desk, not read by this plan): Linux on ARM64; Docker Swarm with Traefik holding ports 80 and 443; Cirak rc.32; OpenCode under its own user; a rootless daemon of its own user with the socket in `/run/cirak-ws-sock`; the parts (Cirak's wrapper and agent) in one directory of the old set; five workers' tmux sessions under the **same** user as the Bridge.

`scripts/ops/move-check.sh` is the reading half of this plan. It prints, for each point of the next part, `fits`, `note` or `BLOCKED`, and changes nothing (no sudo, no write, no service; docker only by `version`, `network ls` and `network inspect`). Run it as an ordinary user, first.

## What collides

`first-install.sh` is written for a host that has no Cirak. Point by point, what it does on this one:

| Point | What happens | `move-check.sh` |
|---|---|---|
| The socket directory | `first-install.sh` has `/run/cirak-ws-sock` fixed in it (no flag). It writes `/etc/tmpfiles.d/cirak-ws.conf` with `d /run/cirak-ws-sock 0750 <its user> <its user> -` and runs `systemd-tmpfiles --create` on it: **a `d` line sets the owner and the mode of a directory that is there.** With the old daemon running, that would hand the old daemon's directory to the new user and cut the old daemon off. Its own check (`[ -e cirak-ws.conf ]`) looks only at its own file, so it does not notice. | `socket-dir`, `tmpfiles` |
| Port 443 (and 80) | The new set publishes neither. Its Bridge has a private address inside the compose subnet, and only the console is published, on `127.0.0.1`. **The default port of the console is 443 now (TRIAL-FIX-5: its gate takes a Host with no port, so the name `localhost` with no port is the address that works on a host with no proxy); on this server Traefik holds 443, so the move gives `--console-port 8444` to `first-install.sh` (step 4), and the console is reached through Traefik's route, which has to send the Host the console's gate accepts (`console.hosts`).** Nothing collides; what is left is a **route**: Traefik has to send the Bridge's name to the new Bridge, and the console's name to the new console (step 7). | `ports` (443 and 80 are only read) |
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

Run `bash scripts/ops/move-check.sh` with the same `--data`, `--apps`, `--dir` and `--daemon-user` you will give `first-install.sh`; a line that says "not known" means the script could not look (a tool is missing, or a directory is closed to this user): look yourself before you go on. Fix every `BLOCKED` with a flag or a value in `.env` (`--daemon-user`, `--data`, `--apps`, `--dir`, `CIRAK_SUBNET`, `CIRAK_CONSOLE_PORT`), except `socket-dir` and `tmpfiles`, which step 4 answers. Then run `first-install.sh` with `--dry-run`: it prints the plan and stops. Pin the image and the workspace image by digest and `cosign verify` them, on the way the release notes say. On ARM64, check that the image's index lists `linux/arm64` and that the workspace image does too, before anything else.

**Way back:** nothing was changed; there is nothing to go back to.

### Step 2 — Keep a copy of the old set

Stop no service. Make read-only copies, owned by the person (mode 0600, in a directory only the person can read), outside the old set's directories: the old state directory and the parts directory (`tar -C <dir> -czf`), the old configuration directory, the old units' files, `/etc/tmpfiles.d/cirak-ws-sock.conf`, **and the route of the proxy**: Traefik's own file if it reads its routes from a file, **or**, if it reads them from the labels of a Swarm service, the labels of the two services (`docker service inspect <service> --format '{{json .Spec.Labels}}'`; they can hold a password hash, so the copy stays private). Which of the two it is, is not known here. Write down, in the person's own notes and not in this repository, the old set's settings that step 5 has to set again (the principal, the organisations the projects may come from, the public origin). Check that each copy can be listed (`tar -tzf`).

**Way back:** nothing of the old set was changed; remove only the copies this step made, if they are not wanted.

### Step 3 — Separate the workers

Decided (D259): **the five workers get a user of their own, `cirak-work`, before the new set is made.** The maintainer does it by hand, after his yes; the workers **pause** meanwhile (no task is taken; not measured). In this order:
1. Let each worker finish or park the task it holds, then stop the five tmux sessions.
2. `sudo useradd -m -s /bin/bash cirak-work`. The user is in no group of the old set, not in the `docker` group, has no linger for any Cirak unit and no access entry on any path of either set.
3. Hand the workers' own directories to it: `sudo chown -R cirak-work: <the workers' directories>` (the names are the maintainer's, not written here).
4. Each worker signs in again under the new user (`gh`, the agent's own CLI, the git identity): **only the person types a login or a key**; nothing is copied from the old user's home, and the Go build cache is built again (the first run is slow).
5. Check, as the new user, that it **cannot** reach the old set: `sudo -u cirak-work ls /run/cirak-ws-sock` and a read of the old state directory must both say "Permission denied". Start the five tmux sessions under `cirak-work`.
Check also that no worker's tmux sits inside one of the units that step 4 stops (`systemctl --user status` of the unit lists its processes).

**Way back:** one command: stop the five sessions, then `sudo chown -R cirak: <the workers' directories>`, and start them under the user they had. `cirak-work` is not removed (nothing is deleted here).

### Step 4 — Let go of `/run/cirak-ws-sock`

This is the one step that **stops** the old set. It is done only when no agent is running and every agent's work is published or copied (the part "What comes along"). `first-install.sh` does not look at whether the folder `/run/cirak-ws-sock` is somebody else's: today it would write its tmpfiles file and `systemd-tmpfiles --create` would hand the folder to the new user under a running daemon. A change makes it **stop before it writes anything** when the folder is there and is not its own (another owner, a live socket in it, or another tmpfiles file that names it), and say what uses it: #3159 (TRIAL-FIX-9), which was not merged when this was written. Until a `first-install.sh` with it is the one you run, this step is the only guard, and `move-check.sh` (`socket-dir`, `tmpfiles`) is the check; after it, its stop is a second guard, and a stop from it means this step was not finished.

There is no `--socket-dir` (D259): the two sets run one after the other, and they never use the folder together. In this order, each line safe to stop after:
```
# (a) the old Bridge and console: stopped AND disabled, so that a reboot does not bring them back without their daemon
systemctl --user --machine=OLD@.host disable --now <bridge unit> <console unit>
# (b) the old rootless daemon: stopped and disabled, so that a reboot does not start it on the same path
systemctl --user --machine=OLD@.host disable --now docker.service
# (c) the old tmpfiles file moved aside: systemd-tmpfiles reads a directory's files in name order and, as its manual says, ignores a later line for a path an earlier one has (not tried: "Not known"), and cirak-ws-sock.conf sorts before cirak-ws.conf
sudo mv /etc/tmpfiles.d/cirak-ws-sock.conf /etc/tmpfiles.d/cirak-ws-sock.conf.moved
```
(a) and (b) are run as root through `sudo`, for the old user's own manager. The old set's OpenCode, on its own port, is a separate unit and stays. Then check: the folder has no `docker.sock` in it, and `move-check.sh` says `fits` for `socket-dir` and `tmpfiles`. The old containers of the workspaces stop with the daemon; their files are in the old state directory, which is not touched.

**Way back:** one command, and it works after any of the lines above, or none, or a reboot in the middle, because each part does nothing when its line did not run: `sudo sh -c '[ ! -e /etc/tmpfiles.d/cirak-ws-sock.conf.moved ] || mv /etc/tmpfiles.d/cirak-ws-sock.conf.moved /etc/tmpfiles.d/cirak-ws-sock.conf; systemd-tmpfiles --create /etc/tmpfiles.d/cirak-ws-sock.conf; systemctl --user --machine=OLD@.host enable --now docker.service; systemctl --user --machine=OLD@.host enable --now <bridge unit> <console unit>'` (the unit names are the old set's own; write them in the notes of step 2; the parts are separated by `;` so one that has nothing to do does not stop the next). If the new set is already there (step 5), run its way back first.

### Step 5 — Make the new set beside the old

Run `first-install.sh` with the flags of step 1 **and `--console-port 8444`** (443 is Traefik's), in a directory of its own (`--dir`), **not** in the old set's directories. It shows its plan, asks once, and records what it made in `.first-install-made`. Its first start writes the configuration and a new connector token into volumes (`cirak-config`, `cirak-token`); the token is never printed. The console prints no password either: its one-time setup code is in the log of `cirak-console`, and the person sets a password with it. Check with the person's own eyes: the Bridge answers on its private address from the host, the console answers on `127.0.0.1` and its port, a first workspace starts and stops. The old set's Bridge and console stay stopped, and nothing is routed to the new one yet.

**Way back:** one command: `cd <the --dir> && bash first-install.sh undo` (it removes exactly what it made, after one question; never a package, never a user that existed, never a tree with something in it), then `docker compose -f compose.filtered.yaml -f compose.workspaces.yaml down` **before** it if the stack is running; then step 4's way back. The volumes of the compose project are removed only by the person, with `docker compose ... down -v`.

### Step 6 — Carry over what is carried over

Only the items marked "carried" in the next part: projects are onboarded again, each agent's unpublished work is published or copied in, the person types the publishing key. Every item lists how long the person is without it.

**Way back:** nothing is deleted from the old set in this step (carrying is copying or publishing). Remove what this step made in the new set: the workspaces and the projects of the new set, through its console.

### Step 7 — Move the route

Point Traefik's route of the Bridge's name to the new Bridge (a private TLS backend: `docs/deploy/TRAEFIK_PRIVATE_BACKEND.md`), and of the console's name to the new console. Because the connector's address is the public origin and its token is new, **the connector stops working at this step until the person has put the new token in it** (the connector is out of this plan: the person does it, and the token is read by the person from the new set's volume, never copied through a worker). If a second name can be had, try the new set under it first (`CIRAK_PUBLIC_ORIGIN` in `.env`) and move the real name when it works. Swarm services and a compose network do not see each other by default; whether Traefik reaches `10.30.0.2:8443` from its overlay network is not known (below).

**Way back:** one command: put the old route back from the copy of step 2 (a file: `cp <the copy> <the route>`, which Traefik's file provider reads without a restart; labels: `docker service update --label-add` with each saved label) and run step 4's way-back line, which starts the old Bridge and console. The old connector token is then valid again.

### Step 8 — Keep both for a time, and decide

For a time the person chooses (not fixed here) the old set stays stopped, disabled and complete, and the new one runs. The old set is **never deleted** by this plan; removing it is a separate decision of the maintainer, after the new set has been through at least one upgrade (`first-install.sh upgrade`) and one restart of the server.

**Way back:** step 7's, then step 4's.

## What comes along

"Carried": copied or published so that it is there in the new set. "Made again": the new set makes its own, the person sets what is needed. "Left behind": stays on the old set, readable only there. "Without" is how long the person has no such thing; **no time was measured**, the words say where it starts and ends.

| Item | What happens | Without it |
|---|---|---|
| Projects (the registry, the clones) | **Made again.** A clone is a copy of a repository on GitHub, so each project is onboarded again in the new set, from the organisations `--orgs` allows. Nothing is copied from the old registry. | From step 4 (no Bridge) until each project is onboarded in step 6: a few minutes per project. |
| Agents and their work | **Carried, by publishing.** Each agent has its own copy of the repository on its own branch. Before step 4, each agent's branch is published (or its last commits copied with `git bundle`); an agent that has unpublished work is not stopped. An agent itself (its workspace, its session) is made again in the new set on that branch. | From step 4 until the agent is made again in step 6. |
| History (the days page) | **Carried by copy**, only when both sets are the same release: the store is `<state directory>/history/`, daily files in one format (ADR-045). The new tree belongs to 65532 with mode 0710, so the copy needs `sudo cp -a` and then `sudo chown -R 65532:65532` on what was copied; it has not been tried. Without the copy the page starts empty. | From step 5 until the copy, or for good. |
| Conversation and session records | **Left behind**, readable on the old set only; the new set starts empty. Whether a record can be read by the new set is not known. | For good, in the new set. |
| Archives (exported sessions) | **Left behind** by default; **carried** by copying the old artifact directory into the new one's, only when both sets are the same release, with the same `sudo cp -a` and `sudo chown -R 65532:65532` as the history, and not tried. | From step 4 until the copy (or for good). |
| Settings (the configuration) | **Made again.** `container-init` writes the new configuration from `.env`; a file of the old set is not read, not copied, not compared by a script. The person sets: the principal, the organisations, the public origin, the templates file. | None after step 5. |
| The publishing key | **Made again, by the person.** Only the person types a key: this plan and `move-check.sh` never read, copy or print one, and the old key stays where it is (so the way back keeps publishing). | From step 5 until the person has typed it in the new set. |
| The connector's address and token | The **address** is carried by the route (step 7). The **token** is made again: the new set makes its own at its first start and never prints it; the person gets its values with `docker compose exec cirak cirak connect` (the command `container-init` itself names): **it prints the connector's values, the token included, in the person's own terminal**, so it is never run where a worker, a log or Chat can see it, and the person types or pastes them into the connector. | From step 7 until the person has changed the token in the connector. |
| The console's sign-in | **Made again.** The new console starts with a one-time setup code (in its log) and a password the person sets; the old console's sign-in is not carried. Whether the old sign-in's other ways (a provider's) can be had in the container is not known. | From step 4 until the person sets the password in step 5. |
| The parts (Cirak's wrapper and agent) | **Made again** by the new image for its own release (`cirak workspace apps build --without-claude`, inside `first-install.sh`); it checks the release's signature and checksum before it writes a byte. The old parts are not reused. | None after step 5. |

## The workers

The five workers run as the same user as the old Bridge: they can reach everything that user can, the old daemon's socket included (the old socket's list gives the Bridge's user `rw`), and the Bridge's runtime directory. An incident of this kind is what D253 is about. The new set is built so that this stops being true of it, and step 3 takes the workers out of the old user.

What the new set already does: the Bridge, the console and the filter run in containers as their own numeric users (65532 and 65533), with no host user; their sockets are in Docker **volumes**, not in a directory of the host's user; the rootless daemon belongs to `cirakws` and `/run/cirak-ws-sock` is `0750` for it, so a worker that runs as another user gets `EACCES` on it, and a test that tries to replace a socket there fails instead of succeeding; the state tree is `0710` for 65532 with one access entry for the daemon's user. A bare `cirak serve` on the host can no longer replace "the live Bridge's sockets" (incident #2315): the live Bridge's sockets are not in the host's filesystem.

What was decided (D259, DQ-MOVE-2): **the workers get a user of their own**, `cirak-work`, with its own home, no linger for any Cirak unit, not in the `docker` group and no access entry on any path of either set; their directories are handed to it. Step 3 says how, in what order, with its way back, and that the workers pause meanwhile; the maintainer does it by hand after his yes, **before the new set is made**. Until then: (1) the workers never start a unit, never run `docker compose`, never open `.env` or the volumes of the new set; (2) every run of a binary is `env -i` with a sandbox `HOME` and `XDG_RUNTIME_DIR`, as the tasks already say; (3) the old user's manager is not the workers' manager (step 3's check).

## What this does not do

It does not touch the host: no service is stopped, no file written, no package installed by anything in this repository; the person runs every command above. It does not delete the old set, does not read any configuration, credential or provider file, does not change Traefik, DNS, the firewall or the connector, and does not move the workers (step 3 is the maintainer's, by hand). `move-check.sh` is tested against a fake host (a temporary tree and stub commands); it has **not** been run against a real one.

## Not known

- ARM64: whether the image, the parts of the release, the workspace image and `first-install.sh` work there. The trial has only run on x86.
- Whether Traefik reads its routes from a file or from the labels of a Swarm service: step 2 and step 7 say what to copy and put back for each, and neither was tried.
- Whether Traefik in a Swarm reaches `10.30.0.2:8443` on a compose bridge network (the routing and isolation rules of the two are Docker's, and not tried). The plan may need the proxy on the host's network, or a published loopback port.
- What `systemd-tmpfiles` does here with two lines for one path: the manual was read, the server was not tried.
- Whether two rootless daemons (two users) can run at once on one host. `first-install.sh` has no flag for another path and none is added (D259), so the plan runs them one after the other.
- Whether the new set can read the old set's conversation history or its archives.
- Whether the console's other ways to sign in exist in the container.
- How long each "without" lasts.

## Decided (D259)

- **DQ-MOVE-1:** no `--socket-dir`. The two sets run one after the other; `first-install.sh` is to stop when the folder is somebody else's (#3159); step 4 says so.
- **DQ-MOVE-2:** yes, the workers get their own user, `cirak-work`, before the new set is made (step 3).
- Open: which way Traefik holds its routes (a file or the labels of a Swarm service), and the times of the boxed "not measured" lines: the maintainer's server tells.
