#!/usr/bin/env bash
# Move the host OpenCode server to its own OS user (ADR-038 Q6 (c), slice H1).
# Operator script for docs/deploy/OPENCODE-SEPARATE-USER.md. Run by the maintainer, as root, on the host.
#
#   check      read-only: says what is there and what apply would refuse (default)
#   apply      does the move; every step can be repeated; a failure after the cut-over starts the old server again
#   login      asks for one provider key, interactively, as the new user (`opencode auth login`)
#   verify     the probes of runbook section 8
#   rollback   back to the old server, the old modes and memberships; nothing is deleted
#
# No secret is printed. Root never writes inside the new user's home: that user does it itself.
# The server gets no Basic-auth password because the live one has none; check refuses when it finds one (this script would drop it).
set -Eeuo pipefail
umask 022

OLD_USER=${OLD_USER:-cirak}
NEW_USER=${NEW_USER:-cirak-oc}
SHARE_GROUP=${SHARE_GROUP:-cirak-ocws}
WS=${WS:-/opt/cirak/workspace}
SHARED=${SHARED:-"hello shyntr"}          # the only directories of $WS that OpenCode may read and write
PORT=${PORT:-4196}
NEW_HOME=${NEW_HOME:-/var/lib/$NEW_USER}
BIN_DIR=${BIN_DIR:-/usr/local/lib/cirak-opencode}
BIN=$BIN_DIR/opencode
UNIT=opencode.service
BRIDGE_CONFIG=${BRIDGE_CONFIG:-.config/cirak/config.json}      # below the old user's home
RECORD_DIR=${RECORD_DIR:-/root/cirak-h1}
TIOCSTI_FILE=${TIOCSTI_FILE:-/proc/sys/dev/tty/legacy_tiocsti}
CGROUP_ROOT=${CGROUP_ROOT:-/sys/fs/cgroup/user.slice}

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
as_old() { runuser -u "$OLD_USER" -- env -i HOME="$OLD_HOME" USER="$OLD_USER" PATH=/usr/local/bin:/usr/bin:/bin "$@"; }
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

