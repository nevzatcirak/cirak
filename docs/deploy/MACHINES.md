# Machines: the loopback listener (ADR-042 M1.1)

Off by default. This slice is the first half of "workspaces on several machines": a listener on **loopback only** and the closed control calls and the `run` stream a machine may use. Nothing in the Bridge asks a machine for anything yet.

| key | env | meaning |
| --- | --- | --- |
| `machines.listen` | `CIRAK_MACHINES_LISTEN` | a loopback IP literal and a port, `127.0.0.1:9443` or `[::1]:9443`. A name, `0.0.0.0`, `::` or any other address is refused |
| `machines.registry_file` | `CIRAK_MACHINES_REGISTRY_FILE` | absolute path of a `0600` file of the service user (one link, private directories above): `{"machines":[{"id":"m-1","name":"laptop","public_key":"<64 hex>","owner":"default"}]}`, at most 16 |

Both unset: nothing is opened. There is no pairing yet: you write the registry file, and the machine's key is one you made by hand. A machine runs only containers (D159): its provider must be the container one, or it refuses with `no_container_runtime`; there is no key to choose the host.

`cirak config check` refuses a half-set pair, a listener that is not loopback and a registry file that is not private. The listener's audit lines are in the Bridge's log with `owner=default`: `machine_connected`, `machine_key_second_connection`, `handshake_refused`, `attach_refused`, `frame_refused`, `too_many_connections`.
