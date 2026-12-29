#!/usr/bin/env bash
# L1 of ADR-038 A18 (section 6 with step 8): the maintainer's live test of one sign-in volume shared by two containers while a Claude login renews. Run by the maintainer, as root,
# on the host with rc.27; every container is started by the workspace daemon's user on its own socket, never by root's or the system's Docker.
#
#   check            root, the tools, the guards, the daemon, the image (pinned by digest); it starts one throwaway container to read the version of claude in it (v2.1.318 or
#                    later, A18 P10) and changes nothing else
#   signin           the test volume; claude auth login WITHOUT a terminal, stopped at its prompt (is a link printed, is a prompt printed, is a file left: P12, P13); then WITH a
#                    terminal, where you sign in yourself; then claude auth status: authMethod and whether loginExpiresAt is there
#   run [HOURS]      two containers on the one volume, each calling claude once a minute for HOURS (default 24), noting the inode and time of the credentials file, never its content
#   status           the two loops: calls against the ones expected, failures by class, the first failing minute, whether each loop finished; then, once both have ended,
#                    claude auth status in a fresh container on the volume; the verdict: GEÇTİ only for a run that ran whole (each loop said bitti, at least 90 % of the calls)
#   paths            opencode debug paths in a throwaway container with an empty home (A18 O3); no sign-in is made
#   clean            removes the two containers; the volume only after you type its name
#
# No line this script prints holds a secret: the code, the status JSON and the credentials file are never printed, and a failed call is logged by a closed class (rate, network,
# sign_in, other), never its text. The sign-in link of `signin`'s second step comes from claude itself and appears on your terminal only: do not record that session.
# The run uses your subscription: two calls a minute, about 2,900 in 24 hours. Its containers are not the shape of a workspace's (default capabilities, a writable root, the
# daemon's default network), so a pass is for the shared volume; L2 repeats the check in a workspace's own shape. Lines are in Turkish for the maintainer.
set -Eeuo pipefail
umask 077
PATH=${LL_PATH:-/usr/sbin:/usr/bin:/sbin:/bin}; export PATH

DAEMON_USER=${DAEMON_USER:-cirak-ws}
SOCK=${SOCK:-/run/cirak-ws-sock/docker.sock}
IMAGE=${IMAGE:-}                          # the image of the workspace template, as in its templates file: name@sha256:<64 hex>
VOLUME=${VOLUME:-cirak-login-l1test}      # a test owner's volume, never a real person's
WANT=2.1.318                              # loginExpiresAt from this version on (A18 P10)
A=cirak-l1-a B=cirak-l1-b
MNT=/home/ws/.cirak-login
CRED=$MNT/claude/.credentials.json

say()  { printf '%s\n' "$*" || true; }
ok()   { printf 'tamam  %s\n' "$*" || true; }
warn() { printf 'uyarı  %s\n' "$*" || true; }
die()  { printf 'DUR    %s\n' "$*" >&2 || true; exit 1; }
trap 'printf "DUR    beklenmeyen hata, satır %s; aynı komutu tekrar çalıştırın ya da: %s check\n" "$LINENO" "$0" >&2 || true' ERR

