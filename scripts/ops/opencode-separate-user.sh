#!/usr/bin/env bash
# Move the host OpenCode server to its own OS user (ADR-038 Q6 (c), slice H1).
# Operator script for docs/deploy/OPENCODE-SEPARATE-USER.md. Run by the maintainer, as root, on the host.
#
#   check      read-only: says what is there and what apply would refuse (default)
#   apply      does the move; every step can be repeated; a failure after the cut-over starts the old server again
#   login      asks for one provider key, interactively, as the new user (`opencode auth login`)
#   verify     the probes of runbook section 8
#   rollback   back to the old server, the access lists removed; nothing is deleted
#
# Access lists, not a shared group (D102): a process takes a new group only when its service manager restarts, and the
# Bridge, the console and the workers run under that manager. Here only the OpenCode server is replaced.
# File modes are not changed. An access list is set by the owner of the file, never by root.
# No secret is printed. Root never writes inside the new user's home: that user does it itself.
# The server gets no Basic-auth password because the live one has none; check refuses when it finds one (this script would drop it).
set -Eeuo pipefail
umask 022

OLD_USER=${OLD_USER:-cirak}
NEW_USER=${NEW_USER:-cirak-oc}
WS=${WS:-/opt/cirak/workspace}
SHARED=${SHARED:-"hello shyntr"}          # the only directories of $WS that OpenCode may read and write
PORT=${PORT:-4196}
NEW_HOME=${NEW_HOME:-/var/lib/$NEW_USER}
BIN_DIR=${BIN_DIR:-/usr/local/lib/cirak-opencode}
BIN=$BIN_DIR/opencode
UNIT=opencode.service
BRIDGE_CONFIG=${BRIDGE_CONFIG:-.config/cirak/config.json}      # below the old user's home
TIOCSTI_FILE=${TIOCSTI_FILE:-/proc/sys/dev/tty/legacy_tiocsti}

# "|| true": when the terminal is gone a message must not end the way back to the old server.
say()  { printf '%s\n' "$*" || true; }
ok()   { printf 'ok     %s\n' "$*" || true; }
warn() { printf 'warn   %s\n' "$*" || true; }
die()  { printf 'STOP   %s\n' "$*" >&2 || true; exit 1; }

trap 'printf "STOP   unexpected error at line %s; repeat the same command, or go back with: %s rollback\n" "$LINENO" "$0" >&2' ERR

[ "$(id -u)" = 0 ] || die "run this as root"
OLD_UID=$(id -u "$OLD_USER") || die "no user $OLD_USER"
OLD_HOME=$(getent passwd "$OLD_USER" | cut -d: -f6)

# A clean environment: runuser -u keeps root's HOME otherwise.
as_old() { (cd / && runuser -u "$OLD_USER" -- env -i HOME="$OLD_HOME" USER="$OLD_USER" PATH=/usr/local/bin:/usr/bin:/bin "$@"); }
as_new() { (cd / && runuser -u "$NEW_USER" -- env -i HOME="$NEW_HOME" USER="$NEW_USER" TERM="${TERM:-dumb}" PATH=/usr/local/bin:/usr/bin:/bin "$@"); }
old_ctl() { systemctl --user -M "$OLD_USER@.host" "$@"; }
new_ctl() { systemctl --user -M "$NEW_USER@.host" "$@"; }

listener_uid() { # the uid that listens on 127.0.0.1:$PORT, empty when nobody does
  local hex; hex=$(printf '0100007F:%04X' "$PORT")
  awk -v a="$hex" '$2==a && $4=="0A" {print $8; exit}' /proc/net/tcp
}
wait_listener() { # wait_listener <uid>
  local i; for i in $(seq 1 40); do [ "$(listener_uid)" = "$1" ] && return 0; sleep 0.5; done; return 1
}

# Access list entries of anybody but the two users: this script would drop or hide them.
foreign_acl() { as_old getfacl -s -p -P "$@" 2>/dev/null | grep -E '^(default:)?(user|group):[^:]+:' | grep -vE "^(default:)?user:($NEW_USER|$OLD_USER):" || true; }

