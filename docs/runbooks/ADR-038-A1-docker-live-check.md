# ADR-038 A1 Docker workspace live check: operator runbook (templates, registries, build, read-only volume, code-server, agent)

**Status: a runbook, not evidence.** Every expected output below is **UNVERIFIED**: it is what the code on `main` and Docker's own pages say should happen, written without access to the host.
The maintainer runs it on the host and records one verdict line per step in `docs/evidence/ADR038_EVIDENCE_<date>.md`. Nothing here is run by its author.

This page **continues** `docs/evidence/ADR038_W7_RUNBOOK.md` (the W7 live check) and does not repeat it. **Do W7's sections 2 and 3.1 to 3.3 first**: H1 (OpenCode under its own user), the rootless daemon for
`cirak-ws`, where the socket is (its DESIGN-QUESTION W7-2), the file system of `state_dir` (U1), "the daemon says it is rootless", the Bridge's startup validation against the real socket, and the
image pinned by digest. Here they are step 0 and are only named.

## 0. What can and cannot be run on `main` (read this first)

**Out of date, kept as the record of that day: the Bridge uses the Docker provider now** (`cmd/cirak/workspaceruntime.go` builds it, and a workspace is made with `create_session` with a project). What follows is what was true when this runbook was written: `workspace.provider docker` with a complete configuration ends in
`the Docker provider is built (ADR-038 W2) but the Bridge does not use it yet` (`cmd/cirak/workspace.go`, the last line of `workspaceStartupWith`), and nothing on `main` creates a workspace: there is no `cirak`
subcommand and no MCP tool that makes one, and `docker.New`, `wslife` and the build step (`internal/workspace/imagebuild`) are called by no `cirak` command (only the wrapper binary `cirak-ws-run` is a command of its own). So **"create a workspace from the `dev`
template for a small Go repo and see `go version` inside" cannot be done with the shipped binary**. This page marks every step:

- **RUNNABLE**: it uses only commands that exist on `main` (`cirak config check`, `cirak doctor`, the rootless `docker` CLI) and settles a claim by hand;
- **BLOCKED**: it needs a slice that is not on `main`. The step then gives the shape of the check and its PASS criterion from the ADR, and says what is missing. **No command is invented for it.**