[ "$(id -u)" = 0 ] || die "root olarak çalıştırın (sudo $0 ${1:-check})"
for t in runuser getent docker timeout grep sed; do command -v "$t" >/dev/null || die "$t bulunamadı"; done
getent passwd "$DAEMON_USER" >/dev/null || die "$DAEMON_USER kullanıcısı yok"
# the guards the header promises, which the environment cannot talk round: the daemon's own socket, never root's or the system's; never root as the daemon's user; a test volume only
[[ $SOCK =~ ^/run/cirak-ws-sock/[A-Za-z0-9._-]+$ && $SOCK != *..* ]] || die "SOCK /run/cirak-ws-sock/ altında olmalı (root'un ya da sistemin Docker'ı asla): $SOCK"
[ "$(getent passwd "$DAEMON_USER" | cut -d: -f3)" != 0 ] || die "DAEMON_USER root olamaz (uid 0): $DAEMON_USER"
[[ $VOLUME =~ ^cirak-login-l1test[a-z0-9-]{0,32}$ ]] || die "VOLUME cirak-login-l1test ile başlamalı (gerçek bir kişinin volume'u asla): $VOLUME"
[[ $IMAGE =~ ^[a-z0-9]([a-z0-9._:/-]{0,198}[a-z0-9])?@sha256:[0-9a-f]{64}$ ]] || die "IMAGE ayarlı değil ya da digest ile sabitlenmemiş: IMAGE=<şablondaki image> $0 ${1:-check}"

# The daemon's user runs docker on its own socket, with a clean environment, from /.
dk() { local h; h=$(getent passwd "$DAEMON_USER" | cut -d: -f6); (trap - ERR; cd / && runuser -u "$DAEMON_USER" -- env -i HOME="$h" PATH=/usr/bin:/bin DOCKER_HOST="unix://$SOCK" docker "$@"); }
on_vol() { dk run --rm -v "$VOLUME:$MNT" -e CLAUDE_CONFIG_DIR="$MNT/claude" "$@"; }
newer() { [ "$(printf '%s\n%s\n' "$WANT" "$1" | sort -V | head -1)" = "$WANT" ]; }

check() {
	dk version --format '{{.Server.Version}}' >/dev/null 2>&1 || die "$DAEMON_USER'in daemon'una $SOCK üzerinden ulaşılamıyor"
	ok "$DAEMON_USER'in daemon'u yanıt veriyor"
	dk image inspect "$IMAGE" >/dev/null 2>&1 || die "imaj bu daemon'da yok: önce $DAEMON_USER olarak çekin"
	local v; v=$(dk run --rm --network none "$IMAGE" claude --version 2>/dev/null | grep -oE '[0-9]+\.[0-9]+\.[0-9]+' | head -1 || true)
	[ -n "$v" ] || die "imajda claude çalışmadı"
	newer "$v" || die "imajdaki claude $v; en az $WANT gerekli (loginExpiresAt)"
	ok "imajdaki claude $v (en az $WANT)"
}

signin() {
	check
	local u; u=$(dk run --rm --network none "$IMAGE" id -u)
	dk volume create --label cirak.test=l1 "$VOLUME" >/dev/null
	dk run --rm --network none --user 0 -v "$VOLUME:/v" "$IMAGE" sh -c "mkdir -p /v/claude && chown -R $u:$u /v && chmod 700 /v"
	ok "test volume'u hazır: $VOLUME"
	say "-- 1. adım: terminal olmadan claude auth login (20 saniye sonra durdurulur; bağlantının kendisi yazılmaz)"
	local out rc=0; out=$(on_vol -i "$IMAGE" timeout 20 claude auth login </dev/null 2>&1) || rc=$?
	if grep -qE 'https://[^ ]+' <<<"$out"; then say "bağlantı yazdı: evet"; else say "bağlantı yazdı: hayır"; fi
	if grep -qiE 'paste|code' <<<"$out"; then say "kod istemi yazdı: evet"; else say "kod istemi yazdı: hayır"; fi
	say "çıkış kodu: $rc"
	if on_vol --network none "$IMAGE" test -e "$CRED"; then warn "yarım kalan giriş bir dosya bıraktı (A18 P13 tutmuyor)"; else ok "yarım kalan giriş dosya bırakmadı"; fi
	say "-- 2. adım: terminal ile claude auth login. Gösterilen bağlantıyı tarayıcıda açın, giriş yapın, kodu buraya yapıştırın."
	on_vol -it "$IMAGE" claude auth login || die "giriş tamamlanmadı; tekrar: $0 signin"
	status_one
}

