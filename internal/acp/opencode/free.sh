# The pinned CLI can retry a terminal free-plan refusal for several minutes
# without sending an ACP update. Only relay a fixed signal, never log lines.
run_free() {
  exec 3<&0
  timeout -k 5s 2h "$cli" acp <&3 3<&- &
  pid=$!
  exec 3<&-
  (
    while kill -0 "$pid" 2>/dev/null; do
      if grep -qE 'level=ERROR .*message="stream error" .*providerID=opencode .*error.error="AI_APICallError: Free usage limit reached' "$XDG_DATA_HOME"/opencode/log/*.log 2>/dev/null; then
        printf 'ROUNDPEN_OPENCODE_FREE_LIMIT\n' >&2
        kill -TERM "$pid" 2>/dev/null || :
        exit 0
      fi
      sleep 2
    done
  ) &
  watcher=$!
  result=0
  wait "$pid" || result=$?
  kill "$watcher" 2>/dev/null || :
  wait "$watcher" 2>/dev/null || :
  return "$result"
}
