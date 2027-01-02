#!/usr/bin/env bash
# Status: The main way to run Cirak from v0.1.0 on. Until v0.1.0 is out it is being finished: expect changes. No image is published yet (ADR-038 A17, DOCKER-6 part 3, task #2639).
#
# The way with workspaces as ONE script, for a Debian or Ubuntu host with Docker Engine 26 or later and `docker compose`. It prepares what the README's three commands leave to you when you want
# workspaces: a rootless Docker daemon of its own user with its socket in a directory that holds nothing else, the state tree (owner, mode and the daemon user's access), the templates file, `.env`,
# Cirak's parts for the agents (the wrapper and the agent; Claude Code only as YOUR OWN copy, see --claude-binary), and then it starts the two compose files. This script downloads NOTHING (only with --add-docker-apt-source: Docker's apt key, as data, see below) and runs no downloaded text: you have the compose files and this script from the
# repository already, and you can read it first. The one thing that is fetched is the parts: the PINNED Bridge image you name runs `cirak workspace apps build --without-claude` for ITS OWN release (the tag
# its `cirak version` says), and that command downloads the parts and checks the release's signature and checksum before it writes a byte (there is no mode that skips the signature). An image
# that is built from source says no release: `--parts-release v...` names the release whose parts are fetched then (a person's trial; the parts of another release than the image's are the person's word).
#
#   sh is not enough, bash is: bash first-install.sh --image NAME@sha256:... --workspace-image NAME@sha256:... --orgs ORG[,ORG] --name NAME [--dry-run] [--yes]
#   (and --egress-proxy-image NAME@sha256:...: the egress proxy's image, which every workspace needs: the repository's deploy/cirak-egress-proxy, built and pushed by you)
#   bash first-install.sh undo
#   --claude-binary FILE --claude-version X.Y.Z   (your OWN copy of Claude Code and the version it says: `FILE --version`. Cirak never brings Claude Code and never holds a Claude login or token. The copy goes into the parts
#                              as bin/claude, the template asks for it, and the Bridge's Claude Code adapter is switched on in single_user mode with that command and pin; without the two the adapter stays off)
#   --add-docker-apt-source    (only when apt has no package docker-ce-rootless-extras: adds Docker's official apt source, the key and one file, as docs.docker.com describes; `undo` removes them)
#   bash first-install.sh upgrade --image NEWNAME@sha256:...      (a new Bridge image: its parts are built for ITS release, the template, .env and the configuration follow, the stack is started again)
#
# It SHOWS what it will do (--dry-run stops there), ASKS ONCE ("Do this? [y/N]", --yes answers it), and can be RUN AGAIN: a step whose result is already there is said so and skipped. It writes down
# in `.first-install-made` (in the directory you run it in) only what IT made, and `undo` removes exactly those, after one question; it never removes a package, an existing user, an existing file
# or a tree that has something in it. It changes no kernel setting: on Ubuntu 24.04 (which stops unprivileged user namespaces for programs without a profile) it says so in the plan and, only with
# your yes, installs ONE narrow AppArmor profile for `rootlesskit`, the way Docker's own rootless guide does; `kernel.apparmor_restrict_unprivileged_userns` stays as it is.
# Everything that needs root goes through `sudo`; the script itself refuses to run as root.
# `set -eu` and not `-o pipefail`, on purpose: the checks below pipe nothing whose first command could fail in a way that matters (a value is tested with bash's own `[[ =~ ]]`, never with
# `printf | grep`), and the one pipe that remains (`getent | cut`) is read for its text, with the user's existence tested on its own line before. A failing step stops the script (`-e`), and an
# unset variable is a bug (`-u`).
set -eu

DIR="$PWD"
DATA=/var/lib/cirak-data
DUSER=cirakws
INSECURE="" # --insecure-registry HOST:PORT: a registry of the person's own that the rootless daemon may reach over plain http (a trial's, on the runner)
CONSOLEPORT="" # --console-port
CLAUDEBIN="" CLAUDEVER="" # --claude-binary / --claude-version: the person's own Claude Code (TRIAL-FIX-6, #3122); both or none
PARTSREL="" # --parts-release: the release whose parts are fetched when the image says no release of its own (a trial's image is built from source)
APPS="" # the parts' directory; empty is ${DATA}-parts/apps, set after the arguments
IMAGE="" WSIMAGE="" EGRESS="" ORGS="" NAME="" DRY=0 YES=0 CMD=run
ADDSRC=0 # --add-docker-apt-source (TRIAL-FIX-2, #3073)
# FIX-3074 (P3-6): the apt directory, the directory of the distribution's own rootless tools, the directories the tools are trusted from, the owner they must have, the codename and the os-release file are
# the hooks of a TEST: they are read only when CIRAK_FIRST_INSTALL_TEST=1 (a person never sets it), so a stray variable cannot point a sudo write somewhere else.
APTDIR=/etc/apt
CONTRIB=/usr/share/docker.io/contrib
TOOLDIRS="/usr/bin /usr/local/bin /usr/sbin /usr/local/sbin"
TOOLOWNER=0
OSRELEASE=/etc/os-release
ENVFILE=/etc/environment
FORCED_CODENAME=""
TOOLROOT="" # the directory above which the directories of a tool are not looked at (a test's temporary directory); empty: every directory up to / is looked at
OSID=""
WAITS=30 # seconds the rootless daemon's socket is waited for
if [ "${CIRAK_FIRST_INSTALL_TEST:-}" = 1 ]; then
	OSID="${CIRAK_FIRST_INSTALL_OS:-}"
	WAITS="${CIRAK_FIRST_INSTALL_WAIT:-30}"
	TOOLROOT="${CIRAK_FIRST_INSTALL_TOOLROOT:-}"
	APTDIR="${CIRAK_FIRST_INSTALL_APTDIR:-$APTDIR}"
	CONTRIB="${CIRAK_FIRST_INSTALL_CONTRIB:-$CONTRIB}"
	TOOLDIRS="${CIRAK_FIRST_INSTALL_TOOLDIRS:-$TOOLDIRS}"
	TOOLOWNER="${CIRAK_FIRST_INSTALL_TOOLOWNER:-$TOOLOWNER}"
	OSRELEASE="${CIRAK_FIRST_INSTALL_OSRELEASE:-$OSRELEASE}"
	ENVFILE="${CIRAK_FIRST_INSTALL_ENVFILE:-$ENVFILE}"
	FORCED_CODENAME="${CIRAK_FIRST_INSTALL_CODENAME:-}"
fi

while [ $# -gt 0 ]; do
	case "$1" in
	undo) CMD=undo ;;
	upgrade) CMD=upgrade ;;
	--dry-run) DRY=1 ;;
	--yes) YES=1 ;;
	--dir) DIR="$2"; shift ;;
	--data) DATA="$2"; shift ;;
	--apps) APPS="$2"; shift ;;
	--parts-release) PARTSREL="$2"; shift ;;
	--console-port) CONSOLEPORT="$2"; shift ;; # TRIAL-FIX-10 (#3171): the host's loopback port of the console (443 by default); a server whose proxy holds 443 gives another
	--claude-binary) CLAUDEBIN="$2"; shift ;;
	--claude-version) CLAUDEVER="$2"; shift ;;
	--insecure-registry) INSECURE="$2"; shift ;;
	--add-docker-apt-source) ADDSRC=1 ;;
	--image) IMAGE="$2"; shift ;;
	--workspace-image) WSIMAGE="$2"; shift ;;
	--egress-proxy-image) EGRESS="$2"; shift ;;
	--orgs) ORGS="$2"; shift ;;
	--name) NAME="$2"; shift ;;
	--daemon-user) DUSER="$2"; shift ;;
	-h | --help) sed -n '2,20p' "$0"; exit 0 ;;
	*) echo "first-install: unknown argument: $1" >&2; exit 2 ;;
	esac
	shift
done

die() { echo "first-install: $*" >&2; exit 1; }
# TRIAL-FIX-1 (#3042): when a step of the doing fails, the LAST line the script prints says which step it was and what this script has made so far (the record), and that it can be run again. STEP is
# set before each step and emptied at the end; the trap below runs on every way out of the doing, `set -e` and `die` included.
STEP=""
finish() { # finish <exit status>
	local rc="$1" made=""
	rm -rf "$tmp"
	rm -f "$DIR/.env.part" "$DIR/.first-install-upgrading.part"
	if [ "$rc" != 0 ] && [ -n "$STEP" ]; then
		if [ -s "$RECORD" ]; then made="$(tr '\n' ';' < "$RECORD")"; else made="nothing"; fi
		echo "first-install: STOPPED at the step: $STEP (status $rc). Made so far, as written in $RECORD: $made. Run the same command again: a step whose result is there is skipped. To remove what was made: bash first-install.sh undo" >&2
	fi
}
say() { printf '%s\n' "$*"; }
RECORD="$DIR/.first-install-made"
# TRIAL-FIX-4 (#3106): the daemon's user starts from NOTHING of the caller's: a sudo that keeps the environment would hand on XDG_CONFIG_HOME, HOME or DOCKER_CONFIG and the daemon's files would go to the caller's
# home (seen: `mkdir: cannot create directory '/home/runner'`). So it is `env -i` with the user's own values, from `/`.
as_user() { (cd / && sudo -u "$DUSER" env -i "HOME=$DHOME" "USER=$DUSER" "LOGNAME=$DUSER" "SHELL=/bin/bash" "PATH=/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin" "XDG_RUNTIME_DIR=/run/user/$DUID" "DBUS_SESSION_BUS_ADDRESS=unix:path=/run/user/$DUID/bus" "$@"); }

# FIX-DOCKER6 (R-DOCKER6-D P2-1): EVERY value is checked as a whole, with bash's own regular expression (`[[ =~ ]]`: `^` and `$` are the ends of the whole value, and no class holds a newline), before it is
# used anywhere; no value is ever pasted into a program text (.env is made by awk from the environment). A path is absolute, clean and made of letters, digits and `._-/`.
valid() { [[ $2 =~ $1 ]]; }
clean_path() { # clean_path <name> <value>
	valid '^/[A-Za-z0-9._/-]+$' "$2" || die "$1 must be an absolute path of letters, digits and . _ - / only"
	case "$2" in */ | *//* | */./* | */../* | */. | */..) die "$1 must be a clean path (no //, no . or .. part, no trailing /)" ;; esac
}
clean_path --dir "$DIR"
clean_path --data "$DATA"
[ -n "$APPS" ] || APPS="${DATA}-parts/apps" # DOCKER-8-2 (D240): Cirak's parts, in a directory of their own: the Bridge refuses one inside, or above, the state tree
clean_path --apps "$APPS"
[ -z "$INSECURE" ] || valid '^[a-z0-9][a-z0-9.-]{0,60}:[0-9]{2,5}$' "$INSECURE" || die "--insecure-registry must be HOST:PORT (a name or an address, and a port)"
# TRIAL-FIX-6 (#3122): the person's own Claude Code: both values or none, and a plain file and version, before anything is done
[ -z "$CLAUDEBIN" ] && [ -z "$CLAUDEVER" ] || { [ -n "$CLAUDEBIN" ] && [ -n "$CLAUDEVER" ] || die "--claude-binary and --claude-version go together (your own copy of Claude Code and the version it says)"; }
if [ -n "$CLAUDEBIN" ]; then
	[ "$CMD" != upgrade ] || die "upgrade takes no --claude-binary: the new parts are built with the copy that is in the old ones (bin/claude)"
	clean_path --claude-binary "$CLAUDEBIN"
	valid '^[0-9]+\.[0-9]+\.[0-9]+$' "$CLAUDEVER" || die "--claude-version must be one version such as 2.1.4 (the first word of what your copy says for --version)"
	[ -f "$CLAUDEBIN" ] && [ ! -L "$CLAUDEBIN" ] && [ -r "$CLAUDEBIN" ] || die "--claude-binary $CLAUDEBIN must be a plain readable file (not a link)"
	# FIX-3109: the build of the parts refuses a file that is not an ELF program (`apps: the Claude binary: not an ELF program`); that is said here, before anything is changed, not after the plan and a download
	[ "$(od -An -tx1 -N4 "$CLAUDEBIN" | tr -d ' \n')" = 7f454c46 ] || die "--claude-binary $CLAUDEBIN is not an ELF program: give the claude file itself (a script or a wrapper is refused by the build of the parts)"
