# LFS 13.1-systemd §5.3: GCC, pass 1.
for prerequisite in mpfr-4.2.2 gmp-6.3.0 mpc-1.4.1; do
    tar --extract --file "$sources/$prerequisite.tar.xz" --no-same-owner --no-same-permissions
    mv "$prerequisite" "${prerequisite%%-*}"
done
sed -e '/m64=/s/lib64/lib/' -i.orig gcc/config/i386/t-linux64

lfs_phase configure
mkdir build
cd build
../configure --target="$LFS_TGT" --prefix="$LFS/tools" \
    --with-glibc-version=2.44 --with-sysroot="$LFS" \
    --with-newlib --without-headers --enable-default-pie \
    --enable-default-ssp --disable-fixincludes --disable-nls \
    --disable-shared --disable-multilib --disable-threads \
    --disable-libatomic --disable-libgomp --disable-libquadmath \
    --disable-libssp --disable-libvtv --disable-libstdcxx \
    --enable-languages=c,c++
lfs_phase build
make -j"$jobs"
lfs_phase install
make install
include=$($LFS_TGT-gcc -print-file-name=include)
cat ../gcc/{limitx,glimits,limity}.h > "$include/limits.h"
lfs_phase check
test -s "$include/limits.h"
"$LFS_TGT-gcc" --version
