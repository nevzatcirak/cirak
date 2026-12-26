#!/usr/bin/env bash
# The stubs of scripts/ops/workspace-host.sh's tests (task #1692). One file, one function per tool, called as `workspacehost_stubs.sh <tool> args...` through a wrapper of that name.
#
# They are meant to be AS STRICT AS THE REAL TOOLS: an argument list a real tool would refuse, or that the script was never meant to send, exits 2 with a line "stub: REFUSED ..." and that line
# is also written to $W/refused.log, which every test asserts is empty. Nothing is accepted "because it is probably fine". Every call is logged in $W/calls.log (a tool, then its argv).
# The world is the directory $W: passwd, pkgs, subuid/subgid, meta/<path> (owner group mode type), acl/<path>, units, the daemon's home as real files.
set -u
T=$1; shift
LOG=$W/calls.log
printf '%s %s\n' "$T" "$*" >> "$LOG"
refuse() { printf 'stub: REFUSED %s %s\n' "$T" "$*" >&2; printf '%s %s\n' "$T" "$*" >> "$W/refused.log"; exit 2; }
enc() { printf '%s' "$1" | sed 's#/#%#g'; }
who() { printf '%s' "${WHOAMI:-root}"; }
user_line() { grep -m1 "^$1:" "$W/passwd" 2>/dev/null; }
meta_of() { cat "$W/meta/$(enc "$1")" 2>/dev/null; }
set_meta() { mkdir -p "$W/meta"; printf '%s %s %s %s\n' "$2" "$3" "$4" "$5" > "$W/meta/$(enc "$1")"; }
bits() { local n=0 s=$1; case $s in r*) n=$((n+4));; esac; case $s in ?w*) n=$((n+2));; esac; case $s in ??x) n=$((n+1));; esac; echo $n; }
perm_str() { local n=$1; printf '%s%s%s' "$([ $((n&4)) != 0 ] && echo r || echo -)" "$([ $((n&2)) != 0 ] && echo w || echo -)" "$([ $((n&1)) != 0 ] && echo x || echo -)"; }