fi
[ -z "$CONSOLEPORT" ] || { valid '^[1-9][0-9]{0,4}$' "$CONSOLEPORT" && [ "$CONSOLEPORT" -le 65535 ]; } || die "--console-port must be a port number, 1 to 65535"
[ -z "$PARTSREL" ] || valid '^v[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z.]+)?$' "$PARTSREL" || die "--parts-release must be a release tag such as v0.2.0"
# the Bridge knows the parts of an EARLIER release by their name, `apps` or `apps-<release>`, next to each other in one directory (ADR-038 A15): so a workspace made under them is brought forward by an upgrade
valid '^apps(-[A-Za-z0-9][A-Za-z0-9._-]{0,40})?$' "${APPS##*/}" || die "--apps must be named apps or apps-<release> (the Bridge knows the parts of an earlier release by that name)"
APPSROOT="${APPS%/*}"
case "$APPS/" in "$DATA"/* ) die "--apps must be outside --data: the Bridge refuses a parts directory inside the state tree" ;; esac
case "$DATA/" in "$APPS"/* ) die "--apps must not be above --data: the Bridge refuses a parts directory above the state tree" ;; esac
# a system directory is nobody's to give: the tree gets an ACL entry and a record, and --dir gets files (FIX-2672, R-DOCKER6-D P3-2)
not_system_dir() { # not_system_dir <name> <value>
	case "$2" in
	/ | /bin | /boot | /dev | /etc | /home | /lib | /lib32 | /lib64 | /media | /mnt | /opt | /proc | /root | /run | /sbin | /srv | /sys | /tmp | /usr | /var | /var/lib | /var/log | /var/run | /var/tmp | /var/cache | /var/spool | /usr/bin | /usr/lib | /usr/local | /usr/sbin | /usr/share | /usr/include | /usr/src)
		die "$1 must be a directory of its own, not the system directory $2" ;;
	esac
}
not_system_dir --dir "$DIR"
not_system_dir --data "$DATA"
not_system_dir --apps "$APPS"
[ "$APPSROOT" != "$DATA" ] || die "--apps must be outside --data: the Bridge refuses a parts directory inside the state tree"
valid '^[a-z_][a-z0-9_-]{0,31}$' "$DUSER" || die "--daemon-user must be a plain user name (lower-case letters, digits, _ and -)"
[ "$DUSER" != root ] || die "--daemon-user must not be root"
if duid="$(id -u "$DUSER" 2>/dev/null)" && [ "$duid" -lt 1000 ]; then die "--daemon-user $DUSER is a system account (uid $duid): give a user of its own"; fi
image_re='^[a-z0-9][a-z0-9._:/-]*@sha256:[0-9a-f]{64}$'
valid '^/[A-Za-z0-9._/-]+$' "$APTDIR" || die "the apt directory must be an absolute path of letters, digits and . _ - / only"
valid '^/[A-Za-z0-9._/-]+$' "$CONTRIB" || die "the directory of the distribution's rootless tools must be an absolute path of letters, digits and . _ - / only"
case "$APTDIR$CONTRIB" in *..*) die "the apt directory and the tools' directory must have no .. in them" ;; esac
valid '^[0-9]+$' "$TOOLOWNER" || die "the owner of the tools must be a user id"
valid '^[0-9]+$' "$WAITS" || die "the time to wait for the daemon's socket must be a number of seconds"
[ -z "$TOOLROOT" ] || valid '^/[A-Za-z0-9._/-]+$' "$TOOLROOT" || die "the directory above which tools are not looked at must be an absolute path"
APTKEY="$APTDIR/keyrings/docker.asc"
APTSRC="$APTDIR/sources.list.d/docker.sources"
SOCKDIR=/run/cirak-ws-sock
TMPFILES=/etc/tmpfiles.d/cirak-ws.conf
# TRIAL-FIX-9 (#3159): the filter's own uid (the user of its container, the Containerfile's 65533): it walks the state tree to look at what it must judge, and gets the search entry of the daemon's user, nothing more
FILTERUID=65533
TMPFILES_DIRS="/etc/tmpfiles.d /usr/lib/tmpfiles.d /run/tmpfiles.d"
SOCKDIR_OWNER_HOOK="" # TEST only: the owner name a test says the directory has
if [ "${CIRAK_FIRST_INSTALL_TEST:-}" = 1 ]; then
	SOCKDIR="${CIRAK_FIRST_INSTALL_SOCKDIR:-$SOCKDIR}"
	TMPFILES_DIRS="${CIRAK_FIRST_INSTALL_TMPFILESDIRS:-$TMPFILES_DIRS}"
	SOCKDIR_OWNER_HOOK="${CIRAK_FIRST_INSTALL_SOCKDIR_OWNER:-}"
fi
# TRIAL-FIX-7 (#3143): a rootless daemon can limit a container's CPU, memory and processes only where the cgroup controllers are delegated to the users' service managers; without it the daemon REFUSES a container
# made with a CPU limit ("NanoCPUs can not be set ..."), and every workspace has one. Docker's rootless guide asks for this drop-in; it is host-wide (every user's manager), which the plan says.
DELEGATE_DIR=/etc/systemd/system/user@.service.d
DELEGATE=$DELEGATE_DIR/cirak-first-install-delegate.conf
if [ "${CIRAK_FIRST_INSTALL_TEST:-}" = 1 ]; then DELEGATE_DIR="${CIRAK_FIRST_INSTALL_DELEGATEDIR:-$DELEGATE_DIR}"; DELEGATE=$DELEGATE_DIR/cirak-first-install-delegate.conf; fi # a test's own directory
DELEGATE_TEXT='[Service]
Delegate=cpu cpuset io memory pids
'
PROFILE=/etc/apparmor.d/usr.bin.rootlesskit

[ "$(id -u)" != 0 ] || die "do not run this as root: it uses sudo for the steps that need it, and the files it writes for you stay yours"
command -v sudo >/dev/null 2>&1 || die "sudo is needed for the steps that change the system"

ask() { # ONE question for the whole plan
	if [ "$YES" = 1 ]; then return 0; fi
	printf 'Do this? [y/N] '
	read -r answer || answer=""
	[ "$answer" = y ] || [ "$answer" = Y ]
}

have_user() { getent passwd "$DUSER" >/dev/null 2>&1; }
record() { # a line is written once: a second run after a stop that makes the same thing again does not name it twice
	[ -f "$RECORD" ] && grep -qxF -- "$*" "$RECORD" && return 0
	printf '%s\n' "$*" >> "$RECORD"
}
step() { # step <needed 0|1> <what> [already]
	if [ "$1" = 1 ]; then say "  - $2"; else say "  = ${3:-$2}: already there"; fi
}

# DOCKER-8-2 (D240): Cirak's parts. The pinned Bridge image builds them for its own release (it says which: `cirak version`), in a directory of ours that it may write, and the pin it prints is the one
# the template will carry. Every output of the image goes to a file and is read with bash's own `[[ =~ ]]`: nothing of it is ever pasted into a command. Both modes use these, the first install
# and `upgrade`; each is called before the system is changed, so a release that cannot be fetched or verified stops the script with the host as it was.
# FIX-3046 (P2-2, P2-3): a thing that a second run takes for done must be whole. The parts are done when BOTH programs are there (a directory with one is a stop in the middle); .env is put in place by one
# rename, so a stop never leaves an empty or half file that the second run keeps ("already there").
parts_complete() { [ -x "$1/bin/cirak-ws-run" ] && [ -x "$1/bin/cirak-ws-agent" ]; }
put_env() { # put_env <file with the whole new content>: .env keeps its mode and owner, and is replaced in one step
	if [ -e "$DIR/.env" ]; then cp -p "$DIR/.env" "$DIR/.env.part"; else : > "$DIR/.env.part"; fi
	cat "$1" > "$DIR/.env.part"
	mv -f "$DIR/.env.part" "$DIR/.env"
}
PIN=""
read_pin() { # read_pin <file>: the last line that is exactly a sha256 pin
	local line
	PIN=""
	while read -r line || [ -n "$line" ]; do
		if [[ $line =~ ^sha256:[0-9a-f]{64}$ ]]; then PIN="$line"; fi
	done < "$1"
}
read_installed_pin() { # read_installed_pin <dir>: the pin of a parts directory that is there, read by the image
	docker run --rm -v "$1:$1:ro" "$IMAGE" workspace apps pin "$1" > "$tmp/pin.out"
	read_pin "$tmp/pin.out"
	[ -n "$PIN" ] || die "the pin of $1 could not be read: look at what is in it"
}
image_tag() { # image_tag: the release tag the image says it is (TAG), or the script stops; --parts-release names the release by hand (an image built from source says none)
	if [ -n "$PARTSREL" ]; then TAG="$PARTSREL"; return 0; fi
	docker run --rm "$IMAGE" version > "$tmp/version.out"
	TAG=""
	read -r _ TAG _ < "$tmp/version.out" || true
	[[ $TAG =~ ^v[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z.]+)?$ ]] || die "the image says its version is not a release tag ($TAG): the parts cannot be fetched for it. Name the release (--parts-release v...) or build them yourself (cirak workspace apps build --without-claude --out DIR ...) and run this again"
}
# TRIAL-FIX-7 (#3143): Cirak never pulls an image (by design), and nothing else brought the workspace image and the egress proxy's into the rootless daemon: the provider then said "the worker image is
# missing". So this script does it, as the daemon's own user, for exactly the two images it was given (each by its digest), and then asks the daemon for the user of each with the rule the Bridge
# has (a numeric non-root user: `^[1-9][0-9]*(:[1-9][0-9]*)?$`), so that a person is told here, in a plain sentence, what the Bridge would refuse later with one word. What is in the daemon already is not pulled again.
# D256 (TRIAL-FIX-8): Cirak in a container cannot read the rootless daemon's /proc/<pid>/uid_map (another PID namespace, a filter in between), so the person's statement of it goes into the configuration,
# and this script reads it where it can: on the host, from the running daemon's own process (the dockerd of $DUSER's daemon: the same namespace every container of it is made in). Every line is three
# decimal numbers (at most 340 lines, as the kernel allows) and one of them maps id 0 to the daemon's uid, or the script stops: the Bridge judges the same with its own rules and proves the map on the
# first workspace that starts. The map is put in .env as CIRAK_UID_MAP, its lines joined by `;`.
# uid_num: a plain decimal number as the kernel prints it (no sign, no leading zero) that fits 32 bits: what ParseUIDMap of the Bridge takes (TRIAL-FIX-10, P3-5 of #3152)
uid_num() { valid '^(0|[1-9][0-9]{0,9})$' "$1" && [ "$1" -le 4294967295 ]; }
read_uid_map() {
	local src="${CIRAK_FIRST_INSTALL_UIDMAP_FILE:-}" pid="" a b c extra n=0 zero=0 out=""
	if [ "${CIRAK_FIRST_INSTALL_TEST:-}" != 1 ]; then src=""; fi
	if [ -z "$src" ]; then
		pid="$(pgrep -u "$DUID" -x dockerd | head -n 1 || true)"
		valid '^[0-9]+$' "$pid" || die "the daemon's own process (dockerd of $DUSER) was not found: its user map (/proc/PID/uid_map) is what Cirak in a container cannot read, and it is the person's statement in the configuration. Is the daemon running (systemctl --user status docker, as $DUSER)?"
		src="/proc/$pid/uid_map"
	fi
	[ -r "$src" ] || die "$src cannot be read: the daemon's user map is what the configuration must state"
	while read -r a b c extra || [ -n "$a" ]; do
		[ -n "$a$b$c$extra" ] || continue
		n=$((n + 1))
		[ "$n" -le 340 ] && [ -z "$extra" ] && uid_num "$a" && uid_num "$b" && uid_num "$c" || die "$src is not a user map of lines with three decimal numbers"
		if [ "$a" = 0 ] && [ "$b" = "$DUID" ]; then zero=1; fi
		out="${out:+$out;}$a $b $c"
	done < "$src"
	[ "$n" -ge 1 ] && [ "$zero" = 1 ] || die "the user map in $src does not map id 0 to $DUSER's uid $DUID: it is not the map of $DUSER's daemon"
	UIDMAP="$out"
}
pull_images() { # pull_images <image>...
	local img u dk="unix://$SOCKDIR/docker.sock"
	for img in "$@"; do
		if as_user docker -H "$dk" image inspect "$img" > /dev/null 2>&1; then
			say "The image $img is in $DUSER's daemon already: it is not pulled again."
		else
			as_user docker -H "$dk" pull -q "$img" > /dev/null || die "the pull of $img into $DUSER's daemon failed: is the registry reachable from the daemon (a registry that is plain http needs --insecure-registry HOST:PORT when the daemon is made), and does it ask for a login (this script holds none)? Pull it yourself as $DUSER (sudo -u $DUSER docker -H $dk pull $img) and run this again"
		fi
		u="$(as_user docker -H "$dk" image inspect --format '{{.Config.User}}' "$img")"
		valid '^[1-9][0-9]*(:[1-9][0-9]*)?$' "$u" || die "the image $img is in $DUSER's daemon but would run as '${u:-no user}': Cirak starts only an image whose user is a number that is not 0 (USER 10001 in its Dockerfile). Nothing was started; build it with such a user"
	done
}
build_parts() { # build_parts <dir> <root> <record|norecord>: build for the image's tag into a new <dir> (the directory <root> is made when it is not there)
	local dest="$1" root="$2" rec="$3" built part
	image_tag
	if [ -n "$CLAUDEBIN" ]; then # TRIAL-FIX-6: the person's own copy goes into the parts (the build reads it from a read-only mount; the pin covers it)
		docker run --rm --user "$(id -u):$(id -g)" --cap-drop ALL --security-opt no-new-privileges --read-only --tmpfs /tmp -v "$tmp:/out" -v "$CLAUDEBIN:/in/claude:ro" "$IMAGE" workspace apps build --out /out/apps --claude /in/claude --from-release "$TAG" > "$tmp/build.out"
	else
		docker run --rm --user "$(id -u):$(id -g)" --cap-drop ALL --security-opt no-new-privileges --read-only --tmpfs /tmp -v "$tmp:/out" "$IMAGE" workspace apps build --out /out/apps --without-claude --from-release "$TAG" > "$tmp/build.out"
	fi
	read_pin "$tmp/build.out"
	[ -n "$PIN" ] || die "the build of the parts printed no pin: nothing was installed"
	built="$PIN"
	if [ ! -d "$root" ]; then
		sudo install -d -o 65532 -g 65532 -m 0755 "$root"
		if [ "$rec" = record ]; then record "tree $root"; fi
	fi
	# built beside its name (<dest>.part: not a name the Bridge knows as parts) and moved in one step: a stop never leaves a directory of the right name with one program in it
	[ ! -e "$dest" ] || die "$dest is there and is not complete (it lacks one of the two programs): this script does not change what it did not finish; remove it and run this again"
	part="$dest.part"
	sudo rm -rf -- "$part" # what an earlier stop left
	sudo install -d -o 65532 -g 65532 -m 0755 "$part" "$part/bin"
	sudo install -o 65532 -g 65532 -m 0755 "$tmp/apps/bin/cirak-ws-run" "$part/bin/cirak-ws-run"
	sudo install -o 65532 -g 65532 -m 0755 "$tmp/apps/bin/cirak-ws-agent" "$part/bin/cirak-ws-agent"
	if [ -n "$CLAUDEBIN" ]; then sudo install -o 65532 -g 65532 -m 0755 "$tmp/apps/bin/claude" "$part/bin/claude"; fi # owned by the Bridge's user, not group or other writable: what its single_user check demands
	read_installed_pin "$part"
	if [ "$PIN" != "$built" ]; then die "the parts in $part are not what was built (the pin there is $PIN, the build said $built): remove $part and run this again"; fi
	sudo mv -- "$part" "$dest"
	if [ "$rec" = record ]; then record "parts $dest"; fi
	read_installed_pin "$dest"
	if [ "$PIN" != "$built" ]; then die "the parts in $dest are not what was built (the pin there is $PIN, the build said $built): remove $dest and run this again"; fi
}

# TRIAL-FIX-10 (#3171): what the Bridge of this release asks of an installation that an EARLIER release made, given by the upgrade itself (or the Bridge would stop at its start: the state directory's list
# names the filter's user, and the daemon's user map is stated in the configuration). Every step is idempotent: the state directory's access list (the daemon's and the filter's search entries, the
# group empty), the filter's search entry on the workspace folders made before (<id> and <id>/claude), and the statement of the daemon's map in the configuration (container-init --set-uid-map) and in .env.
# UPDATA is the state tree named by .env; UIDMAP is read before anything is changed (read_uid_map). A dry run and a refusal never get here.
old_data() { # old_data: UPDATA from .env's CIRAK_DATA
	local line
	UPDATA=""
	while read -r line || [ -n "$line" ]; do
		if [[ $line =~ ^CIRAK_DATA=(/[A-Za-z0-9._/-]+)$ ]]; then UPDATA="${BASH_REMATCH[1]}"; fi
	done < "$DIR/.env"
	[ -n "$UPDATA" ] || die "$DIR/.env names no CIRAK_DATA: this is not the .env of a first install"
	clean_path CIRAK_DATA "$UPDATA"
}
mend_older() {
	local w
	STEP="the state tree's access list (the filter's search entry)"
	sudo setfacl -m "u:$DUID:x,u:$FILTERUID:x,g::---" "$UPDATA"
	STEP="the filter's search entry on the workspace folders made before"
	while read -r w; do
		valid '^ws_[a-z2-7]{26}$' "$w" || continue
		sudo setfacl -m "u:$FILTERUID:x" "$UPDATA/$w"
		if sudo test -e "$UPDATA/$w/claude"; then sudo setfacl -m "u:$FILTERUID:x" "$UPDATA/$w/claude"; fi
	done < <(sudo find "$UPDATA" -mindepth 1 -maxdepth 1 -type d -name 'ws_*' -printf '%f\n')
	STEP="the daemon's user map in the configuration (container-init --set-uid-map)"
	docker compose -f compose.filtered.yaml -f compose.workspaces.yaml run --rm --no-deps cirak-init container-init --config /etc/cirak/config.json --set-uid-map "$UIDMAP"
}
if [ "$CMD" = undo ]; then
	[ -f "$RECORD" ] || die "nothing to undo: $RECORD does not exist (this script has made nothing here)"
	# FIX-DOCKER6 (R-DOCKER6-D P2-2): the record is a file in a directory, so it is trusted for nothing. Every line must be EXACTLY a kind and a path this script writes (its own fixed paths, the
	# directory and the tree it was told, the user it was told) with no other field; one line that is not refuses the whole record, before the question and before anything is removed.
	while read -r kind value extra || [ -n "$kind" ]; do
		case "$kind" in
		aptkey | aptsource | delegate) valid '^[0-9a-f]{64}$' "$extra" || die "refused: $RECORD has a $kind line without the sum of what was written; nothing was changed" ;;
		*) [ -z "$extra" ] || die "refused: $RECORD has a line with more than a kind and a path; nothing was changed" ;;
		esac
		case "$kind $value" in
		"file $DIR/.env" | "file $DIR/workspaces.json" | "tmpfiles $TMPFILES" | "apparmor $PROFILE" | "tree $DATA" | "tree $APPSROOT" | "parts $APPS" | "user $DUSER" | "aptkey $APTKEY" | "aptsource $APTSRC" | "delegate $DELEGATE") ;;
		*) die "refused: $RECORD names something this script does not write ($kind $value); it is not trusted and nothing was changed" ;;
		esac
		kind="" value="" extra=""
	done < "$RECORD"
	say "This removes ONLY what this script wrote down that it made:"
	sed 's/^/  /' "$RECORD"
	say "Packages are not removed, nor anything that was there before. A tree is removed only if it is empty."
	say "The images this script pulled into $DUSER's daemon (the workspace image and the egress proxy's) are not removed by it: they go with the user's home when the user is removed below, and stay when $DUSER was there before (remove them yourself: docker image rm as $DUSER)."
	if grep -q '^user ' "$RECORD"; then
		say "Removing the user runs userdel -r: it removes the home of the user $DUSER, with every workspace image and volume of its rootless daemon (they are not copied anywhere)."
	fi
	ask || { say "Nothing was changed."; exit 1; }
	while read -r kind value sum; do
		case "$kind" in
		file) rm -f -- "$value" 2>/dev/null || sudo rm -f -- "$value" ;;
		tmpfiles | apparmor) sudo rm -f -- "$value" ;;
		aptkey | aptsource | delegate) # only a file that is still what this script wrote: a file the person put there since is theirs
			if [ ! -e "$value" ]; then continue; fi
			have=""
			read -r have _ < <(sha256sum -- "$value") || have=""
			if [ "$have" = "$sum" ]; then sudo rm -f -- "$value"; else say "  left $value: it is not what this script wrote"; fi
			if [ "$kind" = delegate ]; then sudo rmdir -- "$DELEGATE_DIR" 2>/dev/null || true; sudo systemctl daemon-reload || true; fi ;;
		tree) sudo rmdir -- "$value" 2>/dev/null || say "  left $value: it is not empty" ;;
		parts) # only the two programs this script put there and the two directories, if they are then empty
			sudo rm -f -- "$value/bin/cirak-ws-run" "$value/bin/cirak-ws-agent" "$value/bin/claude"
			sudo rmdir -- "$value/bin" "$value" 2>/dev/null || say "  left $value: it holds something this script did not put there" ;;
		user)
			sudo loginctl disable-linger "$value" || true
			if uid="$(id -u "$value" 2>/dev/null)"; then sudo systemctl stop "user@$uid.service" || true; fi
			sudo userdel -r "$value" || say "  left the user $value"
			;;
		esac
	done < "$RECORD"
	rm -f -- "$RECORD"
	say "Done."
	exit 0
fi


if [ "$CMD" = upgrade ]; then
	# DOCKER-8-2 (D240): an upgrade of the image brings the parts of ITS release. The parts change with every release and a container binds them by path (ADR-038 A15), so they are built into a NEW
	# directory next to the old one (`apps-<release>`, the name the Bridge knows as the parts of a release); the template's pin, .env and the configuration's workspace.apps_dir follow, and the stack is
	# started again. The old parts directory, the old files (`*.before-upgrade`) and every workspace stay; nothing is removed. Like the first install it builds BEFORE it changes anything.
	[ -n "$IMAGE" ] || die "give --image: the new Bridge image, pinned by digest"
	valid "$image_re" "$IMAGE" || die "--image must be pinned by digest: NAME@sha256:<64 hex>, the name of lower-case letters, digits and . _ : / - (it starts with a letter or digit)"
	for f in compose.filtered.yaml compose.workspaces.yaml .env workspaces.json; do
		[ -f "$DIR/$f" ] || die "$f is not in $DIR: this is the directory of the first install (use --dir)"
	done
	OLDIMAGE="" OLDAPPS=""
	while read -r line || [ -n "$line" ]; do
		if [[ $line =~ ^CIRAK_IMAGE=(.+)$ ]]; then OLDIMAGE="${BASH_REMATCH[1]}"; fi
		if [[ $line =~ ^CIRAK_APPS=(.+)$ ]]; then OLDAPPS="${BASH_REMATCH[1]}"; fi
	done < "$DIR/.env"
	valid "$image_re" "$OLDIMAGE" || die ".env has no CIRAK_IMAGE pinned by digest: this is not the .env of a first install"
	[ -n "$OLDAPPS" ] || die ".env has no CIRAK_APPS: the first install of this version brings the parts (run the first install again, or build them and name them there)"
	clean_path CIRAK_APPS "$OLDAPPS"
	valid '^apps(-[A-Za-z0-9][A-Za-z0-9._-]{0,40})?$' "${OLDAPPS##*/}" || die "CIRAK_APPS in .env is not named apps or apps-<release>: the Bridge knows the parts of a release by that name"
	# FIX-3046 (P2-1): .env is written BEFORE the configuration and the stack follow (the init container runs the NEW image, which .env names), so a stop after it leaves .env on the new image. The
	# upgrade writes a marker just before .env, takes it away after the stack is started, and a second run that finds the marker for THIS image and the parts .env names finishes the two steps left.
	MARK="$DIR/.first-install-upgrading"
	if [ "$OLDIMAGE" = "$IMAGE" ]; then
		[ -f "$MARK" ] || { say "Already on this image: nothing to do."; exit 0; }
		mark_image="" mark_apps=""
		while read -r mk mv_ extra || [ -n "$mk" ]; do
			[ -z "$extra" ] || die "refused: $MARK has a line with more than a word and a value"
			case "$mk" in
			image) valid "$image_re" "$mv_" && mark_image="$mv_" ;;
			apps) valid '^/[A-Za-z0-9._/-]+$' "$mv_" && mark_apps="$mv_" ;;
			esac
			mk="" mv_="" extra=""
		done < "$MARK"
		if [ "$mark_image" != "$IMAGE" ] || [ "$mark_apps" != "$OLDAPPS" ]; then die "$MARK is not of this upgrade (it names $mark_image and $mark_apps; .env names $OLDIMAGE and $OLDAPPS): look at it, remove it if it is a leftover, and run this again"; fi
		parts_complete "$OLDAPPS" || die "$OLDAPPS is not complete: this script does not change what it did not finish; look at it"
		say "A stopped upgrade to $IMAGE is finished (the files are changed already):"
		say "  - set workspace.apps_dir in the configuration to $OLDAPPS (container-init --set-apps-dir, in the config volume)"
		say "  - give what this release's Bridge asks of an older installation (the filter's search entry on the state tree and the workspace folders, the daemon's user map in the configuration)"
		say "  - run: docker compose -f compose.filtered.yaml -f compose.workspaces.yaml up -d"
		have_user || die "$DUSER is not a user of this host: this is not a host a first install of this script made"
		DUID="$(id -u "$DUSER")"
		DGID="$(id -g "$DUSER")"
		DHOME="$(getent passwd "$DUSER" | cut -d: -f6)"
		old_data
		UIDMAP=""
		read_uid_map
		if [ "$DRY" = 1 ]; then say "Nothing was changed (dry run)."; exit 0; fi
		ask || { say "Nothing was changed."; exit 1; }
		tmp="$(mktemp -d)"
		trap 'finish $?' EXIT
		cd "$DIR"
		STEP="workspace.apps_dir in the configuration (container-init --set-apps-dir)"
		docker compose -f compose.filtered.yaml -f compose.workspaces.yaml run --rm --no-deps cirak-init container-init --config /etc/cirak/config.json --set-apps-dir "$OLDAPPS"
		mend_older
		STEP="starting the stack (docker compose up -d)"
		docker compose -f compose.filtered.yaml -f compose.workspaces.yaml up -d
		STEP=""
		rm -f "$MARK"
		say "Moved to $IMAGE. The parts are $OLDAPPS."
		exit 0
	fi
	OLDROOT="${OLDAPPS%/*}"
	tpl="$(sudo cat "$DIR/workspaces.json")" # the Bridge's own file: 0600, owned by 65532
	OLDPIN=""
	while [[ $tpl =~ \"volume\":\"(sha256:[0-9a-f]{64})\"(.*)$ ]]; do
		if [ -n "$OLDPIN" ] && [ "${BASH_REMATCH[1]}" != "$OLDPIN" ]; then die "workspaces.json names more than one parts pin: change them by hand"; fi
		OLDPIN="${BASH_REMATCH[1]}"
		tpl="${BASH_REMATCH[2]}"
	done
	[ -n "$OLDPIN" ] || die "workspaces.json names no parts pin (apps.volume): this is not the templates file of a first install with parts"
	tmp="$(mktemp -d)"
	trap 'finish $?' EXIT
	# the tag of the new image is asked first: a version that is no release stops here, before the plan
	image_tag
	have_user || die "$DUSER is not a user of this host: this is not a host a first install of this script made"
	DUID="$(id -u "$DUSER")"
	DGID="$(id -g "$DUSER")"
	DHOME="$(getent passwd "$DUSER" | cut -d: -f6)"
	old_data
	STEP="the daemon's user map (its dockerd's /proc/PID/uid_map)"
	UIDMAP=""
	read_uid_map # before anything is changed: a daemon that is not there stops the upgrade with the host as it was
	STEP=""
	NEWAPPS="$OLDROOT/apps-$TAG"
	valid '^/[A-Za-z0-9._/-]+$' "$NEWAPPS" || die "the parts directory for $TAG would be $NEWAPPS: not a clean path"
	if [ "$NEWAPPS" = "$OLDAPPS" ]; then die "the new image is the release the parts already are for ($TAG): $OLDAPPS is that directory; change CIRAK_IMAGE by hand or use the first install"; fi
	NEED_BUILD=0
	parts_complete "$NEWAPPS" || NEED_BUILD=1
	if [ -f "$OLDAPPS/bin/claude" ] && [ ! -L "$OLDAPPS/bin/claude" ]; then CLAUDEBIN="$OLDAPPS/bin/claude"; fi # TRIAL-FIX-6: the person's own copy travels with the parts; the pin in the configuration stays
	if [ "$NEED_BUILD" = 1 ] && [ -e "$NEWAPPS" ]; then die "$NEWAPPS is there and is not complete (it lacks one of the two programs): this script does not change what it did not finish; remove it and run this again"; fi
	say "What this script will do (in $DIR) to move to $IMAGE ($TAG):"
	step "$NEED_BUILD" "build Cirak's parts for $TAG into $NEWAPPS (the pinned new image runs \`cirak workspace apps build\`: it verifies the release signature first; $(if [ -n "$CLAUDEBIN" ]; then echo "your own copy of Claude Code, $CLAUDEBIN, goes into them unchanged"; else echo "Claude Code is NOT in them"; fi))" "the parts directory $NEWAPPS"
	say "  - put the pin of those parts into $DIR/workspaces.json (a copy of the file as it is: workspaces.json.before-upgrade)"
	say "  - set CIRAK_IMAGE and CIRAK_APPS in $DIR/.env (a copy: .env.before-upgrade)"
	say "  - set workspace.apps_dir in the configuration to $NEWAPPS (container-init --set-apps-dir, in the config volume)"
	say "  - run: docker compose -f compose.filtered.yaml -f compose.workspaces.yaml up -d"
	say "  - give what this release's Bridge asks of an older installation: the filter's search entry on $UPDATA (setfacl: the daemon's entry and the filter's, the group empty) and on the workspace folders made before, and the daemon's user map stated in the configuration (container-init --set-uid-map) and in .env. Each is the same line again if it is already there"
	say "  - look, as $DUSER, whether the images the workspaces are made from (the template's and the egress proxy's, as $DIR/workspaces.json and .env name them) are in its daemon, and pull the ones that are not"
	say "Nothing is removed: the old parts $OLDAPPS stay, and so do the workspaces (a workspace of the old release is brought forward by the Bridge, ADR-038 A15)."
	if [ "$DRY" = 1 ]; then say "Nothing was changed (dry run)."; exit 0; fi
	ask || { say "Nothing was changed."; exit 1; }
	IMAGE_NEW="$IMAGE"
	# TRIAL-FIX-7 (#3143): the images the workspaces are made from (workspaces.json, .env) are looked at in the daemon again and pulled when they are not there (a pruned daemon): the new Bridge image is not one of them
	STEP="the images of the workspaces in $DUSER's daemon"
	UPIMGS=()
	tpl_img="$(sudo cat "$DIR/workspaces.json")"
	while [[ $tpl_img =~ \"image\"[[:space:]]*:[[:space:]]*\"([^\"]+)\"(.*)$ ]]; do
		one="${BASH_REMATCH[1]}" tpl_img="${BASH_REMATCH[2]}" # valid() is a [[ =~ ]] too and would replace BASH_REMATCH
		if valid "$image_re" "$one"; then UPIMGS+=("$one"); fi
	done
	while read -r line || [ -n "$line" ]; do
		if [[ $line =~ ^CIRAK_EGRESS_PROXY_IMAGE=(.+)$ ]]; then
			one="${BASH_REMATCH[1]}"
			if valid "$image_re" "$one"; then UPIMGS+=("$one"); fi
		fi
	done < "$DIR/.env"
	if [ "${#UPIMGS[@]}" -gt 0 ]; then pull_images "${UPIMGS[@]}"; fi
	STEP="the parts of $TAG in $NEWAPPS"
	if [ "$NEED_BUILD" = 1 ]; then
		build_parts "$NEWAPPS" "$OLDROOT" norecord
	else
		read_installed_pin "$NEWAPPS"
	fi
	NEWPIN="$PIN"
	# every value is known and checked: now the changes, files first (each with a copy of what it was), then the configuration, then the stack
	STEP="the copies and the new pin in $DIR/workspaces.json"
	# a copy of the file as it was; a second run after a stop finds the new pin there already and keeps the copy the first run made
	if [ "$OLDPIN" != "$NEWPIN" ] || [ ! -e "$DIR/workspaces.json.before-upgrade" ]; then sudo cp -p "$DIR/workspaces.json" "$DIR/workspaces.json.before-upgrade"; fi
	cp -p "$DIR/.env" "$DIR/.env.before-upgrade"
	tpl_all="$(sudo cat "$DIR/workspaces.json")" # the Bridge's own file: 0600, owned by 65532
	printf '%s\n' "${tpl_all//$OLDPIN/$NEWPIN}" > "$tmp/workspaces.json"
	sudo install -o 65532 -g 65532 -m 0600 "$tmp/workspaces.json" "$DIR/workspaces.json"
	STEP="CIRAK_IMAGE and CIRAK_APPS in $DIR/.env"
	# an .env of an earlier release has no line for the daemon map: it is added (TRIAL-FIX-10)
	FI_CIRAK_IMAGE="$IMAGE_NEW" FI_CIRAK_APPS="$NEWAPPS" FI_CIRAK_UID_MAP="$UIDMAP" awk '
		BEGIN { n = split("CIRAK_IMAGE CIRAK_APPS CIRAK_UID_MAP", set, " "); seen = 0 }
		{
			out = $0
			for (i = 1; i <= n; i++) {
				if (index($0, set[i] "=") == 1 || (set[i] == "CIRAK_UID_MAP" && index($0, "# CIRAK_UID_MAP=") == 1)) { out = set[i] "=" ENVIRON["FI_" set[i]]; if (set[i] == "CIRAK_UID_MAP") seen = 1 }
			}
			print out
		}
		END { if (!seen) print "CIRAK_UID_MAP=" ENVIRON["FI_CIRAK_UID_MAP"] }' "$DIR/.env" > "$tmp/env"
	printf 'image %s\napps %s\n' "$IMAGE_NEW" "$NEWAPPS" > "$tmp/mark"
	cp "$tmp/mark" "$MARK.part"
	mv -f "$MARK.part" "$MARK" # the marker first: from here on a stop leaves .env on the new image and a second run finishes
	put_env "$tmp/env"
	cd "$DIR"
	STEP="workspace.apps_dir in the configuration (container-init --set-apps-dir)"
	docker compose -f compose.filtered.yaml -f compose.workspaces.yaml run --rm --no-deps cirak-init container-init --config /etc/cirak/config.json --set-apps-dir "$NEWAPPS"
	mend_older
	STEP="starting the stack (docker compose up -d)"
	docker compose -f compose.filtered.yaml -f compose.workspaces.yaml up -d
	STEP=""
	rm -f "$MARK"
	say "Moved to $IMAGE ($TAG). The new parts are $NEWAPPS (pin $NEWPIN); the old ones are $OLDAPPS and stay."
	say "To go back: put the old values (.env.before-upgrade, workspaces.json.before-upgrade) back, run container-init --set-apps-dir $OLDAPPS in the same way, and start the stack again."
	exit 0
fi

# ---- the values and the checks, before anything is changed
[ -n "$IMAGE" ] && [ -n "$WSIMAGE" ] && [ -n "$ORGS" ] && [ -n "$NAME" ] || die "give --image, --workspace-image, --egress-proxy-image, --orgs and --name (see the top of this script)"
[ -n "$EGRESS" ] || die "give --egress-proxy-image NAME@sha256:<64 hex>: every workspace reaches its model's API only through an egress proxy (it allows api.anthropic.com and platform.claude.com and nothing else), and Cirak does not start a workspace without one. The image is the repository's own deploy/cirak-egress-proxy: build it once (docker build -f deploy/cirak-egress-proxy/Containerfile --build-arg GO_IMAGE=<golang image>@sha256:<64 hex> -t cirak-egress-proxy .), push it to a registry and name it by the digest the push prints (docs/runbooks/ADR-038-W7-live-check.md, section 2.1b)"
valid "$image_re" "$IMAGE" || die "--image must be pinned by digest: NAME@sha256:<64 hex>, the name of lower-case letters, digits and . _ : / - (it starts with a letter or digit)"
valid "$image_re" "$EGRESS" || die "--egress-proxy-image must be pinned by digest: NAME@sha256:<64 hex>, the name of lower-case letters, digits and . _ : / - (it starts with a letter or digit)"
valid "$image_re" "$WSIMAGE" || die "--workspace-image must be pinned by digest: NAME@sha256:<64 hex>, the name of lower-case letters, digits and . _ : / - (it starts with a letter or digit)"
valid '^[a-z0-9][a-z0-9-]*(,[a-z0-9][a-z0-9-]*)*$' "$ORGS" || die "--orgs must be lower-case GitHub names, comma separated"
valid '^[A-Za-z0-9][A-Za-z0-9-]{0,38}$' "$NAME" || die "--name must be letters, digits and hyphens (at most 39)"
for f in compose.filtered.yaml compose.workspaces.yaml .env.example; do
	[ -f "$DIR/$f" ] || die "$f is not in $DIR: download it from the repository's deploy/cirak-container first (the README says how)"
done
if [ -z "$OSID" ] && [ -r /etc/os-release ]; then OSID="$(. /etc/os-release; echo "${ID:-}:${VERSION_ID:-}")"; fi
case "$OSID" in
ubuntu:* | debian:*) ;;
*) die "this script knows Debian and Ubuntu only ($OSID). The packages it installs are docker-ce-rootless-extras, uidmap, dbus-user-session, slirp4netns and acl: install them yourself, and read the head of deploy/cirak-container/compose.workspaces.yaml for the rest" ;;
esac
dv="$(docker version --format '{{.Server.Version}}' 2>/dev/null || true)"
[ -n "$dv" ] || die "docker is not running or you may not use it (is your user in the docker group?)"
[ "${dv%%.*}" -ge 26 ] 2>/dev/null || die "Docker Engine 26 or later is needed (this is $dv)"
docker compose version >/dev/null 2>&1 || die "docker compose is needed"

# ---- what is already there
NEED_DELEGATE=0 NEED_PKG=0 NEED_USER=0 NEED_PROFILE=0 NEED_LINGER=0 NEED_TMPFILES=0 NEED_DAEMON=0 NEED_TREE=0 NEED_TPL=0 NEED_ENV=0 NEED_APPS=0
# TRIAL-FIX-1 (#3042): the question is the STATUS of each package, `install ok installed`. dpkg-query answers 0 for a package it only knows (`unknown ok not-installed`, `deinstall ok config-files`),
# so its exit code says nothing; only the first line of its answer for one package is read (a package of two architectures answers with two).
pkg_installed() { # pkg_installed <package>: EVERY line of the answer (a package of two architectures answers twice) is an installed state; a package held back by the person is installed
	local st="" line="" n=0
	st="$(dpkg-query -W -f='${Status}\n' "$1" 2>/dev/null)" || return 1
	while IFS= read -r line; do
		[ -n "$line" ] || continue
		case "$line" in
		"install ok installed" | "hold ok installed") n=$((n + 1)) ;;
		*) return 1 ;;
		esac
	done <<< "$st"
	[ "$n" -gt 0 ]
}
# TRIAL-FIX-2 (#3073): everything below only LOOKS (apt-cache, apt-get -s, command -v): nothing is changed and nothing is downloaded before the plan is shown and answered.
PKGS="docker-ce-rootless-extras uidmap dbus-user-session slirp4netns acl"
# FIX-3074 (P2-1): a tool is "there by another way" only when it is in one of a CLOSED list of absolute system directories (TOOLDIRS and the distribution's own directory), and the file it resolves
# to and the directory that file is in belong to root and are not writable by the group or by others. The caller's PATH is never trusted (a person's ~/bin, a world-writable directory, a relative
# entry are not "there"), the tool is resolved ONCE, and it is run by that full name. (The AppArmor profile of Ubuntu 24.04 is for /usr/bin/rootlesskit only: a rootlesskit elsewhere gets no profile.)
dir_ok() { # dir_ok <path>: owned by TOOLOWNER (root) and not writable by the group or by others
	local u="" m=""
	read -r u m < <(stat -c '%u %A' -- "$1" 2>/dev/null) || return 1
	[ "$u" = "$TOOLOWNER" ] || return 1
	[[ $m =~ ^.{5}-.{2}-.$ ]] # no write bit for the group (6th character) or for others (9th)
}
trusted_file() { # trusted_file <path>: sets TOOLREAL to the file it resolves to; the file and EVERY directory above it (up to / or TOOLROOT) must be root's and not writable by others
	local real="" d=""
	real="$(readlink -f -- "$1" 2>/dev/null)" || return 1
	[ -f "$real" ] && [ -x "$real" ] || return 1
	dir_ok "$real" || return 1
	d="${real%/*}"
	while :; do
		[ -n "$d" ] || d=/
		[ "$d" = "$TOOLROOT" ] && break
		dir_ok "$d" || return 1
		[ "$d" = / ] && break
		d="${d%/*}"
	done
	TOOLREAL="$real"
}
find_tool() { # find_tool <program>: sets TOOLREAL (the file) and TOOLDIR (its directory)
	local d=""
	for d in $TOOLDIRS $CONTRIB; do
		if [ -e "$d/$1" ] && trusted_file "$d/$1"; then TOOLDIR="${TOOLREAL%/*}"; return 0; fi
	done
	return 1
}
path_tool() { # path_tool <program>: where the caller's PATH has it (an entry that is empty or relative is the current directory), "" when it does not
	local d="" IFS=:
	for d in $PATH; do
		if [ -x "${d:-.}/$1" ]; then printf '%s\n' "${d:-.}/$1"; return 0; fi
	done
	return 1
}
SETUPTOOL="dockerd-rootless-setuptool.sh" TOOLPATH="" TOOLDIR="" TOOLREAL="" setupdir=""
TOOLS_THERE=0 TOOLS_REFUSED=""
if find_tool dockerd-rootless-setuptool.sh; then
	setupdir="$TOOLDIR" SETUPREAL="$TOOLREAL"
	if find_tool dockerd-rootless.sh; then
		rootlessdir="$TOOLDIR"
		if find_tool rootlesskit; then
			TOOLS_THERE=1
			SETUPTOOL="$SETUPREAL" # run by the full name it was resolved to, with a PATH made of the directories of the three tools and the system's
			TOOLPATH="PATH=$setupdir:$rootlessdir:$TOOLDIR:/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin"
		fi
	fi
