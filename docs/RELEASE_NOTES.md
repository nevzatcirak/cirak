# Release notes

Operator-facing changes that need an action on upgrade. The GitHub release page carries the generated changelog; this file carries what an
operator must do.

## Unreleased (planned for v0.1.0-rc.6)

### The start can refuse a group-writable or symlinked ancestor of a private directory (ADR-032 S1, D54)

**What changed.** The writer lock directory, the overlay directory and the console gate's files (gate secret, TLS key and certificate,
console socket) are now checked as a **private path chain**: every component from `/` down to the directory must be owned by the service
user or by root and must not be group- or other-writable (a sticky root-owned directory such as `/tmp` is exempt), and a component that is
a symbolic link is refused unless it is root-owned in a clean root-owned parent (its target is then checked hop by hop). Before, only the
last directory was checked. `cirak config check` and `cirak doctor` apply the same rule.

**Who is affected.** After the upgrade the service may **refuse to start** with a message naming each offending directory and
`cirak doctor --fix` when, for example:
- `~/.local`, `~/.local/state` or `~/.config` are `0775` (the default umask `0002` with user-private groups on Ubuntu and Debian creates
  them that way);
- a directory on the path is a **symbolic link owned by the user**, for example `/opt/cirak -> /data/cirak`.

**What to do.**
1. Run `cirak doctor` (as the service user). It lists every offending component.
2. Run `cirak doctor --fix`: for each directory you own it asks `chmod go-w <path>? [y/N]`, removes only group and other write, never
   follows a symlink, never touches another owner's directory, and re-checks. `--dry-run` lists without changing anything; `--yes` applies
   all. The manual equivalent is `chmod g-w,o-w <path>`.
3. A symlinked component must be replaced by the real path in the configuration (or by a root-owned link in a root-owned directory).
4. A **root-owned** group-writable ancestor (for example Debian's `/usr/local`, `2775 root:staff`) cannot be fixed by Cirak: `doctor`
   names it "not yours; ask its owner". Move the directory under a path whose ancestors are not group-writable, or have the owner change
   the mode.

A single-member private group makes a `0775` directory harmless in practice; it is still flagged (with a note) because the rule is "no
group write". Whether that case should stay a start refusal or become a warning is an open maintainer question.

### `doctor.acknowledge` (ADR-032 S1, D54 Q5)

New config key `doctor.acknowledge: ["shared_account"]`: `doctor` prints the shared-account fact as `acknowledged:` (with the held paths)
instead of counting it as a warning; `doctor --no-ack` shows it raw. It never suppresses another warning or a refusal.
