# LFS 13.1-systemd §6.2: M4.
lfs_phase configure
printf 'ac_cv_func_posix_spawn_file_actions_addchdir=yes\nac_cv_func_posix_spawn_file_actions_addfchdir=yes\n' > "$CONFIG_SITE"
./configure --prefix=/usr --host="$LFS_TGT" --build="$(build-aux/config.guess)"
lfs_phase build
make -j"$jobs"
lfs_phase install
make DESTDIR="$LFS" install
lfs_phase check
test -x "$LFS/usr/bin/m4"
