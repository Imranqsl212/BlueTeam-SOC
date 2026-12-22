#!/bin/sh
# Blue SOC Lite preview. Install in a new per-user directory only.
# sh lite.sh [--start] [--archive PATH]
# Keep all actions inside the function so a truncated download cannot run them.
install_blue_soc() (
    set -eu
    umask 077
    export LC_ALL=C LANG=C LC_CTYPE=C
    fail() { printf '%s\n' "$*" >&2; exit 1; }
    run=no
    local_file=
    if [ "$#" -gt 0 ] && [ "$1" = --start ]; then run=yes; shift; fi
    if [ "$#" -eq 2 ] && [ "$1" = --archive ] && [ -n "$2" ]; then
        local_file=$2
    elif [ "$#" -ne 0 ]; then
        fail 'Usage: sh lite.sh [--start] [--archive PATH]'
    fi
    case ${HOME:-} in
        /|'') fail 'Use your own home directory.' ;;
        /*) ;;
        *) fail 'HOME must be an absolute path.' ;;
    esac
    [ -d "$HOME" ] || fail 'HOME must exist.'
    system=$(uname -s)
    machine=$(uname -m)
    case "$system/$machine" in
        Darwin/arm64)
            platform=darwin-arm64
            expected=33699bd408860767c9fb104fb6f94989091e3d5c549fc72863d53841a76a71cb ;;
        Darwin/x86_64)
            platform=darwin-amd64
            expected=a96b889bdaa8f9ade4bc8f6772abcd4ea69db092fd120ca41c6282cb54cb032b ;;
        Linux/x86_64|Linux/amd64)
            platform=linux-amd64
            expected=b4a16cda5a8b0ef6e90ff70963330d3ddce80e7f5c369bff963de4575e8a2ec3 ;;
        Linux/aarch64|Linux/arm64)
            platform=linux-arm64
            expected=125a1f766a909e53adb827d9981c6d9637f2987860ad5d62433359b90125218f ;;
        *) fail "No Lite preview for $system/$machine. Try https://imranqsl212.github.io/BlueTeam-SOC/" ;;
    esac

    dest="$HOME/.blue-soc"
    if [ -e "$dest" ] || [ -L "$dest" ]; then
        fail "Already exists: $dest. Left unchanged. To reopen an existing installation, run ~/.blue-soc/start"
    fi
    tmp=$(mktemp -d "$HOME/.blue-soc-download.XXXXXXXX")
    trap 'rm -rf "$tmp"' EXIT
    trap 'exit 1' HUP INT TERM
    archive="$tmp/lite.tar.gz"
    if [ -n "$local_file" ]; then
        [ -f "$local_file" ] || fail 'Expected a local Lite archive.'
        cat < "$local_file" > "$archive"
    else
        url="https://github.com/Imranqsl212/BlueTeam-SOC/releases/download/v0.2.0-rc.2/blue-soc-lite-$platform.tar.gz"
        curl -q --proto '=https' --proto-redir '=https' -fsSL --connect-timeout 15 --max-time 300 --retry 2 -o "$archive" "$url"
    fi
    if command -v sha256sum >/dev/null 2>&1; then
        actual=$(sha256sum < "$archive")
    else
        actual=$(shasum -a 256 < "$archive")
    fi
    [ "${actual%% *}" = "$expected" ] || fail 'Archive SHA-256 mismatch. Nothing was installed.'
    mkdir "$tmp/app"
    tar -xzf "$archive" -C "$tmp/app"
    [ -x "$tmp/app/bin/bluesoc" ] && [ -s "$tmp/app/NOTICE" ] || fail 'Incomplete Lite archive.'
    [ -f "$tmp/app/SOURCE_REVISION" ] && [ "$(cat "$tmp/app/SOURCE_REVISION")" = 080669dc3fc9591f64a8bee89be3b62099e86e7b ] || fail 'Unexpected Lite source revision.'
    cat > "$tmp/start" <<'LAUNCH'
#!/bin/sh
set -eu
umask 077
cd "$HOME/.blue-soc"
exec ./app/bin/bluesoc start -home "$PWD/data" -port 0
LAUNCH
    chmod 700 "$tmp/start"
    # mkdir also excludes a second installer which raced the initial check.
    mkdir -m 700 "$dest" || fail 'Could not reserve a new installation directory.'
    mv "$tmp/app" "$dest/app"
    mv "$tmp/start" "$dest/start"
    rm -rf "$tmp"
    trap - EXIT HUP INT TERM
    printf '%s\n' "Installed Blue SOC Lite v0.2.0-rc.2 ($platform)." 'Run ~/.blue-soc/start to open Lite. Keep the printed local URL private.'
    if [ "$run" = yes ]; then exec "$dest/start" </dev/null; fi
)
install_blue_soc "$@"
