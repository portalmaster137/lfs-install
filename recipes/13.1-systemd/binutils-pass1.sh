# LFS 13.1-systemd §5.2: Binutils, pass 1.
lfs_phase configure
mkdir build
cd build
../configure --prefix="$LFS/tools" \
             --with-sysroot="$LFS" \
             --target="$LFS_TGT" \
             --disable-nls \
             --enable-gprofng=no \
             --disable-werror \
             --enable-new-dtags \
             --enable-default-hash-style=gnu
lfs_phase build
make -j"$jobs"
lfs_phase install
make install
lfs_phase check
"$LFS_TGT-ld" --version
