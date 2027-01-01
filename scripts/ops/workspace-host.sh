#!/usr/bin/env bash
# Prepare the host for the Docker workspace provider (ADR-038 W7, Part A of docs/runbooks/ADR-038-W7-live-check.md). Run by the maintainer, as root, on the host.
#
#   check      read-only: says what is there, what apply would do and what it would refuse (default)
#   apply      does Part A (1.2, 1.4) and the state directory's entry (2.2); every step can be repeated; it stops with one line and changes nothing when something is not as expected
#   verify     the probes of 1.5 and 2.2: the rootless daemon, the API version, the socket's exact lists, who can and cannot reach it, what cirak-ws cannot read, the free disk
#   rollback   undoes what apply recorded (never a package, never a user's home); nothing else
#
# Access lists, not groups (D103): a process takes a new group only when its service manager restarts, and the Bridge, the console and the workers run under cirak's manager. This script
# never restarts that manager, the Bridge, the console or OpenCode, and never touches the system Docker, its containers, its Swarm or the firewall: check says what could change
# them, apply reads them before and after and fails loudly if one moved. An access list is set by the owner of the file, never by root. No secret is printed. Root never writes
# inside cirak-ws's home: that user does it itself. Root never runs a program the Bridge's user can replace (cirak doctor runs as that user), and rollback trusts only a record that
# root made in a directory only root can write, with only the paths and ids this script itself writes.
# D109: it changes no directory above state_dir; it prints the one setfacl line for that directory's owner to run. RECORD must lie under directories only root can write.
set -Eeuo pipefail
umask 022
# Root runs the system's tools by a PATH of its own, not the caller's (sudo -E or su could hand over another). WH_PATH exists for the tests, which put their stubs on it.
PATH=${WH_PATH:-/usr/sbin:/usr/bin:/sbin:/bin}; export PATH

BRIDGE_USER=${BRIDGE_USER:-cirak}
DAEMON_USER=${DAEMON_USER:-cirak-ws}
OC_USER=${OC_USER:-cirak-oc}
STRANGER=${STRANGER:-nobody}             # a user that has nothing to do with Cirak: it must not reach the socket
SD=${SD:-/var/lib/cirak/ws-state}        # workspace.state_dir: it must exist (the Bridge's, 0700)
DAEMON_HOME=${DAEMON_HOME:-/var/lib/cirak-ws}
SOCK_DIR=${SOCK_DIR:-/run/cirak-ws-sock}
SOCK=$SOCK_DIR/docker.sock
PACKAGES=${PACKAGES:-"uidmap dbus-user-session systemd-container docker-ce-rootless-extras acl"}
SUBUID_FILE=${SUBUID_FILE:-/etc/subuid}
SUBGID_FILE=${SUBGID_FILE:-/etc/subgid}
SUBID_FLOOR=${SUBID_FLOOR:-100000}
SUBID_COUNT=65536
TMPFILES_CONF=${TMPFILES_CONF:-/etc/tmpfiles.d/cirak-ws-sock.conf}
DELEGATE_CONF=${DELEGATE_CONF:-/etc/systemd/system/user@.service.d/delegate.conf}
RECORD=${RECORD:-/etc/cirak-workspace-host/record}   # in a directory of its own that only root can write: /etc/cirak can belong to the Bridge's user
WATERMARK_GIB=${WATERMARK_GIB:-10}
API_WANT=${API_WANT:-1.44}               # the version the provider pins (internal/workspace/workspace.go, DockerAPIVersion: Docker 25 and later)
SETUPTOOL=${SETUPTOOL:-/usr/bin/dockerd-rootless-setuptool.sh}
NETNS_FIX_BELOW=29.5.0                  # dockerd older than this cannot run with the --detach-netns that Docker's rootless wrapper turns on (seen live: 29.1.3)
FIREWALL_UNITS=${FIREWALL_UNITS:-"docker.service hb-firewall.service"}   # read, never changed
WAIT_TRIES=${WAIT_TRIES:-40}             # how many times the script asks whether the rootless daemon answers after it was started, and how long it waits between the questions (40 x 0.5 s)
WAIT_STEP=${WAIT_STEP:-0.5}
case $WAIT_TRIES in '' | *[!0-9]* | 0?*) WAIT_TRIES=40 ;; esac   # a value that is not a plain whole number is not used: the default stays
[ "$WAIT_TRIES" -le 400 ] || WAIT_TRIES=40
case $WAIT_STEP in '' | . | *[!0-9.]* | *.*.*) WAIT_STEP=0.5 ;; esac

TMPFILES_TEXT="d $SOCK_DIR 0700 $DAEMON_USER $DAEMON_USER -
a+ $SOCK_DIR - - - - u:$BRIDGE_USER:--x,d:u::rw-,d:u:$BRIDGE_USER:rw-,d:g::---,d:m::rw-,d:o::---"
DELEGATE_TEXT="[Service]
Delegate=cpu cpuset io memory pids"
OVERRIDE_TEXT="[Service]
ExecStart=
ExecStart=/usr/bin/dockerd-rootless.sh --host unix://$SOCK"
NETNS_TEXT="[Service]
Environment=DOCKERD_ROOTLESS_ROOTLESSKIT_DETACH_NETNS=false"

# "|| true": when the terminal is gone a message must not end the way back.
say()  { printf '%s\n' "$*" || true; }
ok()   { printf 'ok     %s\n' "$*" || true; }
warn() { printf 'warn   %s\n' "$*" || true; }
die()  { printf 'STOP   %s\n' "$*" >&2 || true; exit 1; }

trap 'printf "STOP   unexpected error at line %s; repeat the same command, or look at: %s check\n" "$LINENO" "$0" >&2 || true' ERR

