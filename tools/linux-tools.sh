#!/bin/sh
# Builds static bwrap and socat for the wall's Linux tools bundle. It runs
# inside the pinned Alpine image that wall/tools.lock names (tools/pack-tools.sh
# starts it, one container per arch), so the two programs link musl in and
# need no C library of the machine. No upstream ships builds of either.
#
#   linux-tools.sh BWRAP_TARBALL SOCAT_TARBALL OUT [UID:GID]
#
# The tarballs are checked against the lock before this runs. OUT gets bwrap,
# socat and each one's licence text, owned by UID:GID when given (the user
# who started the container, so they can remove them). Paths, flags and SOURCE_DATE_EPOCH are
# fixed, so the same image and sources build the same bytes.
set -eu

bwrap_src=$1
socat_src=$2
out=$3
owner=${4:-}

export SOURCE_DATE_EPOCH=0 LC_ALL=C TZ=UTC
apk add --no-cache -q build-base linux-headers meson ninja libcap-dev libcap-static >/dev/null

mkdir -p /build/bwrap /build/socat "$out"

# bubblewrap: no SELinux, no man pages, no tests; static, so libcap is in it.
tar -xJf "$bwrap_src" -C /build/bwrap --strip-components=1
cd /build/bwrap
meson setup _build --buildtype=release --prefer-static -Ddefault_library=static \
	-Dc_link_args=-static -Dselinux=disabled -Dman=disabled -Dtests=false \
	-Dbash_completion=disabled -Dzsh_completion=disabled >/dev/null
ninja -C _build bwrap >/dev/null
strip -o "$out/bwrap" _build/bwrap
cp COPYING "$out/bwrap.COPYING"

# socat: no OpenSSL, readline or libwrap; srt uses it only to carry a socket.
tar -xzf "$socat_src" -C /build/socat --strip-components=1
cd /build/socat
./configure -q --disable-openssl --disable-readline --disable-libwrap LDFLAGS=-static >/dev/null
make -s socat >/dev/null 2>&1
strip -o "$out/socat" socat
cp COPYING "$out/socat.COPYING"

chmod 755 "$out/bwrap" "$out/socat"
chmod 644 "$out/bwrap.COPYING" "$out/socat.COPYING"
[ -z "$owner" ] || chown "$owner" "$out/bwrap" "$out/socat" "$out/bwrap.COPYING" "$out/socat.COPYING"
"$out/bwrap" --version
"$out/socat" -V | sed -n 2p