env_names() { local kv; while IFS= read -r -d '' kv; do printf '%s\n' "${kv%%=*}"; done 2>/dev/null < "/proc/$1/environ"; } # names, never a value or a line of one
server_pid() { local p; p=$(old_ctl show -p MainPID --value "$UNIT" 2>/dev/null || echo 0); [ -r "/proc/${p:-0}/environ" ] && echo "$p" || echo self; }
# Variables of the server that a login session or the service manager sets anyway; every other one goes to the new server.
own_variable() {
  case "$1" in
    HOME|USER|LOGNAME|SHELL|PATH|PWD|OLDPWD|SHLVL|_|LANG|LC_*|TERM|TZ|XDG_*|DBUS_*|SYSTEMD_*|SSH_*|GSM_*|INVOCATION_ID|JOURNAL_STREAM|MANAGERPID*|MEMORY_PRESSURE_*|OPENCODE_DISABLE_AUTOUPDATE|CIRAK_*|LD_*|NODE_OPTIONS) return 1 ;;
    *[!A-Za-z0-9_]*|[0-9]*|"") return 1 ;;
  esac
}
carried_names() { local n; [ "$1" = self ] || env_names "$1" | sort -u | while IFS= read -r n; do ! own_variable "$n" || printf '%s\n' "$n"; done; }
multiline_names() { local kv n; [ "$1" != self ] || return 0; while IFS= read -r -d '' kv; do n=${kv%%=*}; case "$kv" in *$'\n'*) ! own_variable "$n" || printf '%s\n' "$n" ;; esac; done < "/proc/$1/environ"; }
carry_variables() { # from the running old server into a 0600 file of the new user; a value is in no output and in no argument list
  local kv n v
  [ "$1" != self ] || return 0
  while IFS= read -r -d '' kv; do
    n=${kv%%=*}; v=${kv#*=}
    own_variable "$n" || continue
    case "$v" in *$'\n'*) die "the variable $n has more than one line" ;; esac
    v=${v//\\/\\\\}; v=${v//\"/\\\"}; v=${v//\$/\\\$}; v=${v//\`/\\\`}
    printf '%s="%s"\n' "$n" "$v"
  done < "/proc/$1/environ" | as_new sh -c 'umask 077; mkdir -p ~/.config/cirak-oc && cat > ~/.config/cirak-oc/opencode.env'
}

preflight() {
  local bad=0 d s s2 url pid opid known=()
  ! id "$NEW_USER" >/dev/null 2>&1 || known=(! -user "$NEW_USER")
  [ -d "$WS" ] && [ ! -L "$WS" ] || die "$WS is not a directory"
  as_old test -x "$OLD_HOME/.opencode/bin/opencode" && ok "OpenCode binary found" || die "no OpenCode binary in $OLD_HOME/.opencode/bin"
  for s in jq curl git setfacl getfacl; do command -v "$s" >/dev/null || die "$s is missing"; done
  as_old test -r "$OLD_HOME/$BRIDGE_CONFIG" || die "the Bridge's config was not found: $OLD_HOME/$BRIDGE_CONFIG"
  url=$(as_old jq -r '.harness.opencode.url // empty' "$OLD_HOME/$BRIDGE_CONFIG")
  if [ "$url" = "http://127.0.0.1:$PORT" ]; then ok "the Bridge uses this server: $url"; else warn "the Bridge uses '$(sed 's#//[^/@]*@#//#' <<<"$url")', this script port $PORT"; bad=1; fi
  pid=$(old_ctl show -p MainPID --value cirak.service 2>/dev/null || echo 0)
  opid=$(server_pid)
  [ -r "/proc/${pid:-0}/environ" ] || { warn "the running Bridge was not found"; bad=1; pid=self; }
  # after the move the old unit is off
  [ "$opid" != self ] || [ "$(listener_uid)" != "$OLD_UID" ] || { warn "the server on port $PORT is not $UNIT of $OLD_USER"; bad=1; }
  s=$(carried_names "$opid" | grep -v '^OPENCODE_SERVER_' | paste -sd' ' || true)
  [ -z "$s" ] || ok "variables of today's server that go to the new one (names only): $s"
  s=$(multiline_names "$opid" | paste -sd' ' || true)
  [ -z "$s" ] || { warn "variables with more than one line cannot be carried (names only): $s"; bad=1; }
  if as_old jq -e '.harness.opencode | (.username // .password_file // .password_credential // "") != ""' "$OLD_HOME/$BRIDGE_CONFIG" >/dev/null \
     || old_ctl show -p Environment "$UNIT" 2>/dev/null | grep -c 'OPENCODE_SERVER_' >/dev/null \
     || env_names "$opid" | grep -c '^OPENCODE_SERVER_' >/dev/null \
     || env_names "$pid" | grep -c '^OPENCODE_SERVER_' >/dev/null; then
    warn "the OpenCode server has a password (OPENCODE_SERVER_*): this script would drop it"; bad=1
  else say "note   the OpenCode server has no password today; that stays so (any local user can reach port $PORT)"; fi
  for s in "$UNIT" cirak.service cirak-console.service; do [ "$(old_ctl show -p LoadState --value "$s" 2>/dev/null)" = loaded ] || { warn "$OLD_USER has no unit $s"; bad=1; }; done
  if old_ctl show -p Requires -p Requisite -p BindsTo -p PartOf -p Wants cirak.service cirak-console.service 2>/dev/null | grep -cF "$UNIT" >/dev/null; then
    warn "a Cirak unit depends on $UNIT of $OLD_USER: it would stop with it, or start it again"; bad=1
  fi
  d=$WS; while [ "$d" != / ]; do d=$(dirname "$d"); [ $(( 0$(stat -c %a "$d") & 1 )) = 1 ] || { warn "$d is not searchable for other users"; bad=1; }; done
  if [ $(( 0$(stat -c %a "$OLD_HOME") & 7 )) = 0 ]; then ok "$OLD_HOME is closed to other users"
  else warn "$OLD_HOME is open to other users ($(stat -c %a "$OLD_HOME")): the new user could read in it; close it first: chmod o-rwx $OLD_HOME"; bad=1; fi
  if [ $(( 0$(stat -c %a "$WS") & 7 )) = 0 ]; then ok "$WS is closed to other users"
  else warn "$WS is open to other users ($(stat -c '%a %U:%G' "$WS")); look at it first"; bad=1; fi
  [ -z "$(foreign_acl "$WS")" ] || { warn "$WS has access list entries of others"; bad=1; }
  d=$(find -P "$WS" -mindepth 1 -maxdepth 1 ! -user "$OLD_USER" -print | head -5)
  [ -z "$d" ] || { warn "not owned by $OLD_USER: $d"; bad=1; }
  [ "$(cat "$TIOCSTI_FILE" 2>/dev/null || echo 0)" = 0 ] || { warn "dev.tty.legacy_tiocsti is on: set it to 0 first"; bad=1; }
  for s in $SHARED; do
    d=$WS/$s
    if [ ! -d "$d" ] || [ -L "$d" ]; then warn "$d is not a directory"; bad=1
    elif [ "$(stat -c %U "$d")" != "$OLD_USER" ]; then warn "$d does not belong to $OLD_USER"; bad=1
    elif ! s2=$(as_old find -P "$d" ! -user "$OLD_USER" "${known[@]}" -print -quit) || [ -n "$s2" ]; then warn "$d holds files that do not belong to $OLD_USER"; bad=1
    elif [ -n "$(foreign_acl -R "$d")" ]; then warn "$d has access list entries of others"; bad=1
    elif s2=$(as_old find -P "$d" -type f -links +1 ! -perm -o+r -print -quit) && [ -n "$s2" ]; then warn "a private file in $d has a second name elsewhere: $s2"; bad=1
    else ok "will be shared with OpenCode: $d ($(as_old find -P "$d" -type f -links +1 -printf x | wc -c) files with a second name become files of their own)"; fi
  done
  if id "$NEW_USER" >/dev/null 2>&1; then
    own_groups || { warn "$NEW_USER is in another group than its own, which it must not be"; bad=1; }
  else ok "user $NEW_USER will be created"; fi
  case "$(listener_uid)" in
    "$OLD_UID") ok "port $PORT: the server runs as $OLD_USER today"
      say "note   the move ends the OpenCode server: work it is doing now is lost ($(pgrep -c -P "$opid" || true) child processes at this moment)" ;;
    "") warn "port $PORT: nobody listens on 127.0.0.1"; bad=1 ;;
    *) ok "port $PORT: the server already runs as another user" ;;
  esac
  for s in opencode.json opencode.jsonc; do
    if as_old test -f "$OLD_HOME/.config/opencode/$s"; then
      ok "$s will be copied (its content is never shown)"
      if as_old grep -q '{file:' "$OLD_HOME/.config/opencode/$s"; then warn "$s points at files with {file:...}: the new user cannot read files in $OLD_HOME"; fi
    fi
  done
  if as_old test -f "$OLD_HOME/.local/share/opencode/auth.json"; then say "note   provider keys are stored in auth.json: enter them once for the new user with: $0 login"; fi
  return $bad
}

