#!/usr/bin/env bash
# Status: experimental, not supported, not shipped (MOVE-PLAN, task #3149, D258). The reading half of docs/deploy/MOVE_TO_DOCKER.md.
#
#   bash scripts/ops/move-check.sh [--data DIR] [--subnet A.B.C.D/N] [--console-port N] [--daemon-user NAME] [--min-mem-mib N] [--min-disk-gib N]
#
# For each point the plan's part 1 names, it prints ONE line: `fits`, `note` (a thing to know, nothing in the way) or `BLOCKED` (first-install.sh would collide or stop), and a last line with the counts.
# Exit 0: nothing is blocked. Exit 1: something is blocked. Exit 2: the script was called wrongly, or as root.
#
# It READS and changes nothing: no sudo, no write, no service started or stopped, no container made; docker only by `version`, `compose version`, `network ls` and `network inspect`. It prints no secret and
# no content of a configuration file: from /etc/subuid it uses the numbers, from tmpfiles.d whether a line names the socket directory, from the state tree whether there is anything in it (never what), and it
# opens no file of any provider, harness or credential. The tool lookups, the files and the directories it reads can be pointed elsewhere only when CIRAK_MOVE_CHECK_TEST=1 (a test's fake host; a person never sets it).
set -u

DATA=/var/lib/cirak-data
SUBNET=10.30.0.0/24 # the default of CIRAK_SUBNET in deploy/cirak-container/.env.example
CPORT=8444          # the default of CIRAK_CONSOLE_PORT
DUSER=cirakws       # the default of first-install.sh --daemon-user
MINMEM=3072         # MiB available: the old set keeps running while the new one starts
MINDISK=20          # GiB free, on / and where the state tree goes
SOCKDIR=/run/cirak-ws-sock
TMPFILESD=/etc/tmpfiles.d
PROFILE=/etc/apparmor.d/usr.bin.rootlesskit
MEMINFO=/proc/meminfo
SUBUID=/etc/subuid
TOOLPATH=$PATH
MYUID=""
if [ "${CIRAK_MOVE_CHECK_TEST:-}" = 1 ]; then
	TOOLPATH="${CIRAK_MOVE_CHECK_PATH:-$PATH}"
	PATH="$TOOLPATH:$PATH"
	SOCKDIR="${CIRAK_MOVE_CHECK_SOCKDIR:-$SOCKDIR}"
	TMPFILESD="${CIRAK_MOVE_CHECK_TMPFILESD:-$TMPFILESD}"
	PROFILE="${CIRAK_MOVE_CHECK_PROFILE:-$PROFILE}"
	MEMINFO="${CIRAK_MOVE_CHECK_MEMINFO:-$MEMINFO}"
	SUBUID="${CIRAK_MOVE_CHECK_SUBUID:-$SUBUID}"
	MYUID="${CIRAK_MOVE_CHECK_UID:-1000}"
fi
[ -n "$MYUID" ] || MYUID="$(id -u)"

usage() { sed -n '2,12p' "$0"; }
bad() { echo "move-check: $*" >&2; exit 2; }
valid() { [[ $2 =~ $1 ]]; }

while [ $# -gt 0 ]; do
	case "$1" in
	--data) [ $# -ge 2 ] || bad "--data needs a value"; DATA="$2"; shift ;;
	--subnet) [ $# -ge 2 ] || bad "--subnet needs a value"; SUBNET="$2"; shift ;;
	--console-port) [ $# -ge 2 ] || bad "--console-port needs a value"; CPORT="$2"; shift ;;
	--daemon-user) [ $# -ge 2 ] || bad "--daemon-user needs a value"; DUSER="$2"; shift ;;
	--min-mem-mib) [ $# -ge 2 ] || bad "--min-mem-mib needs a value"; MINMEM="$2"; shift ;;
	--min-disk-gib) [ $# -ge 2 ] || bad "--min-disk-gib needs a value"; MINDISK="$2"; shift ;;
	-h | --help) usage; exit 0 ;;
	*) bad "unknown argument: $1" ;;
	esac
	shift
done

