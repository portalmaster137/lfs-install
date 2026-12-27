# LFS 13.1-systemd §5.2: Binutils, pass 1. Run as the build user, never root.
set -eu
set +h
umask 022
archive=$1
work=$2
jobs=$3
mkdir "$work/src"
tar --extract --file "$archive" --directory "$work/src" --strip-components=1 --no-same-owner --no-same-permissions
mkdir "$work/src/build"
cd "$work/src/build"

../configure --prefix="$LFS/tools" \
             --with-sysroot="$LFS" \
             --target="$LFS_TGT" \
             --disable-nls \
             --enable-gprofng=no \
             --disable-werror \
             --enable-new-dtags \
             --enable-default-hash-style=gnu

make -j"$jobs"
make install
