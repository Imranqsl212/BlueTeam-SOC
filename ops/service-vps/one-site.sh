#!/bin/sh
# Run with sh from a verified Linux console kit. User services only.
set -eu
umask 077
export LC_ALL=C
unset CDPATH

fail() { printf '%s\n' "$1" >&2; exit 1; }
usage() {
    fail 'Usage: sh one-site.sh install|upgrade ABSOLUTE_INBOX_KIT, enable REVIEWED_DIGEST, review, status, test-inbox, receipt DELIVERY_ID, inbox, pause, resume or remove'
}
present() { [ -e "$1" ] || [ -L "$1" ]; }
regular() { [ ! -L "$1" ] && [ -f "$1" ] || fail 'Expected a regular file in the verified kit or private installation.'; }
digest() {
    [ "${#1}" -eq 64 ] || fail 'Expected the full 64-character digest.'
    case "$1" in *[!a-f0-9]*) fail 'Expected a lowercase SHA-256 digest.' ;; esac
}
# The shell and systemd must agree on the destination. Refuse redirected
# configuration directories, substituted files and writable parent paths.
owned() {
    [ -d "$1" ] && [ ! -L "$1" ] && [ "$(cd "$1" && pwd -P)" = "$1" ] &&
        [ "$(stat -c %u "$1")" = "$uid" ] || fail 'Use a real directory owned by this account.'
    mode=$(stat -c %a "$1")
    [ "$((0$mode & 022))" -eq 0 ] || fail 'A parent directory is writable by another account.'
}
managed() {
    owned "$1"
    [ "$mode" = 700 ] || fail 'Expected private installation directories with mode 700.'
}
userctl() { systemctl --user "$@"; }

[ "$#" -gt 0 ] || usage
action=$1
shift
case "$action" in
    install|upgrade|enable) [ "$#" -eq 1 ] || usage ;;
    receipt)
        [ "$#" -eq 1 ] || usage
        [ "${#1}" -eq 64 ] || fail 'Use the full 64-character delivery ID from the panel.'
        case "$1" in *[!a-f0-9]*) fail 'Expected a lowercase hexadecimal delivery ID.' ;; esac ;;
    review|status|test-inbox|inbox|pause|resume|remove) [ "$#" -eq 0 ] || usage ;;
    *) usage ;;
