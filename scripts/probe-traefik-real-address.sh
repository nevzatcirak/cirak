#!/bin/sh
# probe-traefik-real-address.sh: a READ-ONLY probe for the maintainer's server (ADR-042 section 14, D160, task #2283).
#
# It answers one question with yes, no or unknown: does the real address of a client reach Traefik, so that `inFlightConn` and the Bridge's approval of an address see the
# client and not the Swarm routing mesh? It looks at three things and says each:
#   1. the Traefik version (from the image tag of its Swarm service);
#   2. whether the entry point's port is published in `mode: host` (the routing mesh is bypassed) or in `ingress` mode;
#   3. whether the addresses in Traefik's access log (the HTTP routers' lines) are outside the private, loopback and shared-address ranges, which no routing-mesh address is.
#
# What it runs: `docker info` and `docker service inspect`, each with a --format that selects a few fields, `docker service logs --raw --tail`, and `awk` over the lines it reads. It changes nothing,
# starts nothing and reads no file but the access log you name. What it PRINTS: the version, a port and a mode word, and COUNTS of log lines: never a label, an environment value, a router, a rule,
# a token, a secret or an address. It does not touch the network. It does not prove that the address reaches the Bridge: that is the PROXY protocol's part (ADR-042 section 14.6), and the CI case of
# `internal/machineaddr` (TestARealTraefikPasses...) shows it for the pinned Traefik image only.
#
# Usage: probe-traefik-real-address.sh [--service NAME] [--port N] [--access-log FILE] [--lines N]
#   --service NAME      the Swarm service of Traefik (default: traefik)
#   --port N            the published port of the entry point your clients reach (default: 443)
#   --access-log FILE   Traefik's access log as a file on this host; without it the last lines of `docker service logs` are read (which needs the access log to go to stdout)
#   --lines N           how many of the last lines to read (default: 200, at most 5000)
# Exit status: 0 yes, 1 no, 2 unknown (or a usage error). The last line is always `answer: yes|no|unknown`.
#
# The Traefik version the cited documentation describes is 3.8. Any other version is reported, not judged: read the pages again for it.

set -u
export LC_ALL=C

DOCKER=${DOCKER:-docker}
service=traefik
port=443
logfile=
lines=200

die() {
	printf 'usage error: %s\n' "$1" >&2
	printf 'answer: unknown\n'
	exit 2
}

while [ $# -gt 0 ]; do
	case $1 in
	--service) [ $# -ge 2 ] || die "--service needs a name"; service=$2; shift 2 ;;
	--port) [ $# -ge 2 ] || die "--port needs a number"; port=$2; shift 2 ;;
	--access-log) [ $# -ge 2 ] || die "--access-log needs a file"; logfile=$2; shift 2 ;;
	--lines) [ $# -ge 2 ] || die "--lines needs a number"; lines=$2; shift 2 ;;
	-h | --help) sed -n '2,25p' "$0" | sed 's/^# \{0,1\}//'; exit 2 ;;
	*) die "unknown argument" ;;
	esac
done

case $service in
'' | *[!A-Za-z0-9_.-]*) die "the service name has characters a Swarm name does not" ;;
esac
case $port in
'' | *[!0-9]*) die "the port is not a number" ;;
esac
[ "$port" -ge 1 ] && [ "$port" -le 65535 ] || die "the port is not 1 to 65535"
case $lines in
'' | *[!0-9]*) die "--lines is not a number" ;;
esac
[ "$lines" -ge 1 ] && [ "$lines" -le 5000 ] || die "--lines is not 1 to 5000"

mode_result=unknown # the published mode: yes (host), no (ingress), unknown
addr_result=unknown # real addresses in the log: yes, unknown

say() { printf '%s\n' "$*"; }

# 0. the tool
if ! command -v "$DOCKER" >/dev/null 2>&1; then
	say "docker: unknown (no docker command on this host: run this on a Swarm manager)"
	say "answer: unknown"
	exit 2
fi

# 1. a Swarm manager
swarm=$("$DOCKER" info --format '{{.Swarm.LocalNodeState}} {{.Swarm.ControlAvailable}}' 2>/dev/null || true)
if [ "$swarm" != "active true" ]; then
	say "swarm: unknown (this host is not an active Swarm manager, or docker did not answer)"
	say "answer: unknown"
	exit 2
fi
say "swarm: this host is a manager"

# 2. the service and its version
image=$("$DOCKER" service inspect "$service" --format '{{.Spec.TaskTemplate.ContainerSpec.Image}}' 2>/dev/null || true)
if [ -z "$image" ]; then
	say "service: unknown (no Swarm service named $service)"
	say "answer: unknown"
	exit 2
fi
say "service: found"
name=${image%%@*} # without a digest
tag=
case $name in
*:*) tag=${name##*:} ;;
esac
case $tag in
v[0-9]*.[0-9]* | [0-9]*.[0-9]*)
	ver=$(printf '%s\n' "$tag" | sed -n 's/^v\{0,1\}\([0-9][0-9]*\.[0-9][0-9]*\(\.[0-9][0-9]*\)\{0,1\}\).*$/\1/p') # only the numbers: the rest of a tag is not printed (review #2288 P3-1)
	say "version: $ver (the pages the document cites describe 3.8)"
	case $ver in
	3.8 | 3.8.*) say "version check: the version of the cited pages" ;;
	*) say "version check: not the version of the cited pages: read them again for this one (unverified)" ;;
	esac
	;;