fi
if [ "$TOOLS_THERE" = 0 ]; then # a tool that is on the PATH but not trusted is said, not used
	for t in dockerd-rootless-setuptool.sh dockerd-rootless.sh rootlesskit; do
		if ! find_tool "$t" && where="$(path_tool "$t")"; then TOOLS_REFUSED="$TOOLS_REFUSED $where"; fi
	done
fi
INSTALL_LIST="$PKGS"
if [ "$TOOLS_THERE" = 1 ]; then INSTALL_LIST="uidmap dbus-user-session slirp4netns acl"; fi # the tool is there by another way: its package is not needed
MISSING=""
for pkg in $INSTALL_LIST; do
	pkg_installed "$pkg" || MISSING="$MISSING $pkg"
done
if [ -n "$MISSING" ]; then NEED_PKG=1; fi
# FIX-3080 (TRIAL-FIX-3): where docker-ce is installed, the rootless extras are asked for in EXACTLY its version (docker-ce-rootless-extras=<version>), in the simulation and in the installation: the newest
# extras would bring the newest Docker with them and replace the one that is there (a server that has run for some months is like that). No docker-ce, no version asked for.
DOCKER_VER=""
if pkg_installed docker-ce; then
	DOCKER_VER="$(dpkg-query -W -f='${Version}' docker-ce 2>/dev/null)" || DOCKER_VER=""
	valid '^[A-Za-z0-9.+~:_-]+$' "$DOCKER_VER" || DOCKER_VER=""
