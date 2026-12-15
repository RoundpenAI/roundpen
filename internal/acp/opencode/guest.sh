# Called only inside the owner's Linux Agent sandbox via env -i.
set -eu
umask 077
version=1.18.31
cache=/tmp/roundpen-opencode-$version
mkdir -p "$cache"
case "$(uname -m)" in
  x86_64) arch=x64
    digest=8132799c636af8a25b97099ebac11dcfc605c2f915edadf14ce57d10a2849acbf42e46da8eafe840ef63102d2c3224baea68c70ceae12e0214c5256a7cb04cf2 ;;
  aarch64|arm64) arch=arm64
    digest=b4b4d994e796cf8bb8f1641683b3e12939f88085cf1dfef16a25921dc99c8b53b7a8a5c40cbbff4da3339aa22e30285dc2d7e5bb63d23480b4d16f878a3fc890 ;;
  *) exit 10 ;;
esac
home=$(mktemp -d)
trap 'rm -rf "$home"' EXIT
export HOME="$home" XDG_CONFIG_HOME="$home/config" XDG_DATA_HOME="$home/data" XDG_STATE_HOME="$home/state" XDG_CACHE_HOME="$home/cache"
export OPENCODE_DISABLE_AUTOUPDATE=1 OPENCODE_DISABLE_SHARE=1 OPENCODE_DISABLE_CLAUDE_CODE=1 OPENCODE_DISABLE_EXTERNAL_SKILLS=1
export OPENCODE_DISABLE_PROJECT_CONFIG=1 OPENCODE_DISABLE_MODELS_FETCH=1
cli=/usr/local/bin/opencode
if ! test -x "$cli" || ! test "$("$cli" --version)" = "$version"; then
  # Older code-agent images contain neither Node nor OpenCode. Cache only
  # the verified archive, never credentials, plugins or ACP session state.
  pkg=opencode-linux-$arch
  archive="$cache/$pkg.tgz"
  valid() { echo "$digest  $1" | sha512sum -c --status; }
  if ! test -f "$archive" || ! valid "$archive"; then
    fetch() {
      curl -fsSL --proto '=https' --connect-timeout 10 --max-time "$2" "https://$1/$pkg/-/$pkg-$version.tgz" -o "$home/pkg" && valid "$home/pkg"
    }
    fetch registry.npmmirror.com 45 || fetch registry.npmjs.org 300 || exit 11
    mv "$home/pkg" "$archive"
  fi
  tar -xzf "$archive" -C "$home" package/bin/opencode
  cli="$home/package/bin/opencode"
fi
catalog="$cache/models.json"
if [ "$1" = models ] && [ -z "$(find "$catalog" -mmin -15 -type f 2>/dev/null)" ]; then
  curl -fsS --compressed --retry 1 --max-time 95 --connect-timeout 12 https://models.dev/api.json -o "$home/models.json" || exit 13
  mv "$home/models.json" "$catalog"
fi
mkdir -p "$XDG_CACHE_HOME/opencode"
cp "$catalog" "$XDG_CACHE_HOME/opencode/models.json"
export OPENCODE_MODELS_PATH="$XDG_CACHE_HOME/opencode/models.json"
if [ "$1" = models ]; then
  # Discovery is offline. A non-secret placeholder makes Go visible without
  # exposing the user's key to the discovery process.
  if [ "$2" = opencode-go ]; then
    export OPENCODE_API_KEY=discovery
    export OPENCODE_CONFIG_CONTENT='{"enabled_providers":["opencode-go"]}'
  fi
  "$cli" models "$2" --verbose
else
  if [ -z "$2" ]; then
    # Chat-only assistants get a new empty directory, with no checkout.
    mkdir "$3"
    trap 'rm -rf "$home"; rmdir "$3" 2>/dev/null || :' EXIT
    cd "$3"
  else
    cd "./$2"
  fi
  test "$(pwd -P)" = "$3" || exit 14
  export OPENCODE_CONFIG_CONTENT="$4"
  if [ "$5" = opencode-go ]; then
    # Read one private preamble line before handing the same stdin to ACP.
    IFS= read -r OPENCODE_API_KEY
    test -n "$OPENCODE_API_KEY"
    export OPENCODE_API_KEY
    timeout 2h "$cli" acp
  else
    run_free
  fi
fi