# authMethod and whether loginExpiresAt is there; nothing else of the JSON is printed.
status_one() {
	local js rc=0; js=$(on_vol "$IMAGE" claude auth status 2>/dev/null) || rc=$?
	say "claude auth status çıkış kodu: $rc"
	say "authMethod: $(grep -oE '"authMethod" *: *"[a-z_.]+"' <<<"$js" | sed -E 's/.*"([a-z_.]+)"$/\1/' || echo yok)"
	if grep -qE '"loginExpiresAt" *: *"[0-9]{4}-[0-9]{2}-[0-9]{2}' <<<"$js"; then say "loginExpiresAt: var ($(grep -oE '"loginExpiresAt" *: *"[0-9]{4}-[0-9]{2}-[0-9]{2}' <<<"$js" | grep -oE '[0-9]{4}-[0-9]{2}-[0-9]{2}'))"
	else say "loginExpiresAt: yok"; fi
}

# LOOP is what each of the two containers runs: one call a minute for HOURS, a line for each call with its exit code, the closed class of a failure (never its text) and
# the inode and time of the credentials file (never its content), then "bitti".
# shellcheck disable=SC2016
LOOP='end=$(( $(date +%s) + HOURS*3600 ))
while [ "$(date +%s)" -lt "$end" ]; do
	out=$(claude -p "say ok" 2>&1 >/dev/null); rc=$?; c=ok
	if [ "$rc" -ne 0 ]; then
		case "$out" in
			*[Rr]ate*|*429*|*"usage limit"*) c=rate ;;
			*ENOTFOUND*|*ECONNRESET*|*ETIMEDOUT*|*EAI_AGAIN*|*[Nn]etwork*) c=network ;;
			*"log in"*|*[Ll]ogin*|*401*|*[Aa]uthenticat*|*credential*) c=sign_in ;;
			*) c=other ;;
		esac
	fi
	echo "$(date -u +%FT%T) exit=$rc class=$c $(stat -c "inode=%i mtime=%Y" "$CRED" 2>/dev/null || echo dosya=yok)"
	sleep 60
done
echo bitti'

run() {
	local hours=${1:-24}; [[ $hours =~ ^[1-9][0-9]{0,2}$ ]] || die "saat 1 ile 999 arasında bir sayı olmalı"
	check
	dk volume inspect "$VOLUME" >/dev/null 2>&1 || die "önce: $0 signin"
	local n
	for n in $A $B; do
		dk rm -f "$n" >/dev/null 2>&1 || true
		dk run -d --name "$n" --label cirak.test=l1 --label cirak.test.hours="$hours" -v "$VOLUME:$MNT" -e CLAUDE_CONFIG_DIR="$MNT/claude" -e HOURS="$hours" -e CRED="$CRED" \
			"$IMAGE" sh -c "$LOOP" >/dev/null
		ok "$n başladı ($hours saat, dakikada bir çağrı)"
	done
	say "durum için: $0 status"
}

