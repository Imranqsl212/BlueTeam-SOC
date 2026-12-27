#!/bin/sh
# Build only the disposable, loopback lab binary. No host install or configuration.
set -eu
umask 077
version=1.31.11
digest=70a9423c0adb82c6092ce2aed7b724c0fb5a50ca15749b1be36f5d76eb19915e
[ "$#" -eq 1 ] || { echo 'Usage: build-nginx.sh ABSOLUTE_PRIVATE_CACHE' >&2; exit 2; }
cache=$1
case "$cache" in /*) ;; *) echo 'Use an absolute cache directory' >&2; exit 2;; esac
[ ! -L "$cache" ] || exit 2
mkdir -p "$cache"
python3 -I -B - "$cache" <<'PY'
import os, stat, sys
st = os.lstat(sys.argv[1])
if not stat.S_ISDIR(st.st_mode) or st.st_uid != os.getuid() or st.st_mode & 0o077:
    sys.exit("Use a private lab cache directory owned by this user")
PY
checksum() {
    if command -v sha256sum >/dev/null 2>&1; then sha256sum <"$1" | awk '{print $1}'
    else shasum -a 256 <"$1" | awk '{print $1}'
    fi
}
if [ -x "$cache/nginx" ] && [ ! -L "$cache/nginx" ] && [ -f "$cache/nginx.sha256" ] &&
    [ ! -L "$cache/nginx.sha256" ] && [ "$(cat "$cache/nginx.sha256")" = "stripped-1 $digest $(checksum "$cache/nginx")" ]; then
    "$cache/nginx" -v
    exit 0
fi
work=$(mktemp -d "$cache/build.XXXXXXXX")
trap 'rm -rf "$work"' EXIT
trap 'exit 1' HUP INT TERM
name=nginx-$version.tar.gz
if [ -n "${BLUE_NGINX_SOURCE:-}" ]; then
    cp "$BLUE_NGINX_SOURCE" "$work/$name"
elif [ -f "$cache/$name" ] && [ ! -L "$cache/$name" ]; then
    cp "$cache/$name" "$work/$name"
else
    curl --fail --silent --show-error --max-time 90 --proto '=https' \
        "https://nginx.org/download/$name" --output "$work/$name"
fi
[ "$(checksum "$work/$name")" = "$digest" ] || { echo 'Nginx archive checksum mismatch' >&2; exit 1; }
(
    cd "$work"
    tar -xzf "$name"
    cd "nginx-$version"
    # Keep private build directories out of the portable laboratory.
    ./configure --with-cc-opt=-g0 --with-ld-opt=-Wl,-S --prefix=/blue-soc-lab --without-pcre --without-http_rewrite_module \
        --without-http_auth_basic_module --without-http_gzip_module --without-http_autoindex_module \
        --without-http_scgi_module --without-http_uwsgi_module --without-http_fastcgi_module \
        --without-http_memcached_module --without-http_grpc_module
    make -j2
) >"$work/build.log" 2>&1 || { tail -n 20 "$work/build.log" >&2; exit 1; }
built=$work/nginx-$version/objs/nginx
"$built" -v
printf 'stripped-1 %s %s\n' "$digest" "$(checksum "$built")" >"$work/nginx.sha256"
for dest in nginx nginx.sha256 "$name"; do
    if [ -e "$cache/$dest" ] && [ ! -f "$cache/$dest" ]; then exit 2; fi
    [ ! -L "$cache/$dest" ] || exit 2
done
mv "$built" "$cache/nginx"
mv "$work/$name" "$cache/$name"
mv "$work/nginx.sha256" "$cache/nginx.sha256"