# every value is tested as a whole with bash's own regular expression before it is used; none is pasted into a program text
[ "$MYUID" != 0 ] || bad "run this as an ordinary user, not as root: it reads only, and root would read more than it needs"
valid '^/[A-Za-z0-9._/-]+$' "$DATA" || bad "--data must be an absolute path of letters, digits and . _ - / only"
valid '^([0-9]{1,3}\.){3}[0-9]{1,3}/[0-9]{1,2}$' "$SUBNET" || bad "--subnet must be A.B.C.D/N"
valid '^[1-9][0-9]{0,4}$' "$CPORT" && [ "$CPORT" -le 65535 ] || bad "--console-port must be a port, 1 to 65535"
valid '^[a-z_][a-z0-9_-]{0,31}$' "$DUSER" || bad "--daemon-user must be a plain user name"
valid '^[0-9]{1,7}$' "$MINMEM" || bad "--min-mem-mib must be a number"
valid '^[0-9]{1,5}$' "$MINDISK" || bad "--min-disk-gib must be a number"

ip2int() { # ip2int A.B.C.D: prints the number, or fails when an octet is over 255
	local a b c d
	IFS=. read -r a b c d <<< "$1"
	[ "$a" -le 255 ] && [ "$b" -le 255 ] && [ "$c" -le 255 ] && [ "$d" -le 255 ] || return 1
	echo $(((a << 24) | (b << 16) | (c << 8) | d))
}
SNET="${SUBNET%/*}" SLEN="${SUBNET#*/}"
SINT="$(ip2int "$SNET")" || bad "--subnet has an octet over 255"
{ [ "$SLEN" -ge 8 ] && [ "$SLEN" -le 30 ]; } || bad "--subnet's prefix must be from 8 to 30"

NFIT=0 NNOTE=0 NBLOCK=0
out() { # out <state> <point> <text>
	case "$1" in
	fits) NFIT=$((NFIT + 1)) ;;
	note) NNOTE=$((NNOTE + 1)) ;;
	BLOCKED) NBLOCK=$((NBLOCK + 1)) ;;
	esac
	printf '%-8s%s: %s\n' "$1" "$2" "$3"
}
have() { PATH="$TOOLPATH" command -v "$1" >/dev/null 2>&1; }
nonempty() { [ -d "$1" ] && [ -n "$(find "$1" -mindepth 1 -print -quit 2>/dev/null)" ]; }

# 1. the socket directory: first-install.sh uses /run/cirak-ws-sock and has no flag for another (see the plan, DQ-MOVE-1)
if [ -e "$SOCKDIR/docker.sock" ]; then
	out BLOCKED socket-dir "$SOCKDIR holds a daemon's socket: a second rootless daemon cannot use the same path while the first runs (first-install.sh has no flag for another directory); see the plan, step 4"
elif [ -d "$SOCKDIR" ]; then
	out note socket-dir "$SOCKDIR exists without a socket in it (a left-over directory, or the old daemon is stopped): first-install.sh gives it to its own daemon user only through its own tmpfiles file"
else
	out fits socket-dir "$SOCKDIR is free"
fi

# 1b. a tmpfiles entry for the same directory: two entries for one path, the file that sorts first wins at boot
held=""
for f in "$TMPFILESD"/*.conf; do
	[ -f "$f" ] || continue
	if awk -v d="$SOCKDIR" '$1 !~ /^#/ && $2 == d { n++ } END { exit !n }' "$f" 2>/dev/null; then held="${held:+$held, }${f##*/}"; fi
done
if [ -n "$held" ]; then
	out BLOCKED tmpfiles "a tmpfiles.d file already names $SOCKDIR ($held): first-install.sh would add a second entry for the same path with another owner; the old one keeps it until the plan's step 4 retires it"
else
	out fits tmpfiles "no tmpfiles.d file names $SOCKDIR"
fi

# 1c. ports: the console's port on the host; 80 and 443 are only read (first-install.sh publishes neither)
listen="$(ss -ltn 2>/dev/null | awk '$1 == "LISTEN" { n = split($4, a, ":"); print a[n] }')"
if printf '%s\n' "$listen" | grep -qx "$CPORT"; then
	out BLOCKED ports "port $CPORT is listened on already (the new console publishes it on 127.0.0.1): give another with CIRAK_CONSOLE_PORT in .env and --console-port here"
