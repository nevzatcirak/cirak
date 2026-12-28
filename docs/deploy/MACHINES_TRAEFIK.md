# Machines behind Traefik (ADR-042 section 14, D160)

**Status: a document and a test, nothing switched on.** No machine can dial in yet: the machines' listener (ADR-042 M1.1) is loopback only, and what reads the PROXY header (`internal/machineaddr`, M1.3) is a library that no running program calls. The keys the ADR names for the Bridge (`machines.trusted_proxies`) do not exist. This page says what **Traefik** must do for the machines when the maintainer is asked to open them to the internet (D160 says he is asked again first), what **Docker Swarm** must do so that the real client address reaches Traefik, what the Bridge will need from the header, and **what is verified and what is not**. Nothing here was run on the maintainer's server.

Three things go with it: the probe `scripts/probe-traefik-real-address.sh` (read-only, for the maintainer's server), the CI case `internal/machineaddr/traefik_ci_test.go` (a real Traefik container, below), and the configuration of that case in `internal/machineaddr/testdata/traefik/`, which is the example in section 2 made to run.

## 0. What is verified, and what is not

| | |
|---|---|
| **Verified by the CI case** (Traefik **3.8.3**, the image `traefik@sha256:1b619d8d1a5b81c0669c88bb131d09e8fbf578f5105e6d4bc516121ef7db0a09`, on a plain Linux host with the container on the host network) | the PROXY protocol version 2 header that Traefik writes for a TLS-passthrough connection carries **the client's own address and port**, and Traefik's own address is the connection's peer; the TLS the client sees is the backend's own certificate; an HTTP router on the same entry point is still answered by Traefik; **`inFlightConn` works with a passthrough router, counts by the client's address (a third connection of one address is closed before the backend is asked, another address is another count) and lets the address back in when its connections end**; a PROXY line that a client sends before its hello **never reaches the backend**; a header from a peer that is not on the trusted list is refused by the parser (a client's own header sent straight to the backend, and Traefik's header when its address is not trusted). Each check also fails against a Traefik that is set wrongly (no PROXY header, TLS terminated, no limit): the case has its own negative controls. |
| **Not verified** | anything in **Swarm**: that `mode: host` brings the real client address to Traefik, what address a Traefik **task** connects from to a Bridge on the host, the labels of a TCP router with a serversTransport in Swarm, and Traefik's behaviour in any version but 3.8.3. The official Docker page says only that `mode: host` bypasses the routing mesh and says **nothing** about the client's address. These are what the probe and the maintainer's own test answer, and they stay **UNVERIFIED** here. |
| **Decided since this page was first written** | **D163** (the maintainer, 2026-12-28, on #117; **its text is not in this repository's record, so this page does not restate it: it is named here as review #2288 reports it**) decided the machines' host name (`nodes.nevzatcirak.com`, as a configuration value, not a constant) and DQ-R2 (option (b)). The placeholder `nodes.example` below is the host name's place. |
| **Not decided** | DQ-2, DQ-4, DQ-A1 to DQ-A4 of ADR-042; and **how the Bridge gets a trusted peer that only Traefik can reach** (section 4: a DESIGN-QUESTION, not answered here). |

## 1. The picture

```
machine  --TLS (SNI nodes.example)-->  Traefik, entry point websecure (:443, port in mode host)
                                         |-- TCP router  HostSNI(`nodes.example`), tls.passthrough, inFlightConn   --PROXY v2-->  Bridge listener
                                         `-- HTTP routers (the ones you have: Host(`...`), TLS terminated by Traefik)  --> their services
```

Traefik does not open the TLS of the machines' name: section 3 of ADR-042 ("no terminating proxy") stays true. The HTTP routers on the same entry point are untouched. The Bridge reads the PROXY header **before** the TLS handshake and learns the client's address from it; the machine's key is still proved inside the TLS by its signature.

## 2. What Traefik needs: the dynamic configuration

Put this in a **file provider** file (the Bridge is not a Swarm service, so it has no labels; your HTTP routers keep theirs). `nodes.example` is a placeholder for the machines' host name; `BRIDGE_ADDR:PORT` is where the Bridge's machines listener is (section 4).

```yaml
tcp:
  routers:
    machines:
      entryPoints:
        - websecure
      rule: "HostSNI(`nodes.example`)"
      tls:
        passthrough: true
      middlewares:
        - machines-limit
      service: machines
  middlewares:
    machines-limit:
      inFlightConn:
        amount: 8            # a number for the maintainer to choose; ADR-042 section 3 has 8 connections per address before the key is known
  services:
    machines:
      loadBalancer:
        servers:
          - address: "BRIDGE_ADDR:PORT"
        serversTransport: machines-pp
  serversTransports:
    machines-pp:
      proxyProtocol:
        version: 2
```

What each part is, from the official pages (the pages describe **v3.8**: their edit links point at `edit/v3.8/`; read on 2026-12-28):

- **The TCP router goes before the HTTP routers on the same entry point.** "If both HTTP routers and TCP routers listen to the same" entry point, "the TCP routers will apply before the HTTP routers." and "If no matching route is found for the TCP routers, then the HTTP routers will take over." (https://doc.traefik.io/traefik/reference/routing-configuration/tcp/routing/rules-and-priority/). So a connection whose SNI is not the machines' name goes on to the HTTP routers as before. (The CI case checks it.)
- **`HostSNI`:** "Checks if the connection's Server Name Indication is equal to `domain`." (same page). A connection with no SNI does not match a name; the page does not say what then happens to a connection that matches nothing beyond "the HTTP routers will take over" (UNVERIFIED for a non-TLS connection).
- **TLS passthrough:** the option "Defines whether the requests should be forwarded "as is", keeping all data encrypted." and "By default, a router with a TLS field will terminate the TLS connections" (https://doc.traefik.io/traefik/reference/routing-configuration/tcp/tls/). Whether `HostSNI` is **required** with passthrough is NOT STATED on that page; this document always writes one.
- **`inFlightConn`:** "The middleware closes the connection if there are already `amount` connections opened." and "the number of allowed simultaneous connections by IP can be limited with the `inFlightConn` TCP middleware." (https://doc.traefik.io/traefik/middlewares/tcp/inflightconn/). The page does **not** say which address "by IP" uses and does not mention passthrough; **the CI case shows, for 3.8.3, that it counts by the client's address with a passthrough router** (so, with the real address reaching Traefik, one address cannot hold more than `amount` connections and cannot shut out another).
- **The PROXY protocol to the Bridge:** "An empty `proxyProtocol` section enables Proxy Protocol version 2." and "It can be configured by setting `proxyProtocol.version` on the serversTransport." (https://doc.traefik.io/traefik/reference/routing-configuration/tcp/serverstransport/); the service points at it with `loadBalancer.serversTransport`. The page says nothing of **which address** goes into the header; **the CI case shows, for 3.8.3, that it is the client's own address and port**.
- **Do not set `entryPoints.websecure.proxyProtocol`.** That option is for a PROXY header **received** from a load balancer in front of Traefik ("Enable PROXY protocol with Trusted IPs."; "The replacement of the remote client address will occur only for IP addresses listed in `trustedIPs`."; https://doc.traefik.io/traefik/reference/install-configuration/entrypoints/). Turned on for the entry point that serves the machines it would make Traefik expect a header from clients, and `insecure` would trust every one ("We recommend to use this option only for tests purposes, not in production."). The machines' entry point sends a header; it does not read one.
- **Timeouts.** For TCP, `transport.respondingTimeouts.readTimeout` is "the maximum duration for the first bytes to be read on the connection" (default 60 s; same page). ADR-042 section 3 gives the Bridge **10 seconds** before the key is known; Traefik's 60 s is the outer bound and is not changed here.

A change to this file is loaded by the file provider while Traefik runs (the CI case relies on it); a change of the entry point itself is a restart.

## 3. What Swarm needs so that the real address arrives

**The condition (D160, not verified on the maintainer's server):** the real client address must reach Traefik. `inFlightConn` and the Bridge's approval of an address both depend on it (ADR-042 14.6 rule 4: behind the routing mesh `inFlightConn` would see one address for everyone, and one attacker holding `amount` connections would shut out every machine).

- **Publish the port in `mode: host`.** "To bypass the routing mesh, you must use the long `--publish` service and set `mode` to `host`." and "If you omit the `mode` key or set it to `ingress`, the routing mesh is used." (https://docs.docker.com/engine/swarm/ingress/). In a stack file:

  ```yaml
  services:
    traefik:
      ports:
        - target: 443
          published: 443
          protocol: tcp
          mode: host
  ```

  **UNVERIFIED:** the Docker page does **not** say whether the routing mesh keeps the client's source address, nor that `mode: host` does. The CI case ran Traefik on the host network, not in Swarm. The probe (section 5) checks the mode and what Traefik's own log shows; **your own request from outside is the test**.
- **What `mode: host` costs.** There is no routing mesh for that port: the node that holds the Traefik task answers on its own address, so a Traefik service in this mode is normally `deploy.mode: global` (or pinned to one node by a placement constraint), and DNS must point at the node (or nodes) that run it. This is Docker's behaviour, not a claim of the cited page; read the page before you rely on it.
- **Labels are on services, in `deploy`:** "While in Swarm Mode, Traefik uses labels found on services, not on individual containers." and "labels should be defined in the `deploy` part of your service." (https://doc.traefik.io/traefik/reference/routing-configuration/other-providers/swarm/). "Docker Swarm does not provide any port detection information to Traefik", so a service routed by labels needs `traefik.http.services.<name>.loadbalancer.server.port` (https://doc.traefik.io/traefik/reference/install-configuration/providers/swarm/). That page names the label `traefik.swarm.network` for the network to use.
- **The machines' router is not a Swarm label.** The Bridge is a process on the host, not a service, and the Swarm pages show TCP labels only for `tls`, `tls.passthrough`, `middlewares`, `loadbalancer.server.port` and `loadbalancer.serverstransport` (a reference to a transport); they show **no label that defines a serversTransport or its `proxyProtocol`**. So the machines' router, middleware, service and transport are written in a file provider (section 2). **UNVERIFIED:** whether the Swarm provider and a file provider can both be on at once on the maintainer's Traefik is a question about his configuration; Traefik allows several providers, but this page was not run with Swarm.

## 4. The Bridge's side, and the one open question

ADR-042 section 14.6 sets the rules; `machineaddr.ReadProxy` is their parser (version 1 and 2, 107 and 256 byte bounds, `LOCAL`, `UNKNOWN` and every header without a client address refused, a header from a peer that is not trusted refused, a trusted peer **without** a header refused). **It departs from the specification on purpose:** the specification says a receiver must accept a version 2 `LOCAL` command (a connection the proxy made itself, with no client behind it) and use the real endpoints; `ReadProxy` refuses it, because the real endpoint is the proxy's own, which is never a client's address (ADR-042 14.6 rule 2). A Traefik health check, or another proxy, that sends `LOCAL` to the Bridge's listener is therefore refused and audited as `machine.address_unknown`; do not point a health check at that port. The header must be read **before** the TLS handshake (`net/http` would need a connection that replays the bytes the reader already took; M1.3 says so and nobody has wired it). The specification says the same of the receiver: "The receiver SHOULD ensure proper access filtering so that only trusted proxies are allowed to use this protocol." and "MUST not try to guess whether the protocol header is present or not." (https://www.haproxy.org/download/1.8/doc/proxy-protocol.txt, 2020/03/05), and that without it a forged header would be "a major security breach by allowing untrusted parties to spoof their connection addresses".

**DESIGN-QUESTION (the maintainer's; this document does not decide it): what is the Bridge's trusted peer?** Section 14.6 rule 1 says the trusted peer must be "a dedicated address or a Unix socket that only Traefik can reach", because an address that other local processes share (Traefik arriving through `127.0.0.1`, the node's own address, a shared Docker bridge) lets any of them send a forged header; `NewTrust` therefore refuses loopback, and an address on a bridge that other containers use is a risk the rule names. **What the CI case does** is use the machine's own address as the one trusted peer; that tests the parser and is **not** a setup rule 1 would accept in production. Options, none verified on his server: (a) a dedicated address that only Traefik's connection comes from, with a firewall rule that lets only that source reach the Bridge's port (how a Swarm task gets a stable source address is **UNVERIFIED**); (b) Traefik on the host network, the Bridge's listener on an address of its own and a firewall rule that allows only Traefik's user or cgroup (a host-side rule, not something Traefik provides); (c) a Unix socket: **the cited TCP service page shows `address: "host:port"` only**, so whether a Traefik TCP service can dial a Unix socket is NOT STATED and must not be assumed. Until this is answered, the Bridge's listener must not be switched on behind a proxy (ADR-042 14.6 rule 3 already makes it refuse without `machines.trusted_proxies`).

## 5. The probe for the maintainer's server

```sh
sh scripts/probe-traefik-real-address.sh --service traefik --port 443
```

It is **read-only** and runs on a Swarm manager: `docker info` and `docker service inspect`, each with a `--format` that picks a few fields (`service logs` has no `--format`), `docker service logs --raw --tail` (Docker puts the task id and the node in front of every log line; `--raw` leaves them out, and a Docker without `--raw` is asked again without it and the script takes the prefix off), and `awk` over the lines it reads (or `--access-log FILE`). It prints **the Traefik version** (from the service's image tag), **whether the port is published in `mode host` or `ingress`**, and **counts** of the client addresses in the last access-log lines (how many are outside the private, loopback and shared ranges); it prints **no secret, no label, no environment value, no router or rule and no address**, and the last line is `answer: yes`, `answer: no` or `answer: unknown` (exit 0, 1, 2). `yes` needs the port in `mode host` **and** public addresses in the log; `no` is a port behind the routing mesh; anything it cannot see is `unknown`, which is not a yes. It needs Traefik's **access log** switched on (HTTP routers' lines; whether TCP routers are logged is not stated on the pages cited) and one request from a public network. It says only what Traefik **sees**: that the address then reaches the Bridge is the PROXY header's part, shown by the CI case for 3.8.3 and by nothing on his server. **A `yes` does not prove the address is the client's:** the access log holds the address Traefik was connected from, and behind a load balancer or a cloud proxy that has a public address of its own that is the balancer's address, which is public too; the probe cannot tell a balancer from a client, so it answers `yes` for it. Run it on a host that clients reach directly (the document's picture), and read the addresses of one request you made yourself.

## 6. The CI case

`go test ./internal/machineaddr -run TestARealTraefik` starts the pinned image with `docker run --network host`, the configuration of `testdata/traefik/`, and a backend that is the test itself, and reads the header with `machineaddr.ReadProxy`. It runs **in GitHub Actions** (where a missing Docker or `sudo` is a **failure**, not a skip) and on any machine with `CIRAK_TRAEFIK_TEST=1`; elsewhere it is skipped and says so. It adds two addresses (`198.18.77.1` and `.2`, the benchmark range) to the loopback interface with `sudo -n ip addr add` and removes them after: a client needs an address of its own that is not the proxy's and not one Docker rewrites (**Docker's masquerade rule rewrote a bridge address to the host's own on the first CI run, and Traefik then saw the host as the client**: an example of why the real address is a thing to test, not to assume). The image is pinned by the digest of its multi-architecture index (`docker.io/library/traefik:v3.8.3`, read from the registry on 2026-12-28); a test pins that this page, the test and the probe name the same digest and version.

**What the case does not show:** Swarm, the routing mesh, a Traefik task's peer address, any other Traefik version, IPv6, or a connection from the internet.

## 7. Before anything is switched on (a list, nothing here is done)

1. Run the probe; make one request from outside; read what Traefik logged. If it is not `yes`, stop: layer 1 (`inFlightConn`) and layer 2 (the approval of an address) both fail (ADR-042 14.6 rule 4).
2. Answer section 4's question: how the Bridge gets a trusted peer.
3. Read the cited pages for **your** Traefik version if it is not 3.8 (the probe says so), and re-run the CI case with the image you run.
4. Ask the maintainer (D160 says he is asked again before anything is opened to the internet).

## 8. Sources (read 2026-12-28)

| Claim | Page |
|---|---|
| TCP routers before HTTP routers; HostSNI; ClientIP | https://doc.traefik.io/traefik/reference/routing-configuration/tcp/routing/rules-and-priority/ |
| `tls.passthrough` | https://doc.traefik.io/traefik/reference/routing-configuration/tcp/tls/ |
| `inFlightConn` | https://doc.traefik.io/traefik/middlewares/tcp/inflightconn/ |
| `proxyProtocol` on a serversTransport; `tcp.serversTransports`; `loadBalancer.serversTransport` | https://doc.traefik.io/traefik/reference/routing-configuration/tcp/serverstransport/ and https://doc.traefik.io/traefik/reference/routing-configuration/tcp/service/ |
| entry point `proxyProtocol` (received), `respondingTimeouts` | https://doc.traefik.io/traefik/reference/install-configuration/entrypoints/ |
| Swarm provider and its labels | https://doc.traefik.io/traefik/reference/install-configuration/providers/swarm/ and https://doc.traefik.io/traefik/reference/routing-configuration/other-providers/swarm/ |
| the routing mesh and `mode: host` | https://docs.docker.com/engine/swarm/ingress/ |
| the PROXY protocol | https://www.haproxy.org/download/1.8/doc/proxy-protocol.txt |

All the Traefik pages carry edit links to `v3.8`; none states a patch version. Quotes are the pages' own words, cut to what they say; "NOT STATED" means the page was read and does not say it.
