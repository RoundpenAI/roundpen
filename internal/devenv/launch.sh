# The original, minimal code-agent image has only POSIX tools, Git and curl.
# Selecting a repository never downloads anything, even on that image.
set -eu
export PATH=/usr/local/bin:/usr/bin:/bin
root=$1
repo=$2
mode=$3
mirror=$4
fail() {
    printf '{"error":"%s"}\n' "$1"
    exit 0
}
[ -d "./$repo/.git" ] && [ ! -L "./$repo/.git" ] || fail path
[ "$(cd "./$repo" && pwd -P)" = "$(pwd -P)/$repo" ] || [ "$repo" = . ] || fail path
python=$root/runtime/bin/python3
compatible() {
    [ -x "$1" ] && "$1" -I -B -S -c 'import sys; sys.exit(sys.version_info < (3,9))'
}
if compatible /usr/bin/python3; then
    python=/usr/bin/python3
elif compatible /usr/local/bin/python3; then
    python=/usr/local/bin/python3
fi
if [ ! -x "$python" ]; then
    [ "$mode" = bootstrap ] || {
        free=$(df -Pm . | awk 'END {print $4+0}')
        printf '{"bootstrap":true,"projects":[],"freeMB":%s}\n' "$free"
        exit 0
    }
    case "$(uname -m)" in
        x86_64) sha=cd332a11067f6b347839bc5f88a350b0bc00437a1e1db7629d66e03a7d4fba56 ;;
        aarch64) sha=f6ef16a71467610f47734e0621aaf4e7d3ea14e8000ca62999e43a02e25065a0 ;;
        *) fail platform ;;
    esac
    umask 077
    mkdir -p "$root" || fail storage
    tmp=$(mktemp -d "$root/.runtime.XXXXXX") || fail storage
    trap 'rm -rf "$tmp"' EXIT
    url="https://github.com/astral-sh/python-build-standalone/releases/download/20261211/cpython-3.12.16%2B20261211-$(uname -m)-unknown-linux-gnu-install_only_stripped.tar.gz"
    fetch() {
        curl -q -fsSL --proto '=https' --proto-redir '=https' --max-filesize 40000000 \
            --connect-timeout 7 --max-time 60 "$1" -o "$tmp/runtime.tar.gz" &&
        printf '%s  %s\n' "$sha" "$tmp/runtime.tar.gz" | sha256sum -c - >/dev/null
    }
    # Use the proxy only for this fixed public release with a pinned hash.
    { [ "$mirror" = cn ] && fetch "https://gh-proxy.com/$url"; } || fetch "$url" || fail download
    tar --no-same-owner -xzf "$tmp/runtime.tar.gz" -C "$tmp" || fail storage
    mv -T "$tmp/python" "$root/runtime" || [ -x "$python" ] || fail storage
    rm -rf "$tmp"
    trap - EXIT
fi
exec "$python" -I -S -c "$5" "$6" "$root"
