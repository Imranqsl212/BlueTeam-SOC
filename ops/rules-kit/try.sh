#!/bin/sh
# Local offline folder only. Check the complete folder against a trusted
# digest first. Its unsigned checksum index only detects changed bytes.
run_blue_soc_trial() (
    set -eu
    umask 077
    export LC_ALL=C LANG=C LC_CTYPE=C
    unset CDPATH TAR_OPTIONS COPYFILE_DISABLE
    fail() { printf '%s\n' "$1" >&2; exit 2; }
    usage() { fail 'Usage: sh try.sh start | test | broken | stop'; }
    [ "$#" = 1 ] || usage
    action=$1
    case "$action" in start|test|broken|stop) ;; *) usage ;; esac
    case "$HOME" in /*) ;; *) fail 'Use an absolute home directory.' ;; esac
    [ "$HOME" != / ] && [ -d "$HOME" ] || fail 'Use an existing private home.'
    bundle=$(cd "$(dirname "$0")" && pwd -P)
    case "$(uname -s)/$(uname -m)" in
        Darwin/arm64) platform=darwin-arm64 ;;
        Darwin/x86_64) platform=darwin-amd64 ;;
        Linux/aarch64|Linux/arm64) platform=linux-arm64 ;;
        Linux/x86_64) platform=linux-amd64 ;;
        *) fail 'Choose a supported local macOS or Linux kit.' ;;
    esac
    checksum() {
        if command -v sha256sum >/dev/null 2>&1; then sha256sum < "$1"
        else shasum -a 256 < "$1"
        fi
    }
    snapshot() {
        source_file="$bundle/$1"
        [ -f "$source_file" ] && [ ! -L "$source_file" ] || fail 'Missing local package.'
        expected=$(awk -v name="$1" 'NF==2 && $2==name {print $1}' "$bundle/SHA256SUMS")
        [ "${#expected}" = 64 ] || fail 'Expected a single checksum for each package.'
        cat < "$source_file" > "$2" || fail 'Cannot copy the local package.'
        actual=$(checksum "$2") || fail 'Cannot check package bytes.'
        [ "${actual%% *}" = "$expected" ] || fail 'Checksum mismatch. Keep the current installation unchanged.'
    }
    stage=$(mktemp -d "$HOME/.blue-soc-run.XXXXXXXX") || fail 'Cannot create the temporary program folder.'
    trap 'rm -rf "$stage"' EXIT
    trap 'exit 130' INT
    trap 'exit 143' HUP TERM
    snapshot SOURCE_REVISION "$stage/revision"
    revision=$(cat "$stage/revision")
    [ "${#revision}" = 40 ] && printf '%s\n' "$revision" | cmp -s - "$stage/revision" ||
        fail 'Expected a full source revision with a final newline.'
    case "$revision" in *[!a-f0-9]*) fail 'Invalid revision.' ;; esac
    snapshot "lite/$platform/blue-soc-lite-$platform.tar.gz" "$stage/lite.tar.gz"
    tar -xzf "$stage/lite.tar.gz" -C "$stage" || fail 'Could not unpack the Lite kit.'
    cmp -s "$stage/revision" "$stage/SOURCE_REVISION" || fail 'Lite revision mismatch.'
    cli="$stage/bin/bluesoc"
    [ -x "$cli" ] || fail 'Missing Lite executable.'
    case "$action" in
        test|broken)
            snapshot rules/blue-soc-rules-examples.tar.gz "$stage/rules.tar.gz"
            tar -xzf "$stage/rules.tar.gz" -C "$stage" || fail 'Could not unpack the rules kit.'
            examples="$stage/blue-soc-rules-examples"
            cmp -s "$stage/revision" "$examples/SOURCE_REVISION" || fail 'Rules revision mismatch.'
            if [ "$action" = broken ]; then
                "$cli" rules test --suite "$examples/suites/third-export.yaml" --variant broken
            else
                "$cli" rules test --suite "$examples/suites"
            fi
            exit 0 ;;
    esac
    profile="$HOME/.blue-soc-trial-$revision"
    new_trial=no
    if [ "$action" = start ] && [ ! -e "$profile" ] && [ ! -L "$profile" ]; then
        mkdir -m 700 "$profile" || fail 'Cannot create a new private trial.'
        new_trial=yes
    fi
    [ -d "$profile" ] && [ ! -L "$profile" ] || fail 'No private trial for this revision.'
    identity() {
        case "$platform" in
            darwin-*) stat -f '%u:%Lp' "$1" ;;
            linux-*) stat -c '%u:%a' "$1" ;;
        esac
    }
    owner=$(id -u)
    [ "$(identity "$profile")" = "$owner:700" ] || fail 'Use a private trial directory owned by this account.'
    cd "$profile"
    # A matching folder name alone does not make existing data a trial.
    if [ "$new_trial" = yes ]; then
        (set -C; cat "$stage/revision" > ./TRIAL_REVISION) ||
            fail 'Cannot create TRIAL_REVISION. Leave this folder unchanged.'
    fi
    [ ! -L ./TRIAL_REVISION ] && [ -f ./TRIAL_REVISION ] &&
        [ "$(identity ./TRIAL_REVISION)" = "$owner:600" ] && cmp -s "$stage/revision" ./TRIAL_REVISION ||
        fail 'No matching private TRIAL_REVISION. Leave this folder unchanged and use its original launcher.'
    if [ "$action" = stop ]; then
        [ -S ./stop.sock ] && [ ! -L ./stop.sock ] || fail 'This trial is not running.'
        "$cli" stop -control ./stop.sock
        printf '%s\n' 'Local trial stopped. Trial data retained.'
    else
        printf 'Blue SOC · local trial %.12s · Ctrl+C to stop\n' "$revision"
        "$cli" start -home "$profile/data" -port 0 -control ./stop.sock
    fi
)
run_blue_soc_trial "$@"