fi
INSTALL_ARGS="$INSTALL_LIST"
APT_FLAGS="--no-remove --no-upgrade" # the installation itself refuses a removal and an upgrade of anything that is there (as far as apt offers it); the simulation is asked with the same
PINNED=0
if [ -n "$DOCKER_VER" ] && [[ " $MISSING " == *" docker-ce-rootless-extras "* ]]; then # extras that are there in another version are left as they are
	INSTALL_ARGS="${INSTALL_LIST/docker-ce-rootless-extras/docker-ce-rootless-extras=$DOCKER_VER}"
	PINNED=1
fi
DID="${OSID%%:*}" # ubuntu or debian
apt_candidate() { # apt_candidate <package>: apt has a version to install (`Candidate:` is not `(none)`), on the lists as they are
	local out=""
	out="$(apt-cache policy "$1" 2>/dev/null)" || return 1
	[[ $out =~ Candidate:\ ([^[:space:]]+) ]] && [ "${BASH_REMATCH[1]}" != "(none)" ]
}
stop_nochange() { # stop_nochange <text>: the reason, and that nothing was changed; a stop here is before anything is downloaded, written or run with sudo
	echo "first-install: $*" >&2
	echo "first-install: Nothing was changed." >&2
	exit 1
}
version_there() { # version_there <package> <version>: apt's policy lists that version (a word of its table)
	local out="" line="" w=""
	out="$(apt-cache policy "$1" 2>/dev/null)" || return 1
	while IFS= read -r line; do
		for w in $line; do [ "$w" = "$2" ] && return 0; done
	done <<< "$out"
	return 1
}
check_extras_version() { # check_extras_version <before|after>: docker-ce is there, and apt has the extras in exactly its version, or the script stops with what to do
	local where="Nothing was changed." cand=""
	[ "$PINNED" = 1 ] || return 0
	[ "$1" = after ] && where="Docker's apt source was added already (it is in $RECORD): bash first-install.sh undo removes it."
	[ "$1" = last ] && where="No package was installed by this script (what it made before is in $RECORD): bash first-install.sh undo removes it."
	version_there docker-ce-rootless-extras "$DOCKER_VER" && return 0
	apt_candidate docker-ce-rootless-extras && cand="${BASH_REMATCH[1]}"
	echo "first-install: docker-ce $DOCKER_VER is installed on this host, and apt has no docker-ce-rootless-extras in that version (the newest it has is ${cand:-not known}): the rootless extras must be the version of the Docker that is there, and this script does not replace that Docker. Bring Docker up to date by hand (read what apt would do first: sudo apt-get install --dry-run docker-ce docker-ce-cli containerd.io), then run this again. $where" >&2
	exit 1
}
# TRIAL-FIX-5 (#3113): the console is published on 127.0.0.1:$CIRAK_CONSOLE_PORT (443 by default) and its gate takes a Host with NO port: https://localhost is the address that works. The port is read from the
# .env there is, else from .env.example (the script's own copy of it); a port that something listens on already stops the script before it changes anything, and another port than 443 is said in the plan.
CPORT=443
for cf in "$DIR/.env" "$DIR/.env.example"; do
	if [ -r "$cf" ]; then
		while IFS= read -r line || [ -n "$line" ]; do
			if [[ $line =~ ^CIRAK_CONSOLE_PORT=([0-9]{1,5})[[:space:]]*$ ]]; then CPORT="${BASH_REMATCH[1]}"; fi
		done < "$cf"
		break
	fi
