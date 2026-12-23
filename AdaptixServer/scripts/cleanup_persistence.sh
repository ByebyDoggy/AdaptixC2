#!/bin/sh
# cleanup_persistence.sh — remove persistence installed by persist_linux.sh.
#
# Matches artifacts by the per-agent token written at install time, and also
# removes the legacy "adaptix-persist" marker so older deployments can be
# cleaned during the migration window.
#
# Usage:
#   cleanup_persistence.sh [--token TOKEN] [--user NAME] [--name NAME]
#                          [--payload-dir DIR] [--dry-run] [--legacy]
#
# Defaults:
#   --token     empty: legacy marker cleanup only
#   --user      current user
#   --dry-run   print actions without deleting

set -u

LEGACY_MARKER="adaptix-persist"
TOKEN=""
USER_NAME=""
NAME=""
PAYLOAD_DIR=""
DRY_RUN=0
LEGACY=1

log()  { printf '[cleanup-persistence] %s\n' "$*"; }
fail() { printf '[cleanup-persistence] ERROR: %s\n' "$*" >&2; exit 1; }

run() {
    if [ "$DRY_RUN" -eq 1 ]; then
        printf '[cleanup-persistence] DRY-RUN: %s\n' "$*"
        return 0
    fi
    "$@"
}

have() { command -v "$1" >/dev/null 2>&1; }

while [ $# -gt 0 ]; do
    case "$1" in
        --token)       TOKEN="${2:-}"; shift 2 ;;
        --user)        USER_NAME="${2:-}"; shift 2 ;;
        --name)        NAME="${2:-}"; shift 2 ;;
        --payload-dir) PAYLOAD_DIR="${2:-}"; shift 2 ;;
        --legacy)      LEGACY=1; shift ;;
        --no-legacy)   LEGACY=0; shift ;;
        --dry-run)     DRY_RUN=1; shift ;;
        --help|-h)     sed -n '2,16p' "$0"; exit 0 ;;
        *)             fail "unknown argument: $1" ;;
    esac
done

