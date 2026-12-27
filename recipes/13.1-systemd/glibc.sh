# LFS 13.1-systemd §5.5: Glibc (x86-64).
lfs_phase configure
ln -sf ../lib/ld-linux-x86-64.so.2 "$LFS/lib64/ld-linux-x86-64.so.2"
ln -sf ../lib/ld-linux-x86-64.so.2 "$LFS/lib64/ld-lsb-x86-64.so.3"
patch -Np1 -i "$sources/glibc-fhs-1.patch"
patch -Np1 -i "$sources/glibc-2.44-upstream_fixes-1.patch"
mkdir build
cd build
printf 'rootsbindir=/usr/sbin\n' > configparms
../configure --prefix=/usr --host="$LFS_TGT" \
    --build="$(../scripts/config.guess)" --disable-nscd \
    libc_cv_slibdir=/usr/lib --enable-kernel=5.10
lfs_phase build
make -j"$jobs"
lfs_phase install
make DESTDIR="$LFS" install
sed '/RTLDLIST=/s@/usr@@g' -i "$LFS/usr/bin/ldd"
lfs_phase check
if ! printf 'int main(void) { return 0; }\n' | "$LFS_TGT-gcc" -x c - -v -Wl,--verbose > dummy.log 2>&1; then
    cat dummy.log
    exit 1
fi
"$LFS_TGT-readelf" -l a.out | grep -F 'Requesting program interpreter: /lib64/ld-linux-x86-64.so.2'
grep -F "$LFS/usr/include" dummy.log
test -s "$LFS/usr/lib/libc.so.6"
test -e "$LFS/lib64/ld-linux-x86-64.so.2"
rm a.out dummy.log