# A clean environment: runuser -u keeps root'"'"'s HOME otherwise. cd / first: a working directory root can reach is not one the other user can.
as_user() { local u=$1 h; shift; h=$(getent passwd "$u" | cut -d: -f6); (cd / && runuser -u "$u" -- env -i HOME="$h" USER="$u" PATH="$h/.local/bin:/usr/local/bin:/usr/bin:/bin" "$@"); }
as_bridge() { as_user "$BRIDGE_USER" "$@"; }
as_daemon() { as_user "$DAEMON_USER" "$@"; }
daemon_ctl() { systemctl --user --machine="$DAEMON_USER@.host" "$@"; }   # `systemctl cat` refuses --machine: only show, list-units and the verbs here are used

# What is there, read from the file system by stat (a probe reads the thing itself, not `ls`).
st()    { stat -c "$1" -- "$2" 2>/dev/null; }
is_dir()  { [ "$(st %F "$1" || true)" = directory ]; }
is_sock() { [ "$(st %F "$1" || true)" = socket ]; }
owner() { st %U "$1" || true; }
mode()  { st %a "$1" || true; }
user_exists() { id "$1" >/dev/null 2>&1; }
root_only() { local m; m=$(mode "$1"); [ "$(owner "$1")" = root ] && [ -n "$m" ] && [ $(( 8#$m & 8#22 )) = 0 ]; }   # root's, and neither group nor others can write it

[ "$(id -u)" = 0 ] || die "run this as root"
for t in awk sed grep sort cut stat df getent runuser systemctl loginctl; do command -v "$t" >/dev/null || die "$t is missing"; done
user_exists "$BRIDGE_USER" || die "no user $BRIDGE_USER"
case $SD in
  /*) case $SD in *//*|*/|*/.|*/..|*/./*|*/../*) die "state_dir (SD=$SD) must be an absolute, clean path: nothing was changed" ;; esac ;;
  *) die "state_dir (SD=$SD) must be an absolute, clean path: nothing was changed" ;;
esac

# ---- the three things this script must never move: the system Docker, the firewall, and the Bridge's own manager -------------------------------------------------
snapshot() { # one line each: the system Docker's process and the firewall's rules as hashes and pids, never the rules themselves
  local u p fw=unreadable
  for u in $FIREWALL_UNITS; do
    p=$(systemctl show -p MainPID -p ActiveEnterTimestampMonotonic "$u" 2>/dev/null | paste -sd, - || true)
    printf 'unit %s %s\n' "$u" "${p:-not-loaded}"
  done
  # a tool that fails is "unreadable", never the hash of nothing
  # Counters move with every packet, so they are not read: nft -s is the stateless listing; iptables-save has none, and its [packets:bytes] of the chains (and of a rule, with -c) are cut.
  if command -v nft >/dev/null; then fw=$(nft -s list ruleset 2>/dev/null) && fw=$(printf '%s\n' "$fw" | sha256sum | cut -c1-16) || fw=unreadable
  elif command -v iptables-save >/dev/null; then fw=$(iptables-save 2>/dev/null) && fw=$(printf '%s\n' "$fw" | grep -v '^#' | sed 's/\[[0-9]*:[0-9]*\]//g' | sha256sum | cut -c1-16) || fw=unreadable; fi
  printf 'firewall %s\n' "${fw:-unreadable}"
  p=$(systemctl show -p MainPID -p ActiveEnterTimestampMonotonic "user@$(id -u "$BRIDGE_USER").service" 2>/dev/null | paste -sd, - || true)
  printf 'manager %s\n' "${p:-unreadable}"
}

# ---- packages (1.2) -------------------------------------------------------------------------------------------------------------------------------------------
missing_packages() { local p; for p in $PACKAGES; do [ "$(dpkg-query -W -f='${db:Status-Abbrev}' "$p" 2>/dev/null || true)" = "ii " ] || printf '%s\n' "$p"; done; }
# The simulation must name only what was asked: apt would pull docker-ce itself in, which restarts the system Docker (and with it the Swarm and the firewall chains).
simulate_install() { # prints the plan's package names; returns 1 when the plan touches anything that is not ours
  local plan bad=0 kind name up names=()
  plan=$(apt-get -s install -y "$@" 2>&1) || {
    if grep -q 'Unable to locate package' <<<"$plan"; then
      warn "apt does not know the package $(clean "$(sed -n 's/^E: Unable to locate package \(.*\)$/\1/p' <<<"$plan" | head -1)" 80) (the host has only the distribution's sources): add Docker's apt source with the preference of the runbook's 1.2 (only docker-ce-rootless-extras from download.docker.com), then run check again; nothing was changed" >&2
    else warn "apt cannot plan the install: $(clean "$(printf '%s\n' "$plan" | tail -1)" 200)" >&2; fi
    return 1
  }
  # fields, not leading text: read splits on any run of blanks, so a leading space or a tab does not hide a line. apt prints `Inst name [old] (new ...)` for an upgrade and
  # `Inst name (new ...)` for a new package.
  while read -r kind name up _; do
    case "$kind" in
      Remv|Purg) warn "the install would remove $name" >&2; bad=1 ;;
      Inst)
        name=${name%%:*} # docker.io:amd64 is docker.io
        names+=("$name")
        case "$name" in # anything of the container side or the firewall's persistence that apt could pull in: only what was asked is allowed
          docker-*|docker.io|containerd*|runc|moby-*|podman*|nerdctl|cri-o*|iptables|nftables|iptables-persistent|netfilter-persistent|ufw|firewalld)
            case " $* " in *" $name "*) ;; *) warn "the install would add or upgrade $name, which replaces or restarts the system Docker side or the firewall: $kind $name $up" >&2; bad=1 ;; esac ;;
        esac
        # an upgrade of any package, asked or not: a library or systemd itself is restarted by its postinst, and nothing here asked for that
        case "$up" in "["*) warn "the install would UPGRADE $name: $kind $name $up" >&2; bad=1 ;; esac ;;
    esac
  done <<<"$plan"
  printf '%s\n' "${names[*]:-}"
  return $bad
}

# ---- subordinate ids (1.2) ------------------------------------------------------------------------------------------------------------------------------------
subrange() { awk -F: -v u="$2" '$1==u {print $2 "-" ($2+$3-1)}' "$1" 2>/dev/null; } # first-last of every line of a user
subcount() { awk -F: -v u="$2" '$1==u {n++} END{print n+0}' "$1" 2>/dev/null; }
sub_overlaps() { # sub_overlaps <file> <first> <last>: another user's range that meets it
  awk -F: -v u="$DAEMON_USER" -v a="$2" -v b="$3" '$1!=u && $3>0 {s=$2; e=$2+$3-1; if (s<=b && e>=a) {print $1; exit}}' "$1" 2>/dev/null
}
free_range() { # the first free block of SUBID_COUNT above every range in both files and above the floor; found, not asked
  local max
  max=$(cat "$SUBUID_FILE" "$SUBGID_FILE" 2>/dev/null | awk -F: -v f="$SUBID_FLOOR" 'BEGIN{m=f-1} $3>0 {e=$2+$3-1; if (e>m) m=e} END{print m}')
  [ $((max + SUBID_COUNT)) -le 4294967295 ] || return 1   # the id space ends there
  printf '%s-%s\n' "$((max + 1))" "$((max + SUBID_COUNT))"
}

# ---- the state directory and the path to it (2.2) -----------------------------------------------------------------------------------------------------------
# A pipe into `grep -q` is never used: with pipefail the writer dies of SIGPIPE when grep leaves early, and the test then reads as false.
has_entry() { local out; out=$(as_bridge getfacl -p -c -- "$2" 2>/dev/null) || return 1; grep -xF "$1" <<<"$out" >/dev/null; }   # the exact line of getfacl's output
foreign_entries() { # every named entry of an access list that is not cirak-ws's own --x
  as_bridge getfacl -p -c -- "$1" 2>/dev/null | grep -E '^(default:)?(user|group):[^:]+:' | grep -vxF "user:$DAEMON_USER:--x" || true
}
ancestors() { local d=$1; while [ "$d" != / ] && [ "$d" != . ]; do d=$(dirname "$d"); printf '%s\n' "$d"; done; }
searchable_for_daemon() { # by the mode bits, or by a named entry of cirak-ws with x; true when cirak-ws can search the directory
  local d=$1 m; m=$(mode "$d"); [ -n "$m" ] || return 1
  [ $(( 0$m & 1 )) = 1 ] && return 0
  local out; out=$(as_bridge getfacl -p -c -- "$d" 2>/dev/null) || return 1; grep -E "^user:$DAEMON_USER:..x$" <<<"$out" >/dev/null
}

# ---- the checks --------------------------------------------------------------------------------------------------------------------------------------------
preflight() {
  local bad=0 m s d plan miss r1 r2 first last o r out dv
  say "== 1.1 the host (read-only)"
  say "note   $(uname -m 2>/dev/null || echo '?'), $(lsb_release -ds 2>/dev/null || echo 'os unknown'); free: / $(df -h --output=avail / 2>/dev/null | tail -1 | tr -d ' ') and $SD $(df -h --output=avail "$SD" 2>/dev/null | tail -1 | tr -d ' ')"
  for s in apt-get dpkg-query systemd-tmpfiles machinectl; do command -v "$s" >/dev/null || { warn "$s is missing"; bad=1; }; done
  local snap; snap=$(snapshot)
  if grep unreadable <<<"$snap" >/dev/null; then warn "the firewall or the Bridge's manager cannot be read here: apply would have nothing to compare with"; bad=1; fi
  say "note   what could change the system Docker, its Swarm and the firewall: installing the package docker-ce (apt would pull it in), a restart of docker.service, a change of /etc/docker, a rule of iptables or nft. This script plans the install with apt-get -s and refuses a plan that names anything of Docker's (or podman, nerdctl, cri-o, a firewall's persistence) that was not asked, and any upgrade; it installs with NEEDRESTART_MODE=l, so that needrestart only lists what it would restart and restarts nothing (a package's own postinst is not stopped by that: the before and after reading is the proof); it reads docker.service, hb-firewall and the rules before and after apply and fails if one moved; it never calls iptables, nft or the system docker's socket for a change"

  say "== state directory"
  if ! is_dir "$SD"; then warn "$SD is not a directory: make it first, as $BRIDGE_USER (runbook 2.2)"; bad=1
  else
    o=$(owner "$SD"); m=$(mode "$SD")
    [ "$o" = "$BRIDGE_USER" ] || { warn "$SD belongs to '$o', not to $BRIDGE_USER"; bad=1; }
    case "$m" in 700|710) ok "$SD: mode $m, owner $o" ;; *) warn "$SD has mode $m (0700 before, 0710 after this script)"; bad=1 ;; esac
    s=$(foreign_entries "$SD"); [ -z "$s" ] || { warn "$SD has access-list entries that are not $DAEMON_USER's --x: $(printf '%s' "$s" | paste -sd' ' -)"; bad=1; }
    if has_entry "user:$DAEMON_USER:--x" "$SD"; then ok "$SD already has the entry for $DAEMON_USER"; else say "will   give $DAEMON_USER --x on $SD, as $BRIDGE_USER"; fi
  fi
  # D109: a directory above state_dir is never changed by this script. If cirak-ws cannot search one, the one line is printed and nothing is done.
  while IFS= read -r d; do
    if searchable_for_daemon "$d"; then ok "$d is searchable for $DAEMON_USER"; continue; fi
    warn "$d is not searchable for $DAEMON_USER and this script does not change a directory above state_dir. Run it yourself, as the directory's owner, $(owner "$d"), and then run this again: setfacl -m u:$DAEMON_USER:--x -- $d"; bad=1
  done < <(ancestors "$SD")

  say "== 1.2 packages and users"
  miss=$(missing_packages | paste -sd' ' - || true)
  if [ -z "$miss" ]; then ok "every package is installed"
  else
    say "will   install: $miss"
    # shellcheck disable=SC2086
    if plan=$(simulate_install $miss); then ok "apt's plan names: $plan"; else bad=1; fi
  fi
  if user_exists "$DAEMON_USER"; then
    [ "$(getent passwd "$DAEMON_USER" | cut -d: -f6)" = "$DAEMON_HOME" ] || { warn "$DAEMON_USER exists with another home"; bad=1; }
    [ "$(id -nG "$DAEMON_USER")" = "$DAEMON_USER" ] || { warn "$DAEMON_USER is in another group than its own, which it must not be"; bad=1; }
    ok "user $DAEMON_USER exists"
    r1=$(subrange "$SUBUID_FILE" "$DAEMON_USER"); r2=$(subrange "$SUBGID_FILE" "$DAEMON_USER")
    if [ -z "$r1$r2" ]; then
      if r=$(free_range); then say "will   add the range $r to $SUBUID_FILE and $SUBGID_FILE (the first free block, found from both files)"
      else warn "no free block of $SUBID_COUNT ids is left above the ranges of $SUBUID_FILE and $SUBGID_FILE (the id space ends at 4294967295)"; bad=1; fi
    elif [ "$(subcount "$SUBUID_FILE" "$DAEMON_USER")" = 1 ] && [ "$(subcount "$SUBGID_FILE" "$DAEMON_USER")" = 1 ] && [ "$r1" = "$r2" ]; then
      first=${r1%-*}; last=${r1#*-}
      if [ $((last - first + 1)) -ge $SUBID_COUNT ]; then ok "subordinate ids $r1 for $DAEMON_USER in both files"; else warn "the range $r1 of $DAEMON_USER is shorter than $SUBID_COUNT"; bad=1; fi
      [ -z "$(sub_overlaps "$SUBUID_FILE" "$first" "$last")$(sub_overlaps "$SUBGID_FILE" "$first" "$last")" ] || { warn "the range $r1 of $DAEMON_USER overlaps another user's"; bad=1; }
    else warn "$DAEMON_USER has more than one range or different ranges in $SUBUID_FILE and $SUBGID_FILE ($r1 / $r2): look at them first"; bad=1; fi
  else
    ok "user $DAEMON_USER will be created ($DAEMON_HOME, nologin, no group but its own)"
    if r=$(free_range); then say "will   add the range $r to $SUBUID_FILE and $SUBGID_FILE (found, not asked)"
    else warn "no free block of $SUBID_COUNT ids is left above the ranges of $SUBUID_FILE and $SUBGID_FILE (the id space ends at 4294967295)"; bad=1; fi
  fi

  say "== 1.3 H1 (OpenCode under its own user)"
  # as the Bridge's user: root never runs a program that user can replace. cirak doctor exits 1 on any warning, so its exit code says nothing about this line.
  if ! as_bridge sh -c 'command -v cirak' >/dev/null 2>&1; then warn "cirak is not on PATH (of $BRIDGE_USER): the H1 line cannot be read"; bad=1
  else
    # no --from-unit: the Bridge is a systemd --user unit, which --from-unit asks the SYSTEM manager about (it finds no unit and prints no line). Plain doctor, as that user, reads the
    # Bridge's own configuration.
    out=$(as_bridge cirak doctor 2>&1 || true)
    s=$(grep -m1 'opencode user' <<<"$out" || true)
    if [ -z "$s" ]; then warn "cirak doctor gave no 'opencode user' line: H1 cannot be told"; bad=1
    else
      s=$(clean "$s" 300)
      case "$s" in
        warn*) warn "H1 is not done: $s"; bad=1 ;;
        # only doctor's positive answer is H1 done (cmd/cirak/opencodeuser.go: "the OpenCode server at <url> runs as uid <n>, not the Bridge's own user"). Every other ok line is an
        # ok about something that was not looked at ("was not checked", "is not a loopback address, so who runs it cannot be seen from this host", ...): a warning here.
        ok*"runs as uid "*"not the Bridge's own user"*) ok "$s" ;;
        ok*) warn "H1 was not answered (an ok line that is not 'runs as uid <n>, not the Bridge's own user' is not H1 done): $s"; bad=1 ;;
        *) warn "the H1 line is not understood: $s"; bad=1 ;;
      esac
    fi
  fi

  say "== the record (what rollback will trust)"
  d=$(dirname "$RECORD")
  if [ -e "$d" ]; then
    if is_dir "$d" && root_only "$d"; then ok "$d is root's and only root can write it"
    else warn "the record's directory $d is not a directory of root's that only root can write ($(owner "$d") $(mode "$d")): rollback could not trust what it holds; pick another with RECORD=, in a directory of root's"; bad=1; fi
  else say "will   make $d (root only) for the record"; fi
  if [ -e "$RECORD" ]; then
    if [ "$(st %F "$RECORD" || true)" = "regular file" ] && root_only "$RECORD"; then ok "the record $RECORD is root's"
    else warn "the record $RECORD is not a regular file of root's that only root can write: look at it first"; bad=1; fi
  fi

  say "== 1.4 files of the host"
  for s in "$TMPFILES_CONF:$TMPFILES_TEXT" "$DELEGATE_CONF:$DELEGATE_TEXT"; do
    d=${s%%:*}; s=${s#*:}
    if [ ! -e "$d" ]; then say "will   write $d"
    elif [ "$(cat "$d")" = "$s" ]; then ok "$d is as this script writes it"
    else warn "$d exists and is not what this script writes: look at it first"; bad=1; fi
  done
  say "note   $DELEGATE_CONF is HOST-WIDE: it gives cgroup delegation to every user's manager the next time that manager starts (cirak's manager is not restarted by this script, so it does not apply to it until the host restarts or its manager does). daemon-reload is the only systemctl call that follows it"
  if daemon_up; then ok "the rootless daemon of $DAEMON_USER is active and answers on $SOCK"
  elif is_sock "$SOCK"; then say "note   $SOCK exists but the daemon does not answer (a left-over file, not a running daemon): apply starts it"
  else say "note   the socket $SOCK appears when the rootless daemon is up"; fi
  # dockerd comes from the host's PATH (docker-ce-rootless-extras ships none): looked for as root, never run, so that check says it before apply creates anything
  if ! command -v dockerd >/dev/null 2>&1; then warn "dockerd is not on the PATH ($PATH): docker-ce-rootless-extras takes the daemon from the system Docker's package (docker-ce); without it the rootless daemon cannot start"; bad=1; fi
  if user_exists "$DAEMON_USER"; then
    dv=$(dockerd_version)
    if [ -z "$dv" ]; then warn "cannot read 'dockerd --version' as $DAEMON_USER (dockerd is taken from the host's PATH): the netns drop-in cannot be decided"; bad=1
    elif netns_needed "$dv"; then
      if has_netns_dropin; then ok "dockerd $dv is older than $NETNS_FIX_BELOW and the drop-in that turns the detached network namespace off is in place"
      else say "will   write the drop-in docker.service.d/netns.conf for $DAEMON_USER (dockerd $dv is older than $NETNS_FIX_BELOW: Docker's rootless wrapper turns --detach-netns on, which that dockerd cannot use)"; fi
    else ok "dockerd $dv needs no netns drop-in"; fi
  else say "note   dockerd's version is read, and the netns drop-in decided, once $DAEMON_USER exists"; fi

  say "== disk"
  m=$(df --output=avail -B1 "$SD" 2>/dev/null | tail -1 | tr -d ' ' || true)
  case "$m" in ''|*[!0-9]*) warn "the free disk of $SD cannot be read"; bad=1 ;;
    *) if [ "$m" -ge $((WATERMARK_GIB * 1073741824)) ]; then ok "free disk under $SD: $((m / 1073741824)) GiB, the provider's watermark is $WATERMARK_GIB GiB (the packages and the image need more)"
       else warn "free disk under $SD is $((m / 1073741824)) GiB: under the provider's watermark of $WATERMARK_GIB GiB (workspace_quota)"; bad=1; fi ;;
  esac
  return $bad
}

# ---- apply -------------------------------------------------------------------------------------------------------------------------------------------------
recorded() {
  local d; d=$(dirname "$RECORD")
  [ -d "$d" ] || { mkdir -p "$d"; chmod 0700 "$d"; }
  root_only "$d" || die "the record's directory $d is not root's: stopping before more is changed"
  grep -qxF "$1" "$RECORD" 2>/dev/null || (umask 077; printf '%s\n' "$1" >> "$RECORD")
}

write_file() { # write_file <path> <text>: root's own file, replaced whole, never partly
  local t; install -d -m 0755 "$(dirname "$1")"
  t=$(mktemp "$1.XXXXXX"); printf '%s\n' "$2" > "$t"; chmod 0644 "$t"; mv -f "$t" "$1"
}

do_packages() {
  local miss; miss=$(missing_packages | paste -sd' ' - || true)
  [ -z "$miss" ] || {
    # shellcheck disable=SC2086
    # NEEDRESTART_MODE=l: needrestart (Ubuntu's default) would otherwise restart the services that use a replaced library, docker.service and hb-firewall among them; "l" only lists
    # them. It does not stop a package's own postinst from restarting a unit: the comparison after apply is the proof for that.
    DEBIAN_FRONTEND=noninteractive NEEDRESTART_MODE=l apt-get install -y $miss
    ok "installed: $miss"; recorded "packages=$miss"
  }
}
do_user() {
  if ! user_exists "$DAEMON_USER"; then
    useradd --system --create-home --home-dir "$DAEMON_HOME" --shell /usr/sbin/nologin "$DAEMON_USER"
    recorded "user=$DAEMON_USER"
  fi
  [ "$(id -nG "$DAEMON_USER")" = "$DAEMON_USER" ] || die "$DAEMON_USER is in another group than its own"
  if [ -z "$(subrange "$SUBUID_FILE" "$DAEMON_USER")$(subrange "$SUBGID_FILE" "$DAEMON_USER")" ]; then
    local r; r=$(free_range) || die "no free block of $SUBID_COUNT ids is left (the id space ends at 4294967295); nothing more was changed"
    usermod --add-subuids "$r" --add-subgids "$r" "$DAEMON_USER"
    recorded "subids=$r"
  fi
  [ "$(subrange "$SUBUID_FILE" "$DAEMON_USER")" = "$(subrange "$SUBGID_FILE" "$DAEMON_USER")" ] || die "the ranges of $DAEMON_USER differ in the two files"
  ok "user $DAEMON_USER ready"
}
do_files() {
  local fresh=0
  [ -e "$TMPFILES_CONF" ] || { write_file "$TMPFILES_CONF" "$TMPFILES_TEXT"; recorded "tmpfiles=$TMPFILES_CONF"; fresh=1; }
  if [ $fresh = 1 ] || ! is_dir "$SOCK_DIR"; then systemd-tmpfiles --create "$TMPFILES_CONF"; fi
  [ -e "$DELEGATE_CONF" ] || { write_file "$DELEGATE_CONF" "$DELEGATE_TEXT"; recorded "delegate=$DELEGATE_CONF"; systemctl daemon-reload; }
  ok "the tmpfiles entry and the delegation are in place"
}
# A socket file is not a running daemon: the unit's state and the API answer, not the file (a failed first start leaves the file).
daemon_up() { user_exists "$DAEMON_USER" && daemon_ctl is-active --quiet docker >/dev/null 2>&1 && docker_as "$DAEMON_USER" version --format '{{.Server.APIVersion}}' >/dev/null 2>&1; }
dockerd_version() { as_daemon dockerd --version 2>/dev/null | sed -n 's/^Docker version \([0-9][0-9.]*\).*/\1/p' | head -1 || true; }
netns_needed() { ! version_ge "$1" "$NETNS_FIX_BELOW"; }
has_netns_dropin() { as_daemon sh -c 'grep -rqs "^Environment=DOCKERD_ROOTLESS_ROOTLESSKIT_DETACH_NETNS=false\$" "$HOME/.config/systemd/user/docker.service.d"' >/dev/null 2>&1; }
journal_tail() { # the lines of the daemon's journal that say why it did not come up, through the filter: root's terminal gets plain characters only
  local l
  say "note   the last lines of the daemon's journal follow; they come from $DAEMON_USER's own journal, which that user can write: they are data, not instructions:"
  while IFS= read -r l; do say "journal $(clean "$l" 200)"; done < <(journalctl --user --machine="$DAEMON_USER@.host" -u docker -n 25 --no-pager 2>&1 | tail -25 || true)
}
# The daemon did not come up: say why, and still make the comparison (a failed start must not hide a move of the system Docker, the firewall or the Bridge's manager).
fail_daemon() {
  local after; warn "$1"; journal_tail
  after=$(snapshot)
  if [ "$before" != "$after" ]; then warn "something this script must not move moved:"; diff <(printf '%s\n' "$before") <(printf '%s\n' "$after") || true; die "the rootless daemon did not come up, and the system Docker, the firewall or $BRIDGE_USER's manager changed during apply"; fi
  ok "the system Docker, the firewall and $BRIDGE_USER's manager are exactly as before"
  die "the rootless daemon of $DAEMON_USER did not come up (the journal is above); fix that, then run apply again (it can be repeated), or go back with: $0 rollback"
}
do_daemon() {
  local dir=$DAEMON_HOME/.config/systemd/user/docker.service.d f i changed=0 dv; f=$dir/socket.conf
  [ "$(loginctl show-user "$DAEMON_USER" -p Linger --value 2>/dev/null || true)" = yes ] || { loginctl enable-linger "$DAEMON_USER"; recorded "linger=$DAEMON_USER"; }
  if ! as_daemon test -r "$DAEMON_HOME/.config/systemd/user/docker.service"; then
    # machinectl shell says success although the setup tool failed: its exit code is not trusted, the unit it must have made is looked at
    machinectl shell "$DAEMON_USER@" "$SETUPTOOL" install || true
    as_daemon test -r "$DAEMON_HOME/.config/systemd/user/docker.service" || die "the setup tool made no docker.service for $DAEMON_USER (machinectl shell reports success even when it failed): run $SETUPTOOL install as $DAEMON_USER by hand and read what it says, then run apply again; nothing more was changed"
    recorded "rootless=installed"; changed=1
  fi
  if [ "$(as_daemon cat "$f" 2>/dev/null || true)" != "$OVERRIDE_TEXT" ]; then
    printf '%s\n' "$OVERRIDE_TEXT" | as_daemon sh -c 'mkdir -p "$HOME/.config/systemd/user/docker.service.d" && cat > "$HOME/.config/systemd/user/docker.service.d/socket.conf"'
    changed=1
  fi
  dv=$(dockerd_version)
  [ -n "$dv" ] || die "cannot read 'dockerd --version' as $DAEMON_USER: the netns drop-in cannot be decided (dockerd comes from the host's PATH); nothing more was changed"
  if netns_needed "$dv" && ! has_netns_dropin; then # dockerd before 29.5.0 with Docker's rootless wrapper: iptables runs outside the daemon's own namespace and fails
    printf '%s\n' "$NETNS_TEXT" | as_daemon sh -c 'mkdir -p "$HOME/.config/systemd/user/docker.service.d" && cat > "$HOME/.config/systemd/user/docker.service.d/netns.conf"'
    changed=1
  fi
  daemon_up || changed=1
  if [ $changed = 1 ]; then # only a daemon that is not already as wanted is restarted: the rootless daemon of cirak-ws, a unit of cirak-ws's own manager
    daemon_ctl daemon-reload
    daemon_ctl reset-failed docker >/dev/null 2>&1 || true # a unit that failed once is refused by the start limit until it is reset
    daemon_ctl restart docker || true
  fi
  daemon_ctl is-enabled --quiet docker || daemon_ctl enable docker || true
  for i in $(seq 1 "$WAIT_TRIES"); do daemon_up && break; sleep "$WAIT_STEP"; done # a daemon that does not come up is waited for 20 s (40 x 0.5 s); a test shortens it (CI-TIME, #3079)
  daemon_up || fail_daemon "the rootless daemon of $DAEMON_USER is not active or does not answer on $SOCK"
  is_sock "$SOCK" || fail_daemon "the daemon answers but did not make $SOCK"
  ok "the rootless daemon listens on $SOCK"
}
do_state_dir() { # the owner sets its own lists
  local d
  has_entry "user:$DAEMON_USER:--x" "$SD" || { as_bridge setfacl -m "u:$DAEMON_USER:--x" -- "$SD"; recorded "stateacl=$SD"; }
  while IFS= read -r d; do # preflight refused an ancestor that cirak-ws cannot search; this is the same rule again, and nothing above state_dir is changed (D109)
    searchable_for_daemon "$d" || die "$d is not searchable for $DAEMON_USER and this script does not change it: nothing more was changed"
  done < <(ancestors "$SD")
  ok "$DAEMON_USER may search $SD"
}

# ---- verify (1.5, 2.2) ------------------------------------------------------------------------------------------------------------------------------------
FAILS=0
private() { # private <name> <path>: with a positive control, so that a missing thing cannot pass the probe
  if as_bridge test -e "$2"; then
    expect "control: $BRIDGE_USER reads $1" as_bridge test -r "$2"
    denied "$DAEMON_USER cannot read $1" as_daemon test -r "$2"
  else say "note   $1 does not exist yet: that probe is skipped, not passed"; fi
}
expect() { if "${@:2}" >/dev/null 2>&1; then ok "$1"; else warn "FAILED: $1"; FAILS=$((FAILS+1)); fi; }
denied() { if "${@:2}" >/dev/null 2>&1; then warn "FAILED, it was allowed: $1"; FAILS=$((FAILS+1)); else ok "$1"; fi; }
version_ge() { [ "$(printf '%s\n%s\n' "$1" "$2" | sort -V | head -1)" = "$2" ]; } # version_ge a b: a >= b
exact_list() { # exact_list <path> <line>...: getfacl prints exactly these entries (comments and blank lines left out), nothing else
  local p=$1 want got; shift
  got=$(as_bridge getfacl -p -c -- "$p" 2>/dev/null | grep -v '^$' | sort) || return 1
  want=$(printf '%s\n' "$@" | sort)
  [ "$got" = "$want" ]
}
docker_as() { local u=$1; shift; as_user "$u" env DOCKER_HOST="unix://$SOCK" docker "$@"; }

verify() {
  local info ver api min free cfs
  FAILS=0
  expect "the socket exists" is_sock "$SOCK"
  expect "the socket is 660 and $DAEMON_USER's" test "$(mode "$SOCK")/$(owner "$SOCK")" = "660/$DAEMON_USER"
  expect "the socket's list is exactly the Bridge's rw-" exact_list "$SOCK" "user::rw-" "user:$BRIDGE_USER:rw-" "group::---" "mask::rw-" "other::---"
  expect "the socket's directory is 710 and exactly the Bridge's --x" test "$(mode "$SOCK_DIR")/$(owner "$SOCK_DIR")" = "710/$DAEMON_USER"
  expect "the directory's list is exactly the Bridge's --x" exact_list "$SOCK_DIR" "user::rwx" "user:$BRIDGE_USER:--x" "group::---" "mask::--x" "other::---" "default:user::rw-" "default:user:$BRIDGE_USER:rw-" "default:group::---" "default:mask::rw-" "default:other::---"
  info=$(docker_as "$DAEMON_USER" info --format '{{json .SecurityOptions}}' 2>/dev/null || true)
  case "$info" in *'"name=rootless"'*) ok "the daemon is rootless" ;; *) warn "FAILED: the daemon does not say name=rootless"; FAILS=$((FAILS+1)) ;; esac
  # LIMITS-2 (ADR-022 A2 5.2): the daemon says whether it can limit CPU. A rootless daemon can only where the cpu controller is delegated to its user's manager (Delegate=cpu ... in $DELEGATE_CONF);
  # without it the daemon refuses a container made with a CPU limit ("NanoCPUs can not be set, as your kernel does not support CPU CFS scheduler or the cgroup is not mounted"), and every workspace is.
  cfs=$(docker_as "$DAEMON_USER" info --format '{{.CPUCfsQuota}}' 2>/dev/null || true)
  case "$cfs" in
    true) ok "the daemon can limit CPU (the cpu controller is delegated to $DAEMON_USER's manager)" ;;
    *) warn "FAILED: the daemon cannot limit CPU (CpuCfsQuota is '$cfs'): a workspace cannot be made with a CPU limit; delegate the cpu controller (Delegate=cpu cpuset io memory pids in $DELEGATE_CONF), log $DAEMON_USER's manager out and in, and run verify again"; FAILS=$((FAILS+1)) ;;
  esac
  ver=$(docker_as "$DAEMON_USER" version --format 'server {{.Server.Version}} API {{.Server.APIVersion}} min {{.Server.MinAPIVersion}}' 2>/dev/null || true)
  api=$(printf '%s\n' "$ver" | sed -n 's/.* API \([0-9.]*\) min .*/\1/p'); min=$(printf '%s\n' "$ver" | sed -n 's/.* min \([0-9.]*\).*/\1/p')
  if [ -n "$api" ] && [ -n "$min" ] && version_ge "$api" "$API_WANT" && version_ge "$API_WANT" "$min"; then ok "API $api (min $min) includes v$API_WANT"; else warn "FAILED: the server's API range ($ver) does not include v$API_WANT"; FAILS=$((FAILS+1)); fi
  expect "$BRIDGE_USER connects to the socket" docker_as "$BRIDGE_USER" version --format '{{.Server.APIVersion}}'
  if user_exists "$OC_USER"; then denied "$OC_USER cannot connect" docker_as "$OC_USER" version --format '{{.Server.APIVersion}}'; else say "note   no user $OC_USER: that probe is skipped"; fi
  if user_exists "$STRANGER"; then denied "$STRANGER cannot connect" docker_as "$STRANGER" version --format '{{.Server.APIVersion}}'; else say "note   no user $STRANGER: that probe is skipped"; fi
  expect "$DAEMON_USER's entry on $SD is exactly --x" exact_list "$SD" "user::rwx" "user:$DAEMON_USER:--x" "group::---" "mask::--x" "other::---"
  expect "control: $DAEMON_USER runs a command" as_daemon test -r /
  denied "$DAEMON_USER cannot read or list $SD" as_daemon test -r "$SD"
  private "the profile store" "$SD/profiles"
  private "bridge-id" "$SD/bridge-id"
  free=$(df --output=avail -B1 "$SD" 2>/dev/null | tail -1 | tr -d ' ' || true)
  case "$free" in ''|*[!0-9]*) warn "FAILED: the free disk cannot be read"; FAILS=$((FAILS+1)) ;;
    *) if [ "$free" -ge $((WATERMARK_GIB * 1073741824)) ]; then ok "free disk $((free / 1073741824)) GiB, over the watermark of $WATERMARK_GIB GiB"; else warn "FAILED: free disk $((free / 1073741824)) GiB is under the provider's watermark of $WATERMARK_GIB GiB"; FAILS=$((FAILS+1)); fi ;;
  esac
  [ "$FAILS" = 0 ] || die "$FAILS probe(s) failed; send this output, or go back with: $0 rollback"
  ok "all probes passed"
}