# Processes of the old user's systemd manager that a restart of it would kill, apart from the three services that come back by themselves.
# A layout it cannot read is a stranger too (fail closed).
manager_strangers() {
  local base=$CGROUP_ROOT/user-$OLD_UID.slice/user@$OLD_UID.service f p c
  [ -d "$base" ] || { echo "- $base does not exist: the processes cannot be listed"; return 0; }
  while IFS= read -r f; do
    while IFS= read -r p; do
      [ "$(awk '/^State:/{print $2}' "/proc/$p/status" 2>/dev/null || echo Z)" != Z ] || continue
      c=$(tr '\0' ' ' < "/proc/$p/cmdline" 2>/dev/null | cut -c1-60) || c=
      [ -n "$c" ] || c="[$(cat "/proc/$p/comm" 2>/dev/null || echo unknown)]"
      case "$f" in
        */opencode.service/*|*/cirak-console.service/*|*/init.scope/*|*/dbus.service/*|*/dbus.socket/*) continue ;;
        */cirak.service/*) case "$c" in *"/cirak serve"*) continue ;; esac ;;
        */code-server.service/*) c="$c  (code-server: stop it first, start it again afterwards)" ;;
      esac
      printf '%s %s\n' "$p" "$c"
    done < "$f"
  done < <(find "$base" -name cgroup.procs 2>/dev/null)
}

preflight() {
  local bad=0 d s url
  [ -d "$WS" ] && [ ! -L "$WS" ] || die "$WS is not a directory"
  as_old test -x "$OLD_HOME/.opencode/bin/opencode" && ok "OpenCode binary found" || die "no OpenCode binary in $OLD_HOME/.opencode/bin"
  for s in jq curl git; do command -v "$s" >/dev/null || die "$s is missing"; done
  as_old test -r "$OLD_HOME/$BRIDGE_CONFIG" || die "the Bridge's config was not found: $OLD_HOME/$BRIDGE_CONFIG"
  url=$(as_old jq -r '.harness.opencode.url // empty' "$OLD_HOME/$BRIDGE_CONFIG")
  if [ "$url" = "http://127.0.0.1:$PORT" ]; then ok "the Bridge uses this server: $url"; else warn "the Bridge uses '$url', this script port $PORT"; bad=1; fi
  if as_old jq -e '.harness.opencode | (.username // .password_file // .password_credential // "") != ""' "$OLD_HOME/$BRIDGE_CONFIG" >/dev/null \
     || old_ctl cat "$UNIT" 2>/dev/null | grep -c 'OPENCODE_SERVER_\|EnvironmentFile' >/dev/null; then
    warn "the OpenCode server has a password or an environment file: this script would drop it"; bad=1
  else say "note   the OpenCode server has no password today; that stays so (any local user can reach port $PORT)"; fi
  for s in "$UNIT" cirak.service cirak-console.service; do old_ctl cat "$s" >/dev/null 2>&1 || { warn "$OLD_USER has no unit $s"; bad=1; }; done
  d=$WS; while [ "$d" != / ]; do d=$(dirname "$d"); [ $(( 0$(stat -c %a "$d") & 1 )) = 1 ] || { warn "$d is not searchable for other users"; bad=1; }; done
  if [ $(( 0$(stat -c %a "$OLD_HOME") & 7 )) = 0 ]; then ok "$OLD_HOME is closed to other users"
  else warn "$OLD_HOME is open to other users ($(stat -c %a "$OLD_HOME")): the new user could read in it; close it first: chmod o-rwx $OLD_HOME"; bad=1; fi
  case "$(stat -c '%a %G' "$WS")" in
    700\ *|"710 $SHARE_GROUP") ok "only $OLD_USER can open $WS today: closing the other directories takes access from nobody" ;;
    *) warn "$WS is open to others ($(stat -c '%a %U:%G' "$WS")): someone could lose access; look at it first"; bad=1 ;;
  esac
  d=$(find -P "$WS" -mindepth 1 -maxdepth 1 ! -user "$OLD_USER" -print | head -5)
  [ -z "$d" ] || { warn "not owned by $OLD_USER: $d"; bad=1; }
  [ "$(cat "$TIOCSTI_FILE" 2>/dev/null || echo 0)" = 0 ] || { warn "dev.tty.legacy_tiocsti is on: set it to 0 first"; bad=1; }
  for s in $SHARED; do
    d=$WS/$s
    if [ ! -d "$d" ] || [ -L "$d" ]; then warn "$d is not a directory"; bad=1
    elif [ "$(stat -c %U "$d")" != "$OLD_USER" ]; then warn "$d does not belong to $OLD_USER"; bad=1
    else ok "will be shared with OpenCode: $d"; fi
  done
  if id "$NEW_USER" >/dev/null 2>&1; then
    # only its own group and the shared one are allowed
    for s in $(id -nG "$NEW_USER"); do
      case "$s" in "$NEW_USER"|"$SHARE_GROUP") ;; *) warn "$NEW_USER is in group $s, which it must not be"; bad=1 ;; esac
    done
  else ok "user $NEW_USER will be created"; fi
  s=$(manager_strangers)
  if [ -n "$s" ]; then
    warn "these processes run under $OLD_USER's service manager and would be killed by its restart:"; printf '%s\n' "$s" | sed 's/^/         /'; bad=1
  else ok "nothing else runs under $OLD_USER's service manager"; fi
  case "$(listener_uid)" in
    "$OLD_UID") ok "port $PORT: the server runs as $OLD_USER today" ;;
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
  getent group "$SHARE_GROUP" >/dev/null || groupadd --system "$SHARE_GROUP"
  id "$NEW_USER" >/dev/null 2>&1 || useradd --system --user-group --create-home --home-dir "$NEW_HOME" --shell /usr/sbin/nologin "$NEW_USER"
  [ "$(getent passwd "$NEW_USER" | cut -d: -f6)" = "$NEW_HOME" ] || die "$NEW_USER exists with another home"
  as_new chmod 0700 "$NEW_HOME"
  usermod -aG "$SHARE_GROUP" "$NEW_USER"
  usermod -aG "$SHARE_GROUP" "$OLD_USER"
  ok "users and group ready"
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

share_roots() {
  local e s keep d rec
  # a record of what is changed, for rollback; the first one is the true old state and is never overwritten
  install -d -o root -g root -m 0700 "$RECORD_DIR"; rec=$RECORD_DIR/modes
  [ -e "$rec" ] || { find -P "$WS" -maxdepth 1 ! -type l -printf '%m %g %p\n' > "$rec.new"; mv "$rec.new" "$rec"; }
  # 1. close every other entry first (as its owner), so that opening the parent reveals nothing
  while IFS= read -r -d '' e; do
    keep=0; for s in $SHARED; do [ "$e" = "$WS/$s" ] && keep=1; done
    [ $keep = 1 ] || as_old chmod o-rwx -- "$e" || die "cannot close $e"
  done < <(find -P "$WS" -mindepth 1 -maxdepth 1 ! -type l -print0)
  [ ! -d "$WS/.gh" ] || as_old chmod 0700 "$WS/.gh"
  # 2. the shared repositories
  for s in $SHARED; do
    d=$WS/$s
    chgrp -R -P "$SHARE_GROUP" "$d"
    chmod -R g+rwX,o-rwx "$d"
    find -P "$d" -type d -exec chmod g+s {} +
    if as_old test -d "$d/.git"; then as_old git -C "$d" config core.sharedRepository group; fi
  done
  # 3. the parent: search only
  chgrp -h "$SHARE_GROUP" "$WS"; chmod 0710 "$WS"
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
  local uid; uid=$(id -u "$NEW_USER")
  loginctl enable-linger "$NEW_USER"
  systemctl restart "user@$uid.service"      # it takes the new group only at its start
  # shellcheck disable=SC2034
  for i in $(seq 1 40); do [ -S "/run/user/$uid/bus" ] && break; sleep 0.5; done
  new_ctl daemon-reload || die "the service manager of $NEW_USER does not answer"
}

back_to_old() {
  trap - ERR INT TERM HUP
  warn "going back to the old server"
  new_ctl disable --now "$UNIT" 2>/dev/null || true
  old_ctl enable --now "$UNIT" || true
  old_ctl start cirak.service cirak-console.service || true
  if wait_listener "$OLD_UID"; then warn "the old server runs again as $OLD_USER"; else warn "the old server did NOT come back: systemctl --user -M $OLD_USER@.host status $UNIT"; fi
}

undo_access() { # modes of $WS and its entries, memberships, linger; files inside the shared repositories keep their group, which then has no member
  local m g f
  if [ -f "$RECORD_DIR/modes" ]; then
    while read -r m g f; do
      [ -e "$f" ] && [ ! -L "$f" ] || continue
      [ "$f" != "$WS" ] || chgrp -h "$g" "$WS"
      as_old chmod "$m" -- "$f" || warn "could not restore $f"
    done < "$RECORD_DIR/modes"
    ok "modes restored from $RECORD_DIR/modes"
  fi
  loginctl disable-linger "$NEW_USER" 2>/dev/null || true
  gpasswd -d "$NEW_USER" "$SHARE_GROUP" >/dev/null 2>&1 || true
  gpasswd -d "$OLD_USER" "$SHARE_GROUP" >/dev/null 2>&1 || true
  ok "group memberships removed; $NEW_HOME is kept"
}

cut_over() {
  local uid i; uid=$(id -u "$NEW_USER")
  [ -z "$(manager_strangers)" ] || die "something started under $OLD_USER's service manager; run check"
  trap 'back_to_old; exit 1' ERR INT TERM HUP   # an SSH connection that drops must not leave both servers off
  old_ctl disable --now "$UNIT"
  new_ctl enable --now "$UNIT"
  wait_listener "$uid" || { back_to_old; die "the new server did not listen on port $PORT"; }
  ok "the server runs as $NEW_USER"
  if [ -n "$(manager_strangers)" ]; then back_to_old; die "something started under $OLD_USER's service manager in the meantime; run check"; fi
  systemctl restart "user@$OLD_UID.service"  # the Bridge takes the shared group only at its manager's start
  # shellcheck disable=SC2034
  for i in $(seq 1 40); do [ -S "/run/user/$OLD_UID/bus" ] && break; sleep 0.5; done
  as_old test -d "/run/user/$OLD_UID/cirak" || as_old mkdir -m 0700 "/run/user/$OLD_UID/cirak"
  old_ctl start cirak.service cirak-console.service
  sleep 5
  old_ctl is-active --quiet cirak.service || { back_to_old; die "the Bridge did not start"; }
  trap - ERR
  trap - INT TERM HUP
  trap 'printf "STOP   unexpected error at line %s; go back with: %s rollback\n" "$LINENO" "$0" >&2' ERR
  ok "Bridge restarted"
}

FAILS=0
expect()  { if "${@:2}" >/dev/null 2>&1; then ok "$1"; else warn "FAILED: $1"; FAILS=$((FAILS+1)); fi; }
denied()  { if "${@:2}" >/dev/null 2>&1; then warn "FAILED, it was allowed: $1"; FAILS=$((FAILS+1)); else ok "$1"; fi; }

has_group() { grep -qE "^Groups:.*[[:space:]]$2([[:space:]]|\$)" "/proc/${1:-0}/status"; }
own_groups() { local g; for g in $(id -nG "$NEW_USER"); do case "$g" in "$NEW_USER"|"$SHARE_GROUP") ;; *) return 1 ;; esac; done; }
private() { # private <name> <path>: the old user can read it, the new one cannot
  expect "control: $OLD_USER reads $1" as_old ls "$2"
  denied "$NEW_USER cannot read $1" as_new ls "$2"
}

verify() {
  local pid gid s e first tok; gid=$(getent group "$SHARE_GROUP" | cut -d: -f3); first=${SHARED%% *}
  FAILS=0
  expect "the server listens as $NEW_USER, on loopback" test "$(listener_uid)" = "$(id -u "$NEW_USER")"
  expect "the server answers" as_old curl -fsS -m 10 -o /dev/null "http://127.0.0.1:$PORT/session"
  expect "$NEW_USER is in no other group" own_groups
  private "the Bridge's state" "$OLD_HOME/.local/state/cirak"
  private "the Bridge's config" "$OLD_HOME/.config/cirak"
  private "$OLD_USER's Claude directory" "$OLD_HOME/.claude"
  tok=$(as_old jq -r '.token.file // empty' "$OLD_HOME/$BRIDGE_CONFIG")
  if [ -n "$tok" ]; then
    expect "control: $OLD_USER reads the connector token file" as_old test -r "$tok"
    denied "$NEW_USER cannot read the connector token file" as_new test -r "$tok"
  fi
  private "the workspace directory" "$WS"
  while IFS= read -r -d '' e; do
    for s in $SHARED; do [ "$e" = "$WS/$s" ] && continue 2; done
    private "$(basename "$e")" "$e"
  done < <(find -P "$WS" -mindepth 1 -maxdepth 1 -type d -print0)
  for s in $SHARED; do
    expect "$NEW_USER writes in $s" as_new sh -c 'umask 007; : > "$1/.h1-probe"' sh "$WS/$s"
    expect "$OLD_USER reads what it wrote in $s" as_old cat "$WS/$s/.h1-probe"
    as_new rm -f "$WS/$s/.h1-probe" || true
  done
  expect "$NEW_USER can use git in $first" as_new git -C "$WS/$first" status --short
  pid=$(old_ctl show -p MainPID --value cirak.service 2>/dev/null || echo 0)
  expect "the running Bridge has the shared group" has_group "$pid" "$gid"
  pid=$(new_ctl show -p MainPID --value "$UNIT" 2>/dev/null || echo 0)
  expect "the running OpenCode server has the shared group" has_group "$pid" "$gid"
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