done
[ -z "$CONSOLEPORT" ] || CPORT="$CONSOLEPORT" # the flag wins over .env and .env.example
valid '^[0-9]{1,5}$' "$CPORT" && [ "$CPORT" -ge 1 ] && [ "$CPORT" -le 65535 ] || die "CIRAK_CONSOLE_PORT must be a port number"
if [ "$CPORT" = 443 ]; then CONSOLE_URL="https://localhost"; else CONSOLE_URL="https://localhost:$CPORT (refused by the console's gate, which takes a Host with no port, unless a proxy of yours in front sends Host: localhost)"; fi
if [ ! -e "$DIR/.env" ]; then # no .env yet: nothing of this script's runs on that port, a listener there is somebody else's
	if (exec 3<>"/dev/tcp/127.0.0.1/$CPORT") 2>/dev/null; then
		stop_nochange "something listens on 127.0.0.1:$CPORT already (a proxy of yours?), which is where the console is published (CIRAK_CONSOLE_PORT): its gate takes a Host with no port, so the address that works is https://localhost on 443. Free the port, or publish the console on another one behind a proxy of yours that sends Host: localhost (set CIRAK_CONSOLE_PORT in $DIR/.env before this runs), then run this again."
	fi
fi
# TRIAL-FIX-4 (#3106): /etc/environment is read by PAM for EVERY user, the daemon's too. GitHub's runner image puts its own XDG_RUNTIME_DIR and XDG_CONFIG_HOME there, so the daemon's user would look for its
# files in another user's home. The script does not edit that file: it says which lines, before it changes anything.
if [ -r "$ENVFILE" ]; then
	xdglines=""
	while IFS= read -r line || [ -n "$line" ]; do
		if [[ $line =~ ^[[:space:]]*(export[[:space:]]+)?(XDG_(RUNTIME_DIR|CONFIG_HOME|DATA_HOME|STATE_HOME|CACHE_HOME))= ]]; then xdglines="$xdglines ${BASH_REMATCH[2]}"; fi
	done < "$ENVFILE"
	[ -z "$xdglines" ] || stop_nochange "$ENVFILE sets$xdglines for EVERY user (GitHub's runner image does; PAM reads that file for $DUSER too), so the rootless daemon's user would look for its files in another user's home. Remove those lines from $ENVFILE (sudo sed -i -E '/^(export )?XDG_(RUNTIME_DIR|CONFIG_HOME|DATA_HOME|STATE_HOME|CACHE_HOME)=/d' $ENVFILE), log in again or start a new session, and run this again."