esac
[ "$(uname -s)" = Linux ] || fail 'This kit requires Linux.'
uid=$(id -u)
[ "$uid" != 0 ] || fail 'Use a dedicated unprivileged account.'
case "$HOME" in /*) ;; *) fail 'Use a private absolute home directory.' ;; esac
owned "$HOME"
[ "${XDG_CONFIG_HOME:-$HOME/.config}" = "$HOME/.config" ] || fail 'Use the default user configuration directory.'
root="$HOME/blue-soc-site"
site="$root/site"
receipts="$root/receipts"
units="$HOME/.config/systemd/user"
panel=blue-soc-site.service
inbox=blue-soc-site-inbox.service
case "$(uname -m)" in
    x86_64) cpu=amd64 ;;
    aarch64|arm64) cpu=arm64 ;;
    *) fail 'Supply an x64 or ARM64 Linux kit.' ;;
esac

# Read only the three fixed files from the two separately verified packages.
# Check the bytes after copying. Never execute a command from a manifest.
copy_program() {
    regular "$1/SHA256SUMS"
    regular "$1/$2"
    install -m 700 "$1/$2" "$stage/$3"
    hash=$(sha256sum < "$stage/$3")
    grep -Fqx "${hash%% *}  $2" "$1/SHA256SUMS" || fail 'Program checksum mismatch. Recheck both original kits.'
}
manifest() { (cd "$1" && sha256sum bluesoc-vps bluesoc-lite blue-inbox); }
verify_release() {
    managed "$1"
    for name in bluesoc-vps bluesoc-lite blue-inbox SHA256SUMS; do regular "$1/$name"; done
    manifest "$1" | cmp -s - "$1/SHA256SUMS" || fail 'Installed program bytes changed.'
    hash=$(sha256sum < "$1/SHA256SUMS")
    [ "$1" = "$root/release-${hash%% *}" ] || fail 'Unexpected release directory.'
}
write_marker() {
    marker=$(mktemp "$root/.selection.XXXXXXXX")
    printf '%s\n' "$2" > "$marker"
    mv -f "$marker" "$root/$1"
}
select_release() {
    regular "$root/current"
    release=$(cat "$root/current")
    digest "$release"
    bin="$root/release-$release"
    verify_release "$bin"
}
cleanup_stage() {
    if [ -n "${stage:-}" ]; then
        rm -f "$stage/bluesoc-vps" "$stage/bluesoc-lite" "$stage/blue-inbox" "$stage/SHA256SUMS"
        rmdir "$stage"
    fi
    # Allow a retry after a bad kit. Never discard a partially created site.
    if [ "$action" = install ]; then rmdir "$root" 2>/dev/null || :; fi
}
stage_release() {
    kit=$(cd "$(dirname "$0")" && pwd -P)
    case "$1" in /*) ;; *) fail 'Use an absolute path to the verified Blue Inbox kit.' ;; esac
    owned "$1"
    stage=$(mktemp -d "$root/.stage.XXXXXXXX")
    copy_program "$kit" bluesoc-vps bluesoc-vps
    copy_program "$kit" bluesoc-lite bluesoc-lite
    copy_program "$1" "blue-inbox-linux-$cpu" blue-inbox
    manifest "$stage" > "$stage/SHA256SUMS"
    hash=$(sha256sum < "$stage/SHA256SUMS")
    release=${hash%% *}
    digest "$release"
    bin="$root/release-$release"
    if ! present "$bin"; then
        mv "$stage" "$bin"
        stage=
    fi
    verify_release "$bin"
}
review() {
    "$bin/bluesoc-vps" review "$site"
}
check_approval() {
    digest "$1"
    selection=$(review)
    [ "$(printf '%s\n' "$selection" | sed -n 's/^approval //p')" = "$1" ] ||
        fail 'Scope or version changed. Run review and approve the new digest explicitly.'
}
unit() {
    case "$1" in
        "$panel")
            description='Blue SOC one-site console'
            command="bluesoc-vps run %h/blue-soc-site/site --approve $approval"
            printf '[Unit]\nAfter=%s\n' "$inbox"
            ;;
        "$inbox")
            description='Blue SOC one-site notification inbox'
            command='blue-inbox serve -dir %h/blue-soc-site/receipts'
            printf '[Unit]\n'
            ;;
    esac
    cat <<EOF
Description=$description
StartLimitIntervalSec=120
StartLimitBurst=3

[Service]
Type=exec
UMask=0077
NoNewPrivileges=true
LimitCORE=0
ExecStart=%h/blue-soc-site/release-$release/$command
Restart=on-failure
RestartSec=5
TimeoutStopSec=40

[Install]
WantedBy=default.target
EOF
}
check_units() {
    for dir in "$HOME/.config" "$HOME/.config/systemd" "$units"; do
        if present "$dir"; then owned "$dir"; fi
    done
    if present "$root/approval"; then
        regular "$root/approval"
        approval=$(cat "$root/approval")
        digest "$approval"
    fi
    assigned=no
    for name in "$inbox" "$panel"; do
        if present "$units/$name"; then
            [ -n "${approval:-}" ] || fail 'Existing user service belongs to another installation.'
            regular "$units/$name"
            unit "$name" | cmp -s - "$units/$name" || fail 'User service changed. Review it before continuing.'
            assigned=yes
        fi
    done
}
pause() {
    if [ "$assigned" = yes ]; then
        # Stop readers before their recipient. Preserve both durable stores.
        for name in "$panel" "$inbox"; do
            if present "$units/$name"; then
                userctl disable --now "$name"
                rm "$units/$name"
            fi
        done
        userctl daemon-reload
    fi
}
start() {
    mkdir -p "$units"
    for name in "$inbox" "$panel"; do
        if ! present "$units/$name"; then
            # Create without clobbering a pre-existing unit.
            (set -C; unit "$name" > "$units/$name")
        fi
    done
    userctl daemon-reload
    userctl enable --now "$inbox" "$panel"
    echo 'Start requested. Run status and confirm receipt of a fresh source record.'
}
linger_status() {
    linger=$(loginctl show-user "$uid" -p Linger --value 2>/dev/null || true)
    if [ "$linger" = yes ]; then
        echo 'linger=yes'
    else
        echo 'Boot and logout continuity unconfirmed. Ask the host administrator about user lingering.'
    fi
}

stage=
if [ "$action" = install ]; then
    mkdir -m 700 "$root" || fail 'Use a fresh home or upgrade a paused installation. Existing data was left intact.'
fi
case "$action" in install|upgrade) trap cleanup_stage EXIT ;; esac
managed "$root"
exec 9< "$root"
flock -n 9 || fail 'Another site operation is active.'
approval=
if [ "$action" = install ]; then
    check_units
    stage_release "$1"
    "$bin/bluesoc-vps" init "$site" --inbox
    "$bin/blue-inbox" init -dir "$receipts" -workspace svc-site -service site -receiver duty -port 19120
    write_marker current "$release"
    echo 'Installed. No service started. Secure site/owner.token, then run review.'
    exit 0
fi
select_release
check_units
case "$action" in
    review)
        echo "release=$release"
        echo 'Enable starts two user services now and at user-manager startup. Notifications stay local.'
        linger_status
        review ;;
    enable)
        check_approval "$1"
        [ "$assigned" = no ] || [ "$approval" = "$1" ] || fail 'Pause both services before changing their approval.'
        approval=$1
        write_marker approval "$approval"
        start ;;
    resume)
        [ -n "$approval" ] || fail 'Run review and enable before resuming.'
        check_approval "$approval"
        start ;;
    status)
        echo "installed=$release"
        for name in "$panel" "$inbox"; do
            if present "$units/$name"; then
                active=$(userctl show "$name" -p ActiveState --value) || fail 'Cannot read the user service state.'
                echo "$name=$active"
            else
                echo "$name=unregistered"
            fi
        done
        linger_status
        "$bin/bluesoc-vps" diagnose "$site"
        "$bin/blue-inbox" status -dir "$receipts" ;;
    test-inbox)
        "$bin/blue-inbox" test -dir "$receipts" ;;
    receipt)
        "$bin/blue-inbox" receipt -dir "$receipts" -id "$1" ;;
    inbox)
        "$bin/blue-inbox" list -dir "$receipts" ;;
    pause)
        pause
        echo 'User units removed. Site data and the delivery queue remain available.' ;;
    upgrade)
        [ "$assigned" = no ] && [ "$("$bin/bluesoc-vps" status "$site")" = stopped ] ||
            fail 'Pause the site before upgrading.'
        stage_release "$1"
        "$bin/bluesoc-vps" review "$site" >/dev/null
        "$bin/blue-inbox" status -dir "$receipts" >/dev/null
        rm -f "$root/approval"
        write_marker current "$release"
        echo 'Programs staged. Review again before starting. The earlier kit is retained.' ;;
    remove)
        pause
        [ "$("$bin/bluesoc-vps" status "$site")" = stopped ] || fail 'Site manager is still running.'
        for dir in "$root"/release-*; do verify_release "$dir"; done
        for dir in "$root"/release-*; do
            rm "$dir/bluesoc-vps" "$dir/bluesoc-lite" "$dir/blue-inbox" "$dir/SHA256SUMS"
            rmdir "$dir"
        done
        rm -f "$root/approval" "$root/current"
        echo 'Removed installed programs. Preserved site, inputs, owner credentials, evidence and receipts.' ;;
esac
