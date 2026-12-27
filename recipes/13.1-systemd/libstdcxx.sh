# LFS 13.1-systemd §5.6: Libstdc++ from GCC.
lfs_phase configure
mkdir build
cd build
../libstdc++-v3/configure --host="$LFS_TGT" \
    --build="$(../config.guess)" CXX="$LFS_TGT-gcc" --prefix=/usr \
    --disable-multilib --disable-nls --disable-libstdcxx-pch \
    --with-gxx-include-dir="/tools/$LFS_TGT/include/c++/16.2.0"
lfs_phase build
make -j"$jobs"
lfs_phase install
make DESTDIR="$LFS" install
rm -v "$LFS/usr/lib/"lib{stdc++{,exp,fs},supc++}.la
lfs_phase check
test -e "$LFS/usr/lib/libstdc++.so.6"