fi
NEED_SRC=0
if [ "$NEED_PKG" = 1 ]; then
	NOCAND=""
	for pkg in $MISSING; do apt_candidate "$pkg" || NOCAND="$NOCAND $pkg"; done
	for pkg in $NOCAND; do
		[ "$pkg" = docker-ce-rootless-extras ] || stop_nochange "apt has no installation candidate for $pkg on this host: its lists may be old or lack the component that has it (run: sudo apt-get update, and on Ubuntu check that universe is enabled), then run this again."
	done
	if [ -n "$NOCAND" ]; then
		if [ "$ADDSRC" != 1 ]; then
			stop_nochange "docker-ce-rootless-extras has no installation candidate on this host: apt does not know it (Docker's own apt source is not set up here, or its lists are old: run sudo apt-get update and this again). Three ways on:
  1. run this script again with --add-docker-apt-source: it adds Docker's official apt source (the key and one file, the way https://docs.docker.com/engine/install/$DID/ describes it; the plan names both, and undo removes them);
  2. add Docker's apt source yourself (https://docs.docker.com/engine/install/$DID/) and run this again;
  3. use your distribution's own Docker: where it carries the rootless tools (dockerd-rootless-setuptool.sh, dockerd-rootless.sh and rootlesskit, for example under $CONTRIB), this script finds them and needs no package for them."
		fi
		NEED_SRC=1
		command -v curl >/dev/null 2>&1 || stop_nochange "--add-docker-apt-source needs curl to fetch Docker's key (sudo apt-get install curl), or add the source yourself: https://docs.docker.com/engine/install/$DID/"
		CODENAME="$FORCED_CODENAME"
		if [ -z "$CODENAME" ] && [ -r "$OSRELEASE" ]; then CODENAME="$(. "$OSRELEASE"; echo "${UBUNTU_CODENAME:-${VERSION_CODENAME:-}}")"; fi
		valid '^[a-z]+$' "$CODENAME" || stop_nochange "the release name of this host is not known (/etc/os-release has no VERSION_CODENAME): add Docker's apt source yourself: https://docs.docker.com/engine/install/$DID/"
		DARCH="$(dpkg --print-architecture 2>/dev/null || true)"
		valid '^[a-z0-9-]+$' "$DARCH" || stop_nochange "dpkg does not say the architecture of this host"
		# FIX-3074 (P3-2): any file that names Docker's repository, whatever its name: a second source for it with another Signed-By makes apt refuse both
		for f in "$APTDIR/sources.list" "$APTDIR"/sources.list.d/*; do
			if [ -f "$f" ] && grep -qs 'download\.docker\.com' -- "$f"; then stop_nochange "a Docker source is there already ($f) and apt still has no candidate: its lists may be old (run sudo apt-get update and this again); this script does not change a source it did not make."; fi
		done
	elif [ "$ADDSRC" = 1 ]; then
		say "(--add-docker-apt-source is not needed here: apt has every package already; the source is not added.)"
	fi
fi
# what apt WOULD do with the packages: read before anything is done; a removal stops the script, naming the package
UPGRADES=""
NEWPKGS="" PLANNED_NEW=""
check_simulation() { # check_simulation <before|after>: apt-get -s install; "after" is when Docker's source has been added already
	local out="" line="" remv="" up="" new="" where="Nothing was changed."
	[ "$1" = after ] && where="Docker's apt source was added already (it is in $RECORD): bash first-install.sh undo removes it."
	[ "$1" = last ] && where="No package was installed by this script (what it made before is in $RECORD): bash first-install.sh undo removes it."
	out="$(apt-get -s install -y $APT_FLAGS $INSTALL_ARGS 2>&1)" || { echo "first-install: apt cannot work out the installation of $INSTALL_LIST: $(printf '%s\n' "$out" | tail -n 1). $where" >&2; exit 1; }
	while IFS= read -r line; do
		if [[ $line =~ ^Remv\ ([^[:space:]]+) ]]; then remv="$remv ${BASH_REMATCH[1]}"; fi
		if [[ $line =~ ^Inst\ ([^[:space:]]+)\ \[ ]]; then up="$up ${BASH_REMATCH[1]}"; elif [[ $line =~ ^Inst\ ([^[:space:]]+)\ \( ]]; then new="$new ${BASH_REMATCH[1]}"; fi
	done <<< "$out"
	[ -z "$remv" ] || { echo "first-install: apt would REMOVE$remv to install $INSTALL_LIST (for example a Docker from another source): this script does not do that; decide by hand. $where" >&2; exit 1; }
	for pkg in $up; do
		case "$pkg" in docker* | containerd* | runc | moby*) echo "first-install: apt would REPLACE $pkg (it is installed, and another version would come): this script does not do that; decide by hand. $where" >&2; exit 1 ;; esac
	done
	# FIX-3074 (P2-2): what apt says it would install NEW is named (names only, and only names of a closed shape: the text is apt's), and a new Docker Engine package stops the script: this script's premise is
	# that Docker Engine is already on the host, and a second one over a Docker that no package owns would overwrite files
	local engine=""
	for pkg in $new; do
		valid '^[a-z0-9][a-z0-9+.:-]*$' "$pkg" || { echo "first-install: apt's simulation names a package that is not a package name: this script does not go on. $where" >&2; exit 1; }
		case "$pkg" in docker-ce-rootless-extras) ;; docker* | containerd* | runc | moby*) engine="$engine $pkg" ;; esac
	done
	[ -z "$engine" ] || { echo "first-install: apt would install these NEW Docker Engine package(s):$engine (everything apt would install:$new): this script assumes Docker Engine is on this host already, and does not add another engine package over it; decide by hand. $where" >&2; exit 1; }
	UPGRADES="$up"
	NEWPKGS="$new"
	if [ "$1" = last ]; then # FIX-3092 (P2-1): the last simulation, with the arguments of the installation, must name the packages the earlier one named; a new one stops the script
		local added=""
		for pkg in $new; do [[ " $PLANNED_NEW " == *" $pkg "* ]] || added="$added $pkg"; done
		[ -z "$added" ] || { echo "first-install: apt's last simulation, read just before the installation, names packages the plan and the earlier simulation did not:$added (it says now:$new; before:$PLANNED_NEW): this script does not install what it did not show. $where" >&2; exit 1; }
	else
		PLANNED_NEW="$new"
	fi
}
if [ "$NEED_PKG" = 1 ] && [ "$NEED_SRC" = 0 ]; then check_extras_version before; check_simulation before; fi
have_user || NEED_USER=1
case "$OSID" in
ubuntu:24.* | ubuntu:25.* | ubuntu:26.*)
	if [ "$(sysctl -n kernel.apparmor_restrict_unprivileged_userns 2>/dev/null || echo 0)" = 1 ] && [ ! -e "$PROFILE" ]; then NEED_PROFILE=1; fi
	;;
esac
loginctl show-user "$DUSER" -p Linger 2>/dev/null | grep -q 'Linger=yes' || NEED_LINGER=1
# D259 (TRIAL-FIX-9): the directory of the daemon's socket is ONE set's at a time. This script writes nothing, and stops with a plain sentence, when $SOCKDIR is there and is not its own: another
# owner, a live daemon socket in it that this script did not make, or another tmpfiles file that names it (`systemd-tmpfiles --create` below would hand the folder to the new user under a running daemon).
check_sockdir() {
	local d f owner
	for d in $TMPFILES_DIRS; do
		for f in "$d"/*.conf; do
			[ -e "$f" ] && [ "$f" != "$TMPFILES" ] || continue
			if grep -qE -- "[[:space:]]$SOCKDIR([[:space:]]|\$)" "$f" 2>/dev/null; then
				die "$f names $SOCKDIR too: another set of Cirak (or a runbook's setup) keeps that directory, and this script would take it over at the next boot. Nothing was changed. Use one set at a time: stop and remove the other first, then run this again"
			fi
		done
	done
	sudo test -e "$SOCKDIR" || return 0
	owner="$SOCKDIR_OWNER_HOOK"
	[ -n "$owner" ] || owner="$(sudo stat -c %U "$SOCKDIR" 2>/dev/null || true)"
	if [ "$owner" != "$DUSER" ]; then
		die "$SOCKDIR is there and belongs to ${owner:-somebody this script cannot name}, not to $DUSER: something else uses it (another Cirak's rootless daemon, probably). Nothing was changed: two sets must not share it. Stop and remove the other one first, then run this again"
	fi
	if sudo test -S "$SOCKDIR/docker.sock" && ! { [ -f "$RECORD" ] && grep -q '^tmpfiles ' "$RECORD"; }; then
		die "$SOCKDIR/docker.sock is a live daemon socket that this script did not make (its record names no tmpfiles file of it): a daemon of $DUSER listens there already. Nothing was changed; if it is yours to keep, it is not a first install: look at it first"
	fi
}
check_sockdir
[ -e "$TMPFILES" ] || NEED_TMPFILES=1
[ -e "$DELEGATE" ] || NEED_DELEGATE=1
sudo test -S "$SOCKDIR/docker.sock" 2>/dev/null || NEED_DAEMON=1
[ -d "$DATA" ] || NEED_TREE=1
parts_complete "$APPS" || NEED_APPS=1
if [ "$NEED_APPS" = 0 ] && [ -n "$CLAUDEVER" ] && { [ ! -f "$APPS/bin/claude" ] || [ -L "$APPS/bin/claude" ]; }; then die "$APPS is there and has no bin/claude: this script does not change parts it did not make; give another --apps directory (or none) and run this again"; fi
if [ "$NEED_APPS" = 1 ] && [ -e "$APPS" ]; then die "$APPS is there and is not complete (it lacks one of the two programs): this script does not change what it did not finish; remove it and run this again"; fi
[ -e "$DIR/workspaces.json" ] || NEED_TPL=1
[ -e "$DIR/.env" ] || NEED_ENV=1
# what the script would CHANGE that is already there (FIX-2672): an existing daemon.json of the daemon user, and an existing state tree, are named in the plan
HAVE_DJ=0 DAEMONJSON=""
if [ "$NEED_USER" = 0 ] && [ "$NEED_DAEMON" = 1 ]; then
	DAEMONJSON="$(getent passwd "$DUSER" | cut -d: -f6)/.config/docker/daemon.json"
	if sudo test -e "$DAEMONJSON" 2>/dev/null; then HAVE_DJ=1; fi
fi

# ---- the plan
say "What this script will do (in $DIR):"
if [ "$TOOLS_THERE" = 1 ]; then say "  = docker-ce-rootless-extras is not needed: dockerd-rootless-setuptool.sh, dockerd-rootless.sh and rootlesskit are there already (${setupdir}, owned by root and not writable by others; run as $SETUPTOOL)"; fi
if [ -n "$TOOLS_REFUSED" ]; then say "  ! on your PATH, not used (not from a system directory that only root can change):$TOOLS_REFUSED"; fi
if [ "$NEED_SRC" = 1 ]; then
	say "  - add Docker's official apt source, because apt has no package docker-ce-rootless-extras (only for a host like this one; the way https://docs.docker.com/engine/install/$DID/ describes it):"
	say "      fetch the key from https://download.docker.com/linux/$DID/gpg (https, as data: nothing of it is run) into $APTKEY,"
	say "      and write ONE file, $APTSRC: Types deb, URIs https://download.docker.com/linux/$DID, Suites $CODENAME, Components stable, Architectures $DARCH, Signed-By $APTKEY;"
	say "      then apt-get update. Both are recorded, and undo removes them. Docker's packages are installed only as far as the packages below need them; apt's own simulation is read first (apt-get -s), and a removal or a replacement stops the script."
fi
step "$NEED_PKG" "install the packages $INSTALL_ARGS (apt-get)" "the packages"
if [ "$PINNED" = 1 ] && [ "$NEED_PKG" = 1 ]; then say "      docker-ce $DOCKER_VER is installed here: the rootless extras are asked for in exactly that version, so that apt brings no other Docker with them"; fi
if [ -n "$NEWPKGS" ]; then say "      apt would install (names only, from apt's simulation):$NEWPKGS"; fi
if [ -n "$UPGRADES" ]; then say "      apt would also bring newer versions of:$UPGRADES"; fi
step "$NEED_USER" "make the user $DUSER (its own, for the rootless daemon; it owns nothing else)" "the user $DUSER"
if [ "$NEED_PROFILE" = 1 ]; then
	say "  - Ubuntu 24.04 stops unprivileged user namespaces (kernel.apparmor_restrict_unprivileged_userns=1), which a rootless daemon needs. This script does NOT change that setting. With your yes it"
	say "    installs ONE narrow AppArmor profile for /usr/bin/rootlesskit ($PROFILE), the way Docker's rootless guide does, and loads it. Narrow by path, but in effect it lets whatever runs under rootlesskit"
	say "    (rootlesskit runs any program it is given, for any local user who may execute it) create user namespaces, which is what the setting stops for everybody else"
fi
step "$NEED_DELEGATE" "delegate the cgroup controllers cpu, cpuset, io, memory and pids to the users' service managers (the file $DELEGATE, then systemctl daemon-reload). It is HOST-WIDE: it is for every user's manager, not only $DUSER's. Without it the rootless daemon refuses a workspace's CPU limit, and nothing starts" "the cgroup delegation"
step "$NEED_LINGER" "keep $DUSER's services running without a login (lingering)" "lingering for $DUSER"
step "$NEED_TMPFILES" "make the socket directory $SOCKDIR at every boot (a file in /etc/tmpfiles.d), owned by $DUSER, mode 0750" "the socket directory"
if [ -n "$INSECURE" ]; then
	if [ "$NEED_DAEMON" = 1 ]; then
		say "  - the daemon takes $INSECURE as a registry over PLAIN http (insecure-registries in its daemon.json): only for a registry you run yourself, and you named it"
	else
		say "  ! --insecure-registry is NOT applied: the rootless daemon is already there, and this script does not change a daemon it did not make"
	fi
fi
step "$NEED_DAEMON" "install and start $DUSER's rootless daemon with its socket in $SOCKDIR (dockerd-rootless-setuptool.sh install)" "the rootless daemon"
say "  - read the daemon's user map from its own process (/proc/PID/uid_map of $DUSER's dockerd) and state it in the configuration (CIRAK_UID_MAP in .env): Cirak in a container cannot read it itself, and it proves the statement on the first workspace it starts"
say "  - pull, as $DUSER into its daemon, exactly these two images by their digests: the workspace image $WSIMAGE and the egress proxy's $EGRESS (Cirak never pulls an image; an image that is there already is not pulled again). Each is then checked to run as a numeric user that is not root, as the Bridge requires. They stay in the daemon: \`undo\` does not remove them"
if [ "$HAVE_DJ" = 1 ]; then
	say "  - it REPLACES the existing $DAEMONJSON (the daemon's host line must name the socket directory); a copy is kept as $DAEMONJSON.first-install.bak"
fi
step "$NEED_TREE" "make the state tree $DATA: owned by 65532 (the Bridge), mode 0710, with an execute entry for $DUSER" "the state tree $DATA"
if [ "$NEED_TREE" = 0 ]; then
	say "  - put an ACL entry for $DUSER on the EXISTING directory $DATA (an execute entry; its owner and mode are not changed)"
fi
if [ "$NEED_TPL" = 1 ] && [ "$NEED_APPS" = 0 ]; then
	say "  - the template names the pin of the EXISTING parts directory $APPS (read by the pinned image: \`cirak workspace apps pin\`); the directory is not changed"
fi
step "$NEED_APPS" "build Cirak's parts for the agents into $APPS (the directory $APPSROOT is made if it is not there; owned by 65532, mode 0755): the pinned Bridge image runs \`cirak workspace apps build\` for its own release, which downloads the parts and verifies the signature and checksum first; $(if [ -n "$CLAUDEBIN" ]; then echo "your own copy of Claude Code, $CLAUDEBIN, is copied into them as bin/claude"; else echo "Claude Code is NOT in them"; fi)" "the parts directory $APPS"
# TRIAL-FIX-6 (#3122): one plain line on Claude Code: when and how it gets there
if [ -n "$CLAUDEVER" ]; then
	say "  - Claude Code: YOUR OWN copy ($CLAUDEBIN, version $CLAUDEVER) is copied into the parts when they are built, the template asks for it (claude_cli), and the Bridge's Claude Code adapter is switched on in single_user mode with that command and pin. Cirak holds no Claude login or token: a session starts a workspace; signing in to Claude there is yours to do and is not built yet (ADR-038 A18)"
else
	say "  - Claude Code: NOT set up. Without --claude-binary FILE --claude-version X.Y.Z (your own copy; Cirak never brings it) the Bridge refuses a session for Claude Code (claude_off)"
fi
step "$NEED_TPL" "write the templates file $DIR/workspaces.json (one template, your workspace image), owned by 65532, mode 0600" "the templates file"
step "$NEED_ENV" "write $DIR/.env from .env.example with your values (no secret is in it)" ".env"
say "  - run: docker compose -f compose.filtered.yaml -f compose.workspaces.yaml up -d"
if [ "$NEED_SRC" = 1 ]; then say "Nothing is downloaded but Docker's apt key (as data), nothing is removed, and no kernel setting is changed."; else say "Nothing is downloaded, nothing is removed, and no kernel setting is changed."; fi
if [ "$DRY" = 1 ]; then say "Nothing was changed (dry run)."; exit 0; fi
ask || { say "Nothing was changed."; exit 1; }

# ---- do it
tmp="$(mktemp -d)"
trap 'finish $?' EXIT

STEP="Docker's apt source (the key, then the one file)"
if [ "$NEED_SRC" = 1 ]; then
	curl --proto '=https' --proto-redir '=https' --tlsv1.2 -fsSL "https://download.docker.com/linux/$DID/gpg" -o "$tmp/docker.asc"
	[ -s "$tmp/docker.asc" ] || die "the key file from download.docker.com is empty: nothing was installed from it"
	if command -v gpg >/dev/null 2>&1; then
		fpr="$(gpg --batch --no-tty --homedir "$tmp/gnupg" --show-keys --with-colons --with-fingerprint "$tmp/docker.asc" 2>/dev/null || true)"
		while IFS= read -r line; do
			if [[ $line =~ ^fpr:::::::::([0-9A-Fa-f]{40}): ]]; then say "  the fingerprint of the key that was fetched: ${BASH_REMATCH[1]} (compare it with Docker's page if you want to: the page names none today, so this script pins none)"; break; fi
		done <<< "$fpr"
	fi
	printf 'Types: deb\nURIs: https://download.docker.com/linux/%s\nSuites: %s\nComponents: stable\nArchitectures: %s\nSigned-By: %s\n' "$DID" "$CODENAME" "$DARCH" "$APTKEY" > "$tmp/docker.sources"
	sudo install -d -m 0755 "$APTDIR/keyrings" "$APTDIR/sources.list.d" # the mode of an existing keyrings directory is reset to 0755, as Docker's own page does
	if [ ! -e "$APTKEY" ]; then
		sudo install -m 0644 "$tmp/docker.asc" "$APTKEY"
		read -r keysum _ < <(sha256sum -- "$tmp/docker.asc")
		record "aptkey $APTKEY $keysum"
	else
		say "  $APTKEY is there already and is used as it is"
	fi
	sudo install -m 0644 "$tmp/docker.sources" "$APTSRC"
	read -r srcsum _ < <(sha256sum -- "$tmp/docker.sources")
	record "aptsource $APTSRC $srcsum" # what was written, by its sum: undo removes the file only while it is still that
	sudo apt-get update -qq
	STEP="the version of the rootless extras in Docker's source"
	check_extras_version after
	STEP="apt's own simulation of the installation (apt-get -s)"
	check_simulation after
	if [ -n "$NEWPKGS" ]; then say "  apt will install (names only, from apt's simulation):$NEWPKGS"; fi
fi
# FIX-3080: Docker's apt source and apt's simulation (minutes) come BEFORE the parts (400 MB), so that a stop at the simulation leaves no parts behind; without the source step the parts are still first.
# DOCKER-8-2 (D240): Cirak's parts, FIRST: nothing of the system has been changed yet, so a release that cannot be fetched or verified stops the script with the host as it was. The pinned Bridge image builds them for its own release (it says which: `cirak version`), in a directory of ours that it may write, and the pin it prints is the one
# the template will carry. A directory that is already there is not touched; only its pin is read, by the same image, when the template has to name it. Every output of the image goes to a file and is
# read with bash's own `[[ =~ ]]`: nothing of it is ever pasted into a command.
STEP="Cirak's parts for the agents"
if [ "$NEED_APPS" = 1 ]; then
	build_parts "$APPS" "$APPSROOT" record
fi
if [ "$NEED_APPS" = 0 ] && [ "$NEED_TPL" = 1 ]; then
	read_installed_pin "$APPS"
fi

STEP="the packages (apt-get)"
if [ "$NEED_PKG" = 1 ]; then
	if [ "$NEED_SRC" = 0 ]; then sudo apt-get update -qq; fi
	# FIX-3092 (P2-1): nothing that changes apt's answer may come between the LAST simulation and the installation: after the last update (and after the parts, which took minutes) apt is asked again with
	# exactly the arguments of the installation, judged by the same rules, and the packages it names must be those the plan and the earlier simulation named
	STEP="apt's last simulation, just before the installation"
	check_extras_version last
	check_simulation last
	STEP="the packages (apt-get)"
	sudo apt-get install -y -qq $APT_FLAGS $INSTALL_ARGS
fi
STEP="the user $DUSER"
if [ "$NEED_USER" = 1 ]; then
	sudo useradd -m -s /bin/bash "$DUSER"
	record "user $DUSER"
fi
DUID="$(id -u "$DUSER")"
DGID="$(id -g "$DUSER")"
DHOME="$(getent passwd "$DUSER" | cut -d: -f6)"
STEP="the cgroup delegation ($DELEGATE)"
if [ "$NEED_DELEGATE" = 1 ]; then
	printf '%s' "$DELEGATE_TEXT" > "$tmp/delegate"
	sudo install -d -m 0755 "$DELEGATE_DIR"
	sudo install -m 0644 "$tmp/delegate" "$DELEGATE"
	read -r dsum _ < <(sha256sum -- "$tmp/delegate")
	record "delegate $DELEGATE $dsum"
	sudo systemctl daemon-reload
	if systemctl is-active --quiet "user@$DUID.service" 2>/dev/null; then
		say "NOTE: the service manager of $DUSER is running already: it takes the delegation after it restarts (sudo systemctl restart user@$DUID.service: that stops $DUSER's daemon and its containers). This script does not restart it."
	fi
fi
STEP="the AppArmor profile for rootlesskit"
if [ "$NEED_PROFILE" = 1 ]; then
	cat > "$tmp/profile" <<'EOF'
abi <abi/4.0>,
include <tunables/global>
/usr/bin/rootlesskit flags=(unconfined) {
  userns,
  include if exists <local/usr.bin.rootlesskit>
}
EOF
	# loaded FIRST, from the copy: a profile that does not load leaves no file behind that a second run would take for a loaded one (it asks `[ ! -e "$PROFILE" ]`)
	sudo apparmor_parser -r "$tmp/profile"
	sudo install -m 0644 "$tmp/profile" "$PROFILE"
	record "apparmor $PROFILE"
fi
STEP="lingering for $DUSER and the user's service manager"
if [ "$NEED_LINGER" = 1 ]; then
	sudo loginctl enable-linger "$DUSER"
fi
sudo systemctl start "user@$DUID.service"
STEP="the socket directory $SOCKDIR"
if [ "$NEED_TMPFILES" = 1 ]; then
	printf 'd %s 0750 %s %s -\n' "$SOCKDIR" "$DUSER" "$DUSER" > "$tmp/tmpfiles"
	sudo install -m 0644 "$tmp/tmpfiles" "$TMPFILES"
	record "tmpfiles $TMPFILES"
fi
sudo systemd-tmpfiles --create "$TMPFILES"
STEP="the rootless daemon (dockerd-rootless-setuptool.sh install)"
if [ "$NEED_DAEMON" = 1 ]; then
	rc=0
	if [ "$TOOLS_THERE" = 1 ]; then as_user "$TOOLPATH" "$SETUPTOOL" install || rc=$?; else as_user dockerd-rootless-setuptool.sh install || rc=$?; fi
	if [ "$rc" != 0 ]; then # the last lines of what the daemon's user's services said, and the two files its user namespace needs, without any line that looks like a secret
		echo "first-install: the rootless tool failed (status $rc); the last lines of $DUSER's journal:" >&2
		sudo journalctl --no-pager -n 40 "_UID=$DUID" 2>&1 | grep -viE 'token|passw|secret|authorization|bearer|credential|key=' | tail -n 20 >&2 || true
		grep "^$DUSER:" /etc/subuid /etc/subgid >&2 || echo "first-install: $DUSER has no line in /etc/subuid or /etc/subgid: the rootless daemon needs both" >&2
		(exit "$rc")
	fi
	STEP="the rootless daemon's configuration and its start"
	if [ -n "$INSECURE" ]; then
		printf '{"group":"root","hosts":["unix://%s/docker.sock"],"insecure-registries":["%s"]}\n' "$SOCKDIR" "$INSECURE" > "$tmp/daemon.json"
	else
		printf '{"group":"root","hosts":["unix://%s/docker.sock"]}\n' "$SOCKDIR" > "$tmp/daemon.json"
	fi
	if [ "$HAVE_DJ" = 1 ]; then sudo cp -n -p "$DAEMONJSON" "$DAEMONJSON.first-install.bak"; fi # the file the plan said it replaces is kept, before it is replaced
	sudo install -D -o "$DUID" -g "$DGID" -m 0644 "$tmp/daemon.json" "$DHOME/.config/docker/daemon.json"
	as_user systemctl --user restart docker
	n="$WAITS"
	while [ "$n" -gt 0 ] && ! sudo test -S "$SOCKDIR/docker.sock"; do sleep 1; n=$((n - 1)); done
	if [ "$WAITS" != 0 ]; then sudo test -S "$SOCKDIR/docker.sock" || { sudo ls -lan "$SOCKDIR" >&2 || true; die "the rootless daemon's socket did not appear in $SOCKDIR (look at: sudo -u $DUSER journalctl --user -u docker)"; }; fi
fi
STEP="the daemon's limits (docker info)"
q="$(as_user docker -H "unix://$SOCKDIR/docker.sock" info --format '{{.CPUCfsQuota}}' 2>/dev/null || true)"
[ "$q" = true ] || die "$DUSER's daemon cannot limit CPU (docker info says CPUCfsQuota is '${q:-nothing}'): the cpu controller is not delegated to its service manager, and the daemon refuses a workspace made with a CPU limit. The file $DELEGATE says it; a manager that ran before the file was written takes it after sudo systemctl restart user@$DUID.service (that stops $DUSER's daemon and containers), then run this again"
STEP="the daemon's user map (its dockerd's /proc/PID/uid_map)"
UIDMAP=""
read_uid_map
STEP="the two images in $DUSER's daemon (docker pull as $DUSER)"
pull_images "$WSIMAGE" "$EGRESS"
STEP="the state tree $DATA"
if [ "$NEED_TREE" = 1 ]; then
	sudo install -d -o 65532 -g 65532 -m 0710 "$DATA"
	record "tree $DATA"
fi
sudo setfacl -m "u:$DUID:x,u:$FILTERUID:x,g::---" "$DATA" # the group has nothing: the Bridge accepts exactly this list (user, the daemon's --x, the filter's --x (TRIAL-FIX-9: it looks at the bind sources), group ---, mask --x, other ---); install -m 0710 alone leaves group::--x
STEP="the templates file $DIR/workspaces.json"
if [ "$NEED_TPL" = 1 ]; then
	printf '{"formatVersion":2,"templates":{"default":{"version":1,"image":"%s","harnesses":["claudecode"],"limits":{"cpus":1,"memory_mib":2048,"pids":512,"disk_gib":5},"egress":[],"apps":{%s"agent":true,"volume":"%s"}}}}\n' "$WSIMAGE" "$(if [ -n "$CLAUDEVER" ]; then echo '"claude_cli":true,'; fi)" "$PIN" > "$tmp/workspaces.json"
	sudo install -o 65532 -g 65532 -m 0600 "$tmp/workspaces.json" "$DIR/workspaces.json"
	record "file $DIR/workspaces.json"
fi
STEP="the file $DIR/.env"
if [ "$NEED_ENV" = 1 ]; then
	# the values reach awk through the environment (ENVIRON), never through its program text, and awk does not interpret what it reads from there
	FI_CIRAK_IMAGE="$IMAGE" FI_CIRAK_PRINCIPAL="$NAME" FI_CIRAK_REMOTE_ALLOW="$ORGS" FI_CIRAK_DATA="$DATA" FI_CIRAK_WS_SOCKET_DIR="$SOCKDIR" FI_CIRAK_WS_SOCKET_GID="$DGID" \
		FI_CIRAK_WORKSPACES_FILE="$DIR/workspaces.json" FI_CIRAK_DAEMON_UID="$DUID" FI_CIRAK_APPS="$APPS" FI_CIRAK_EGRESS_PROXY_IMAGE="$EGRESS" FI_CIRAK_CLAUDE_VERSION="$CLAUDEVER" FI_CIRAK_UID_MAP="$UIDMAP" FI_CIRAK_CONSOLE_PORT="$CPORT" awk '
		BEGIN {
			n = split("CIRAK_IMAGE CIRAK_PRINCIPAL CIRAK_REMOTE_ALLOW CIRAK_DATA CIRAK_WS_SOCKET_DIR CIRAK_WS_SOCKET_GID CIRAK_CONSOLE_PORT", set, " ")
			m = split("CIRAK_WORKSPACES_FILE CIRAK_DAEMON_UID CIRAK_APPS CIRAK_EGRESS_PROXY_IMAGE CIRAK_CLAUDE_VERSION CIRAK_UID_MAP", unc, " ")
		}
		{
			out = $0
			for (i = 1; i <= n; i++) if (index($0, set[i] "=") == 1) out = set[i] "=" ENVIRON["FI_" set[i]]
			for (i = 1; i <= m; i++) if (index($0, "# " unc[i] "=") == 1) out = unc[i] "=" ENVIRON["FI_" unc[i]]
			print out
		}' "$DIR/.env.example" > "$tmp/env"
	put_env "$tmp/env"
	record "file $DIR/.env"
else
	say ".env is already there and is left as it is: check that it names $DUSER's uid ($DUID) and group ($DGID), $SOCKDIR, $DATA, the parts directory CIRAK_APPS=$APPS and the daemon's user map CIRAK_UID_MAP=$UIDMAP"
fi
cd "$DIR"
STEP="starting the stack (docker compose up -d)"
docker compose -f compose.filtered.yaml -f compose.workspaces.yaml up -d
STEP=""
say "Started. The console is on $CONSOLE_URL: its one-time setup code is in: docker compose -f compose.filtered.yaml -f compose.workspaces.yaml logs cirak-console"
say "To undo what this script made: bash first-install.sh undo"