make_users() {
  id "$NEW_USER" >/dev/null 2>&1 || useradd --system --user-group --create-home --home-dir "$NEW_HOME" --shell /usr/sbin/nologin "$NEW_USER"
  [ "$(getent passwd "$NEW_USER" | cut -d: -f6)" = "$NEW_HOME" ] || die "$NEW_USER exists with another home"
  as_new chmod 0700 "$NEW_HOME"
  own_groups || die "$NEW_USER is in another group than its own"
  ok "user $NEW_USER ready"
}

quiet_new_user() { # nothing of the new user may run while root works on directories it can write to
  local uid; uid=$(id -u "$NEW_USER")
  [ "$(listener_uid)" != "$uid" ] || die "the server already runs as $NEW_USER"
  systemctl stop "user@$uid.service" 2>/dev/null || true
  sleep 1
  [ -z "$(pgrep -u "$NEW_USER" || true)" ] || die "processes of $NEW_USER are still running; nothing was changed in $WS"
}

install_binary() { # a root-owned copy, read as the old user, first run as the new one
  install -d -o root -g root -m 0755 "$BIN_DIR"
  local t; t=$(mktemp "$BIN_DIR/.opencode.XXXXXX")
  as_old cat "$OLD_HOME/.opencode/bin/opencode" > "$t"
  chown root:root "$t"; chmod 0755 "$t"
  as_new "$t" --version >/dev/null || { rm -f "$t"; die "the OpenCode copy does not run as $NEW_USER"; }
  mv -f "$t" "$BIN"
  ok "OpenCode $(as_new "$BIN" --version | head -1) installed in $BIN_DIR (root-owned)"
}

