# LFS 13.1-systemd §5.4: Linux API headers.
lfs_phase configure
make mrproper
lfs_phase build
make -j"$jobs" headers
find usr/include -type f ! -name '*.h' -delete
lfs_phase install
cp -r usr/include "$LFS/usr"
lfs_phase check
test -s "$LFS/usr/include/linux/version.h"
test -s "$LFS/usr/include/asm/unistd.h"
