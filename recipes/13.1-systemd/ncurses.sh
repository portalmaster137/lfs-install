# LFS 13.1-systemd §6.3: Ncurses.
lfs_phase configure
mkdir build
pushd build
  ../configure --prefix="$LFS/tools" AWK=gawk
  make -C include
  make -C progs tic
  install progs/tic "$LFS/tools/bin"
popd
./configure --prefix=/usr --host="$LFS_TGT" --build="$(./config.guess)" \
    --mandir=/usr/share/man --with-manpage-format=normal \
    --with-shared --without-normal --with-cxx-shared --without-debug \
    --without-ada --disable-stripping AWK=gawk
lfs_phase build
make -j"$jobs"
lfs_phase install
make DESTDIR="$LFS" install
ln -s libncursesw.so "$LFS/usr/lib/libncurses.so"
sed -e 's/^#if.*XOPEN.*$/#if 1/' -i "$LFS/usr/include/curses.h"
lfs_phase check
test -e "$LFS/usr/lib/libncurses.so"
test -x "$LFS/tools/bin/tic"
