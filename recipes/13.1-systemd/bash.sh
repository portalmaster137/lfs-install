# LFS 13.1-systemd §6.4: Bash.
lfs_phase configure
./configure --prefix=/usr --build="$(sh support/config.guess)" \
    --host="$LFS_TGT" --without-bash-malloc --docdir=/usr/share/doc/bash-5.3
lfs_phase build
make -j"$jobs"
lfs_phase install
make DESTDIR="$LFS" install
ln -s bash "$LFS/bin/sh"
lfs_phase check
test -x "$LFS/bin/sh"
