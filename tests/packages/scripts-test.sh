#!/bin/sh
# Fast checks of the S4 packaging files, without a container or a root action.
# They pin the complete §4.4 unit key set (one exact match per line; no other
# [Service] line) and catch the RED mutations of ADR-026 section 8/9:
#   - a dropped or changed hardening/credential/directory line (for example
#     NoNewPrivileges, ProtectSystem, ProtectHome, PrivateTmp, LoadCredential,
#     CIRAK_TOKEN_FILE) or an added [Service] key;
#   - the unit with Restart=on-failure;
#   - a preremove that stops unconditionally (an upgrade then stops the unit);
#   - a postinstall that starts, enables or restarts the unit, including an
#     option before the verb (systemctl --no-block restart).
set -eu

root=$(cd -- "$(dirname -- "$0")/../.." && pwd)
pkg="$root/packaging"
gr="$root/.goreleaser.yaml"

ok() { printf 'ok - %s\n' "$*"; }
fail() { printf 'not ok - %s\n' "$*" >&2; exit 1; }

# ---- static files -----------------------------------------------------------------

[ -f "$pkg/cirak.service" ] || fail "packaging/cirak.service is missing"

sandbox=$(mktemp -d "${TMPDIR:-/tmp}/cirak-scripts-test.XXXXXX")
trap 'rm -rf "$sandbox"' EXIT HUP INT TERM

# The §4.4 unit sketch, line for line. One exact match per line; a duplicate
# line, an added or a changed line fails. The [Install] stanza is the one
# documented addition (the operator can enable the unit; the package never does).
cat >"$sandbox/unit.expected" <<'EOF'
[Unit]
Description=Cirak (MCP bridge for coding-agent sessions)
After=network-online.target
[Service]
User=cirak
Group=cirak
EnvironmentFile=-/etc/cirak/cirak.env
LoadCredential=token:/etc/cirak/token
Environment=CIRAK_TOKEN_FILE=%d/token
RuntimeDirectory=cirak-admin cirak-dashboard
RuntimeDirectoryMode=0700
StateDirectory=cirak cirak/overlay cirak/writer-locks
StateDirectoryMode=0700
ExecStart=/usr/bin/cirak
ProtectSystem=strict
ProtectHome=true
PrivateTmp=true
NoNewPrivileges=true
Restart=no
[Install]
WantedBy=multi-user.target
EOF

while IFS= read -r line; do
    [ -n "$line" ] || continue
    count=$(grep -Fxc -- "$line" "$pkg/cirak.service" || true)
    [ "$count" = 1 ] || fail "the unit has $count exact '$line' lines, want exactly 1"
done <"$sandbox/unit.expected"

# Exactly the three sections of the sketch.
for section in '[Unit]' '[Service]' '[Install]'; do
    count=$(grep -Fxc -- "$section" "$pkg/cirak.service" || true)
    [ "$count" = 1 ] || fail "the unit has $count '$section' headers, want exactly 1"
done
while IFS= read -r header; do
    case "$header" in
        '[Unit]'|'[Service]'|'[Install]') ;;
        *) fail "the unit has an unexpected section header: $header" ;;
    esac
done <<EOF
$(grep -E '^\[[^]]+\]$' "$pkg/cirak.service" || true)
EOF

# Each section holds exactly its expected lines, both ways: every non-comment line of a section of the unit must be
# one of the expected lines of the SAME section (this catches an added hardening disable), and every expected line
# must be present in that section (a line moved to another section fails here, though it still occurs once in the
# file; #581 P3-1, P3-2).
section_lines() { # file section: the non-blank, non-comment lines of one section
    awk -v want="[$2]" '/^\[/ { inside = ($0 == want); next } inside && $0 != "" && $0 !~ /^#/' "$1"
}
for section in Unit Service Install; do
    section_lines "$sandbox/unit.expected" "$section" >"$sandbox/$section.expected"
    section_lines "$pkg/cirak.service" "$section" >"$sandbox/$section.actual"
    while IFS= read -r line; do
        grep -Fqx -- "$line" "$sandbox/$section.expected" || fail "unexpected [$section] line: $line"
    done <"$sandbox/$section.actual"
    while IFS= read -r line; do
        grep -Fqx -- "$line" "$sandbox/$section.actual" || fail "the [$section] section lacks the line: $line"
    done <"$sandbox/$section.expected"
