# ADR-038 Amendment A17: Cirak itself in a container, the first way to install (INSTALL-DOCKER, D180)

Date: 2026-12-28. Status: **PROPOSED** (task #2371; a record and a **proof in a sandbox**: **no product code**, nothing published, no image pushed, no host touched). It answers **D180** (the maintainer, 28 December: "ana çalışma yöntemimiz Cirak docker container'da ve Agent'larda container'da olacak ... 2. yöntem k8s, son önerdiğimiz yöntem direkt bilgisayara kurulum"): **Docker first (Cirak and the agents in containers), Kubernetes second, a direct install on the computer last; all of it before v0.1.0.** It builds on ADR-038 A1 section 1.2 (Cirak as a container) and A2 (container mode as the primary target), and **changes no D-item**; where it needs a change of what a record says (the daemon must be rootless; the listen rule; the state paths), it says so as a DESIGN-QUESTION (section 11). The reader of the README is the goal: **one compose file, one command, a page to open.** Facts are marked **VERIFIED** (read in the code, `main` `8fd80b43`, 28 December), **VERIFIED (docs)** (read on the vendor's page that day; where a page did not say it, it is **NOT STATED** and is **UNVERIFIED** here) or **UNVERIFIED** (not read, not run, or from memory). **The proof** (section 2.5) is a test of this change, `internal/workspace/docker/filterproof_test.go`; it ran against the real provider and the fake daemon and shows what it shows (and nothing more).

## 0. Summary and recommendations

1. **What runs (section 1):** Cirak (the Bridge, and its console gate as a second process of the same binary), **a filter** that is the only holder of the daemon's socket, and, made by Cirak through the filter, one egress proxy and one harness container per workspace. **Cirak never holds the daemon's own socket**; it holds a socket that **admits only the calls the provider makes** (the same allowlist the provider's engine already has, `allowed`, plus the closed shape of a workspace's create body, ADR-038 section 7.3). The proof (2.5) shows the provider's whole flow passing such a filter with nothing refused, and **21 hostile calls refused and never reaching the daemon**.
2. **What the socket still gives (section 2):** on **rootless Docker** the filter holds the power of one unprivileged user; on **ordinary Docker** (a root daemon) **whoever holds the socket is root on the host**, and the filter is then a **small, closed program that is the only root-equivalent piece**, not a protection of the host from a bug in the filter. On **Docker Desktop** the daemon is root **inside a VM** (UNVERIFIED on a page read here); the host is reached only through its file sharing. **Recommended default: the filtered socket**, whatever the daemon is, **with the plain words about what it still gives**; **rootless is the better end** and a documented hardening, not a precondition.
3. **Paths (section 3):** a bind mount's source is **resolved by the daemon on the host, not in Cirak's container**: the provider writes `state_dir`-based strings (proved, 2.5), so **the state must be at the same absolute path in both places** (`${CIRAK_DATA}:${CIRAK_DATA}`). Named volumes need a code change (`volume-subpath`, Engine version UNVERIFIED).
4. **Images (section 4):** published with the release, **multi-architecture (amd64, arm64) as one index, signed (cosign, keyless, the release workflow's identity), with the digest in a compose file that is itself a release asset**; the first start, an upgrade guarded by "nothing in flight", a way back by the backup made before, and a backup that takes Cirak down only when it is idle.
5. **The address (section 5):** Cirak **cannot today** listen on a wildcard address (`ValidateListen`); in a container it would have to be a **private IP in remote TLS mode**. **Recommended:** a proxy container in the same compose, **published on the host's loopback only** (`127.0.0.1:...`), talking to Cirak's private address over a compose network with a certificate made at first start; the compose file never publishes on `0.0.0.0`.
6. **Moving the maintainer's host install (section 7)** is possible **without moving a byte of state**: the same uid, the same absolute paths, the rootless `cirak-ws` daemon he already has behind the filter. A plan, not run.
7. **What is lost (section 8):** sessions made by a harness **on the host** (their transcripts and `--resume` need host paths and the host user).
8. **Slices (section 10):** DF-1 the filter, DF-2 the daemon mode and the socket check, DF-3 the images with the release, DF-4 the compose file and the first start, DF-5 upgrade, backup and way back, DF-6 the move of the host install, DF-7 the live check; **about 20 to 26 working days in all**, DF-1 first.
9. **DESIGN-QUESTIONs (section 11), each with a recommendation:** the default daemon mode; the filter's shape; what "rootless required" becomes; the paths; how the proxy reaches Cirak; the first sign-in; the registry; the host-session loss.

## 1. What runs

| Container | What it is | Holds | Network |
|---|---|---|---|
| `cirak` | the released `cirak` binary (the file `cirak upgrade` and `install.sh` install), run as a numeric non-root user: the Bridge, and a **second process of the same binary for the console gate** (ADR-038 A1 1.2) | its state, its config, its token **as files**; **no daemon socket**; the **filter's** socket | the compose network (private address) |
| `docker-filter` | **DF-1**: a small mode of the same binary (`cirak docker-filter`), read-only root, `cap_drop: ALL`, `no-new-privileges`, **no network at all** | **the daemon's socket, and nothing else of Cirak's**; it serves a second socket for Cirak | none |
| `proxy` | the reverse proxy of the user's choice (Caddy in the example), published on the host's **loopback only** | the certificate of the outside name | the compose network + `127.0.0.1` on the host |
| (made by Cirak through the filter) | per workspace: a harness container and an **egress proxy** (`deploy/cirak-egress-proxy`), and the helper containers of A3/A14 | the workspace's own directory | the workspace's own networks |

**The three images of this record:** `cirak` (the binary; also the filter's, by a different command), `cirak-egress-proxy`, and the worker image(s) of `deploy/cirak-worker` (default and `polyglot`). **VERIFIED:** `deploy/cirak-container/{Containerfile,compose.yaml}` exist and say "experimental, not supported, not shipped"; the Containerfile **verifies** the release before it unpacks it (sha256 and cosign over `checksums.txt`) and runs as `65532:65532`; the compose file mounts **one dedicated directory of the rootless daemon's socket**, never the rootful socket and never the rootless runtime directory.

## 2. The daemon's socket

### 2.1 What is true today (read off `main` `8fd80b43`)
| # | Fact | Status |
|---|---|---|
| S1 | The provider's `Engine` sends **only** calls its allowlist names (`allowed`: `GET /info`, `/version`, an image inspect, `POST /networks/create`, `POST /containers/create`, start/stop/inspect/list/delete of the workspace's own `cirak-ws-`, `cirak-px-`, `cirak-eg-`, `cirak-clean-`, `cirak-export-`, `cirak-cn-` names, three exec calls, update and stats of the harness container, the oom `events` query), and **the allowlist is checked by a test at the fake daemon too**. **No pull, no build, no volume, no secret, no kill, no prune.** | **VERIFIED** (`internal/workspace/docker/engine.go`, `dockerfake`) |
| S2 | The create body of a workspace is **exactly** ADR-038 section 7.3: `Image`, `User`, `Labels`, `Env`, and a `HostConfig` of `NetworkMode` (its own network), `CapDrop: ["ALL"]`, `ReadonlyRootfs`, `Tmpfs`, limits, `RestartPolicy`, and **bind mounts whose every source is under `<state_dir>/<id>/`**; never `Privileged`, `PidMode`, `Binds`, `Devices`, `CapAdd`, `SecurityOpt`, a host network, a published port, `docker.sock`. | **VERIFIED** (`TestTheCreateBodyIsExactlySection73`, `TestTheCreateBodyNeverHasWhatSection73Forbids`) |
| S3 | **The provider refuses a daemon that is not rootless** (`ReasonDaemonNotRootless`, `TestCreateRefusesADaemonThatIsNotRootlessAndAnImageThatCannotRun`): an ordinary Docker is not accepted today. | **VERIFIED** |
| S4 | The socket check (`CheckSocket`, W7-ACL, D103) accepts a socket **owned by neither root nor the Bridge's user**, with no access for others, **access-list entries only for the Bridge's user** and no group. A filter socket must be accepted by an equal rule (DF-2). | **VERIFIED** (A1 1.2 and `docs/deploy/CIRAK_CONTAINER.md`) |
| S5 | ADR-038 Q1 / D67: **Cirak never holds the rootful socket.** D180 says the same in other words: "Cirak must never hold the unfiltered root socket". | **VERIFIED** |

### 2.2 What the socket still gives, said plainly
| Daemon | Who holds the socket | What it gives that holder | What the filter changes |
|---|---|---|---|
| **Rootless Docker** (a user's own daemon: the `cirak-ws` user of A1) | the filter | the power of that **one unprivileged user**: containers and files of that user; the daemon runs without root (**VERIFIED (docs)**: "run the Docker daemon and containers as a non-root user to mitigate potential vulnerabilities in the daemon and the container runtime") | Cirak (large, parses data an agent writes) no longer holds it; **a bug in the filter gives the unprivileged user, not the host** |
| **Ordinary Docker on Linux** (a root daemon) | the filter | **root on the host**: the page says "only trusted users should be allowed to control your Docker daemon" and that a bind mount shares a host directory "without limiting the access rights of the container" (**VERIFIED (docs)**). Whoever can send an unfiltered create can mount `/` | **the only root-equivalent piece is the filter**: a closed program that sends what the closed list allows, with every mount under `state_dir`. **A bug in the filter is root on the host**; the filter is small, has no network, and is the thing to review and fuzz |
| **Docker Desktop (Mac, Windows)** | the filter | root **inside the VM**; the host is reached through the VM's **file sharing** only (the page read did not say this: **UNVERIFIED**) | the same as ordinary Docker, with the VM as the second wall |

**Default (recommended): the filtered socket for every daemon**, the compose file **names which of the three rows the person is in** (the filter asks `GET /info` and says "rootless" or "NOT rootless: the filter is root-equivalent on this host") and the **README says it in one sentence**. **Rootless is the better end** (the wall is the OS's, not the filter's) and the runbook says how to get there; it is **not** a precondition for a person who has only ordinary Docker or Docker Desktop: for that person it would stop the first command.

### 2.3 The filter (DF-1)
- **What it is.** A mode of the **same signed binary** (`cirak docker-filter`), run as a **second container from the same image** with a different command (no second image to sign or publish). It listens on a socket for Cirak and dials the daemon's socket; for each request it decides **before a byte reaches the daemon**.
- **What it admits.** (1) **The provider's allowlist itself**: `allowed(method, path)` and the query checks of `Engine.call` (`renameQueryOK`, `topQueryOK`, `statsQueryOK`, `eventsQueryOK`, the update body), **the same code**, so the two cannot drift. (2) **The closed shape of a create body** (S2): the key list, `CapDrop` exactly `["ALL"]`, `ReadonlyRootfs`, the network a workspace's own, **every mount a `bind` whose source is under `state_dir/` (or the parts directory) with no `..`**, and nothing else of `HostConfig`. (3) **The same for the helper containers** (egress proxy, cleaner, export, login helper), each with its own closed shape (**to be written in DF-1**: the proof covers the harness container's body only). (4) Bounded bodies, no redirect, no upgrade but the exec stream.
- **What it does not do.** It does not authenticate Cirak beyond the socket's own owner (the compose network and the socket directory are the wall); it does not rate-limit; it is **not a second allowlist written by hand**: the provider's is imported.
- **The exec stream.** `POST /exec/{id}/start` is a **connection upgrade** (a raw stream): the filter must pass it through after admitting the call; **the proof does not exercise it** (UNVERIFIED; DF-1's first test).

### 2.4 The socket check for the filter (DF-2)
Cirak's `CheckSocket` was written for the rootless socket (S4). The filter's socket in a shared volume has a different owner story (two numeric uids in two containers, ACLs in a volume UNVERIFIED). **DF-2** accepts the filter's socket by **its peer credential** (the uid of the process that holds it, read from the connection as the provider already does for the rootless socket: `Peer`) **and** an identity request the filter answers (a Cirak-only path), not by file ACLs. **Not proven here** (the proof fakes the file system's answers).

### 2.5 The proof, run in a sandbox (a test of this change; no daemon, no host)
`internal/workspace/docker/filterproof_test.go` puts a **filter in front of the fake daemon** (the filter admits with the provider's own `allowed` and query checks plus the create-body shape of 2.3) and gives the **real provider** the filter's socket only.
- **The flow passes.** `Create`, `Start`, `Status`, `Stop` of a workspace through the filter: **nothing refused, and every admitted call reached the daemon** (the filter admitted the same number of calls the daemon saw).
- **The paths are `state_dir` strings.** Every bind source of the create body the daemon received is a string **under `state_dir`** (the proof reads them off the daemon's request): so a Cirak in a container must see `state_dir` at **the same absolute path** the daemon sees on the host (section 3).
- **21 hostile calls are refused with 403 and never reach the daemon:** a privileged create; a create with the host network; with `Binds: ["/:/host"]`; with a mount of `/`; with a mount of `/var/run/docker.sock`; with no `CapDrop`; with `CapAdd: SYS_ADMIN`; with the host PID namespace; with a device; with a top-level `Cmd` the shape does not have; a delete of a container that is not a workspace's; a kill; an attach; an exec in a container that is not a workspace's; a build; a pull; a volume create; a secrets list; a prune; a swarm read; a dot segment. After them **the daemon's request count is unchanged**.
- **The proof has teeth.** With a part of the filter switched off (the allowlist, the body check, the mount check, the capability check), the matching hostile call **does** reach the stand-in daemon, and with the whole filter on it does not; **I also cut six mutants of the test's own filter** (the body check off, the allowlist off, an unknown `HostConfig` key let through, the mount prefix off, everything refused, the network mode unchecked): **all six are caught by a failing test**.
- **What it does not show:** the exec upgrade (above); the helper containers' bodies; a real daemon or a real socket file system; Docker Desktop; throughput. It shows that **a closed filter is derivable from what the provider already is**, and that the provider's real calls pass it.

## 3. Paths: who resolves what

**The fact (proved in 2.5).** The provider tells the daemon `Source: <state_dir>/<id>/work` and the like. **The daemon resolves a bind source on its own host** (**VERIFIED (docs)** only in part: the volumes page read says a volume "is stored within a directory on the Docker host"; the bind-mount page was not read: **UNVERIFIED** as a quotation, and it is how Docker works). So a Cirak in a container that thinks `state_dir` is `/var/lib/cirak/ws` and a host where that path is something else makes **every workspace mount the wrong directory**, or an empty one.

**Rule (recommended, first slices): the same absolute path on both sides.** The compose file mounts the host's state directory **at its own path**: `${CIRAK_DATA}:${CIRAK_DATA}` with `CIRAK_DATA` an absolute path, and `workspace.state_dir`, `workspace.apps_dir` and the other host-visible keys (artifact, cache) are under it. **Named volumes for `state_dir` do not work** with today's provider (a `bind` mount names a path, not a volume); a change to `Type: volume` with `VolumeOptions.Subpath` is a later slice (**the page read says the subdirectory must exist in the volume before it is mounted; the Engine version that offers `volume-subpath` is NOT STATED: UNVERIFIED**).
**Docker Desktop:** the shared host directories are the person's to choose (**the page read did not say which are shared by default: UNVERIFIED**); the compose file's `CIRAK_DATA` must be inside one; file-sharing speed and ownership are UNVERIFIED.
**Who is whom:** the container's user must be the **uid that owns the state on the host** (the compose file takes `user: "${CIRAK_UID}:${CIRAK_GID}"`, not a fixed 65532, when the state already exists: the move of section 7 needs it) and the workspaces' uid mapping (`workspaceuidmap`) is the daemon's: **UNVERIFIED on a rootful daemon**.

| What | Where it lives | Mount |
|---|---|---|
| Cirak's state (registry, overlay, `published.json`, audit journal, the run record, artifacts) | `${CIRAK_DATA}/state` | same-path bind |
| Workspaces' directories (`work`, `claude`, `cache`, secrets of a workspace) | `workspace.state_dir` under `${CIRAK_DATA}/ws` | same-path bind (the daemon mounts them into the harness containers) |
| Cirak's parts for the agents (`apps_dir`) | `${CIRAK_DATA}/apps` | same-path bind, read-only into the harness containers |
| Projects' clones (`projects.clone_root`) | `${CIRAK_DATA}/projects` | same-path bind (the clone is Cirak's own; the workspace gets a copy) |
| Config, token files, logins (profiles), the console's sign-in files | `${CIRAK_CONFIG}` | a volume or a bind, read-only to Cirak where it can be, **files only, no secret in the compose file** |
| The two sockets (the filter's, the console gate's) | a shared tmpfs volume | not on the host |

## 4. The images, the first start, the upgrade, the way back, the backup

### 4.1 Publishing (DF-3; **designed here, not run: no workflow was touched or triggered**)
- **What:** `ghcr.io/nevzatcirak/cirak` (the binary; also the filter), `.../cirak-egress-proxy`, `.../cirak-worker` and `.../cirak-worker-polyglot`, each **a multi-platform index** (amd64, arm64: "a manifest list, pointing to multiple manifests", **VERIFIED (docs)**) built **by the release workflow from the same verified archive** the Containerfile already verifies (sha256 and cosign over `checksums.txt`), **never from a tag alone**.
- **Signed:** each image **by digest** with `cosign sign` in keyless mode (an OIDC identity; **that the GitHub Actions identity is accepted by name was not on the pages read: UNVERIFIED**; the release's own `checksums.txt` is already signed that way, which **I verified for rc.26 in #2315**), with an SBOM; a person verifies with `cosign verify ... --certificate-identity ... --certificate-oidc-issuer ...` (**the shape is VERIFIED (docs)**).
- **GHCR** hosts them; public images are pulled **anonymously** (**VERIFIED (docs)**); **a package's default visibility is private** when first published, so the first publish **must be set public by a person** (a step of DF-3's live check).
- **The compose file is a release asset**, generated by the release workflow with **the digests of that release already in it** (`image: ghcr.io/nevzatcirak/cirak@sha256:...`) and listed in `checksums.txt`, so the **cosign bundle of the release covers it**. The person downloads **one file** and runs **one command**: `docker compose up -d`. **A compose file that names a tag instead of a digest is refused by the release's own check.**
- **Pinned by digest everywhere** (the Containerfile's rule: "every base is given by the operator and pinned by digest, none is defaulted"): the base images are pinned in the repository, updated by a reviewed change.

### 4.2 First start (DF-4)
1. `docker compose up -d` with an **empty** config volume: the entrypoint (a mode of the same binary) writes a **minimal configuration** (the state under `${CIRAK_DATA}`, the filtered daemon mode, a generated **connector token written to a 0600 file** in `${CIRAK_CONFIG}`, the remote-TLS listen address of section 5, a certificate for it) and **never prints the token**.
2. It prints, **once, to the container's log**, **a one-time setup code** and the way to get what the person needs: `docker compose exec cirak cirak connect` (the connector's values, through the existing command) and the page to open (`https://127.0.0.1:<port>`, the proxy's own loopback port).
3. **The console's sign-in** is, as today, **the proxy's** (or a provider's, `console.login`). **D180's "a password set at first start"** is the *node* form's (a second computer); for the main Cirak it would be a **new sign-in method** (an ADR-031 amendment): **DQ-DOCKER-6**.
4. **`cirak doctor` runs at the end of the first start** and its lines are the page's first screen: the daemon's mode (rootless or not), the filter's identity, the paths (that `state_dir` is the same on both sides: a test file written under it and read through the daemon's own view, **to be designed in DF-4**), the proxy, the token's expiry.

### 4.3 Upgrade, the way back, backup (DF-5)
- **Upgrade** is **replace the digest and recreate the container**: the binary inside an image is not replaced by `cirak upgrade` (it refuses in a container, saying so). The release's compose file has the new digests; **`upgrade.sh` (a release asset) checks first that nothing is in flight** (`cirak status` through `docker compose exec`, the in-flight guard of ADR-029), refuses with the same sentence the host command gives, then pulls, **verifies the signature of the new digest**, takes **a backup**, and `docker compose up -d`. **The workspaces survive it** (they are separate containers on the daemon; ADR-038 A15).
- **The way back** is the **previous compose file** (its digests) **and the backup taken before**: **the state's files can gain keys a newer Cirak writes, and an older Cirak refuses them** (the rc.26 reader refuses a publication record with the `branch` key of D168; I verified that on rc.26's code in #2370). So going back **without the backup** can leave a Cirak that cannot read its own state. The runbook says it as the first line of the way back.
- **Backup:** `backup.sh` stops Cirak **only when it is idle** (same guard), archives `${CIRAK_DATA}/state`, `${CIRAK_CONFIG}` and the registry of workspaces (not the workspaces' `work` trees: those are the agents' and large; they have their own export, A14), starts it again, and **verifies the archive lists**. A restore is the reverse and **never overwrites a running Cirak's state**.

## 5. The console's and Chat's address, never open by itself

**The fact.** `ValidateListen` **refuses a wildcard** and any non-loopback address except **an explicit private IP in remote TLS mode** (`CIRAK_LISTEN must use loopback, or an explicit private IP in remote TLS mode`; remote mode needs the public origin, a principal and a TLS certificate and key). **VERIFIED** (`internal/security/listen.go`, `cmd/cirak/ingress.go`). A Cirak that listens on its container's loopback **cannot be reached** by a published port (Docker forwards to the container's address, not its loopback: UNVERIFIED on a page read here).

| Way | What changes | Verdict |
|---|---|---|
| **(B) a private address in remote TLS mode, behind a proxy in the same compose** (recommended) | nothing in Cirak's rule: the compose network has a **fixed subnet** and Cirak a **fixed `ipv4_address`** (the page read shows `subnet`, not `ipv4_address`: **UNVERIFIED**), `CIRAK_LISTEN=<that IP>:<port>`, a TLS certificate for that IP made at first start into `${CIRAK_CONFIG}`; the **proxy container** publishes `127.0.0.1:<port>:<port>` on the host (**the short syntax with a host IP is not on the page read: UNVERIFIED**) and trusts that certificate | **no change of any security rule**; more first-start work (DF-4) |
| (A) a unix socket for the Bridge | a new transport for the connector | a new surface: not now |
| (C) allow a wildcard when "in a container" | relaxes `ValidateListen` | **no**: a rule that says "never a wildcard" must not have an exception that a mistaken variable turns on |

**Chat's address** (the public HTTPS name claude.ai calls) is **the person's proxy or tunnel** (their domain, or a tunnel they run); the compose file ships **no** public listener and **no** tunnel; `cirak connect` prints the values. **The compose file publishes only on `127.0.0.1`.** `cirak doctor` refuses `0.0.0.0` in a `ports:` line of the file it can read.

## 6. A draft of the compose file the reader of the README would run (not shipped; **the shape**, with the checks of `releasecheck`'s compose lint in mind)

```yaml
name: cirak
services:
  docker-filter:                      # DF-1: the only holder of the daemon's socket
    image: ghcr.io/nevzatcirak/cirak@sha256:<this release's digest>
    command: ["docker-filter", "--upstream", "/run/docker-real/docker.sock", "--listen", "/run/cirak-filter/docker.sock", "--state-dir", "${CIRAK_DATA}/ws"]
    network_mode: none
    read_only: true
    cap_drop: [ALL]
    security_opt: ["no-new-privileges:true"]
    volumes:
      - ${DOCKER_SOCKET_DIR:?the directory that holds ONLY the daemon's socket}:/run/docker-real
      - filter-sock:/run/cirak-filter
  cirak:
    image: ghcr.io/nevzatcirak/cirak@sha256:<this release's digest>
    user: "${CIRAK_UID:?}:${CIRAK_GID:?}"
    read_only: true
    cap_drop: [ALL]
    security_opt: ["no-new-privileges:true"]
    depends_on: [docker-filter]
    environment: [CIRAK_CONFIG=/etc/cirak/config.json, CIRAK_WORKSPACE_DOCKER_HOST=unix:///run/cirak-filter/docker.sock]
    volumes:
      - ${CIRAK_DATA:?}:${CIRAK_DATA:?}               # the SAME path on both sides (section 3)
      - ${CIRAK_CONFIG:?}:/etc/cirak
      - filter-sock:/run/cirak-filter:ro
    networks: { cirak: { ipv4_address: 172.28.0.10 } }   # remote TLS mode needs a private address (section 5)
  proxy:
    image: <the person's proxy>@sha256:<digest>
    ports: ["127.0.0.1:8443:8443"]                       # the host's loopback only
    networks: [cirak]
networks: { cirak: { ipam: { config: [{ subnet: 172.28.0.0/24 }] } } }
volumes: { filter-sock: {} }
```
(**Not run.** `docker compose config` was not run; the existing lint of the experimental file is the nearest check, `go test ./internal/releasecheck -run 'Container|Compose'`.)

## 7. Moving the maintainer's host install to it: a plan, not run

**The idea:** nothing about his state moves. **The same uid, the same absolute paths, the rootless `cirak-ws` daemon he already has** (A1 1.2): the container is given the host service user's uid and gid, `${CIRAK_DATA}` is the directory his state already lives in, and the filter takes the existing socket directory. His **workspaces keep running** (they are containers on that daemon; ADR-038 A15).
1. **Look first, change nothing:** `cirak status` and `cirak doctor` on the host; list sessions, workspaces, projects; **an agent in flight is finished or interrupted by him** (the in-flight guard says so).
2. **Back up** with the host `cirak` (stop when idle, archive `state_dir`, the registry, the overlay, `published.json`, `publish_switches.json`, `login-state.json` and the settings files, the token files, `config.json`); **restore is tested into a scratch directory first**.
3. **Write the compose `.env`:** `CIRAK_UID`/`CIRAK_GID` of the service user, `CIRAK_DATA` = his existing parent of `state_dir`, `CIRAK_CONFIG` = the directory that holds `config.json` and the token files, `DOCKER_SOCKET_DIR` = the rootless socket's own directory (A1's dedicated one). **Edit `config.json` only for paths that differ inside the container** (the unix sockets the console and the gate use are moved into the shared volume; **the list of keys is part of DF-6**, `cirak config check` in the container is the test).
4. **Stop the host unit** (`cirak stop`, which waits for idle), **start the compose** (`docker compose up -d`), **`cirak doctor` inside** (`docker compose exec cirak cirak doctor`): the paths, the daemon, the sockets. **Nothing deleted.**
5. **The way back is one command:** `docker compose down` and `cirak start` on the host: the state is the same files (a newer `cirak` may have added keys an older one refuses: the backup of step 2 is the way back if so).
6. **Not done by this record:** disabling the host unit for good, removing the host binary, the console's and the proxy's hostname.
**UNVERIFIED:** that the host service user's uid owns files the container's user (the same uid) can read through a bind mount on his daemon; the console gate's second process and its sockets in the container; the first `docker compose up` on his machine.

## 8. What is lost in a container: sessions made on the host

| Made on the host | In the container |
|---|---|
| **OpenCode sessions** of a host OpenCode server (`CIRAK_ALLOWED_ROOTS`, host paths) | listed only if the OpenCode server is reachable at the address the config names and the roots exist **inside** the Cirak container; **by default they do not**: the sessions are not shown and cannot be continued from Chat |
| **Claude Code sessions** run by the Bridge as the host user (transcripts under the host's `~/.claude`, `--resume <path>`) | the transcript is a **host path** the container does not see (A1 section 5: "the Cirak container does not see the host directories that today's host-mode Bridge reads"); **not readable, not resumable** |
| **Sessions in the Bridge's own history store** (ADR-021 section 5, under `state_dir`) | **kept**: the store moves with the state |
| **Sessions of workspaces** (container workspaces) | **kept**: the transcript is the workspace's own and is read by the same reader or streamed by the agent (A1 section 5) |
| A **terminal-run** session on the host | not Cirak's: shown as "last activity" only where a mount is given: **a mount of host directories into Cirak's container is not offered** (it breaks the rule above) |
**Recommendation:** before the move, **finish or archive** host-made sessions that matter; **keep the host harness running beside** if one is still needed (it is not part of this record); and **the page says it plainly on first start of a container install over a host's state** ("N sessions made on the host are not shown here"). **DQ-DOCKER-8.**

## 9. What this changes in earlier records
- **A1 section 1.2** (precondition 1: "no write-capable host-mode harness is left"; precondition 4: the socket): D180 puts Docker first and the Kubernetes threshold as met; precondition 1 stays true **of the person's own host**, and **precondition 4's UNVERIFIED point is answered by the filter, not by a group mount** (DF-2).
- **A2** (container primary): unchanged; this record is its first way to install.
- **ADR-038 Q1 / D67** ("never the rootful socket"): kept in D180's form ("never the **unfiltered** root socket"); **what S3 refuses today (a non-rootless daemon) becomes acceptable only behind the filter**: **DQ-DOCKER-3**, the maintainer's.
- **The experimental `deploy/cirak-container/*` and `docs/deploy/CIRAK_CONTAINER.md`:** replaced by the release's compose file in DF-4; until then they are as they are.
- **ADR-029/ADR-032 (`cirak upgrade`):** in a container, `cirak upgrade` refuses with a sentence naming `upgrade.sh`.

## 10. Slices (smallest useful first; sizes, not dates)
| Slice | What | Size |
|---|---|---|
| **DF-1: the filter** | `cirak docker-filter` (a mode of the binary): the provider's allowlist imported, the closed create bodies of the harness container **and of every helper container**, the exec upgrade passed through, bounded bodies; tests against the fake daemon (the proof of 2.5 is its first test); mutants | **L**: about 5 to 6 days |
| **DF-2: the daemon mode and the socket check** | `workspace.docker.mode` (`rootless` as today, `filtered`): in `filtered` mode the daemon may be rootful **only through the filter's identity**; `CheckSocket` for the filter by peer credential; `cirak config check` and `doctor` lines that say which row of 2.2 the person is in | **M**: about 3 days |
| **DF-3: the images with the release** | the release workflow builds the three images as multi-platform indexes from the verified archive, signs them by digest, attaches the SBOM, **generates the compose file with the digests** and lists it in `checksums.txt`; **designed here; a person triggers the release** | **L**: about 4 to 5 days (and a live release to prove it) |
| **DF-4: the compose file and the first start** | the entrypoint that writes the minimal configuration, the token file, the certificate for the private address, the setup code in the log; the proxy example; `doctor` at the end; the lint of the file (no `0.0.0.0`, no tag-only image, no socket but the filter's) | **L**: about 4 to 5 days |
| **DF-5: upgrade, backup, way back** | `upgrade.sh`, `backup.sh`, `restore.sh` (idle guard, signature check, backup before, verify the archive), the runbook; `cirak upgrade` in a container says so | **M**: about 3 days |
| **DF-6: the move of the host install** | the list of config keys that change, a `cirak container-check` that reads the host's config and says what to edit; the runbook of section 7 with the maintainer's own values | **S to M**: about 2 days |
| **DF-7: the live check (the maintainer's)** | `docker compose up` on his machine, rootless and (if he has it) ordinary Docker and Docker Desktop; a workspace from Chat; the paths; the upgrade and the way back; each UNVERIFIED point of this record | his time + about 1 day of the desk |
**In all about 20 to 26 working days; DF-1 and DF-2 first** (they are what makes "Cirak never holds the unfiltered socket" true), then DF-3 to DF-5 (what makes it one file and one command), DF-6 and DF-7 at the end.

## 11. DESIGN-QUESTIONs for the maintainer, each with a recommendation

**DQ-DOCKER-1: which daemon mode is the default for a person with only ordinary Docker or Docker Desktop? Recommendation: the filtered socket for every daemon, with the plain words of 2.2; rootless as the documented hardening, not a precondition.** Making rootless a precondition would stop the first command for most people.

**DQ-DOCKER-2: where does the filter live? Recommendation: a second container from the same signed image with a different command (`cirak docker-filter`), no network, read-only.** A separate image would be a second thing to sign and publish; the same binary imports the provider's own allowlist, which is what keeps them from drifting.

**DQ-DOCKER-3: the sentence of D67 and the provider's refusal of a daemon that is not rootless (S3). Recommendation: accept a non-rootless daemon only through the filter** (`workspace.docker.mode: filtered`), keeping "Cirak never holds the unfiltered root socket" true; the maintainer decides because it changes what a record says. (The daemon on his own host stays rootless.)

**DQ-DOCKER-4: the paths. Recommendation: the same absolute path on both sides first (a bind at its own path); named volumes (`volume-subpath`) later**, after the Engine version that has it is read.

**DQ-DOCKER-5: how the proxy reaches Cirak. Recommendation: (B) a private fixed address in remote TLS mode behind a proxy in the same compose, published on the host's loopback only; never a wildcard "in a container".** It changes no security rule; (A) and (C) are in section 5.

**DQ-DOCKER-6: the first sign-in. Recommendation: the setup code in the log and the existing sign-in (the proxy's, or a provider's); a built-in password for the console is a separate decision (an ADR-031 amendment) and belongs with the node form of D180.** He decides whether the main Cirak also gets it.

**DQ-DOCKER-7: the registry. Recommendation: GHCR, public, one index per image, signed by digest.** The first publish must be made public by a person (a package is private at first).

**DQ-DOCKER-8: sessions made on the host. Recommendation: say it plainly on first start and offer no mount of host directories** (it would break "no host path"); a person who needs them keeps the host install beside, which D180 leaves as the last way.

## 12. What this record does not claim
- That the filter is built: **nothing is**; the proof is a test that uses the provider's own allowlist and a body shape written in the test.
- That it is **safe on ordinary Docker**: it narrows what can talk to the root daemon to a small closed program; **a bug in it is root on the host**, and the record says so (2.2).
- That any Docker or Compose feature works as named: the pages read **did not say** the `ports` short syntax with a host IP, the `ipv4_address` of a service, the Engine version of `volume-subpath`, how Docker Desktop shares directories, or that the GitHub Actions identity is accepted by name for image signing; each is **UNVERIFIED** and is checked in DF-7.
- That the move of the host install works: it is **a plan, not run** (section 7).
- That any image was built, signed or pushed: **none was**.
