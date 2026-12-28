# Machines: the loopback listener (ADR-042 M1.1)

Off by default. This slice is the first half of "workspaces on several machines": a listener on **loopback only** and the closed control calls and the `run` stream a machine may use. Nothing in the Bridge asks a machine for anything yet.

| key | env | meaning |
| --- | --- | --- |
| `machines.listen` | `CIRAK_MACHINES_LISTEN` | a loopback IP literal and a port, `127.0.0.1:9443` or `[::1]:9443`. A name, `0.0.0.0`, `::` or any other address is refused |
| `machines.registry_file` | `CIRAK_MACHINES_REGISTRY_FILE` | absolute path of a `0600` file of the service user (one link, private directories above): `{"machines":[{"id":"m-1","name":"laptop","public_key":"<64 hex>","owner":"default"}]}`, at most 16 |

Both unset: nothing is opened. There is no pairing yet: you write the registry file, and the machine's key is one you made by hand. A machine runs only containers (D159): its provider must be the container one, or it refuses with `no_container_runtime`; there is no key to choose the host.

`cirak config check` refuses a half-set pair, a listener that is not loopback and a registry file that is not private. The listener's audit lines are in the Bridge's log with `owner=default`: `machine_connected`, `machine_key_second_connection`, `handshake_refused`, `attach_refused`, `frame_refused`, `too_many_connections`.

**Good to know (FIX-2243).**
- The registry is read **once, at start**: a machine you remove from the file is let in until the Bridge restarts. Its keys must be real Ed25519 public keys: a small-order key (all zeros, the identity) is refused by `cirak config check` and by the hub, because it would let any local process sign in as that machine.
- A crashed machine keeps its key locked for up to 45 s (the heartbeat limit); its reconnect in that time is refused and audited as `machine_key_second_connection`, which can fire after every crash. That is by design.
- A stranger and a known machine are answered the same way at every step, so ids cannot be probed. Every local process shares the loopback address: the 8 connections and the challenge table are shared by all of them.
- `audit_suppressed` says how many audit lines of the same event and machine were swallowed by the one-a-second limit. An id the registry does not know is never written to the audit and never kept as a key; the limiter keeps at most 64 keys and drops a key after a minute of quiet (it then reports what the key swallowed).

## Pairing (M1.2a, ADR-042 section 16): the library and `cirak machine join`

Not switched on in any release yet: the Bridge's keys, the socket and the shell commands that make a code and approve are M1.2b. What exists is the machine's half, `cirak machine join <host> --code <code>|- --server-key <fingerprint> [--name <name>] [--dial <loopback address>] [--state-dir <dir>]`: it checks the server's key against the fingerprint and the server's signature against the host name you typed **before it sends anything derived from the code**, waits for the owner to approve the machine by name, and then saves its identity (a private `machine.json`, 0600, in the state directory; `$XDG_STATE_HOME/cirak/machine` or `~/.local/state/cirak/machine`). A mismatch says so and sends nothing: do not go on, check the host name. This release joins over a loopback address only: an SSH tunnel to the server's loopback listener, with `--dial 127.0.0.1:<port>` (the host you type stays the server's name). A mixed-up code is the same as an old one: ask for a new join line.

**D164: the owner's approval names the key, not only the name.** While it waits the machine prints the first 12 hex digits of its own key's fingerprint; whoever approves it (the console and the shell commands of M1.2b) is shown the same 12 digits next to the name and approves **that** entry, so a different machine that took the same name with a leaked code is refused. **Keep the code off the command line:** `--code -` reads it from standard input (paste it, press Enter), and `CIRAK_MACHINE_JOIN_CODE` is read when no `--code` is given; a code in an argument is visible in the process list and the shell history of that computer for its ten minutes. The state directory must be a private directory of yours (it is made 0700 if absent); an identity that could not be kept is found before the server is asked, not after the owner approved.