*) say "version: unknown (the image has no version tag: a digest, latest or a name that is not a version)" ;;
esac

# 3. the published mode of the entry point's port
ports=$("$DOCKER" service inspect "$service" --format '{{range .Endpoint.Spec.Ports}}{{.PublishedPort}} {{.PublishMode}} {{.Protocol}}{{"\n"}}{{end}}' 2>/dev/null || true)
mode=$(printf '%s\n' "$ports" | awk -v p="$port" '$1 == p && $3 == "tcp" { print $2; exit }')
case $mode in
host)
	mode_result=yes
	say "port $port: published in mode host (the routing mesh is bypassed)"
	;;
ingress)
	mode_result=no
	say "port $port: published in mode ingress (the routing mesh is used)"
	;;
*)
	say "port $port: unknown (no tcp port $port is published by the service with a mode this probe knows)"
	;;
esac

# 4. the addresses in the access log, as counts
if [ -n "$logfile" ]; then
	if [ ! -f "$logfile" ] || [ ! -r "$logfile" ]; then
		say "access log: unknown (the file cannot be read)"
		src=
	else
		src=$(tail -n "$lines" "$logfile" 2>/dev/null || true)
	fi
else
	# `docker service logs` starts every line with the task id and the node ("traefik.1.<id>@<node>    | ..."): --raw leaves that out; a Docker without --raw gets the plain call and the awk
	# below takes the prefix off (FIX-2284, review #2288 P2-1)
	if ! src=$("$DOCKER" service logs --raw --tail "$lines" "$service" 2>/dev/null); then
		src=$("$DOCKER" service logs --tail "$lines" "$service" 2>/dev/null || true)
	fi
fi
counts=$(printf '%s\n' "$src" | awk '
function priv4(a, o, n) {
	n = split(a, o, ".")
	if (n != 4) return -1
	for (i = 1; i <= 4; i++) if (o[i] !~ /^[0-9]+$/ || o[i] + 0 > 255) return -1
	o[1] += 0; o[2] += 0
	if (o[1] == 0 || o[1] == 10 || o[1] == 127) return 1
	if (o[1] == 169 && o[2] == 254) return 1
	if (o[1] == 172 && o[2] >= 16 && o[2] <= 31) return 1
	if (o[1] == 192 && o[2] == 168) return 1
	if (o[1] == 100 && o[2] >= 64 && o[2] <= 127) return 1
	if (o[1] >= 224) return 1
	return 0
}
function priv6(a, l) {
	l = tolower(a)
	if (l == "::1" || l == "::" || l ~ /^f[cd]/ || l ~ /^fe[89ab]/ || l ~ /^ff/) return 1
	if (l ~ /^::ffff:[0-9.]+$/) return priv4(substr(l, 8))
	return 0
}
{
	if ($0 ~ /^[^ \t|]+[ \t]+\| /) sub(/^[^ \t|]+[ \t]+\| /, "") # the task id and node `docker service logs` puts first: a word, spaces, then a bar
	a = ""
	if (match($0, /"ClientHost":"[^"]*"/)) {
		a = substr($0, RSTART + 14, RLENGTH - 15)
	} else if ($0 !~ /^[ \t]*$/ && $1 !~ /^[{\[]/) {
		a = $1
	}
	if (a == "") next
	if (a ~ /:/) r = priv6(a); else r = priv4(a)
	if (r < 0) next
	total++
	if (r == 1) priv++; else pub++
}
END { printf "%d %d %d\n", total + 0, pub + 0, priv + 0 }
')
total=${counts%% *}
rest=${counts#* }
pub=${rest%% *}
priv=${rest#* }
if [ "${total:-0}" -eq 0 ]; then
	say "access log: unknown (no client address could be read from the last lines: is the access log on, and does it go to stdout or the file you named?)"
else
	say "access log: $total lines with a client address, $pub outside the private, loopback and shared ranges, $priv inside them"
	if [ "$pub" -gt 0 ]; then
		addr_result=yes
	else
		say "access log: only private addresses were seen: either every client is on a private network, or Traefik sees the mesh's own address. Make one request from a public network and run this again."
	fi
fi

# 5. the answer
if [ "$mode_result" = no ]; then
	say "reason: the port is behind the routing mesh; the cited Docker page says only that mode host bypasses it and says nothing of the client address (unverified), so do not rely on the real address arriving"
	say "answer: no"
	exit 1
fi
if [ "$mode_result" = yes ] && [ "$addr_result" = yes ]; then
	say "reason: the port bypasses the routing mesh and the log holds addresses a mesh would not show"
	say "note: this is Traefik's side only; the Bridge sees the address through the PROXY protocol (ADR-042 section 14.6), which this probe does not test"
	say "answer: yes"
	exit 0
fi
say "reason: not enough to say (see the lines above)"
say "answer: unknown"
exit 2
