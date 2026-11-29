# Migrating a host from the environment/drop-in deployment to the config file (ADR-027 section 5)

This is an **operator** procedure. The tools below only read, print and write the one file you name: no worker and no
command here edits a unit, runs `systemctl`, restarts a service or touches `/etc` for you. The live H5 host keeps
working with no edit until you choose to run these steps; `BRIDGE_*` is still accepted for one minor release (ADR-026).

Every command that reads a unit needs root, or a user that can read every `EnvironmentFile=` of it. Replace `cirak`
with the unit's name. Outputs name keys and files, never a value; a secret is `set` or `unset`.

## The live H5/H6 host (`harness-bridge-private.service`)

The H5/H6 host still uses its historical unit and paths: `harness-bridge-private.service`,
`/etc/harness-bridge/...`, `/var/lib/harness-bridge/...` and `/run/harness-bridge-*`. Those names remain valid —
the binary reads no fixed path — so the migration only changes the *source* of the settings, not the host's unit
name, paths or token file. Use the unit's exact name in the commands:

```sh
cirak doctor --from-unit harness-bridge-private.service
cirak config import --from-unit harness-bridge-private.service --out /etc/cirak/config.json
cirak config check --from-unit harness-bridge-private.service --config /etc/cirak/config.json
cirak doctor --from-unit harness-bridge-private.service --config /etc/cirak/config.json
```

Migrate the legacy `BRIDGE_*` names in the `zzzz-h5.conf` drop-in one variable at a time: set the matching `CIRAK_*`
to the same value, remove the `BRIDGE_*` line, and let the start's one-warning-per-legacy-name output confirm the
window. Equal values are accepted with a warning; different values **refuse the start**, naming both variables and
never a value (ADR-026 §2.3/§2.5). Keep the old paths; do not rename the unit as part of the config migration.

If the H6 sitting left `Environment=XDG_CONFIG_HOME=/nonexistent` in the drop-in as the old `ProtectHome` workaround,
remove it when you adopt a build with **H6-FIX-1** (#600, in this tree): an inaccessible per-user candidate is now
skipped with one log line, so the workaround is unnecessary (see the next section). **H6-FIX-2 is fixed from
`fd5214d`** (PR #601): `doctor`/`config check --from-unit` evaluate ownership as the unit's `User=`/`Group=` (a
system unit without `User=` is root, an unresolvable account is refused), resolve `LoadCredential` sources, and an
active unit is never "not running" (CONTRACTS, "As the unit's user"; ADR-027 §3.1). Builds before `fd5214d` could
print false `REFUSED` lines for `LoadCredential` paths and unit-owned files; treat those lines as `UNVERIFIED` and
check the journal. Known #601 limitation: a numeric `User=`/`Group=` is currently refused as unresolvable, and the
live `systemctl show` formats are UNVERIFIED. The migration commands above are unchanged.

## 1. Look, read-only

```sh
cirak doctor --from-unit cirak
```

This diagnoses the **unit's** environment (what `systemctl show` and its `EnvironmentFile=` files give), not your
shell. A bare `cirak doctor` is the shell-only first look and must not be used for this comparison. An unreadable,
unparseable or over-1-MiB environment file is an error that stops the command. The ownership rules are judged as the
unit's `User=`, not as root; a token (or a TLS key) delivered with `LoadCredential=` is checked through the file it is
loaded from and reported "via LoadCredential" (a credential systemd supplies itself, `SetCredential=`, is `UNVERIFIED`;
its data is never stored or printed); an active unit is never reported as "not running". See CONTRACTS, `cirak
doctor`.

## 2. Import the unit's environment (not the shell)

```sh
cirak config import --from-unit cirak --out /etc/cirak/config.json
```

- If you cannot write `/etc/cirak`, the file is staged in a private directory and the exact `install` command for root
  is printed; run it, then remove the staging directory it names.
- An existing `--out` needs `--force` and gets a `0600` backup `config.json.bak-<UTC stamp>`.
- An inline `BRIDGE_TOKEN`/`CIRAK_TOKEN` or `OPENCODE_SERVER_PASSWORD` is **not copied**. The command prints
  `install -m 0600 /dev/null <path>`: run it, put the secret in the file with an editor (never on a command line), set
  `token.file` (or `harness.opencode.password_file`) in the config, or move the secret to `LoadCredential=`.
- `--reject-unknown` makes an unrecognised `CIRAK_*`/`BRIDGE_*` name an error; without it the names are warnings.

## 3. Compare, side by side

```sh
cirak config check --from-unit cirak --config /etc/cirak/config.json
cirak doctor --config /etc/cirak/config.json --from-unit cirak
```

The doctor prints a `compare:` table (the unit's value and the file's value for every key either sets). Proceed only
when it says the file and the source agree. `DIFFERENT` is a refusal and `ONLY IN THE SOURCE` is a warning: both mean
**do not remove the legacy lines yet**.

## 4. Point the unit at the file

Add `Environment=CIRAK_CONFIG=/etc/cirak/config.json` to the unit (or its drop-in), keep the legacy lines for one
restart, then `systemctl daemon-reload` and restart. Confirm `tools/list` and `cirak doctor --smoke` are unchanged. The
start logs the config path in use. While the file and the environment are equal, startup accepts them with one
warning per variable; a **difference** is a refusal, which is the intended guard.

## 5. Remove the legacy lines, and the rollback

Remove the migrated `BRIDGE_*`/`CIRAK_*` lines **only when the comparison of step 3 shows no difference**. After the
compatibility window the config file is the source.

**Rollback:** remove `Environment=CIRAK_CONFIG=...` (or the `EnvironmentFile=` line), restore the backup drop-in
(`zzzz-*.conf.bak-<timestamp>`), `systemctl daemon-reload`, restart. The legacy environment still works during the
window; the previous config file, if you replaced one, is `config.json.bak-<UTC stamp>`.

## A unit with `ProtectHome`

With `ProtectHome` and no config file the start used to refuse (`config file /home/<user>/.config/cirak/config.json:
permission denied`). It no longer does: an inaccessible per-user candidate is skipped with one log line, and the
`Environment=XDG_CONFIG_HOME=/nonexistent` workaround is not needed (remove it when you take this build). The
system file `/etc/cirak/config.json` is still fatal when its directory cannot be reached, and an explicit
`--config`/`CIRAK_CONFIG` is always strict (ADR-027 section 1.2).

## Remote mode

`cirak init --remote --tls-cert ... --tls-key ... --public-origin https://host --principal name` writes a remote-mode
config (see [CONTRACTS](../CONTRACTS.md#remote-mode-adr-027-s4)). It never opens a firewall or edits a proxy; the proxy
steps stay yours: [Caddyfile.example](Caddyfile.example) and [PRIVATE_HTTPS_PREPARATION](PRIVATE_HTTPS_PREPARATION.md).

## Not decided here

The `Restart=` policy of the unit, the same-uid writer-lock directory requirement, and the default socket of
`cirak admin` against the daemon's effective configuration are maintainer questions; this procedure changes none of
them.