status() {
	local n lines calls fails first running hours want fin cls run=0 bad=0 short=0 signin=0
	for n in $A $B; do
		lines=$(dk logs "$n" 2>/dev/null) || die "$n yok; önce: $0 run"
		calls=$(grep -c ' exit=' <<<"$lines" || true); fails=$(grep -c ' exit=[1-9]' <<<"$lines" || true)
		fin=$(grep -cx bitti <<<"$lines" || true)
		running=$(dk inspect -f '{{.State.Running}}' "$n" 2>/dev/null || echo false)
		hours=$(dk inspect -f '{{index .Config.Labels "cirak.test.hours"}}' "$n" 2>/dev/null || true)
		[[ $hours =~ ^[1-9][0-9]{0,2}$ ]] || hours=0
		want=$((hours * 60 * 9 / 10))
		say "$n: çağrı $calls (beklenen en az $want), başarısız $fails, bitti: $([ "$fin" -gt 0 ] && echo evet || echo hayır), çalışıyor: $([ "$running" = true ] && echo evet || echo hayır)"
		if [ "$fails" -gt 0 ]; then
			bad=1; first=$(grep -n -m1 ' exit=[1-9]' <<<"$lines" | cut -d: -f1)
			cls=$(grep ' exit=[1-9]' <<<"$lines" | grep -oE 'class=[a-z_]+' | cut -d= -f2 | sort | uniq -c | awk '{printf "%s%s %s", (NR>1?", ":""), $2, $1}')
			say "  sınıflar: $cls"
			grep ' exit=[1-9]' <<<"$lines" | grep -q 'class=sign_in' && signin=1
			say "  ilk başarısız dakika ve çevresi:"; sed -n "$((first > 2 ? first - 2 : 1)),$((first + 2))p" <<<"$lines" | sed 's/^/    /'
		fi
		if [ "$running" = true ]; then run=1
		elif [ "$fin" -eq 0 ] || [ "$hours" -eq 0 ] || [ "$calls" -lt "$want" ]; then short=1; fi
	done
	if [ "$run" = 1 ]; then
		say "SONUÇ: SÜRÜYOR. $([ "$bad" = 1 ] && echo 'Başarısız çağrılar var (yukarıda).' || echo 'Şimdiye kadar hiçbir çağrı başarısız olmadı.')"
		return
	fi
	local frc=0; on_vol "$IMAGE" claude auth status >/dev/null 2>&1 || frc=$?
	say "son claude auth status (taze bir container'da, volume üzerinde): $frc"
	if [ "$bad" = 1 ] && [ "$signin" = 1 ]; then say "SONUÇ: KALDI. Girişle ilgili başarısız çağrılar var; ilk başarısız dakikayı ve çevresini #2468'e yazın: A18'in kilidi (DQ-L-5) gerekebilir."
	elif [ "$bad" = 1 ]; then say "SONUÇ: KALDI, ama başarısızlıklar girişle ilgili değil (sınıflar yukarıda): kilit sorusunu yanıtlamıyor. Sınıfları #2468'e yazın ve testi tekrar koşun."
	elif [ "$short" = 1 ]; then say "SONUÇ: EKSİK. Test tam koşmadı (bir döngü bitmedi ya da çağrılar beklenenin %90'ından az): GEÇTİ değil; tekrar: $0 run [saat]"
	elif [ "$frc" != 0 ]; then say "SONUÇ: KALDI. Döngüler başarısız çağrı yazmadı ama son claude auth status $frc: giriş sonunda geçerli değil. #2468'e yazın."
	else say "SONUÇ: GEÇTİ. İki döngü de tam koştu, başarısız çağrı yok, son status 0. Sonucu #2468'e yazın."; fi
}

paths() {
	check
	say "-- opencode debug paths (boş bir home ile, giriş yok):"
	dk run --rm --network none -e HOME=/tmp/empty "$IMAGE" sh -c 'mkdir -p /tmp/empty && opencode debug paths' 2>&1 | sed 's/^/  /' || warn "opencode debug paths çalışmadı"
}

clean() {
	local n; for n in $A $B; do dk rm -f "$n" >/dev/null 2>&1 && ok "$n kaldırıldı" || true; done
	local typed=""; printf 'Volume %s silinsin mi? Silmek için adını yazın, korumak için Enter: ' "$VOLUME"; read -r typed || true
	if [ "$typed" = "$VOLUME" ]; then dk volume rm "$VOLUME" >/dev/null && ok "$VOLUME silindi"; else ok "$VOLUME korundu"; fi
}

case ${1:-check} in
	check) check ;; signin) signin ;; run) run "${2:-24}" ;; status) status ;; paths) paths ;; clean) clean ;;
	*) die "bilinmeyen komut: ${1}. Komutlar: check, signin, run [saat], status, paths, clean" ;;
esac