share_roots() { # everything here runs as the owner of the files
  local e s keep d
  # 1. every other entry is refused to the new user by name first, so that opening the parent reveals nothing
  while IFS= read -r -d '' e; do
    keep=0; for s in $SHARED; do [ "$e" = "$WS/$s" ] && keep=1; done
    [ $keep = 1 ] || as_old setfacl -P -m "u:$NEW_USER:---" -- "$e" || die "cannot close $e"
  done < <(find -P "$WS" -mindepth 1 -maxdepth 1 ! -type l -print0)
  # 2. the shared repositories: directories with a default list for what is made later; what its owner cannot write is
  #    given to read only. A file with a second name (git clone, a package store) becomes a file of its own first, so that
  #    no list reaches the other name; a private one is refused by check. -P: a link is never followed.
  for s in $SHARED; do
    d=$WS/$s
    as_old find -P "$d" -type f -user "$OLD_USER" -links +1 -perm -o+r -exec sh -c 'for f; do cp -p -- "$f" "$f.h1-copy" && mv -fT -- "$f.h1-copy" "$f" || exit 1; done' sh {} +
    as_old find -P "$d" -type d -user "$OLD_USER" -perm -u+w -exec setfacl -P -m "u:$NEW_USER:rwx,u:$OLD_USER:rwx,d:u:$NEW_USER:rwx,d:u:$OLD_USER:rwx" -- {} +
    as_old find -P "$d" -type f -user "$OLD_USER" -links 1 -perm -u+w -exec setfacl -P -m "u:$NEW_USER:rwX,u:$OLD_USER:rwX" -- {} +
    as_old find -P "$d" \( -type d -o -type f -links 1 \) -user "$OLD_USER" ! -perm -u+w -exec setfacl -P -m "u:$NEW_USER:rX" -- {} +
  done
  # 3. the parent: search only, and what is made in it later is refused by name (and private to its owner)
  as_old setfacl -P -m "u:$NEW_USER:--x,d:u:$NEW_USER:---" -- "$WS"
  ok "shared with OpenCode: $SHARED; everything else in $WS is closed to it"
}

new_home() {
  as_new sh -c 'umask 077; mkdir -p ~/.local/share/opencode ~/.config/opencode ~/.config/systemd/user && chmod 0700 ~/.local ~/.local/share ~/.local/share/opencode ~/.config ~/.config/opencode'
  local f s have
  for f in opencode.json opencode.jsonc; do
    if as_old test -f "$OLD_HOME/.config/opencode/$f" && ! as_new test -e "$NEW_HOME/.config/opencode/$f"; then
      as_old cat "$OLD_HOME/.config/opencode/$f" | as_new sh -c 'umask 077; cat > ~/.config/opencode/"$1"' sh "$f"
    fi
  done
  carry_variables "$(server_pid)"
  for s in $SHARED; do # git refuses a repository of another user otherwise
    have=$(as_new git config --global --get-all safe.directory 2>/dev/null || true)
    grep -qxF "$WS/$s" <<<"$have" || as_new git config --global --add safe.directory "$WS/$s"
  done
  as_new sh -c 'umask 022; cat > ~/.config/systemd/user/opencode.service' <<EOF
[Unit]
Description=OpenCode server for the Cirak Bridge (own user, ADR-038 Q6 c)

[Service]
UMask=0007
WorkingDirectory=%h
Environment=OPENCODE_DISABLE_AUTOUPDATE=1
EnvironmentFile=-%h/.config/cirak-oc/opencode.env
ExecStart=$BIN serve --hostname 127.0.0.1 --port $PORT
Restart=on-failure
RestartSec=5
NoNewPrivileges=yes

[Install]
WantedBy=default.target
EOF
  ok "home, settings and service of $NEW_USER ready"
}

