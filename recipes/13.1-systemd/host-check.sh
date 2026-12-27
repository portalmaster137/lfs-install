# Checks based on LFS 13.1-systemd §2.2. This does not modify host symlinks.
set -eu
fail() { printf 'Host check: %s\n' "$*" >&2; exit 1; }

check_version() {
    command -v "$1" >/dev/null || fail "$1 is missing"
    local version
    version=$({ "$1" --version 2>&1 || true; } | grep -Eo '[0-9]+\.[0-9.]+[a-z]*' | sed -n '1p')
    [ -n "$version" ] || fail "could not determine $1 version"
    printf '%s\n%s\n' "$2" "$version" | sort -V -C || fail "$1 $version is older than $2"
    printf '  %-10s %s\n' "$1" "$version"
}

if sort --version | grep -qi uutils; then check_version sort 0.8; else check_version sort 8.1; fi
check_version bash 3.2
check_version ld 2.13.1
check_version bison 2.7
check_version diff 2.8.1
check_version find 4.2.31
check_version gawk 4.0.1
check_version gcc 5.4
check_version g++ 5.4
check_version grep 2.5.1a
check_version gzip 1.3.12
check_version m4 1.4.10
check_version make 4.0
check_version patch 2.5.4
check_version perl 5.8.8
check_version python3 3.4
check_version sed 4.1.5
check_version tar 1.22
check_version texi2any 5.0
check_version xz 5.0.0

kernel=$(uname -r | grep -Eo '^[0-9]+\.[0-9.]+')
printf '5.10\n%s\n' "$kernel" | sort -V -C || fail "kernel $kernel is older than 5.10"
[ -c /dev/ptmx ] && grep -q ' /dev/pts .* - devpts ' /proc/self/mountinfo || fail 'UNIX 98 PTYs are missing'
awk --version | grep -qi 'GNU Awk' || fail 'awk must be GNU Awk'
yacc --version | grep -qi Bison || fail 'yacc must be Bison'
sh --version | grep -qi Bash || fail 'sh must be Bash'
nproc >/dev/null || fail 'nproc failed'
printf 'int main() { return 0; }\n' | g++ -x c++ - -o check-host || fail 'cannot compile and link with g++'
