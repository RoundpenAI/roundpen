# Single-use home in the owner's Agent sandbox. Never load project settings,
# inherited API keys, local MCP servers, or the terminal's existing login.
set -eu
umask 077
home=$1
mkdir "$home"
trap 'rm -rf "$home"' EXIT
export HOME="$home" CODEX_HOME="$home/.codex"
mkdir "$CODEX_HOME" "$home/task"
cd "$home/task"
export INITIAL_AGENT_MODE=read-only
export CODEX_CONFIG='{"features":{"shell_tool":false,"multi_agent":false},"web_search":"disabled","forced_login_method":"chatgpt"}'
cat > "$CODEX_HOME/config.toml" <<'CONFIG'
forced_login_method = "chatgpt"
cli_auth_credentials_store = "file"
check_for_update_on_startup = false
web_search = "disabled"
[features]
shell_tool = false
multi_agent = false
CONFIG

# Older code-agent images lack Node, Codex and its adapter. Only cache
# integrity-checked archives. Extract each into this private home.
cache=/tmp/roundpen-codex
fetch() {
  archive="$cache/${1##*/}"
  mkdir -p "$cache"
  valid() { echo "$digest  $1" | sha512sum -c --status; }
  if ! test -f "$archive" || ! valid "$archive"; then
    curl -fsSL --proto '=https' --connect-timeout 12 --max-time 420 "https://registry.npmjs.org/$1" -o "$home/pkg" && valid "$home/pkg" || {
      curl -fsSL --proto '=https' --connect-timeout 12 --max-time 300 "https://registry.npmmirror.com/$1" -o "$home/pkg" && valid "$home/pkg" || exit 11
    }
    mv "$home/pkg" "$archive"
  fi
}
case "$(uname -m)" in
 x86_64) arch=x64; cpu=x86_64
  cli=6b8148dc0f2c1adc06aceaa5b6b3dbad2da16a3ac7406e7dd44c2645f891a0b31bd74571741b54196e20bba20955810d898180ee4dcfe239511c4a02654fecf5
  runtime=95f8bed3b37b63e342cfe5ab588bbe5661e45ee4cbb83bfa24ba42007e67f8cbd9786e31f52a1219527e87c95427024a5c6c1950909d0d7a3acd9a0bc35e9118 ;;
 aarch64|arm64) arch=arm64; cpu=aarch64
  cli=2a64c207a493e3ce3379894fa4a3ff2b93ff8116989ade938a1543fb3a2da1ee8ef6ad094813fe158bc2cf803fcd95d1ef10ce1d44534a31e9d2c0fcc164b461
  runtime=abf890102a9c51bd14d20cd63d1ca541b85986fcb7ea244145cc70bfd8e5dc66a53c7710af021c7b69f29a1f55ecbc25a1c451a42b29bb43f73bbbc9a4709039 ;;
 *) exit 10 ;;
esac

export CODEX_PATH=/usr/local/bin/codex
if ! test -x "$CODEX_PATH" || ! test "$("$CODEX_PATH" --version)" = "codex-cli 0.154.0"; then
  digest=$cli
  fetch "@openai/codex/-/codex-0.154.0-linux-$arch.tgz"
  if [ "$2" = run ]; then
    tar -xzf "$archive" -C "$home"
    export CODEX_PATH="$home/package/vendor/$cpu-unknown-linux-musl/bin/codex"
  fi
fi
adapter=/usr/local/bin/codex-acp
if ! test -x "$adapter" || ! test "$("$adapter" --version)" = "@agentclientprotocol/codex-acp 1.11.0"; then
  node=/usr/local/bin/node
  if ! test -x "$node"; then
    digest=$runtime
    fetch "node-linux-$arch/-/node-linux-$arch-22.23.2.tgz"
    if [ "$2" = run ]; then
      tar -xzf "$archive" -C "$home" package/bin/node
      node="$home/package/bin/node"
    fi
  fi
  digest=a293cab1169e9207664293a91eb4741040e7f5c860b6237e6fe87457bf1f4ee40ff384cdcc1eefae7dc4b4a383c1b8894130472409729e348541acc57da4fe55
  fetch '@agentclientprotocol/codex-acp/-/codex-acp-1.11.0.tgz'
  if [ "$2" = run ]; then
    tar -xzOf "$archive" package/dist/index.js > "$home/adapter.mjs"
    adapter="$home/adapter.mjs"
  fi
fi
[ "$2" = run ] || exit 0
IFS= read -r login
printf '%s\n' "$login" > "$CODEX_HOME/auth.json"
unset login
if [ -n "${node:-}" ]; then
  timeout 2h "$node" "$adapter"
else
  timeout 2h "$adapter"
fi