start_new_manager() {
  local uid i; uid=$(id -u "$NEW_USER")
  loginctl enable-linger "$NEW_USER"
  systemctl start "user@$uid.service"
  # shellcheck disable=SC2034
  for i in $(seq 1 40); do [ -S "/run/user/$uid/bus" ] && break; sleep 0.5; done
  new_ctl daemon-reload || die "the service manager of $NEW_USER does not answer"
}

back_to_old() {
  trap - ERR INT TERM HUP
  warn "going back to the old server"
  new_ctl disable --now "$UNIT" 2>/dev/null || true
  old_ctl enable --now "$UNIT" || true
  if wait_listener "$OLD_UID"; then warn "the old server runs again as $OLD_USER"; else warn "the old server did NOT come back: systemctl --user -M $OLD_USER@.host status $UNIT"; fi
}

undo_access() {
  local e s how
  systemctl stop "user@$(id -u "$NEW_USER").service" 2>/dev/null || true
  loginctl disable-linger "$NEW_USER" 2>/dev/null || true
  sleep 1
  [ -z "$(pgrep -u "$NEW_USER" || true)" ] || die "processes of $NEW_USER are still running; the access lists stay until they end"
  as_old setfacl -P -b -- "$WS" || warn "could not restore $WS"
  while IFS= read -r -d '' e; do
    for s in $SHARED; do [ "$e" = "$WS/$s" ] && continue 2; done
    if [ -n "$(foreign_acl "$e")" ]; then how=(-x "u:$NEW_USER"); else how=(-b); fi # -b also drops the mask that is left
    as_old setfacl -P "${how[@]}" -- "$e" || warn "could not restore $e"
  done < <(find -P "$WS" -mindepth 1 -maxdepth 1 ! -type l -print0)
  for s in $SHARED; do # what the new user made goes to the old one, then the lists go
    chown -R -P -h --from="$NEW_USER" "$OLD_USER:$(id -gn "$OLD_USER")" "$WS/$s"
    as_old find -P "$WS/$s" \( -type d -o -type f \) -exec setfacl -P -b -- {} + || warn "could not remove every list in $s"
  done
  ok "access lists removed (every entry in $SHARED, also one added by hand since); $NEW_HOME is kept, with the copied settings and keys in it"
}

cut_over() {
  local uid; uid=$(id -u "$NEW_USER")
  trap 'back_to_old; exit 1' ERR INT TERM HUP   # an SSH connection that drops must not leave both servers off
  old_ctl disable --now "$UNIT"
  new_ctl enable --now "$UNIT"
  wait_listener "$uid" || { back_to_old; die "the new server did not listen on port $PORT"; }
  ok "the server runs as $NEW_USER"
  if ! old_ctl is-active --quiet cirak.service; then back_to_old; die "the Bridge is not running"; fi
  trap - ERR
  trap - INT TERM HUP
  trap 'printf "STOP   unexpected error at line %s; go back with: %s rollback\n" "$LINENO" "$0" >&2' ERR
}

FAILS=0
expect()  { if "${@:2}" >/dev/null 2>&1; then ok "$1"; else warn "FAILED: $1"; FAILS=$((FAILS+1)); fi; }
denied()  { if "${@:2}" >/dev/null 2>&1; then warn "FAILED, it was allowed: $1"; FAILS=$((FAILS+1)); else ok "$1"; fi; }

own_groups() { [ "$(id -nG "$NEW_USER")" = "$NEW_USER" ]; }
private() { # private <name> <path>: the old user can read it, the new one can neither read, write nor enter it
  expect "control: $OLD_USER reads $1" as_old test -r "$2"
  denied "$NEW_USER cannot read $1" as_new sh -c 'test -r "$1" || test -w "$1" || test -x "$1"' sh "$2"
}