else
	seen=""
	for p in 443 80; do if printf '%s\n' "$listen" | grep -qx "$p"; then seen="${seen:+$seen and }$p"; fi; done
	if [ -n "$seen" ]; then
		out fits ports "$CPORT is free; ${seen} are held by the existing proxy, and the new set publishes neither: its Bridge has a private address in the subnet and only the console is on 127.0.0.1:$CPORT (the proxy's route to it is the person's)"
	else
		out fits ports "$CPORT is free; the new set publishes nothing on 80 or 443"
	fi
fi

# 1d. names of users and directories
names=""
if duid="$(getent passwd "$DUSER" 2>/dev/null | cut -d: -f3)" && [ -n "$duid" ]; then
	if [ "$duid" -lt 1000 ]; then
		out BLOCKED names "the user $DUSER is a system account (uid $duid): first-install.sh refuses it; give another with --daemon-user"
		names=1
	else
		out note names "the user $DUSER exists already (uid $duid): first-install.sh would use it and never removes it; if it is the old set's daemon user, give another name with --daemon-user"
		names=1
	fi
fi
for d in "$DATA" "${DATA}-parts/apps"; do
	if nonempty "$d"; then
		out BLOCKED names "$d has something in it: the new set's state tree and parts need directories of their own (--data, --apps)"
		names=1
	fi
done
[ -n "$names" ] || out fits names "the user $DUSER does not exist; $DATA and ${DATA}-parts/apps are free"

# 1e. subordinate ids: a new user takes the next range after the highest one
if [ -r "$SUBUID" ]; then
	top="$(awk -F: '$1 !~ /^#/ && $2 ~ /^[0-9]+$/ && $3 ~ /^[0-9]+$/ { e = $2 + $3; if (e > m) m = e } END { print m + 0 }' "$SUBUID")"
	if [ $((top + 65536)) -gt 4294967296 ]; then
		out BLOCKED subids "the ranges in $SUBUID end at $top: there is no room for one more range of 65536 ids below 4294967296"
	else
		out fits subids "the ranges in $SUBUID end at $top: the next range of 65536 ids fits (the old daemon's range is not touched)"
	fi
else
	out note subids "$SUBUID cannot be read by this user: whether a range of 65536 ids is free is not known"
fi

# 1f. AppArmor
restrict="$(sysctl -n kernel.apparmor_restrict_unprivileged_userns 2>/dev/null || echo 0)"
if [ "$restrict" = 1 ]; then
	if [ -e "$PROFILE" ]; then
		out fits apparmor "unprivileged user namespaces are restricted and a profile for rootlesskit is there already (the old set's): first-install.sh leaves it and the new daemon runs under it; undo does not remove it"
	else
		out note apparmor "unprivileged user namespaces are restricted and there is no profile for rootlesskit: first-install.sh asks once and installs one narrow profile ($PROFILE), which the old set's daemon then runs under too"
	fi
else
	out fits apparmor "unprivileged user namespaces are not restricted: no profile is needed"
fi

# 1g. memory and disk
avail="$(awk '$1 == "MemAvailable:" { print int($2 / 1024) }' "$MEMINFO" 2>/dev/null)"
if [ -z "$avail" ]; then
	out note memory "the available memory could not be read"
elif [ "$avail" -lt "$MINMEM" ]; then
	out BLOCKED memory "${avail} MiB available, ${MINMEM} wanted: the old set keeps running while the new one starts"
else
	out fits memory "${avail} MiB available (${MINMEM} wanted for a second set beside the first)"
fi
free_gib() { # free_gib <path>: GiB free on the file system of the nearest existing directory above it
	local p="$1"
	while [ ! -d "$p" ] && [ "$p" != / ]; do p="${p%/*}"; [ -n "$p" ] || p=/; done
	df -Pk "$p" 2>/dev/null | awk 'NR == 2 { print int($4 / 1048576) }'
}
rootfree="$(free_gib /)" datafree="$(free_gib "$DATA")"
if [ -z "$rootfree" ] || [ -z "$datafree" ]; then
	out note disk "the free disk could not be read"
elif [ "$rootfree" -lt "$MINDISK" ] || [ "$datafree" -lt "$MINDISK" ]; then
	out BLOCKED disk "${rootfree} GiB free on / and ${datafree} GiB where $DATA goes, ${MINDISK} wanted on each (images, the rootless daemon's layers and the workspaces of a second set)"