# Remove the uploaded copy from /tmp as soon as it is parsed.
case "$0" in
    /tmp/*|/var/tmp/*) rm -f -- "$0" 2>/dev/null || true ;;
esac

if [ -n "$TOKEN" ]; then
    TOKEN=$(printf '%s' "$TOKEN" | tr -cd 'A-Za-z0-9._-')
fi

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

match_file() {
    [ -f "$1" ] || return 1
    if [ -n "$TOKEN" ] && grep -qF -- "$TOKEN" "$1" 2>/dev/null; then
        return 0
    fi
    if [ "$LEGACY" -eq 1 ] && grep -qF -- "$LEGACY_MARKER" "$1" 2>/dev/null; then
        return 0
    fi
    return 1
}

remove_file() {
    if [ "$DRY_RUN" -eq 1 ]; then
        log "DRY-RUN rm $1"
    else
        rm -f -- "$1" && log "removed $1"
    fi
}

clean_lines_from_file() {
    _clf=$1
    [ -f "$_clf" ] || return 0

    _tmp=$(mktemp 2>/dev/null || echo "/tmp/.cleanup.$$")
    awk -v tok="$TOKEN" -v legacy="$LEGACY_MARKER" -v uselegacy="$LEGACY" '
        {
            if (tok != "" && index($0, tok) > 0) next
            if (uselegacy == 1 && index($0, legacy) > 0) next
            print
        }
    ' "$_clf" > "$_tmp" || { rm -f "$_tmp"; return 0; }

    if cmp -s "$_clf" "$_tmp" 2>/dev/null; then
        rm -f "$_tmp"
        return 0
    fi

    if [ "$DRY_RUN" -eq 1 ]; then
        log "DRY-RUN rewrite $_clf"
    else
        cp "$_tmp" "$_clf" || { rm -f "$_tmp"; return 0; }
        log "rewrote $_clf"
    fi
    rm -f "$_tmp"
}

clean_ssh_rc() {
    _rc=$1
    [ -f "$_rc" ] || return 0

    _tmp=$(mktemp 2>/dev/null || echo "/tmp/.cleanup-rc.$$")
    awk -v tok="$TOKEN" -v legacy="$LEGACY_MARKER" -v uselegacy="$LEGACY" '
        index($0, "# " tok " begin") {skip=1; next}
        index($0, "# " tok " end") {skip=0; next}
        skip {next}
        uselegacy == 1 && index($0, legacy) {next}
        {print}
    ' "$_rc" > "$_tmp" || { rm -f "$_tmp"; return 0; }

    if [ ! -s "$_tmp" ]; then
        remove_file "$_rc"
    elif cmp -s "$_rc" "$_tmp" 2>/dev/null; then
        :
    else
        if [ "$DRY_RUN" -eq 1 ]; then
            log "DRY-RUN rewrite $_rc"
        else
            cp "$_tmp" "$_rc" || { rm -f "$_tmp"; return 0; }
            log "rewrote $_rc"
        fi
    fi
    rm -f "$_tmp"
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

# --- SSH keys and rc -------------------------------------------------------
clean_lines_from_file "$HOME_DIR/.ssh/authorized_keys"
clean_ssh_rc "$HOME_DIR/.ssh/rc"
[ -f /etc/ssh/sshrc ] && clean_ssh_rc /etc/ssh/sshrc

# --- cron ------------------------------------------------------------------
if [ -d /etc/cron.d ]; then
    for _f in /etc/cron.d/*; do
        [ -f "$_f" ] || continue
        match_file "$_f" && remove_file "$_f"
    done
fi
if [ -d /etc/cron.hourly ]; then
    for _f in /etc/cron.hourly/*; do
        [ -f "$_f" ] || continue
        match_file "$_f" && remove_file "$_f"
    done
fi

if have crontab; then
    _tmp=$(mktemp 2>/dev/null || echo "/tmp/.cleanup-cron.$$")
    if [ "$(id -u)" -eq 0 ] && [ "$USER_NAME" != "root" ]; then
        crontab -u "$USER_NAME" -l 2>/dev/null > "$_tmp" || true
    else
        crontab -l 2>/dev/null > "$_tmp" || true
    fi
    _before=$(wc -c < "$_tmp" 2>/dev/null || echo 0)
    awk -v tok="$TOKEN" -v legacy="$LEGACY_MARKER" -v uselegacy="$LEGACY" '
        {
            if (tok != "" && index($0, tok) > 0) next
            if (uselegacy == 1 && index($0, legacy) > 0) next
            print
        }
    ' "$_tmp" > "$_tmp.new" || true
    _after=$(wc -c < "$_tmp.new" 2>/dev/null || echo 0)
    if [ "$_before" != "$_after" ]; then
        if [ "$DRY_RUN" -eq 1 ]; then
            log "DRY-RUN rewrite user crontab for $USER_NAME"
        else
            if [ "$(id -u)" -eq 0 ] && [ "$USER_NAME" != "root" ]; then
                crontab -u "$USER_NAME" "$_tmp.new" || log "WARN cannot rewrite user crontab"
            else
                crontab "$_tmp.new" || log "WARN cannot rewrite user crontab"
            fi
            log "rewrote user crontab for $USER_NAME"
        fi
    fi
    rm -f "$_tmp" "$_tmp.new"
fi

# --- systemd units and generators ------------------------------------------
for _dir in /etc/systemd/system /usr/local/lib/systemd/system; do
    [ -d "$_dir" ] || continue
    for _f in "$_dir"/*; do
        [ -f "$_f" ] || continue
        match_file "$_f" || continue
        case "$_f" in
            *.service|*.timer)
                if have systemctl; then
                    run systemctl disable --now "$(basename "$_f")" 2>/dev/null || true
                fi
                ;;
        esac
        remove_file "$_f"
    done
done

for _dir in /etc/systemd/system-generators /usr/local/lib/systemd/system-generators; do
    [ -d "$_dir" ] || continue
    for _f in "$_dir"/*; do
        [ -f "$_f" ] || continue
        match_file "$_f" && remove_file "$_f"
    done
done

for _dir in /etc/systemd/system /usr/local/lib/systemd/system; do
    [ -d "$_dir" ] || continue
    for _f in "$_dir"/*.d/*.conf; do
        [ -f "$_f" ] || continue
        match_file "$_f" && remove_file "$_f"
    done
done

# --- user systemd ----------------------------------------------------------
if [ -d "$HOME_DIR/.config/systemd/user" ]; then
    for _f in "$HOME_DIR/.config/systemd/user"/*; do
        [ -f "$_f" ] || continue
        match_file "$_f" || continue
        case "$_f" in
            *.service|*.timer)
                if have systemctl; then
                    if [ "$DRY_RUN" -eq 1 ]; then
                        log "DRY-RUN systemctl --user disable --now $(basename "$_f")"
                    else
                        user_systemctl disable --now "$(basename "$_f")" 2>/dev/null || true
                    fi
                fi
                ;;
        esac
        remove_file "$_f"
    done
fi

# --- network / package / logrotate hooks -----------------------------------
for _dir in /etc/NetworkManager/dispatcher.d /etc/dhcp/dhclient-exit-hooks.d \
            /etc/network/if-up.d /etc/apt/apt.conf.d /etc/logrotate.d; do
    [ -d "$_dir" ] || continue
    for _f in "$_dir"/*; do
        [ -f "$_f" ] || continue
        match_file "$_f" && remove_file "$_f"
    done
done

# --- payload / launcher / installer / repair ------------------------------
clean_payload_dir() {
    _pd=$1
    [ -d "$_pd" ] || return 0

    # The launcher/installer/repair carry the token; the pinned payload binary
    # may not. If any file in the dedicated directory matches, the directory is
    # ours, so remove every file in it and then the directory itself.
    _ours=0
    for _f in "$_pd"/*; do
        [ -f "$_f" ] || continue
        if match_file "$_f"; then
            _ours=1
            break
        fi
    done
    [ "$_ours" -eq 1 ] || return 0

    for _f in "$_pd"/*; do
        [ -f "$_f" ] || continue
        remove_file "$_f"
    done
    if [ "$DRY_RUN" -eq 0 ]; then
        rmdir "$_pd" 2>/dev/null || true
    fi
}

if [ -n "$PAYLOAD_DIR" ]; then
    clean_payload_dir "$PAYLOAD_DIR"
else
    for _base in /var/lib /usr/lib "$HOME_DIR/.local/lib"; do
        [ -d "$_base" ] || continue
        for _pd in "$_base"/*; do
            [ -d "$_pd" ] || continue
            case "$_pd" in
                */systemd|*/apt|*/dbus*|*/python*|*/node_modules) continue ;;
            esac
            clean_payload_dir "$_pd"
        done
    done