verify() {
  local s e first tok; first=${SHARED%% *}
  FAILS=0
  expect "the server listens as $NEW_USER, on loopback" test "$(listener_uid)" = "$(id -u "$NEW_USER")"
  s=$(as_new sh -c 'cut -d= -f1 ~/.config/cirak-oc/opencode.env 2>/dev/null' || true)
  for e in $s; do expect "the server has the variable $e" grep -qxF "$e" <<<"$(env_names "$(new_ctl show -p MainPID --value "$UNIT")")"; done
  expect "the server answers" as_old curl -fsS -m 10 -o /dev/null "http://127.0.0.1:$PORT/session"
  expect "$NEW_USER is in no other group" own_groups
  private "the Bridge's state" "$OLD_HOME/.local/state/cirak"
  private "the Bridge's config" "$OLD_HOME/.config/cirak"
  private "$OLD_USER's Claude directory" "$OLD_HOME/.claude"
  tok=$(as_old jq -r '.token.file // empty' "$OLD_HOME/$BRIDGE_CONFIG")
  [ -z "$tok" ] || private "the connector token file" "$tok"
  denied "$NEW_USER cannot list the workspace directory" as_new test -r "$WS"
  while IFS= read -r -d '' e; do
    for s in $SHARED; do [ "$e" = "$WS/$s" ] && continue 2; done
    private "$(basename "$e")" "$e"
  done < <(find -P "$WS" -mindepth 1 -maxdepth 1 ! -type l -print0)
  as_old sh -c 'umask 022; mkdir "$1" && echo x > "$1/a"' sh "$WS/.h1-later" || true
  private "a directory made later" "$WS/.h1-later"
  as_old rm -f "$WS/.h1-later/a"; as_old rmdir "$WS/.h1-later" || true
  for s in $SHARED; do
    expect "$NEW_USER writes in $s" as_new sh -c 'umask 077; mkdir -p "$1/.h1-probe" && : > "$1/.h1-probe/a"' sh "$WS/$s"
    expect "$OLD_USER reads, changes and deletes what it wrote in $s" as_old sh -c 'cat "$1/a" && echo x >> "$1/a" && rm "$1/a" && : > "$1/b"' sh "$WS/$s/.h1-probe"
    expect "$NEW_USER changes what $OLD_USER wrote in $s" as_new sh -c 'echo x >> "$1/b"' sh "$WS/$s/.h1-probe"
    as_new rm -f "$WS/$s/.h1-probe/a" "$WS/$s/.h1-probe/b"; as_new rmdir "$WS/$s/.h1-probe" || true
  done
  expect "$NEW_USER can use git in $first" as_new git -C "$WS/$first" status --short
  expect "the Bridge runs" old_ctl is-active cirak.service
  expect "the console gate runs" old_ctl is-active cirak-console.service
  e=$(as_new find "$OLD_HOME" -maxdepth 3 ! -type l -readable -print 2>/dev/null | head -8 || true)
  if [ -n "$e" ]; then warn "FAILED: $NEW_USER can read below $OLD_HOME:"; printf '%s\n' "$e" | sed 's/^/         /'; FAILS=$((FAILS+1)); else ok "nothing below $OLD_HOME is readable for $NEW_USER"; fi
  [ "$FAILS" = 0 ] || die "$FAILS probe(s) failed; send this output, or go back with: $0 rollback"
  ok "all probes passed"
}

case "${1:-check}" in
  check) if preflight; then say; ok "ready: run $0 apply"; else say; die "fix the warnings above first; nothing was changed"; fi ;;
  apply)
    preflight || die "fix the warnings above first; nothing was changed"
    if [ "$(listener_uid)" != "$OLD_UID" ]; then say; ok "already moved: only the probes run"; verify; exit 0; fi
    make_users; quiet_new_user; install_binary; share_roots; new_home; start_new_manager; cut_over; verify
    say; say "Next: enter the provider key once for the new user:  $0 login" ;;
  login)
    id "$NEW_USER" >/dev/null 2>&1 || die "run apply first"
    umask 077; as_new "$BIN" auth login
    new_ctl restart "$UNIT"; wait_listener "$(id -u "$NEW_USER")" || die "the server did not come back"
    ok "key stored for $NEW_USER, server restarted" ;;
  verify) verify ;;
  rollback) back_to_old; undo_access ;;
  *) die "usage: $0 check|apply|login|verify|rollback" ;;
esac