else
	out fits disk "${rootfree} GiB free on / and ${datafree} GiB where $DATA goes (${MINDISK} wanted on each)"
fi

# 1h. the network range: the subnet must be free of every Docker network (a Swarm overlay too), every route and every address of the host
overlap() { # overlap <int> <len> <int> <len>: do the two networks share an address?
	local l=$2 m
	[ "$4" -ge "$l" ] || l=$4
	m=$(((0xFFFFFFFF << (32 - l)) & 0xFFFFFFFF))
	[ $(($1 & m)) -eq $(($3 & m)) ]
}
nets=""
if have docker; then
	ids="$(docker network ls -q 2>/dev/null)"
	# shellcheck disable=SC2086
	[ -z "$ids" ] || nets="$(docker network inspect --format '{{range .IPAM.Config}}{{println .Subnet}}{{end}}' $ids 2>/dev/null)"
fi
c1="$(printf '%s\n' "$nets" | grep -oE '[0-9]+\.[0-9]+\.[0-9]+\.[0-9]+/[0-9]+' | while read -r c; do i="$(ip2int "${c%/*}")" || continue; overlap "$SINT" "$SLEN" "$i" "${c#*/}" && { echo "a Docker network (a Swarm overlay too) holds part of it"; break; }; done)"
c2="$(ip -4 route 2>/dev/null | grep -oE '[0-9]+\.[0-9]+\.[0-9]+\.[0-9]+/[0-9]+' | while read -r c; do i="$(ip2int "${c%/*}")" || continue; overlap "$SINT" "$SLEN" "$i" "${c#*/}" && { echo "a route of the host holds part of it"; break; }; done)"
c3="$(ip -o -4 addr 2>/dev/null | grep -oE '[0-9]+\.[0-9]+\.[0-9]+\.[0-9]+/[0-9]+' | while read -r c; do i="$(ip2int "${c%/*}")" || continue; overlap "$SINT" "$SLEN" "$i" 32 && { echo "an address of the host is inside it"; break; }; done)"
clash="$(printf '%s\n' "$c1" "$c2" "$c3" | grep . | paste -sd';' - | sed 's/;/; /g')"
if [ -n "$clash" ]; then
	out BLOCKED network "$SUBNET is not free: $clash; give another with CIRAK_SUBNET, CIRAK_IP, CIRAK_LISTEN and CIRAK_CONSOLE_IP in .env"
elif have docker && [ -n "$nets" ]; then
	out fits network "$SUBNET is held by no Docker network, route or address of this host"
else
	out note network "$SUBNET is held by no route or address; the Docker networks could not be read, so a Swarm overlay network is not ruled out"
fi

# 1i. the architecture
arch="$(uname -m 2>/dev/null)"
case "$arch" in
x86_64 | amd64) out fits arch "$arch: the architecture the trial runs on" ;;
aarch64 | arm64) out note arch "ARM64 ($arch): the trial runs on x86; the image (an index for amd64 and arm64), the parts' release and the workspace image have never been seen on ARM64 by a test: check before the move that each has an arm64 file, and run step 1's rehearsal" ;;
*) out note arch "$arch: neither the image nor the parts are published for it" ;;
esac

# the tools the script of the first install needs, and the Docker it needs
missing=""
for t in sudo setfacl loginctl systemctl docker; do have "$t" || missing="${missing:+$missing, }$t"; done
if [ -n "$missing" ]; then
	out BLOCKED tools "not found: $missing"
else
	ver="$(docker version --format '{{.Server.Version}}' 2>/dev/null)"
	if [ -z "$ver" ]; then
		out note tools "docker does not answer for this user (it may be the group's): its version is not known, and first-install.sh wants Docker Engine 26 or later"
	elif ! valid '^[0-9]+\.' "$ver" || [ "${ver%%.*}" -lt 26 ]; then
		out BLOCKED tools "Docker Engine $ver: first-install.sh wants 26 or later"
	elif ! docker compose version > /dev/null 2>&1; then
		out BLOCKED tools "Docker Engine $ver has no docker compose"
	else
		out fits tools "Docker Engine $ver with docker compose; sudo, setfacl, loginctl and systemctl are there"
	fi
fi

printf 'move-check: %d fits, %d notes, %d blocked\n' "$NFIT" "$NNOTE" "$NBLOCK"
[ "$NBLOCK" -eq 0 ]
