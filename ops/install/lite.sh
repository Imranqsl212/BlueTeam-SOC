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
            expected=dd3937b52ad7499d068a1a11c5e0453f27382f9632f975ed6ac31588f6c98423 ;;
        Linux/x86_64|Linux/amd64)
            platform=linux-amd64
            expected=aef773234886429e3d7ffe4f3cc97c46e7b2438706d06784054ea00799de8631 ;;
        Linux/aarch64|Linux/arm64)
            platform=linux-arm64
            expected=9170bea7e4bfdac1d0b3aa75e93a2dee1944a3cd94bc7c29733b8e6b159981ba ;;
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
        url="https://github.com/Imranqsl212/BlueTeam-SOC/releases/download/v0.2.0-rc.1/blue-soc-lite-$platform.tar.gz"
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
    printf '%s\n' "Installed Blue SOC Lite v0.2.0-rc.1 ($platform)." 'Run ~/.blue-soc/start to open Lite. Keep the printed local URL private.'
    if [ "$run" = yes ]; then exec "$dest/start" </dev/null; fi
)
install_blue_soc "$@"