# ---- rollback: only what the record says ---------------------------------------------------------------------------------------------------------------------
# One line of the record, printed so that a planted one cannot paint the terminal.
clean() { printf '%s' "${1:0:${2:-80}}" | tr -c "A-Za-z0-9 ._/=:,+@'-" '?'; }   # clean <text> [width]: only plain characters reach root's terminal
# rollback runs as root, so it takes nothing from the record that this script did not itself write: the record and its directory are root's and closed to others, every line is one
# of the closed keys, and every value is one of this script's own fixed paths, state_dir and its real ancestors, or a range of exactly the size it makes. A bad line refuses the whole
# record before anything is undone.
check_record() {
  local line k v bad=0 anc rx='^([1-9][0-9]*)-([1-9][0-9]*)$'
  local d; d=$(dirname "$RECORD")
  if ! { is_dir "$d" && root_only "$d"; }; then warn "refusing the record: the record's directory $d is not a directory of root's that only root can write ($(owner "$d") $(mode "$d"))"; return 1; fi
  [ "$(st %F "$RECORD" || true)" = "regular file" ] || { warn "refusing the record: $RECORD is not a regular file"; return 1; }
  [ "$(owner "$RECORD")" = root ] || { warn "refusing the record: $RECORD is not root's (it belongs to '$(owner "$RECORD")')"; return 1; }
  root_only "$RECORD" || { warn "refusing the record: $RECORD is writable by its group or by others (mode $(mode "$RECORD"))"; return 1; }
  anc=$(ancestors "$SD")
  while IFS= read -r line || [ -n "$line" ]; do
    case "$line" in *=*) k=${line%%=*}; v=${line#*=} ;; *) warn "refusing the record: '$(clean "$line")' is not a line this script wrote"; bad=1; continue ;; esac
    case "$k" in
      tmpfiles)  [ "$v" = "$TMPFILES_CONF" ] || { warn "refusing the record: '$(clean "$line")': $(clean "$v") is not a path this script wrote"; bad=1; } ;;
      delegate)  [ "$v" = "$DELEGATE_CONF" ] || { warn "refusing the record: '$(clean "$line")': $(clean "$v") is not a path this script wrote"; bad=1; } ;;
      stateacl)  [ "$v" = "$SD" ] || { warn "refusing the record: '$(clean "$line")': $(clean "$v") is not a path this script wrote"; bad=1; } ;;
      ancestoracl) grep -xF -- "$v" <<<"$anc" >/dev/null || { warn "refusing the record: '$(clean "$line")': $(clean "$v") is not a path this script wrote"; bad=1; } ;;
      subids)    if [[ $v =~ $rx ]] && [ "${BASH_REMATCH[1]}" -ge "$SUBID_FLOOR" ] && [ $((BASH_REMATCH[2] - BASH_REMATCH[1] + 1)) = "$SUBID_COUNT" ] && [ "${BASH_REMATCH[2]}" -le 4294967295 ]; then :
                 else warn "refusing the record: '$(clean "$line")': $(clean "$v") is not a range this script made"; bad=1; fi ;;
      packages)  [[ $v =~ ^[a-z0-9][a-z0-9.+-]*( [a-z0-9][a-z0-9.+-]*)*$ ]] || { warn "refusing the record: '$(clean "$line")' is not a line this script wrote"; bad=1; } ;;
      user|linger) [ "$v" = "$DAEMON_USER" ] || { warn "refusing the record: '$(clean "$line")' is not a line this script wrote"; bad=1; } ;;
      rootless)  [ "$v" = installed ] || { warn "refusing the record: '$(clean "$line")' is not a line this script wrote"; bad=1; } ;;
      *) warn "refusing the record: '$(clean "$line")' is not a line this script wrote"; bad=1 ;;
    esac
  done < "$RECORD"
  return $bad
}