done
ok "the unit carries exactly the §4.4 hardening, credential, directory, unit and install lines"

[ -f "$pkg/cirak.env.example" ] || fail "packaging/cirak.env.example is missing"
for s in preinstall postinstall preremove postremove; do
    [ -f "$pkg/scripts/$s.sh" ] || fail "packaging/scripts/$s.sh is missing"
done
ok "the unit, the example environment and the four maintainer scripts exist"

for want in \
    'package_name: cirak' \
    'formats:' \
    '- deb' \
    '- rpm' \
    'bindir: /usr/bin' \
    'dst: /usr/lib/systemd/system/cirak.service' \
    'dst: /etc/cirak/cirak.env.example' \
    'type: config|noreplace' \
    'dst: /usr/share/doc/cirak/' \
    'preinstall: packaging/scripts/preinstall.sh' \
    'postinstall: packaging/scripts/postinstall.sh' \
    'preremove: packaging/scripts/preremove.sh' \
    'postremove: packaging/scripts/postremove.sh'; do
    grep -Fq -- "$want" "$gr" || fail ".goreleaser.yaml lacks: $want"
done
ok ".goreleaser.yaml declares the deb/rpm contents, the noreplace config and the scripts"

# ---- the scripts, against a fake systemctl ----------------------------------------

mkdir -p "$sandbox/bin"
cat >"$sandbox/bin/systemctl" <<'EOF'
#!/bin/sh
printf '%s\n' "$*" >>"$SYSTEMCTL_LOG"
exit 0
EOF
chmod 0755 "$sandbox/bin/systemctl"
export PATH="$sandbox/bin:$PATH"
export SYSTEMCTL_LOG="$sandbox/calls"

: >"$SYSTEMCTL_LOG"
for arg in upgrade failed-upgrade deconfigure 1 2 3; do
    sh "$pkg/scripts/preremove.sh" "$arg"
    if grep -q 'stop' "$SYSTEMCTL_LOG"; then
        fail "preremove stopped the unit on '$arg' (an upgrade must not stop it)"
    fi
done
ok "preremove does nothing for deb upgrade/failed-upgrade/deconfigure and rpm 1+"

: >"$SYSTEMCTL_LOG"
for arg in remove 0; do
    sh "$pkg/scripts/preremove.sh" "$arg"
    grep -q '^stop cirak.service$' "$SYSTEMCTL_LOG" || fail "preremove did not stop on '$arg'"
    : >"$SYSTEMCTL_LOG"
done
ok "preremove stops only for deb remove and rpm 0"

: >"$SYSTEMCTL_LOG"
sh "$pkg/scripts/postinstall.sh" >/dev/null
grep -q '^daemon-reload$' "$SYSTEMCTL_LOG" || fail "postinstall did not run daemon-reload"
# An allow-list, not a deny-list: the only systemctl call of the postinstall is daemon-reload, so a verb or an option
# the deny-list did not think of (mask, kill, --now, ...) fails too (#581 P3-3).
if [ "$(grep -vxc 'daemon-reload' "$SYSTEMCTL_LOG" || true)" != 0 ]; then
    cat "$SYSTEMCTL_LOG" >&2
    fail "postinstall ran a systemctl command other than daemon-reload"
fi
ok "postinstall runs daemon-reload and nothing else"

: >"$SYSTEMCTL_LOG"
for arg in remove 0 upgrade 1; do
    sh "$pkg/scripts/postremove.sh" "$arg"
    [ ! -s "$SYSTEMCTL_LOG" ] || fail "postremove called systemctl on '$arg'"
done
grep -Fq 'rm -rf /etc/cirak' "$pkg/scripts/postremove.sh" || fail "postremove does not purge /etc/cirak"
if grep -Eq 'systemctl[[:space:]]+(start|stop|restart|enable)' "$pkg/scripts/postremove.sh"; then
    fail "postremove contains a start/stop/restart/enable call"
fi
ok "postremove never calls systemctl; its purge branch removes only /etc/cirak"

printf 'PASS: packaging file and maintainer-script checks\n'
