#!/usr/bin/env bash
# Move the host OpenCode server to its own OS user (ADR-038 Q6 (c), slice H1).
# Operator script for docs/deploy/OPENCODE-SEPARATE-USER.md. Run by the maintainer, as root, on the host.
#
#   check      read-only: says what is there and what apply would refuse (default)
#   apply      does the move; every step can be repeated; a failure after the cut-over starts the old server again
#   login      asks for one provider key, interactively, as the new user (`opencode auth login`)
#   verify     the probes of runbook section 8
#   rollback   back to the old server; nothing is deleted
#
# No secret is printed. Root never writes inside the new user's home: that user does it itself.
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

say()  { printf '%s\n' "$*"; }
ok()   { printf 'ok     %s\n' "$*"; }
warn() { printf 'warn   %s\n' "$*"; }
die()  { printf 'STOP   %s\n' "$*" >&2; exit 1; }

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

# Processes of the old user's systemd manager that a restart of it would kill, apart from the services that come back by themselves.
manager_strangers() {
  local base=/sys/fs/cgroup/user.slice/user-$OLD_UID.slice/user@$OLD_UID.service f p c
  [ -d "$base" ] || return 0
  while IFS= read -r f; do
    while IFS= read -r p; do
      c=$(tr '\0' ' ' < "/proc/$p/cmdline" 2>/dev/null | cut -c1-60) || continue
      case "$f" in
        */opencode.service/*|*/cirak-console.service/*|*/code-server.service/*|*/init.scope/*|*/dbus.service/*|*/dbus.socket/*) continue ;;
        */cirak.service/*) case "$c" in *"/cirak serve"*) continue ;; esac ;;
      esac
      [ -n "$c" ] && printf '%s %s\n' "$p" "$c"
    done < "$f"
  done < <(find "$base" -name cgroup.procs 2>/dev/null)
}

preflight() {
  local bad=0 d s
  [ -d "$WS" ] && [ ! -L "$WS" ] || die "$WS is not a directory"
  as_old test -x "$OLD_HOME/.opencode/bin/opencode" && ok "OpenCode binary found" || die "no OpenCode binary in $OLD_HOME/.opencode/bin"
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
    "") warn "port $PORT: nobody listens" ;;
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
  [ "$(listener_uid)" != "$(id -u "$NEW_USER")" ] || { ok "roots: already shared, the server runs; not touched"; return 0; }
  local e s keep d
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
  local uid i; uid=$(id -u "$NEW_USER")
  loginctl enable-linger "$NEW_USER"
  systemctl restart "user@$uid.service"      # it takes the new group only at its start
  for i in $(seq 1 40); do [ -S "/run/user/$uid/bus" ] && break; sleep 0.5; done
  new_ctl daemon-reload || die "the service manager of $NEW_USER does not answer"
}

back_to_old() {
  trap - ERR
  warn "going back to the old server"
  new_ctl disable --now "$UNIT" 2>/dev/null || true
  old_ctl enable --now "$UNIT" || true
  old_ctl start cirak.service cirak-console.service || true
  if wait_listener "$OLD_UID"; then warn "the old server runs again as $OLD_USER"; else warn "the old server did NOT come back: systemctl --user -M $OLD_USER@.host status $UNIT"; fi
}

cut_over() {
  local uid i; uid=$(id -u "$NEW_USER")
  if [ "$(listener_uid)" = "$uid" ]; then ok "the server already runs as $NEW_USER"; return 0; fi
  [ -z "$(manager_strangers)" ] || die "something started under $OLD_USER's service manager; run check"
  trap 'back_to_old; exit 1' ERR
  old_ctl disable --now "$UNIT"
  new_ctl enable --now "$UNIT"
  wait_listener "$uid" || { back_to_old; die "the new server did not listen on port $PORT"; }
  ok "the server runs as $NEW_USER"
  systemctl restart "user@$OLD_UID.service"  # the Bridge takes the shared group only at its manager's start
  # shellcheck disable=SC2034
  for i in $(seq 1 40); do [ -S "/run/user/$OLD_UID/bus" ] && break; sleep 0.5; done
  as_old test -d "/run/user/$OLD_UID/cirak" || as_old mkdir -m 0700 "/run/user/$OLD_UID/cirak"
  old_ctl start cirak.service cirak-console.service
  sleep 3
  old_ctl is-active --quiet cirak.service || { back_to_old; die "the Bridge did not start"; }
  trap - ERR
  trap 'printf "STOP   unexpected error at line %s; go back with: %s rollback\n" "$LINENO" "$0" >&2' ERR
  ok "Bridge restarted"
}

FAILS=0
expect()  { if "${@:2}" >/dev/null 2>&1; then ok "$1"; else warn "FAILED: $1"; FAILS=$((FAILS+1)); fi; }
denied()  { if "${@:2}" >/dev/null 2>&1; then warn "FAILED, it was allowed: $1"; FAILS=$((FAILS+1)); else ok "$1"; fi; }

verify() {
  local uid pid gid s e first; uid=$(id -u "$NEW_USER"); gid=$(getent group "$SHARE_GROUP" | cut -d: -f3); first=${SHARED%% *}
  FAILS=0
  expect "the server listens as $NEW_USER, on loopback" test "$(listener_uid)" = "$uid"
  expect "control: $OLD_USER reads its own state" as_old ls "$OLD_HOME/.local/state/cirak"
  denied "$NEW_USER cannot read the Bridge's state" as_new ls "$OLD_HOME/.local/state/cirak"
  denied "$NEW_USER cannot read the Bridge's config" as_new ls "$OLD_HOME/.config/cirak"
  denied "$NEW_USER cannot read $OLD_USER's Claude directory" as_new ls "$OLD_HOME/.claude"
  denied "$NEW_USER cannot list $WS" as_new ls "$WS"
  while IFS= read -r -d '' e; do
    for s in $SHARED; do [ "$e" = "$WS/$s" ] && continue 2; done
    denied "$NEW_USER cannot open $(basename "$e")" as_new ls "$e"
  done < <(find -P "$WS" -mindepth 1 -maxdepth 1 -type d -print0)
  for s in $SHARED; do
    expect "$NEW_USER writes in $s" as_new sh -c 'umask 007; : > "$1/.h1-probe"' sh "$WS/$s"
    expect "$OLD_USER reads what it wrote in $s" as_old cat "$WS/$s/.h1-probe"
    as_new rm -f "$WS/$s/.h1-probe" || true
  done
  expect "$NEW_USER can use git in $first" as_new git -C "$WS/$first" status --short
  pid=$(old_ctl show -p MainPID --value cirak.service 2>/dev/null || echo 0)
  expect "the running Bridge has the shared group" grep -qE "^Groups:.*[[:space:]]$gid([[:space:]]|\$)" "/proc/${pid:-0}/status"
  expect "the console gate runs" old_ctl is-active cirak-console.service
  [ "$FAILS" = 0 ] || die "$FAILS probe(s) failed; send this output, or go back with: $0 rollback"
  ok "all probes passed"
}

case "${1:-check}" in
  check) if preflight; then say; ok "ready: run $0 apply"; else say; die "fix the warnings above first; nothing was changed"; fi ;;
  apply)
    preflight || die "fix the warnings above first; nothing was changed"
    make_users; install_binary; share_roots; new_home; start_new_manager; cut_over; verify
    say; say "Next: enter the provider key once for the new user:  $0 login" ;;
  login)
    id "$NEW_USER" >/dev/null 2>&1 || die "run apply first"
    as_new "$BIN" auth login
    new_ctl restart "$UNIT"; wait_listener "$(id -u "$NEW_USER")" || die "the server did not come back"
    ok "key stored for $NEW_USER, server restarted" ;;
  verify) verify ;;
  rollback) back_to_old ;;
  *) die "usage: $0 check|apply|login|verify|rollback" ;;
esac