rollback() {
  local k v before after
  [ -r "$RECORD" ] || die "no record of an apply ($RECORD): nothing to undo"
  check_record || die "refusing the record: nothing was undone (look at $RECORD and its directory; they must be root's and closed to others)"
  before=$(snapshot)
  if grep -qx 'rootless=installed' "$RECORD"; then
    daemon_ctl disable --now docker 2>/dev/null || true
    say "note   the rootless setup stays installed for $DAEMON_USER; remove it as that user: $SETUPTOOL uninstall"
  fi
  while IFS='=' read -r k v; do
    case "$k" in
      stateacl|ancestoracl) as_bridge setfacl -x "u:$DAEMON_USER" -- "$v" || warn "could not remove the entry on $v" ;;
      tmpfiles) rm -f -- "$v"; rm -f -- "$SOCK"; rmdir -- "$SOCK_DIR" 2>/dev/null || true
                say "note   $DAEMON_HOME/.config/systemd/user/docker.service.d/socket.conf and netns.conf (if apply wrote it) still sit in $DAEMON_USER's docker.service.d: socket.conf points the daemon at $SOCK; remove them as $DAEMON_USER, or the daemon will not start" ;;
      delegate) rm -f -- "$v"; systemctl daemon-reload ;;
      subids) usermod --del-subuids "$v" --del-subgids "$v" "$DAEMON_USER" || warn "could not remove the range $v" ;;
      packages) say "note   packages installed by apply stay: $v (remove them yourself if nothing else uses them)" ;;
      user) say "note   user $DAEMON_USER and its home stay (the daemon's data): userdel -r $DAEMON_USER when you want it gone" ;;
    esac
  done < "$RECORD"
  ! grep -qx "linger=$DAEMON_USER" "$RECORD" || loginctl disable-linger "$DAEMON_USER" || true
  after=$(snapshot)
  [ "$before" = "$after" ] || { warn "something this script must not move moved:"; diff <(printf '%s\n' "$before") <(printf '%s\n' "$after") || true; die "the system Docker, the firewall or $BRIDGE_USER's manager changed during rollback"; }
  rm -f -- "$RECORD" # only after the comparison: a rollback that failed it keeps its record and can be repeated
  ok "undone what apply recorded"
}

case "${1:-check}" in
  check) if preflight; then say; ok "ready: run $0 apply"; else say; die "fix the warnings above first; nothing was changed"; fi ;;
  apply)
    preflight || die "fix the warnings above first; nothing was changed"
    before=$(snapshot)
    do_packages; do_user; do_files; do_daemon; do_state_dir
    after=$(snapshot)
    [ "$before" = "$after" ] || { warn "something this script must not move moved:"; diff <(printf '%s\n' "$before") <(printf '%s\n' "$after") || true; die "the system Docker, the firewall or $BRIDGE_USER's manager changed during apply"; }
    ok "the system Docker, the firewall and $BRIDGE_USER's manager are exactly as before"
    verify ;;
  verify) verify ;;
  rollback) rollback ;;
  *) die "usage: $0 check|apply|verify|rollback" ;;
esac