# access lists: the stored list, or the three entries of the mode
acl_get() {
  local f="$W/acl/$(enc "$1")" own grp mode type
  if [ -f "$f" ]; then cat "$f"; return; fi
  read -r own grp mode type < "$W/meta/$(enc "$1")" || return 1
  printf 'user::%s\ngroup::%s\nother::%s\n' "$(perm_str $(( (8#$mode >> 6) & 7 )))" "$(perm_str $(( (8#$mode >> 3) & 7 )))" "$(perm_str $(( 8#$mode & 7 )))"
}
acl_put() { # acl_put path <<< list ; also moves the mode's group bits to the mask, as the kernel does
  local p=$1 own grp mode type m data
  data=$(cat)  # all of stdin first: the writer of the pipe may still be reading the very file this call replaces
  mkdir -p "$W/acl"; printf '%s\n' "$data" > "$W/acl/$(enc "$p")"
  read -r own grp mode type < "$W/meta/$(enc "$p")"
  m=$(grep '^mask::' "$W/acl/$(enc "$p")" | cut -d: -f3)
  if [ -n "$m" ]; then set_meta "$p" "$own" "$grp" "$(printf '%o' $(( (8#$mode & ~8#070) | ($(bits "$m") << 3) )))" "$type"; fi
}
can() { # can <user> <r|w|x> <path>: the path itself, not its ancestors
  local u=$1 want=$2 p=$3 own grp mode type e mask b=0 n
  [ "$u" = root ] && return 0
  read -r own grp mode type < "$W/meta/$(enc "$p")" || return 1
  case $want in r) n=4;; w) n=2;; x) n=1;; *) return 1;; esac
  if [ "$u" = "$own" ]; then b=$(( (8#$mode >> 6) & 7 ))
  else
    e=$(acl_get "$p" | grep -m1 "^user:$u:" | cut -d: -f3 || true)
    if [ -n "$e" ]; then mask=$(acl_get "$p" | grep '^mask::' | cut -d: -f3); b=$(( $(bits "$e") & $(bits "${mask:-rwx}") ))
    else b=$(( 8#$mode & 7 )); fi
  fi
  [ $((b & n)) != 0 ]
}
can_path() { # the path and every directory above it must be searchable
  local u=$1 want=$2 p=$3 d
  d=$p; while [ "$d" != / ] && [ -n "$d" ]; do d=$(dirname "$d"); [ -f "$W/meta/$(enc "$d")" ] && ! can "$u" x "$d" && return 1; done
  can "$u" "$want" "$p"
}

case $T in
  id)
    case "$*" in
      "-u") echo "${STUB_UID:-0}" ;;
      "-u "*) user_line "$2" | cut -d: -f2 || exit 1; user_line "$2" >/dev/null || exit 1 ;;
      "-nG "*) user_line "$2" >/dev/null || exit 1; user_line "$2" | cut -d: -f4 ;;
      [!-]*) user_line "$1" >/dev/null || exit 1; printf 'uid=%s(%s)\n' "$(user_line "$1" | cut -d: -f2)" "$1" ;;
      *) refuse "$@" ;;
    esac ;;
  getent)
    [ "$1" = passwd ] && [ $# = 2 ] || refuse "$@"
    l=$(user_line "$2") || exit 2; IFS=: read -r n uid home groups <<<"$l"; printf '%s:x:%s:%s::%s:/bin/sh\n' "$n" "$uid" "$uid" "$home" ;;
  uname) [ "$*" = -m ] || refuse "$@"; echo aarch64 ;;
  lsb_release) [ "$*" = -ds ] || refuse "$@"; echo "Ubuntu 24.04 LTS" ;;
  dpkg-query)
    [ $# = 3 ] && [ "$1" = -W ] && [ "$2" = '-f=${db:Status-Abbrev}' ] || refuse "$@"
    if grep -qxF "$3" "$W/pkgs" 2>/dev/null; then printf 'ii '; else exit 1; fi ;;
  apt-get)
    case "$1" in
      -s) [ "$2" = install ] && [ "$3" = -y ] && [ $# -ge 4 ] || refuse "$@"; shift 3
          [ -z "${STUB_APT_UNKNOWN:-}" ] || { echo "E: Unable to locate package $STUB_APT_UNKNOWN" >&2; exit 100; }
          if [ -f "$W/aptplan" ]; then cat "$W/aptplan"; else for p in "$@"; do printf 'Inst %s (1.0 Ubuntu:24.04/noble [arm64])\nConf %s (1.0 Ubuntu:24.04/noble [arm64])\n' "$p" "$p"; done; fi ;;
      install) [ "$2" = -y ] && [ $# -ge 3 ] || refuse "$@"; [ "${DEBIAN_FRONTEND:-}" = noninteractive ] || refuse "no DEBIAN_FRONTEND" "$@"
          [ "${NEEDRESTART_MODE:-}" = l ] || refuse "needrestart may restart services of the host (NEEDRESTART_MODE is not l)" "$@"
          shift 2; for p in "$@"; do grep -qxF "$p" "$W/pkgs" 2>/dev/null || echo "$p" >> "$W/pkgs"; done ;;
      *) refuse "$@" ;;
    esac ;;
  useradd)
    [ "$*" = "--system --create-home --home-dir $DAEMON_HOME --shell /usr/sbin/nologin $DAEMON_USER" ] || refuse "$@"
    user_line "$DAEMON_USER" >/dev/null && { echo "useradd: user '$DAEMON_USER' already exists" >&2; exit 9; }
    mkdir -p "$DAEMON_HOME"; printf '%s:%s:%s:%s\n' "$DAEMON_USER" 998 "$DAEMON_HOME" "$DAEMON_USER" >> "$W/passwd" ;;
  usermod)
    case "$1" in
      --add-subuids) [ "$3" = --add-subgids ] && [ "$2" = "$4" ] && [ $# = 5 ] || refuse "$@"
        case "$2" in [0-9]*-[0-9]*) ;; *) refuse "$@";; esac
        f=${2%-*}; l=${2#*-}; printf '%s:%s:%s\n' "$5" "$f" $((l-f+1)) >> "$SUBUID_FILE"; printf '%s:%s:%s\n' "$5" "$f" $((l-f+1)) >> "$SUBGID_FILE" ;;
      --del-subuids) [ "$3" = --del-subgids ] && [ "$2" = "$4" ] && [ $# = 5 ] || refuse "$@"
        f=${2%-*}; l=${2#*-}; for file in "$SUBUID_FILE" "$SUBGID_FILE"; do grep -vxF "$5:$f:$((l-f+1))" "$file" > "$file.new" || true; mv "$file.new" "$file"; done ;;
      *) refuse "$@" ;;
    esac ;;
  stat)
    [ "$1" = -c ] && [ $# = 4 ] && [ "$3" = -- ] || refuse "$@"
    if [ ! -f "$W/meta/$(enc "$4")" ]; then
      # a file or directory the script itself made under the world (the record, its directory): root made it, so it is root's, with the mode it really has
      case "$4" in "$W"/*) [ -e "$4" ] || { echo "stat: cannot statx '$4': No such file or directory" >&2; exit 1; }
        own=root; grp=root; mode=$(/usr/bin/stat -c %a -- "$4"); type=$(/usr/bin/stat -c %F -- "$4") ;;
        *) echo "stat: cannot statx '$4': No such file or directory" >&2; exit 1 ;;
      esac
    else read -r own grp mode type < "$W/meta/$(enc "$4")"; fi
    case "$2" in %a) echo "$mode" ;; %U) echo "$own" ;; %G) echo "$grp" ;; %F) echo "$type" ;; *) refuse "$@" ;; esac ;;
  df)
    case "$*" in
      "-h --output=avail /"|"-h --output=avail $SD") printf 'Avail\n%s\n' "$(( ${STUB_DISK_BYTES:-107374182400} / 1073741824 ))G" ;;
      "--output=avail -B1 $SD") printf 'Avail\n%s\n' "${STUB_DISK_BYTES:-107374182400}" ;;
      *) refuse "$@" ;;
    esac ;;
  runuser)
    [ "$1" = -u ] && [ -n "$2" ] && [ "$3" = -- ] && [ "$4" = env ] && [ "$5" = -i ] || refuse "$@"
    u=$2; shift 5
    user_line "$u" >/dev/null || { echo "runuser: user $u does not exist" >&2; exit 1; }
    [ "$PWD" = / ] || refuse "not run from /: $PWD"
    envs=(); while [ $# -gt 0 ]; do case "$1" in [A-Z]*=*) envs+=("$1"); shift ;; *) break ;; esac; done
    [ $# -gt 0 ] || refuse "no command"
    pass=(); for v in W STUBBIN REALBIN DAEMON_HOME DAEMON_USER BRIDGE_USER SD SOCK SOCK_DIR SETUPTOOL SUBUID_FILE SUBGID_FILE $(compgen -v STUB_); do pass+=("$v=${!v-}"); done
    exec env -i WHOAMI="$u" "${pass[@]}" "${envs[@]}" PATH="$STUBBIN:$REALBIN" "$@" ;;
  test)
    case "$1" in -r|-w|-x|-e) [ $# = 2 ] || refuse "$@" ;; *) refuse "$@" ;; esac
    if [ -f "$W/meta/$(enc "$2")" ]; then
      [ "$1" = -e ] && exit 0
      can_path "$(who)" "${1#-}" "$2"; exit $?
    fi
    exec /usr/bin/test "$@" ;;
  setfacl)
    [ "$(who)" != root ] || refuse "setfacl as root: an access list is set by the owner of the file"
    case "$1" in
      -m) [ "$3" = -- ] && [ $# = 4 ] || refuse "$@"
          case "$2" in u:[a-z]*:[r-][w-][x-]) ;; *) refuse "$@" ;; esac
          p=$4; [ -f "$W/meta/$(enc "$p")" ] || { echo "setfacl: $p: No such file or directory" >&2; exit 1; }
          read -r own grp mode type < "$W/meta/$(enc "$p")"; [ "$own" = "$(who)" ] || { echo "setfacl: $p: Operation not permitted" >&2; exit 1; }
          un=${2#u:}; un=${un%%:*}; pm=${2##*:}
          { acl_get "$p" | grep -v "^user:$un:" | grep -v '^mask::'; echo "user:$un:$pm"; } > "$W/tmp.acl"
          # the mask is the union of the group class
          m=0; for e in $(grep -E '^(user:[^:]+|group):' "$W/tmp.acl" | cut -d: -f3); do m=$(( m | $(bits "$e") )); done
          { sort -t: -k1,1 -k2,2 "$W/tmp.acl" | grep -v '^$'; echo "mask::$(perm_str $m)"; } | acl_put "$p" ;;
      -x) [ "$3" = -- ] && [ $# = 4 ] || refuse "$@"
          case "$2" in u:[a-z]*) ;; *) refuse "$@" ;; esac
          p=$4; read -r own grp mode type < "$W/meta/$(enc "$p")"; [ "$own" = "$(who)" ] || { echo "setfacl: Operation not permitted" >&2; exit 1; }
          un=${2#u:}; acl_get "$p" | grep -v "^user:$un:" | grep -v '^mask::' | acl_put "$p"
          if ! acl_get "$p" | grep -qE '^(user:[^:]+|group):'; then /bin/rm -f "$W/acl/$(enc "$p")"; fi ;;
      *) refuse "$@" ;;
    esac ;;
  getfacl)
    [ "$1" = -p ] && [ "$2" = -c ] && [ "$3" = -- ] && [ $# = 4 ] || refuse "$@"
    [ -f "$W/meta/$(enc "$4")" ] || { echo "getfacl: $4: No such file or directory" >&2; exit 1; }
    acl_get "$4"; [ ! -f "$W/dacl/$(enc "$4")" ] || sed 's/^/default:/' "$W/dacl/$(enc "$4")" ;;
  systemd-tmpfiles)
    [ "$1" = --create ] && [ $# = 2 ] || refuse "$@"
    [ -f "$2" ] || { echo "no file $2" >&2; exit 1; }
    while IFS= read -r l; do
      set -- $l
      case "$1" in
        d) [ $# = 6 ] || refuse "tmpfiles line: $l"; set_meta "$2" "$4" "$5" "${3#0}" directory ;;
        a+) [ $# = 7 ] && [ "$3" = - ] && [ "$4" = - ] && [ "$5" = - ] && [ "$6" = - ] || refuse "tmpfiles line: $l"
            IFS=, read -ra parts <<<"$7"
            for part in "${parts[@]}"; do
              case "$part" in
                u:[a-z]*:[r-][w-][x-]) un=${part#u:}; un=${un%%:*}; pm=${part##*:}
                  { acl_get "$2" | grep -v '^mask::'; echo "user:$un:$pm"; echo "mask::$pm"; } | acl_put "$2" ;;
                d:*) mkdir -p "$W/dacl"; echo "${part#d:}" | sed 's/^u::/user::/; s/^u:/user:/; s/^g::/group::/; s/^m::/mask::/; s/^o::/other::/' >> "$W/dacl/$(enc "$2")" ;;
                *) refuse "tmpfiles acl: $part" ;;
              esac
            done ;;
        *) refuse "tmpfiles line: $l" ;;
      esac
    done < "$2" ;;
  loginctl)
    case "$1" in
      enable-linger|disable-linger) [ $# = 2 ] || refuse "$@"; user_line "$2" >/dev/null || exit 1; echo "$1 $2" >> "$W/linger" ;;
      show-user) [ $# = 5 ] && [ "$3" = -p ] && [ "$4" = Linger ] && [ "$5" = --value ] || refuse "$@"; user_line "$2" >/dev/null || exit 1
        if [ "$(grep -E " $2\$" "$W/linger" 2>/dev/null | tail -1 | cut -d' ' -f1)" = enable-linger ]; then echo yes; else echo no; fi ;;
      *) refuse "$@" ;;
    esac ;;
  machinectl)
    [ "$1" = shell ] && [ "$2" = "$DAEMON_USER@" ] && [ "$3" = "$SETUPTOOL" ] && [ "$4" = install ] && [ $# = 4 ] || refuse "$@"
    [ -z "${STUB_MACHINECTL_LIES:-}" ] || { echo "[ERROR] the setup tool failed" >&2; exit 0; } # machinectl shell reports success although the tool failed
    grep -q "enable-linger $DAEMON_USER" "$W/linger" 2>/dev/null || { echo "machinectl: no user manager" >&2; exit 1; }
    mkdir -p "$DAEMON_HOME/.config/systemd/user"; : > "$DAEMON_HOME/.config/systemd/user/docker.service"
    echo "[INFO] Installed docker.service successfully." ;;
  systemctl)
    case "$1" in
      daemon-reload) [ $# = 1 ] || refuse "$@"; echo "system daemon-reload" >> "$W/units.log"
        [ -z "${STUB_MOVE_FIREWALL_ON_RELOAD:-}" ] || echo "chain forward {}" >> "$W/nft.rules" ;;
      show) # show -p A -p B UNIT: the system manager only; a user manager is asked with --machine
        shift; props=(); while [ "$1" = -p ]; do props+=("$2"); shift 2; done
        [ $# = 1 ] && [ ${#props[@]} -gt 0 ] || refuse "show $*"
        f="$W/units/$1.show"; [ -f "$f" ] || { echo "Unit $1 could not be found." >&2; exit 1; }
        for pr in "${props[@]}"; do grep -m1 "^$pr=" "$f" || true; done ;;
      --user) # --user --machine=U@.host VERB ...
        case "$2" in --machine=*@.host) ;; *) refuse "$@" ;; esac
        mach=${2#--machine=}; mach=${mach%@.host}; shift 2
        case "$1" in
          cat) echo "Cannot use --machine= with cat" >&2; refuse "cat with --machine: $*" ;;
          daemon-reload) [ $# = 1 ] || refuse "$@" ;;
          reset-failed) [ "$mach" = "$DAEMON_USER" ] && [ "$2" = docker ] && [ $# = 2 ] || refuse "$@"; echo reset-failed >> "$W/units.log" ;;
          is-active) [ "$mach" = "$DAEMON_USER" ] && [ "$2" = --quiet ] && [ "$3" = docker ] && [ $# = 3 ] || refuse "$@"; [ -f "$W/run/docker-active" ] ;;
          restart) [ "$mach" = "$DAEMON_USER" ] && [ "$2" = docker ] && [ $# = 2 ] || refuse "restart of anything but cirak-ws's docker: $mach $*"
            if [ -n "${STUB_START_LIMIT:-}" ] && ! grep -q '^reset-failed' "$W/units.log" 2>/dev/null; then echo "Job for docker.service failed: start request repeated too quickly" >&2; exit 1; fi
            [ -z "${STUB_DAEMON_NO_START:-}" ] || exit 0 # the unit is "started" and the daemon dies: nothing is active, no socket is made
            mkdir -p "$W/run"; touch "$W/run/docker-active"
            set_meta "$SOCK_DIR" "$DAEMON_USER" "$DAEMON_USER" 710 directory
            set_meta "$SOCK" "$DAEMON_USER" "$DAEMON_USER" 660 socket
            mkdir -p "$W/acl"; printf 'user::rw-\nuser:%s:rw-\ngroup::---\nmask::rw-\nother::---\n' "$BRIDGE_USER" > "$W/acl/$(enc "$SOCK")"
            [ -z "${STUB_MOVE_DOCKER:-}" ] || printf 'MainPID=999\nActiveEnterTimestampMonotonic=777\n' > "$W/units/docker.service.show"
            [ -z "${STUB_MOVE_MANAGER:-}" ] || printf 'MainPID=998\nActiveEnterTimestampMonotonic=7\n' > "$W/units/user@1000.service.show"
            [ -z "${STUB_MOVE_FIREWALL:-}" ] || { echo "chain forward {}" >> "$W/nft.rules"; echo "-A FORWARD -j DROP" >> "$W/iptables.rules"; } ;;
          enable) [ "$mach" = "$DAEMON_USER" ] && [ "$2" = docker ] && [ $# = 2 ] || refuse "$@"; mkdir -p "$W/run"; touch "$W/run/docker-enabled" ;;
          is-enabled) [ "$mach" = "$DAEMON_USER" ] && [ "$2" = --quiet ] && [ "$3" = docker ] && [ $# = 3 ] || refuse "$@"; [ -f "$W/run/docker-enabled" ] ;;
          disable) [ "$mach" = "$DAEMON_USER" ] && [ "$2" = --now ] && [ "$3" = docker ] && [ $# = 3 ] || refuse "$@"; /bin/rm -f "$W/run/docker-enabled" "$W/run/docker-active" ;;
          *) refuse "$@" ;;
        esac ;;
      *) refuse "$@" ;;
    esac ;;
  journalctl)
    [ "$1" = --user ] && [ "$2" = "--machine=$DAEMON_USER@.host" ] && [ "$3" = -u ] && [ "$4" = docker ] && [ "$5" = -n ] && [ "$6" = 25 ] && [ "$7" = --no-pager ] && [ $# = 7 ] || refuse "$@"
    [ -f "$W/journal" ] && cat "$W/journal"; exit 0 ;;
  dockerd)
    [ "$1" = --version ] && [ $# = 1 ] || refuse "$@"
    [ "$(who)" = "$DAEMON_USER" ] || refuse "dockerd run by $(who)"
    [ "${STUB_DOCKERD_VERSION:-29.1.3}" != none ] || { echo "dockerd: command not found" >&2; exit 127; }
    printf 'Docker version %s, build 0123abc\n' "${STUB_DOCKERD_VERSION:-29.1.3}" ;;
  docker)
    [ "${DOCKER_HOST:-}" = "unix://$SOCK" ] || refuse "DOCKER_HOST=${DOCKER_HOST:-}"
    can_path "$(who)" r "$SOCK" && can_path "$(who)" w "$SOCK" || { echo "permission denied while trying to connect to the Docker daemon socket" >&2; exit 1; }
    [ -f "$W/run/docker-active" ] || { echo "Cannot connect to the Docker daemon" >&2; exit 1; }
    case "$1" in
      info) [ "$2" = --format ] && [ $# = 3 ] || refuse "$@"
        case "$3" in
          '{{json .SecurityOptions}}') echo "${STUB_SECURITY:-[\"name=seccomp,profile=builtin\",\"name=rootless\"]}" ;;
          '{{.CPUCfsQuota}}') echo "${STUB_CPUCFS-true}" ;;
          *) refuse "$@" ;;
        esac ;;
      version) [ "$2" = --format ] && [ $# = 3 ] || refuse "$@"
        case "$3" in
          'server {{.Server.Version}} API {{.Server.APIVersion}} min {{.Server.MinAPIVersion}}') echo "${STUB_VERSION:-server 27.3.1 API 1.47 min 1.24}" ;;
          '{{.Server.APIVersion}}') echo 1.47 ;;
          *) refuse "$@" ;;
        esac ;;
      *) refuse "$@" ;;
    esac ;;
  cirak)
    # a program the Bridge's user can replace is never run by root
    [ "$(who)" != root ] || refuse "cirak run as root: $*"
    [ "$1" = doctor ] && [ $# = 1 ] || refuse "$@" # plain doctor: --from-unit asks the system manager, and the Bridge is a user unit
    [ -f "$W/doctor.out" ] && cat "$W/doctor.out"
    exit "${STUB_DOCTOR_EXIT:-0}" ;;
  # nft without -s prints the counters of every rule, and they move with every packet: the script must ask for the stateless listing
  nft) [ "$*" = "-s list ruleset" ] || refuse "$@"; [ -f "$W/nft.rules" ] && cat "$W/nft.rules" ;;
  # iptables-save has no stateless form: it prints the chains' counters as [packets:bytes], which move with traffic between two reads
  iptables-save) [ $# = 0 ] || refuse "$@"
    n=$(( $(cat "$W/ipt.ctr" 2>/dev/null || echo 0) + 7 )); echo "$n" > "$W/ipt.ctr"
    printf '# Generated by iptables-save v1.8.10 on %s\n*filter\n:INPUT ACCEPT [%s:%s]\n:FORWARD DROP [%s:0]\n' "$(date +%s%N)" "$n" "$((n*100))" "$n"
    [ -f "$W/iptables.rules" ] && cat "$W/iptables.rules"
    printf 'COMMIT\n# Completed on %s\n' "$(date +%s%N)" ;;
  # rm and rmdir act on the world only: a path that is a key of the world (a socket, a directory the script thinks of as /run/...) is forgotten there, and a path of the real machine is never
  # touched, whoever runs the test (root included). Only the two forms the script uses are accepted.
  rm) [ "$1" = -f ] && [ "$2" = -- ] && [ $# = 3 ] || refuse "$@"
    case "$3" in "$W"/*) exec /bin/rm -f -- "$3" ;; *) /bin/rm -f -- "$W/meta/$(enc "$3")" "$W/acl/$(enc "$3")"; exit 0 ;; esac ;;
  rmdir) [ "$1" = -- ] && [ $# = 2 ] || refuse "$@"
    case "$2" in "$W"/*) exec /bin/rmdir -- "$2" ;; *) /bin/rm -f -- "$W/meta/$(enc "$2")"; exit 0 ;; esac ;;
  *) refuse "unknown tool" ;;
esac
