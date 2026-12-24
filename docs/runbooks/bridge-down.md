# The Bridge is down: what Cirak can tell you, and what it cannot do

Task #1491. On 2026-12-21 a root-owned firewall refresh failed twice (a competing firewall manager; a Traefik task being replaced). Its `...-failed` unit stopped the
user's `cirak.service` and `cirak-console.service`, which then stayed down for about 16 hours with `Restart=no`, and nothing in Cirak said why. This page is the
operator side of what Cirak now says. The firewall itself lives in ix-deployment and is not Cirak's: **Cirak never calls root, never edits or starts a root unit,
and never decides that a firewall is safe.**

## 1. Ask the Bridge why it is stopped (read-only, no root)

```sh
cirak status     # "running: no" is followed by "last stop: ..."
cirak doctor     # a "service:" line with the same text
```

Both read only what the user manager already knows: `systemctl --user show -p ActiveState,Result,InactiveEnterTimestamp,ExecMainStatus cirak.service`, and
`systemctl list-units` / `systemctl show -p ActiveEnterTimestamp,InactiveEnterTimestamp,ExecStart,ExecStartPre,ExecStartPost` of system units named `*firewall*-failed.service`, which a normal user may read, and the Bridge's own run record. The text is one of five:

| The line says | It means | What to do |
|---|---|---|
| `stopped by a fail-closed firewall unit (<unit>) at <time>` | that unit ran within 10 minutes of the stop **and one argv of its ExecStart (or ExecStartPre/Post) stops this Bridge's unit**: `--user`, a stopping verb (`stop`, `kill`, `restart`, `try-restart`, `reload-or-restart`, `try-reload-or-restart`, `isolate`, or `disable`/`mask` with `--now`) before the word `cirak.service`, and no other manager's address (`--machine`/`-M` other than this user's `<user>@.host`, or any `--host`/`-H`). A command that only names the unit (`is-active`, `status`, `cat`, `show`) is information | the firewall refresh must **PASS** before a start keeps running: follow ix-deployment `harness-bridge/FIREWALL_RUNBOOK.md` section 4 (re-approve the source by hand if it is a new Traefik address), then `cirak start` |
| `ended at <time> with result <r> (exit status <n>)` | the process failed, no firewall unit matches | `journalctl --user -u cirak.service`, then `cirak start` |
| `stopped by cirak <verb> at <time>` (or `stopped by a cirak command` when the verb could not be told) | `cirak stop`, `restart`, `upgrade` or `uninstall` wrote the request into the run record, the stop command did not fail (a failed one takes the request back out), the Bridge shut down cleanly within 5 minutes of it **and** the manager's own stop time is inside that window; whatever ran near it is not the cause | `cirak start` |
| `stopped normally at <time>` | `systemctl stop` or a logout; either no firewall unit near it, or one is named as **information** (`a firewall unit (<unit>) ran near the stop, but its ExecStart does not stop cirak.service`) | `cirak start`; read the named unit only if you doubt it; when its ExecStart is absent or longer than 1023 characters the line says it **could not be read** instead |
| `never started in this user manager` | systemd has no stop record (a reboot since the last run, or never started) | `cirak start` |

The firewall line is a correlation by time **plus** evidence from the unit's own command line, not a proof. What a normal user can read is the argv of ExecStart: a unit that runs a script shows the script's path only, so what the script stops cannot be read, and such a unit (and any unit of another Bridge, such as the old Harness Bridge's `harness-bridge-firewall-failed.service`) is shown only as information, never as the cause. If you know a wrapper does stop this Bridge, `systemctl status <unit>` and the journal are the evidence. A stop that `cirak stop`, `restart` or `upgrade` made itself is reported as that: only these commands write `asked=` into the run record, and an own firewall unit also ends the service with result `success`, so the result alone cannot tell the two apart.

## 2. The Bridge that comes back says it too

The console Health page has a **Previous stop** row. It is made once, when the Bridge starts, from the Bridge's own run record (`<state>/cirak/last-run`: the start
time, the time of the last clean shutdown and, written by `cirak stop`, `restart` or `upgrade` before they stop the service, who asked and when) and the user manager's stop time. It says whether the previous run ended with a clean shutdown, or "without a clean
shutdown" (killed, crashed or the host lost power), "stopped by cirak <verb>" for a stop a cirak command asked for, and, when a fail-closed firewall unit that names this Bridge ran at that moment, names it as in section 1. The row is at most 200 characters (what the page shows), so its firewall text is shorter than the one of `cirak status`. A first start has no row.

## 3. Starting again

- `cirak start` starts the user service. If a firewall unit stopped it, the start only keeps running once the firewall refresh passes: fix that first.
- `cirak token rotate --restart` on a **stopped** service writes the new token and then starts the service. It does not stop anything and does not ask the restart guard
  (there is no running Bridge and so no execution to lose; ADR-029 E). On a running service it behaves as before: stop through the guard, then start. With no user
  service manager (foreground), or a unit cirak did not write, it writes the token and says to run `cirak start`.
- The connector must be removed and added again in claude.ai after any rotation (ADR-019).

## 4. The token expiry on Health

Header and Health show the same deadline (the row "Connector token expires" is an absolute time and is never rewritten as "N s ago" by the page script).
