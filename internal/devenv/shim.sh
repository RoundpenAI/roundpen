#!/bin/sh
# Match the actual cwd at execution time, including after "cd" inside Bash.
# Only paths are read from home. Never source repository files.
set -eu
bin=${0%/*}
root=${bin%/*}
cmd=${0##*/}
# Strip the dispatchers also when a caller prepended a virtualenv.
case ":$PATH:" in
    *":$bin:"*) PATH=$(printf '%s' "$PATH" | /usr/bin/awk -v shim="$bin" -F: '{s="";for(i=1;i<=NF;i++)if($i!=shim){printf "%s%s",s,$i;s=":"}}') ;;
esac
export PATH
dir=$(pwd -P)
while [ "$dir" = /workspace ] || [ "${dir#/workspace/}" != "$dir" ]; do
    key=$(printf %s "$dir" | sha256sum)
    scope="$root/projects/${key%% *}"
    if [ -d "$scope" ]; then
        if [ -d "$root/bin" ]; then PATH="$root/bin:$PATH"; fi
        case "$root" in /tmp/*) export HOME="$root";; esac
        for name in python node npm pnpm yarn go rust linker; do
            if [ -d "$scope/$name" ]; then
                PATH="$(readlink -f "$scope/$name"):$PATH"
            fi
        done
        if [ -d "$scope/python" ]; then
            VIRTUAL_ENV=$(dirname "$(readlink -f "$scope/python")")
            export VIRTUAL_ENV UV_PROJECT_ENVIRONMENT="$VIRTUAL_ENV"
        fi
        if [ -d "$scope/go" ] || [ -f "$scope/go.system" ]; then
            export GOPATH="$root/gopath" GOTOOLCHAIN=local
        fi
        if [ -d "$scope/rust" ] || [ -f "$scope/rust.system" ]; then
            export CARGO_TARGET_DIR="$scope/target" CARGO_HOME="$root/cargo"
        fi
        if [ -f "$scope/offline" ]; then
            export GOPROXY=off UV_OFFLINE=1 PIP_NO_INDEX=1 NPM_CONFIG_OFFLINE=true CARGO_NET_OFFLINE=true
        elif [ -f "$scope/cn" ]; then
            export GOPROXY="${GOPROXY:-https://goproxy.cn|https://proxy.golang.org,direct}"
            export UV_DEFAULT_INDEX="${UV_DEFAULT_INDEX:-https://pypi.tuna.tsinghua.edu.cn/simple}"
            export PIP_INDEX_URL="${PIP_INDEX_URL:-https://pypi.tuna.tsinghua.edu.cn/simple}"
            export NPM_CONFIG_REGISTRY="${NPM_CONFIG_REGISTRY:-https://registry.npmmirror.com}"
            export CARGO_HOME="$root/cargo-cn"
        elif [ -f "$scope/official" ]; then
            export NPM_CONFIG_REGISTRY=https://registry.npmjs.org
        fi
        if [ -d "$scope/python" ] && { [ "$cmd" = pip ] || [ "$cmd" = pip3 ]; } && [ ! -x "$scope/python/pip" ]; then
            exec uv pip "$@"
        fi
        break
    fi
    [ ! -e "$dir/.git" ] || break
    dir=${dir%/*}
done
exec "$cmd" "$@"