| Slice | State when this page was written | Effect on this sitting |
|---|---|---|
| TW1 (template format 2), T1 (resolver), RG1 (registries), T2 (build step), VP1 (read-only volume), CC1 (experimental Cirak container) | merged (PRs #1322, #1334, #1345, #1381, #1380, #1398) | parsing and validation are RUNNABLE (1.x, 2.x); resolver and build are not called by any command |
| CS1 (code-server through the console gate) | merged (PR #1419); the gate, the provider's `CodeServer` and the forwarder are on `main`, but nothing starts code-server, no `Upstream` is built, and the `cirak console serve` keys for the code surface are not wired | 5.1 stays BLOCKED |
| AG1 (the workspace agent's holder scan) | merged (PR #1402); `cmd/cirak-ws-agent` is on `main`, the Bridge does not call it yet | 6.1 is RUNNABLE by hand (the agent's own answer) and BLOCKED through the Bridge |
| the wiring (the Bridge uses the provider; a way to create a workspace) | **not built** (W3 and W4 are "fake daemon only") | 4.x is BLOCKED |

Check this table against `main` before the sitting; if a PR has merged since, the step is RUNNABLE once its command is named in the slice's "As built" section of `docs/adr/ADR-038-A1-deployment-and-toolchain.md`.

**DESIGN-QUESTIONs this page raises (maintainer; none is decided here):**
- **DQ-1, no way to create a workspace.** The goal of this sitting (one real workspace) needs the wiring slice and a creating command or tool. Until then the A1 claims are settled **by hand**, with a container made with the same flags and the same read-only mount as the provider's bodies (the method of W7 section 3.4). A by-hand run is **not** the provider's own create and the verdict lines say so.
- **DQ-2, answered by task #1693 (W7): `cirak workspace apps build` makes the apps volume's directory and prints its pin, and `cirak workspace apps pin DIR` prints it again.** `apps.volume` is the digest of a host directory (`docker.VolumeDigest`, `internal/workspace/docker/apps.go`); the directory itself is a Go field of the provider's configuration (`Config.AppsDir`), not a `workspace.*` key. `cirak-ws-run` and `cirak-ws-agent` come from a signed release (`cirak-ws-parts_linux_<arch>.tar.gz`, checksummed and covered by the signature of `checksums.txt`), `claude` is the operator's own binary, which Cirak does not publish. See `deploy/cirak-worker/README.md`.
- **DQ-3, `code-server` has no binary on the volume.** Its `--version` is the contract the provider asks of it (VP1 limit 5). Steps 3.x use the three that exist (`cirak-ws-run`, `cirak-ws-agent` from this repository, and the pinned `claude`); code-server is BLOCKED until its binary and its pin are decided.

## 1. The template (TW1, the resolver's presets) and the configuration keys

Names used below: `cirak` is the Bridge's user, `cirak-ws` the rootless daemon's user, `<sock>` the daemon's socket (W7 section 2.3), `<tpl>` the templates file, `<cfg>` the Bridge's config file and `<unit>`
the Bridge's systemd unit. Settings are read as the Bridge reads them: with `--from-unit <unit>` (W7 section 3.2). Nothing on this page prints a secret; credential files are only named.

### 1.1 The templates file, format 2 (`dev`, and `untrusted` beside it)

**RUNNABLE** (parsing and validation only).

Who: `cirak`, in a scratch directory of its own, **never** the live templates file until the check passes.

The `dev` template is the trusted one (repository build files may run code at build time, ADR-038 A1 section 3.3) and `untrusted` ignores them. Both are format 2; a toolchain `preset` replaces
`image` (`image` is refused beside any other toolchain source). `apps.volume` is the pin of step 3.1; **replace the all-zero digest** with it (an all-zero digest loads, and fails at start).

```json templates
{
  "formatVersion": 2,
  "templates": {
    "dev": {
      "version": 1,
      "description_for_chat": "Trusted Go workspace: the repository's own build files may run at build time.",
      "toolchain": { "source": "preset", "preset": "go" },
      "harnesses": ["claudecode", "opencode"],
      "limits": { "cpus": 2, "memory_mib": 4096, "pids": 1024, "disk_gib": 20 },
      "egress": ["github.com", "api.github.com", "codeload.github.com", "proxy.golang.org", "sum.golang.org"],
      "secrets": { "gh_dir": "worker", "claude_config_dir": "worker" },
      "registries": { "global": true },
      "apps": { "code_server": true, "agent": true, "claude_cli": true, "volume": "sha256:0000000000000000000000000000000000000000000000000000000000000000" },
      "lifecycle": { "idle_stop_minutes": 60, "hooks": "none" }
    },
    "untrusted": {
      "version": 1,
      "toolchain": { "source": "preset", "preset": "polyglot" },
      "harnesses": ["claudecode"],
      "limits": { "cpus": 1, "memory_mib": 2048, "pids": 512, "disk_gib": 10 },
      "egress": ["github.com", "api.github.com", "codeload.github.com"],
      "secrets": { "gh_dir": "worker", "claude_config_dir": "worker" },
      "registries": { "global": true },
      "apps": { "claude_cli": true, "volume": "sha256:0000000000000000000000000000000000000000000000000000000000000000" }
    }
  }
}
```

Set the keys (config file keys; each has an environment name, `workspace.provider` is `CIRAK_WORKSPACE_PROVIDER`, `workspace.templates_file` is `CIRAK_WORKSPACE_TEMPLATES_FILE`,
`workspace.state_dir` is `CIRAK_WORKSPACE_STATE_DIR`, `workspace.artifact_dir` is `CIRAK_WORKSPACE_ARTIFACT_DIR` and `workspace.docker.host` is `CIRAK_WORKSPACE_DOCKER_HOST`):
`workspace.provider` = `docker`, `workspace.templates_file` = `<tpl>`, `workspace.state_dir` and `workspace.artifact_dir` = two directories of their own (W7 section 2.4), `workspace.docker.host` = `unix://<sock>`.
A key set in both the config file and the unit's environment with different values is a refusal.

```
# cirak
cirak config check --config <cfg> --from-unit <unit>
```

**Expected on `main`:** the exit code is 2 and the line is the wiring stop
`REFUSED  workspace: workspace.provider docker: the Docker provider is built (ADR-038 W2) but the Bridge does not use it yet: OpenCode per workspace is W3 and Claude W4`.
It is reached only after the keys, the templates file, the roots' templates, the socket, state against overlay and H1 all passed (W7 section 3.2), so **reaching it is the PASS** of this step: the format-2 file parsed.

A file that is refused must be refused with a line that starts `workspace.templates_file:`. Try this one (an `apps.volume` that is not a `sha256:` digest of 64 hex digits):

```json refused
{ "formatVersion": 2, "templates": { "dev": { "version": 1, "toolchain": { "source": "preset", "preset": "go" }, "harnesses": ["claudecode"],
  "limits": { "cpus": 1, "memory_mib": 1024, "pids": 256, "disk_gib": 5 }, "egress": ["github.com"], "secrets": { "gh_dir": "worker", "claude_config_dir": "worker" },
  "apps": { "claude_cli": true, "volume": "latest" } } } }
```

**Expected:** `REFUSED  workspace: workspace.templates_file: ...` and not the wiring stop.

This step verifies: that a format-2 file with the A1 fields loads through the real startup path, and that a bad pin is refused before anything starts. It settles no UNVERIFIED claim.

Verdict line: `1.1: format 2 parsed, reached the wiring stop | FAIL (<the line>)`.

### 1.2 Registries (RG1)

**RUNNABLE** (validation only: no pull, no network, a credential file is only inspected by mode and owner, never opened).

Who: `cirak` for the check, `root` only to create the empty credential file with the right owner.

Keys: `workspace.registry_allow` (`CIRAK_WORKSPACE_REGISTRY_ALLOW`, comma-separated lower-case hosts, for example `ghcr.io,mcr.microsoft.com`) and `workspace.own_registries`
(`CIRAK_WORKSPACE_OWN_REGISTRIES`, a JSON array of `{"host": ..., "credential_file": ...}`; the file is a **reference**, never the credential in the config). A host is either a global registry or one of your own, not both.

```
# root: a stand-in file, mode 0600, owned by cirak, one non-secret byte (never put a real credential here)
install -o cirak -g cirak -m 0600 /dev/null /var/lib/cirak/s4-reg-cred && printf 'x' > /var/lib/cirak/s4-reg-cred
# cirak
cirak config check --config <cfg> --from-unit <unit>
```

**Expected:** still the wiring stop of 1.1. Then make the file group-readable (`chmod 0640 /var/lib/cirak/s4-reg-cred`) and check again.

**Expected:** `REFUSED  workspace: workspace.own_registries: the credential file of <host> (...) must be mode 0600 or 0400, not 0640`. Restore the mode, then point `credential_file` at a link and check again:
`... is not a regular file (a link or a directory is refused)`. Remove the stand-in at the end (Cleanup).

This step verifies: the credential-file rules of RG1 against a real file system (owner, mode, link). It does **not** verify a pull or a registry's TLS (no registry is contacted by anything on `main`).

Verdict line: `1.2: mode and link refused as written | FAIL (<the line>)`.

### 1.3 The toolchain resolver (T1)

**BLOCKED**: the resolver is a pure function over a file listing (`internal/workspace`, the five file families, the polyglot fallback, the `untrusted` rule) and no command calls it.

Who: not applicable. What would be checked: a small Go repository (a `go.mod`, one package) resolves to the `go` preset under `dev`, and under `untrusted` a `.devcontainer/` in the repository is **ignored**. Its PASS criterion is the unit tests of the slice, which are not live evidence; there is nothing to run until a command resolves a repository.

Verdict line: `1.3: BLOCKED (no command calls the resolver)`.

## 2. The rootless daemon for the workspace plane, the build endpoint and the image

### 2.1 The Engine API build endpoint on the rootless daemon (T2's UNVERIFIED)

**RUNNABLE** (by hand: it calls the endpoint the build step is written against, with a build context that needs no network).

Who: `cirak-ws` (the daemon's user; root never acts inside its directories, W7 section 1), in a scratch directory.

The build step uses the Engine API's build endpoint with no `RUN` step reaching the network (`networkmode=none` when no proxy is set; with a proxy the build runs on the default network and the proxy variables are advisory, ADR-038 A1 "As built: T2" limitations). This step asks only whether **the endpoint runs on the rootless daemon**. The API version the provider pins is `v1.44` (`internal/workspace/docker/engine.go`).

```
# cirak-ws
mkdir -p ~/s4-build && cd ~/s4-build
printf 'FROM scratch\nCOPY hello /hello\n' > Dockerfile && printf 'hi' > hello
tar -cf ctx.tar Dockerfile hello
curl -sS --unix-socket <sock> -X POST -H 'Content-Type: application/x-tar' --data-binary @ctx.tar \
  'http://localhost/v1.44/build?t=cirak-s4-probe:1&networkmode=none&rm=1&forcerm=1'
```

**Expected:** a stream of JSON lines ending with a line that names the built image (`"Successfully built <id>"` or an `aux` line with an `ID`); then `docker image inspect cirak-s4-probe:1 --format '{{.Id}} {{.Architecture}}'` prints one id and the architecture of the host (arm64 on neva-cloud; **arm64 is not mentioned on Docker's rootless pages**, W7 section 2.2).

If the endpoint answers an error (the response is JSON with `"error"`), **record the line**: that is the "does not ship until a live check shows it" outcome of T2. Whether the endpoint runs **with the egress proxy in the path** is not tested here (no proxy is built on `main`): the claim stays UNVERIFIED for that half.

This step verifies: T2's "whether the Engine API build endpoint and its features run on the rootless daemon" (without the proxy), and the pinned API version `v1.44` (the daemon accepts it, or says the lowest and highest it supports).

Verdict line: `2.1: build endpoint on rootless: PASS | FAIL (<error line>); API v1.44 accepted: yes | no`.

### 2.2 The image the workspace runs from

**RUNNABLE** (inspection only; the Bridge never pulls, ADR-038 section 5).

Who: `cirak-ws`.

For the `dev` template with `toolchain.source: preset` the image is built by T2 (not callable, 1.3). Until then the by-hand image for steps 3 to 6 is any image whose **declared user is numeric and not root** and that has a Go toolchain, loaded into `cirak-ws`'s daemon by you:

```
# cirak-ws
docker image inspect --format '{{json .RepoDigests}} user={{.Config.User}}' <image>
docker run --rm --entrypoint go <image> version
```

**Expected:** a non-empty `RepoDigests` (or a recorded image id if built locally), a numeric `user=`, and `go version go1.<n> linux/arm64`. This is the "go version inside" check; it is run **by hand** here, not through a Cirak-made workspace (DQ-1).

Verdict line: `2.2: image <digest or id>, user <uid>, go <version>`.

## 3. Cirak's parts from the read-only volume (VP1)

### 3.1 Build the apps directory and compute its pin

**From task #1840 (IDLE-MAIN, D118) the wrapper in this directory is also the container's main process (`cirak-ws-run idle`): a volume built before it must be rebuilt and pinned again.** An old one makes the start answer `wrapper_old`. A workspace made before it keeps its old container: `docker inspect cirak-ws-<id> --format '{{json .Config.Entrypoint}} {{json .Config.Cmd}}'` shows no `idle` for the old body; see the W7 runbook 3.1 for what to do (delete and make it again when it ends; one whose image command stays up needs nothing).

**RUNNABLE**.

Who: `cirak` (the Bridge's user owns the directory; it must be outside `workspace.state_dir`, clean, absolute, not group- or world-writable, with no link, set-uid bit or device inside, VP1).

The layout is `<dir>/bin/` holding `/opt/cirak/bin/cirak-ws-run`, `/opt/cirak/bin/claude`, `/opt/cirak/bin/cirak-ws-agent` and `/opt/cirak/bin/code-server` as the container sees them, the directory mounted read-only at `/opt/cirak` (`WrapperPath`, `ClaudePath`, `AgentPath`, `CodeServerPath` in `internal/workspace/docker/apps.go`).
Only `cirak-ws-run` is built from this repository; the pinned Claude CLI is the operator's (the version `docs/runbooks/ADR-035-S4-live-check.md` section 6 runs with); `cirak-ws-agent` is built from this repository too, and `code-server` does not exist yet (DQ-3):

```
# cirak, in a checkout of main
mkdir -p <dir>/bin && chmod 0755 <dir> <dir>/bin
CGO_ENABLED=0 go build -o <dir>/bin/cirak-ws-run ./cmd/cirak-ws-run
CGO_ENABLED=0 go build -o <dir>/bin/cirak-ws-agent ./cmd/cirak-ws-agent
cp <the pinned claude binary> <dir>/bin/claude && chmod 0755 <dir>/bin/*
file <dir>/bin/cirak-ws-run <dir>/bin/cirak-ws-agent
```

**Expected:** `statically linked` for both (the ADR relies on them being `ldd`-clean).

The directory and its pin are made by one command (DQ-2, task #1693); the `go build` lines above remain the way to build the two programs from a checkout, and the command is the way to get them from a release. The release ships
`cirak-ws-parts_linux_<arch>.tar.gz` from the first release after task #1693; the command refuses a release that does not list it. As `cirak`, with **your own** Claude Code binary (Cirak does not publish it):

```
# cirak, any directory (the command reads no configuration and contacts no daemon)
cirak workspace apps build --out <dir> --claude <path of your claude binary> --from-release <vX.Y.Z>
cirak workspace apps pin <dir>
```

`build` downloads `checksums.txt` and its Sigstore bundle, verifies the signature (the tag must be the one named), checks the archive against its `checksums.txt` entry, accepts only two static ELF programs of one machine,
copies your binary (a regular file of the same machine) and writes `<dir>/bin/{cirak-ws-run,cirak-ws-agent,claude}` with mode 0755, **never over an existing directory**. With no network on the host, `--archive FILE --checksums FILE`
checks the archive against a `checksums.txt` you verified yourself (`cosign verify-blob`) and says it did not check the signature. The command prints the pin; `pin` prints it again for a directory that exists.

**Expected:** `apps.volume pin:` and one `sha256:<64 hex>` line, the same from `pin` on a second run and different after any change of a file's content, mode or path; `refused: docker: the volume is not a clean tree` from `pin` for a tree with a link, a writable entry or a set-uid bit. Put the digest into `apps.volume` of 1.1.

Verdict line: `3.1: pin sha256:<first 12 hex>..., stable on a second run: yes | no`.

### 3.2 Each app runs from the read-only volume in an image that is not ours

**RUNNABLE** (by hand, with the flags of the provider's create body: read-only mount, no capabilities, no new privileges, never a published port).

Who: `cirak-ws`.

```
# cirak-ws   (<image> from 2.2; <dir> from 3.1)
docker run --rm --read-only --cap-drop ALL --security-opt no-new-privileges --user <uid-of-the-image-user> \
  -v <dir>:/opt/cirak:ro <image> /opt/cirak/bin/cirak-ws-run version
docker run --rm --read-only --cap-drop ALL --security-opt no-new-privileges --user <uid-of-the-image-user> \
  -v <dir>:/opt/cirak:ro <image> /opt/cirak/bin/cirak-ws-agent --version
docker run --rm --read-only --cap-drop ALL --security-opt no-new-privileges --user <uid-of-the-image-user> \
  -v <dir>:/opt/cirak:ro <image> /opt/cirak/bin/claude --version
docker run --rm --read-only --cap-drop ALL --security-opt no-new-privileges --user <uid-of-the-image-user> \
  -v <dir>:/opt/cirak:ro <image> sh -c 'touch /opt/cirak/x 2>&1; echo "exit=$?"'
```

**Expected:** the first prints `cirak-ws-run 2` and exits 0 (VP1's start probe; `cirak-ws-run 1` is a wrapper built before ADR-038 A5 PT5, task #1812: see 3.3); the second prints `cirak-ws-agent 1`; the third prints the pinned CLI's version and exits 0; the fourth prints a `Read-only file system` error and `exit=1`. If the CLI does not start (a missing shared library), **record the library**: that is the "an app that cannot run is refused, never installed into the image" outcome (`FORBIDDEN app_cannot_run`).

This step verifies: VP1 UNVERIFIED (1), "each app really running from a read-only volume in an arbitrary image" for the three programs that exist, and `<app> --version` as the start probe's contract. `code-server` stays BLOCKED (DQ-3).

Verdict line: `3.2: wrapper PASS|FAIL, agent PASS|FAIL, claude PASS|FAIL (<missing library>), read-only PASS|FAIL`.

### 3.3 A new wrapper needs a new parts volume (ADR-038 A5 PT5)

**RUNNABLE** (by hand; nothing here is wired to a console button yet).

Who: `cirak-ws` for the `docker` lines, `cirak` for the build and the configuration.

From task #1812 the wrapper relays **application ports** (the one rule of `internal/workspace/portrule`: 1024 to 65535, not 4096 or 8080) besides OpenCode's and the editor's, falls back
to `[::1]` when `127.0.0.1` does not answer, and has `cirak-ws-run listening`. The wrapper lives on the pinned read-only volume, so **none of that exists in a workspace until the volume is
rebuilt, re-pinned and the workspace's container is made again**; an old wrapper is not a failure of the workspace, it is a wrapper that refuses the new commands (fail closed).

**How the operator sees which wrapper a volume holds.** As `cirak-ws`, with `<dir>` the directory `apps.volume` pins:

```
# cirak-ws
docker run --rm --read-only --cap-drop ALL --security-opt no-new-privileges --user <uid-of-the-image-user> \
  -v <dir>:/opt/cirak:ro <image> /opt/cirak/bin/cirak-ws-run version
docker run --rm --read-only --cap-drop ALL --security-opt no-new-privileges --user <uid-of-the-image-user> \
  -v <dir>:/opt/cirak:ro <image> /opt/cirak/bin/cirak-ws-run listening; echo "exit=$?"
```

**Expected from a new volume:** `cirak-ws-run 2`; then `listening` prints nothing (nothing listens in that throw-away container) and `exit=0`. **What an old volume answers:** `cirak-ws-run 1`;
then `cirak-ws-run: refused command line` and `exit=125`, and in a workspace `cirak-ws-run relay 3000` gives the same line and `exit=125` with **nothing dialled**. The start probe
(VP1) asks only for exit 0, so an old volume still starts workspaces: OpenCode and the editor keep working, and only application ports are refused.

**To move to the new wrapper:** build a new directory (3.1: `cirak workspace apps build --out <new dir> ...` from a release that has task #1812, or the `go build` lines from a checkout),
put its new `sha256:` pin into `apps.volume` and `<new dir>` into `workspace.apps_dir`, restart the Bridge. While the pin and the directory disagree the Bridge refuses with
`apps_volume`. A workspace keeps the directory its container was **made** with: `Start` reuses the container, so stop and start do not change it; make the workspace again (or keep the old
directory until it is). To check a running workspace: `docker exec <container> /opt/cirak/bin/cirak-ws-run version` (as `cirak-ws`).

Verdict line: `3.3: new volume says 2 and listening exit 0: yes | no; old volume refuses relay 3000 with 125: yes | no`.

## 4. A real workspace from the `dev` template (the goal of the sitting)

### 4.1 Create a workspace for a small Go repository and see it run

**BLOCKED** by DQ-1 (no creating command or tool on `main`, the Bridge refuses `workspace.provider docker`).

Who: `cirak` (the Bridge's user) once a command exists.

What PASS looks like, from the ADR and the provider's code: the workspace is created from `dev` with the repository cloned into its `work/`; `Start` runs the three probes (`cirak-ws-run version`, each enabled app's `--version`) and answers no `FORBIDDEN app_cannot_run`; `go version` inside prints the toolchain of 2.2; a stopped workspace has no code or OpenCode forwarder socket; no create body carries a port key (`CheckNoPorts`). The by-hand part that **can** be checked now is that no port is published:

```
# cirak-ws   (the docker run of 3.2 with `--rm` replaced by `-d --name cirak-s4-probe`, the same `-v <dir>:/opt/cirak:ro`, and `sleep 600` as the command)
docker inspect --format '{{json .NetworkSettings.Ports}} {{json .HostConfig.PortBindings}}' cirak-s4-probe
```

**Expected:** `{} {}`. Remove the container in Cleanup.

Verdict line: `4.1: BLOCKED (no creating command); no port published (by hand): yes | no`.

### 4.2 Removing a workspace's state (W6)

**BLOCKED**: delete is default-off and not reachable through a command.

Who: `cirak` once a command exists. The claim to settle is W6's UNVERIFIED one: the files of `work/`, `claude/` and `opencode/` are made by a rootless subordinate uid, and the Bridge can remove them only through the group's write bit on the 2770 directories. It can be tried by hand now:

```
# as cirak-ws, make a file as the container user; then, as cirak, remove it
docker run --rm -v <state_dir>/s4-probe/work:/work <image> sh -c 'echo x > /work/f'
# cirak
rm -rf <state_dir>/s4-probe/work
```

(create `<state_dir>/s4-probe/work` first as `cirak`, mode 2770, group `cirak-wsx`, W7 section 1.) **Expected:** `rm` succeeds; if it says `Permission denied`, **record it**: removal needs a different path (the daemon removes it).

Verdict line: `4.2: removal by the Bridge's uid of container-made files: PASS | FAIL`.

## 5. code-server through the console gate (CS1, PR #1419)

### 5.1 No published port and one workspace per socket

**BLOCKED**: PR #1419 is merged, but the Bridge does not start code-server (`Upstream` is not built, `CodeServerCommand()` runs nothing), no code-server binary is on the volume and the console keys for the code surface are not wired.

Who: `cirak` (the console gate runs as the Bridge's second process) and a browser of the operator.

What would be checked: the workspace's `<state_dir>/<id>/code.sock` exists only while it runs, is a socket owned by the Bridge's uid and mode 0600; `ss -ltn` on the host shows no new listener; an unauthenticated request to the code host gets `403` and never reaches the record; the editor loads at `https://<code host>/w/<id>/?folder=/work`.

UNVERIFIED claims this step would settle (the CS1 limits): **code-server behind a stripped path prefix** (`/w/<id>/` removed before it sees the request); **its WebSocket `Host`/`Origin` comparison with the Host unchanged**; **`--user-data-dir` under the read-only root's `/tmp`**. None can be tried before a code-server binary is on the volume (DQ-3).

The part that can be checked now, by hand, is only the absence of a port, as in 4.1.

Verdict line: `5.1: BLOCKED (no Upstream, no code-server binary, console keys not wired)`.

## 6. The agent's holder scan: attach a terminal, a Claude start is refused (AG1)

### 6.1 The agent answers `found` for a Claude someone runs by hand

**RUNNABLE** by hand for the agent's own answer (PR #1402 is merged; the binary is `cmd/cirak-ws-agent`); **BLOCKED** for the Bridge's use of it (the start refusals `workspace_session_held` and `workspace_agent_answer` need the wiring, DQ-1).

Who: `cirak-ws` (the daemon's user), with the container of 4.1 running and `<dir>` (3.1) mounted read-only at `/opt/cirak`.

The agent takes exactly `holders <dir> <nonce>`: `<dir>` an absolute clean path (the run's working directory, `/work`), `<nonce>` 32 lower-case hex digits; it prints **one compact JSON line** with the six keys `v`, `dir`, `nonce`, `verdict`, `holders`, `at`, no pid, path or command line, and exits 0; anything else prints nothing and exits 125.

```
# cirak-ws   (the container of 4.1, which mounts the volume)
docker exec cirak-s4-probe /opt/cirak/bin/cirak-ws-agent holders /work 0123456789abcdef0123456789abcdef
docker exec cirak-s4-probe /opt/cirak/bin/cirak-ws-agent holders work 0123456789abcdef0123456789abcdef; echo "exit=$?"
```

**Expected:** the first prints `{"v":1,"dir":"/work","nonce":"0123456789abcdef0123456789abcdef","verdict":"none","holders":0,"at":"2026-12-20T10:00:00Z"}` (the time is the agent's own clock, RFC 3339); the second prints nothing and `exit=125`.

Now attach a terminal and start the volume's Claude by hand in `/work` (an operator doing what the agent exists to see):

```
# cirak-ws, a second terminal
docker exec -it -w /work cirak-s4-probe /opt/cirak/bin/claude
# the first terminal, while that runs
docker exec cirak-s4-probe /opt/cirak/bin/cirak-ws-agent holders /work 0123456789abcdef0123456789abcdef
```

**Expected:** `"verdict":"found","holders":1` (or more). **If it still says `none`, record it**: the pinned CLI's process did not match the holder rule (the same-uid filter, the family `/opt/cirak/bin`, the node command line and the `comm` rule of ADR-035 D82), which is exactly what this step is for. Exit the CLI, ask again: `none`.

Through the Bridge (BLOCKED): the next Claude start is refused `workspace_session_held`; with the agent stopped or answering garbage it is refused `workspace_agent_answer`, never allowed; a human who attaches **after** a run began is not seen until the next start ("Start-time only, not host parity" in "As built: AG1").

UNVERIFIED claim this step settles: **that the rootless daemon's exec gives the agent the workspace's own PID namespace and a readable `/proc` for the workspace user's processes.** The namespace half, with any shell:

```
# cirak-ws
docker exec cirak-s4-probe sh -c 'ls /proc | grep -c "^[0-9]"; id -u'
```

**Expected:** a small count (the container's own processes, not the host's hundreds) and the container user's uid. A count in the hundreds means the exec saw the host's processes: **record it**.

Verdict line: `6.1: agent none/found as expected: yes | no (<what it said>); exec sees its own PID namespace: yes | no; through the Bridge: BLOCKED (no wiring)`.

## Cleanup

Who: `cirak-ws` for the container and image, `cirak` for its files, `root` only for the stand-in credential file's directory.

```
# cirak-ws
docker rm -f cirak-s4-probe 2>/dev/null; docker image rm cirak-s4-probe:1 2>/dev/null; rm -rf ~/s4-build
# cirak
rm -f /var/lib/cirak/s4-reg-cred; rm -rf <state_dir>/s4-probe; rm -rf cmd/s4digest
```

Restore the templates file and the keys you changed (the real file is replaced only after 1.1 reaches the wiring stop), and `rm -rf <dir>` if you built the apps directory only for this sitting. Nothing here changes a unit or `/etc`.

## The UNVERIFIED claims this sitting settles

Every claim of ADR-038 and A1 that a slice of this page depends on, and the step that settles it (or why it cannot yet be):

| Claim (source) | Step | State |
|---|---|---|
| whether the **Engine API build endpoint** and its features run on the rootless daemon (A1 slice T2) | 2.1 | RUNNABLE (without the egress proxy; with it, BLOCKED: no proxy is built) |
| the pinned **API v1.44** against the live daemon (ADR-038 W2) | 2.1 | RUNNABLE |
| each app running from a **read-only volume in an arbitrary image** (A1 slice VP1, limit 1) | 3.2 | RUNNABLE for `cirak-ws-run`, `cirak-ws-agent` and `claude`; BLOCKED for `code-server` |
| `<app> --version` as the start probe's contract (VP1 limit 5) | 3.2 | RUNNABLE for the three programs that exist |
| a path swapped between the volume check and the mount (VP1 limit 2) | none | not testable by hand without racing the daemon; stays UNVERIFIED |
| that the rootless daemon's exec gives the agent **its own PID namespace** and a readable `/proc` (AG1) | 6.1 | RUNNABLE by hand (the agent's answer and the namespace); the Bridge's refusal BLOCKED |
| code-server behind a **stripped path prefix**, its WebSocket Host/Origin comparison, and `--user-data-dir` under the read-only root's `/tmp` (CS1, limit 4) | 5.1 | BLOCKED |
| the **rootless socket from a container** (A1 1.2 item 4, CC1) | not in this sitting | CC1 is experimental and has its own steps in `docs/deploy/CIRAK_CONTAINER.md` |
| **removing `<state_dir>/<id>`** with container-made files (W6, DESIGN-QUESTION 1) | 4.2 | RUNNABLE by hand |
| the architecture of the host (arm64) against Docker's rootless pages (W7 section 2.2) | 2.1 | RUNNABLE |
| a **real workspace** created from a template, started, stopped and removed through the Bridge | 4.1 | BLOCKED (DQ-1) |

## Limitations of this page

- No step was run by its author. The by-hand containers use a subset of the provider's create body (read-only root, no capabilities, no new privileges, no published port, the apps mount read-only); they do not carry the memory, pids and cpu limits, the user namespace labels or the egress proxy, so a PASS here is not "the provider works".
- `docker` flags and the Engine API call are the ones Docker documents; they were not checked against the installed version.
- Steps 1.3, 4.1, 4.2 (through Cirak), 5.1 and 6.1 (through the Bridge) become RUNNABLE only with the slices named in section 0; when they do, replace the BLOCKED text by their commands and keep the PASS criteria.