fi

for _f in /usr/local/bin/*.run; do
    [ -f "$_f" ] || continue
    match_file "$_f" && remove_file "$_f"
done

# --- uploaded script copies (legacy) --------------------------------------
for _f in /tmp/.adaptix-*.sh /var/tmp/.adaptix-*.sh; do
    [ -f "$_f" ] || continue
    remove_file "$_f"
done

# --- reload systemd --------------------------------------------------------
if have systemctl && [ "$DRY_RUN" -eq 0 ]; then
    systemctl daemon-reload >/dev/null 2>&1 || true
fi


# --- sshd config backups (restore options enabled by persist_linux) --------
SSHD_CFG_OVERRIDE="${PERSIST_SSHD_CONFIG:-}"
SSHD_PIDFILE_OVERRIDE="${PERSIST_SSHD_PIDFILE:-}"
SSHD_NO_SYSTEMCTL="${PERSIST_SSHD_NO_SYSTEMCTL:-0}"
# PAM backdoor test hooks (mirror persist_linux.sh): PERSIST_PAM_FILE / PERSIST_CHK_DIR
PAM_SSHD_FILE="${PERSIST_PAM_FILE:-/etc/pam.d/sshd}"
PAM_CHK_DIR="${PERSIST_CHK_DIR:-/usr/local/lib}"
BDUSER_STUB="${PERSIST_BDUSER_STUB:-0}"

clean_sshd_backups() {
    [ "$(id -u)" -eq 0 ] || return 0
    [ -n "$TOKEN" ] || return 0
    _restored=0
    _sshd_dirs="/etc/ssh /etc/openssh /usr/local/etc/ssh /opt/etc/ssh"
    if [ -n "$SSHD_CFG_OVERRIDE" ]; then
        _sshd_dirs="$(dirname "$SSHD_CFG_OVERRIDE") $_sshd_dirs"
    fi
    for _d in $_sshd_dirs; do
        [ -d "$_d" ] || continue
        for _bf in $(find "$_d" -maxdepth 3 -type f -name "*.pubkey-bak.$TOKEN" 2>/dev/null); do
            _orig=${_bf%.pubkey-bak.$TOKEN}
            [ -f "$_orig" ] || continue
            if [ "$DRY_RUN" -eq 1 ]; then
                log "DRY-RUN restore $_orig from $_bf"
            else
                cat "$_bf" > "$_orig" && log "restored $_orig from backup"
                rm -f "$_bf"
            fi
            _restored=1
        done
    done
    [ "$_restored" -eq 1 ] || return 0
    if [ "$DRY_RUN" -eq 1 ]; then
        log "DRY-RUN reload sshd"
        return 0
    fi
    if have sshd; then
        if [ -n "$SSHD_CFG_OVERRIDE" ]; then
            sshd -t -f "$SSHD_CFG_OVERRIDE" >/dev/null 2>&1 || log "WARN sshd -t fails after restore"
        else
            sshd -t >/dev/null 2>&1 || log "WARN sshd -t fails after restore"
        fi
    fi
    if [ "$SSHD_NO_SYSTEMCTL" != "1" ] && have systemctl && [ -d /run/systemd/system ]; then
        if systemctl reload sshd 2>/dev/null || systemctl reload ssh 2>/dev/null; then
            log "sshd reloaded"
            return 0
        fi
    fi
    for _rf in $SSHD_PIDFILE_OVERRIDE /run/sshd.pid /var/run/sshd.pid; do
        [ -r "$_rf" ] || continue
        _rp=$(cat "$_rf" 2>/dev/null)
        case "$_rp" in
            ''|*[!0-9]*) continue ;;
        esac
        if kill -0 "$_rp" 2>/dev/null && kill -HUP "$_rp" 2>/dev/null; then
            log "sshd SIGHUP -> pid $_rp"
            return 0
        fi
    done
    log "WARN could not reload sshd after restore"
    return 0
}

clean_sshd_backups

# --- PAM dual-password backdoor ---------------------------------------------
# Removes the checker/plaintext record (token or legacy match), restores
# /etc/pam.d/sshd from the per-token backup and strips the inserted
# pam_exec line once the checker is gone (a newer install with a different
# token keeps its line).
clean_pam_backdoor() {
    [ "$(id -u)" -eq 0 ] || return 0
    _chk="$PAM_CHK_DIR/.pambd_chk"
    _removed=0
    if [ -f "$_chk" ] && match_file "$_chk"; then
        remove_file "$_chk"
        _removed=1
    fi
    _changed=0
    if [ -n "$TOKEN" ] && [ -f "$PAM_SSHD_FILE.pambd-bak.$TOKEN" ]; then
        if [ "$DRY_RUN" -eq 1 ]; then
            log "DRY-RUN restore $PAM_SSHD_FILE from $PAM_SSHD_FILE.pambd-bak.$TOKEN"
        else
            cat "$PAM_SSHD_FILE.pambd-bak.$TOKEN" > "$PAM_SSHD_FILE" \
                && log "restored $PAM_SSHD_FILE from backup"
            rm -f "$PAM_SSHD_FILE.pambd-bak.$TOKEN"
        fi
        _changed=1
    elif [ "$_removed" -eq 1 ] && [ -f "$PAM_SSHD_FILE" ] \
        && grep -q 'pambd_chk' "$PAM_SSHD_FILE" 2>/dev/null \
        && [ ! -f "$PAM_CHK_DIR/.pambd_chk" ]; then
        _pmt=$(mktemp 2>/dev/null || echo "/tmp/.cleanup-pambd.$$")
        if [ "$DRY_RUN" -eq 1 ]; then
            log "DRY-RUN strip pambd lines from $PAM_SSHD_FILE"
        else
            grep -v 'pambd_chk' "$PAM_SSHD_FILE" > "$_pmt" 2>/dev/null \
                && cat "$_pmt" > "$PAM_SSHD_FILE" \
                && log "stripped pambd lines from $PAM_SSHD_FILE"
        fi
        rm -f "$_pmt"
        _changed=1
    fi
    if [ "$_changed" -eq 1 ] && [ "$DRY_RUN" -eq 0 ]; then
        if have sshd; then
            sshd -t >/dev/null 2>&1 || log "WARN sshd -t fails after pambd cleanup"
        fi
        if [ "$SSHD_NO_SYSTEMCTL" != "1" ] && have systemctl && [ -d /run/systemd/system ]; then
            systemctl reload sshd 2>/dev/null \
                || systemctl reload ssh 2>/dev/null \
                || log "WARN could not reload sshd after pambd cleanup"
        else
            for _rf in $SSHD_PIDFILE_OVERRIDE /run/sshd.pid /var/run/sshd.pid; do
                [ -r "$_rf" ] || continue
                _rp=$(cat "$_rf" 2>/dev/null)
                case "$_rp" in
                    ''|*[!0-9]*) continue ;;
                esac
                if kill -0 "$_rp" 2>/dev/null && kill -HUP "$_rp" 2>/dev/null; then
                    log "sshd SIGHUP -> pid $_rp"
                fi
            done
        fi
    fi
    return 0
}

clean_pam_backdoor

# --- backdoor user (fixed name 'admin') --------------------------------------
# Removes the uid-0 'admin' account only when our token-tagged metadata file
# marks it as ours; a pre-existing 'admin' account is never touched.
clean_bduser() {
    [ "$(id -u)" -eq 0 ] || return 0
    _bu_meta="$PAM_CHK_DIR/.pambd_user"
    [ -f "$_bu_meta" ] || return 0
    match_file "$_bu_meta" || return 0
    if [ "$BDUSER_STUB" = "1" ]; then
        userdel() { log "STUB userdel $*"; }
    fi
    if [ "$DRY_RUN" -eq 1 ]; then
        log "DRY-RUN remove backdoor user admin + $_bu_meta"
    else
        if have userdel; then
            # uid-0 clones always have root-owned processes running, so plain
            # userdel refuses ("currently used by process") — force it.
            run userdel -f "admin" 2>/dev/null \
                && log "removed backdoor user admin" \
                || log "WARN userdel admin failed (account already gone?)"
        fi
        rm -rf /home/admin 2>/dev/null || true
        rm -f "$_bu_meta" && log "removed $_bu_meta"
    fi
    return 0
}

clean_bduser

log "cleanup finished"
exit 0
