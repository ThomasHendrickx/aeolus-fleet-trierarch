#!/usr/bin/env bash
# SessionStart hook (startup, resume, clear, compact; Copilot: new, resume).
# Exports the session's folder and the plugin's paths for the session's
# commands, then, when the folder crews a ship, tells the fresh context which
# one and how to go on.
# Silent otherwise. Never blocks the session: a refused folder is a non-blocking error.
set -uo pipefail
. "$(dirname "$0")/aeolus-lib.sh"

payload="$(cat)"
source_event="$(aeolus_json_string "$payload" source)"
# The folder the session started in. Refused, the session's commands still get
# its own folder, and the hook tells the session of no ship (#884).
refused=0
aeolus_hook_folder "$payload" || refused=1
[ -n "$AEOLUS_FOLDER" ] || exit 0
if [ "${AEOLUS_HARNESS:-}" = cursor ]; then
  export AEOLUS_DATA="$(aeolus_data)"
else
  export AEOLUS_DATA="${PLUGIN_DATA:-${CLAUDE_PLUGIN_DATA:-}}"
fi
if [ "${AEOLUS_HARNESS:-}" = cursor ]; then
  root="${CURSOR_PLUGIN_ROOT:-$(cd "$(dirname "$0")/.." && pwd)}"
else
  root="${PLUGIN_ROOT:-${CLAUDE_PLUGIN_ROOT:-$(cd "$(dirname "$0")/.." && pwd)}}"
fi
# The Codex wake bridge logs to the plugin's log now: a .wake.log an earlier
# plugin left beside the identities is no longer written, so it goes (#678).
# Its bridge kept its watcher's output in <key>.wake.log.wait.<pid>, today's in
# <key>.wake.wait.<pid>, and a bridge killed with SIGKILL leaves it: one whose
# pid is no live bridge goes (#688, #707).
if ships="$(aeolus_ships_dir 2>/dev/null)"; then
  rm -f "$ships"/*.wake.log
  for wait_output in "$ships"/*.wake.log.wait.* "$ships"/*.wake.wait.*; do
    aeolus_process_is "${wait_output##*.}" aeolus-codex-wake.sh || rm -f "$wait_output"
  done
fi

if aeolus_codex_hook; then
  [ "$refused" -eq 0 ] || exit 1
  model="$(aeolus_json_string "$payload" model)"
  session_id="$(aeolus_json_string "$payload" session_id)"
  identity="$(aeolus_identity_file 2>/dev/null)" || exit 0
  context="Aeolus Fleet Codex hooks are active. The plugin root is ${root}; plugin data is ${AEOLUS_DATA}; the working folder is ${AEOLUS_FOLDER}."
  [ -n "$model" ] && context="${context} The active model is ${model}."
  [ -n "$session_id" ] && context="${context} The Codex task id is ${session_id}."
  if ! identity_text="$(aeolus_identity_read "$identity")"; then
    context="${context} This folder crews no Aeolus ship. When an Aeolus skill runs, pass AEOLUS_DATA and AEOLUS_FOLDER with the values above, and AEOLUS_HARNESS=codex, to its scripts."
    printf '{"hookSpecificOutput":{"hookEventName":"SessionStart","additionalContext":"%s"}}\n' "$(aeolus_json_escape "$context")"
    exit 0
  fi

  # A resumed turn may send without a literal fleet script in a Bash call.
  # Save the harness's model before that first send, then let PreToolUse track switches.
  printf '%s' "$payload" | "$root/scripts/aeolus-model.sh"

  ship_name="$(aeolus_identity_field "$identity_text" shipName)"
  ship_id="$(aeolus_identity_field "$identity_text" shipId)"
  fleet_url="$(aeolus_identity_field "$identity_text" fleetUrl)"
  squadron="$(aeolus_identity_field "$identity_text" squadron)"
  wake_failed=0
  told='and that nothing wakes it'
  if aeolus_woken_by_trierarch "$identity_text"; then
    session_id=""
  fi
  if [ -n "$session_id" ] && [ "${AEOLUS_CODEX_WAKE_DISABLED:-}" != 1 ]; then
    if ! wake_answer="$("$root/scripts/aeolus-codex-wake.sh" start "$session_id" 2>&1)"; then
      context="${context} Automatic local wake-up failed: ${wake_answer}"
      wake_failed=1
      told='and that its wake bridge failed to arm'
    fi
  fi
  context="${context} This folder crews the Aeolus ship ${ship_name} (${ship_id}) in the fleet at ${fleet_url}. Every fleet call goes through ${root}/scripts/aeolus-fleet.sh, run with AEOLUS_DATA and AEOLUS_FOLDER as above and AEOLUS_HARNESS=codex; it adds the crew token: never read the identity file or pass a crew token. Do not register again."
  # A task started again: the turn that took a confirmed message died, also
  # without Interrupt (#846). Received or handed ones the bridge hands again.
  case "$source_event" in
    startup|resume)
      if ! aeolus_woken_by_trierarch "$identity_text" && aeolus_reports_here "$identity_text"; then
        aeolus_store_drop_older_leases
        aeolus_store_died_turn "$identity" "the session it was handed once more to died too (SessionStart: ${source_event})"
        aeolus_send_owed "$identity"
      fi
      ;;
  esac
  # A pushed lease (#756): the bridge hands each message over, so the task receives nothing itself.
  if aeolus_reports_here "$identity_text"; then
    handing='the wake bridge'
    ! aeolus_woken_by_trierarch "$identity_text" || handing='the trierarch'
    context="${context} Go on as the aeolus-fleet-crew skill says: fetch the protocol. Receive and ack nothing: this ship is pushed, so ${handing} hands each message over and it comes into the turn through the plugin's hooks. Then handle what the turn brings in and the work your ship was given, and end the turn only once that is done or waits on someone."
  else
    context="${context} Go on as the aeolus-fleet-crew skill says: fetch the protocol, receive and handle what waits, then handle what the turn brings in and the work your ship was given, and end the turn only once that is done or waits on someone."
  fi
  if aeolus_woken_by_trierarch "$identity_text"; then
    context="${context} The trierarch wakes this session when work arrives: start no watcher."
    told='and that the trierarch wakes it'
  elif [ -n "$session_id" ] && [ "$wake_failed" -eq 0 ]; then
    context="${context} Automatic local wake-up targets this Codex task (${session_id}); re-arm it before ending each completed turn."
    told='and armed the wake bridge for its task'
  fi
  if [ -n "$squadron" ]; then
    context="${context} This ship is a member of the squadron ${squadron}. Before anything else, check in at its flagship ${squadron} as the aeolus-fleet-crew skill says."
    check_in="$(aeolus_identity_field "$identity_text" checkIn)"
    [ -n "$check_in" ] && context="${context} Its check-in interval is ${check_in}: report at least once per interval; the plugin reminds you when one passes without a report."
  fi
  aeolus_log "$identity" sessionStart "told the session after ${source_event:-start} which ship it crews, ${told}"
  printf '{"hookSpecificOutput":{"hookEventName":"SessionStart","additionalContext":"%s"}}\n' "$(aeolus_json_escape "$context")"
  exit 0
fi

# Copilot exports nothing to the session's commands, so the context names what
# each command sets for the scripts to find the folder's ship. In a folder that
# crews no ship it says so too: the Copilot crew skill registers from it.
if [ "${AEOLUS_HARNESS:-}" = copilot ] || [ "${AEOLUS_HARNESS:-}" = cursor ]; then
  harness_name=Copilot
  [ "${AEOLUS_HARNESS:-}" != cursor ] || harness_name=Cursor
  [ "$refused" -eq 0 ] || exit 1
  identity="$(aeolus_identity_file 2>/dev/null)" || exit 0
  if [ "${AEOLUS_HARNESS:-}" = cursor ]; then
    run="AEOLUS_HARNESS=cursor AEOLUS_DATA='$(aeolus_data)' AEOLUS_FOLDER='${AEOLUS_FOLDER}'"
  else
    run="$(aeolus_copilot_run)"
  fi
  if ! identity_text="$(aeolus_identity_read "$identity")"; then
    aeolus_hook_context SessionStart "Aeolus Fleet ${harness_name} hooks are active. This folder crews no Aeolus ship. Run every Aeolus Fleet script with ${run} before it; the scripts are in ${root}/scripts."
    exit 0
  fi
  ship_name="$(aeolus_identity_field "$identity_text" shipName)"
  ship_id="$(aeolus_identity_field "$identity_text" shipId)"
  fleet_url="$(aeolus_identity_field "$identity_text" fleetUrl)"
  squadron="$(aeolus_identity_field "$identity_text" squadron)"
  context="Aeolus Fleet ${harness_name} hooks are active. This folder crews the Aeolus ship ${ship_name} (${ship_id}) in the fleet at ${fleet_url}. Run every Aeolus Fleet script with ${run} before it: every fleet call goes through ${run} \"${root}/scripts/aeolus-fleet.sh\", which adds the crew token: never read the identity file or pass a crew token. Do not register again. It states the model this session runs on every send: state none yourself."
  if [ -n "$squadron" ]; then
    context="${context} This ship is a member of the squadron ${squadron}. Before anything else, check in at its flagship ${squadron}, as the Aeolus Fleet crew-a-ship skill says for a squadron member."
    check_in="$(aeolus_identity_field "$identity_text" checkIn)"
    [ -n "$check_in" ] && context="${context} Its check-in interval is ${check_in}: report at least once per interval; the plugin reminds you when one passes without a report."
  fi
  if aeolus_woken_by_trierarch "$identity_text"; then
    # A pushed lease (#756): the trierarch hands each message over, so the session receives nothing itself.
    if aeolus_reports_here "$identity_text"; then
      handle="fetch the protocol. Receive and ack nothing: this ship is pushed, so the trierarch hands each message over and it comes into the turn through the plugin's hooks. Then"
    else
      handle='fetch the protocol, receive and handle what waits; then'
    fi
    context="${context} Go on as the Aeolus Fleet crew-a-ship skill says: ${handle} handle what the turn brings in and the work your ship was given, and end your turn only once that is done or waits on someone. The trierarch wakes this session when work arrives: start no watcher."
    told='and that the trierarch wakes it'
  else
    context="${context} Go on as the Aeolus Fleet crew-a-ship skill says: fetch the protocol, receive and handle what waits; then handle what the turn brings in and the work your ship was given, and end your turn only once that is done or waits on someone."
    told='and to handle what waits'
  fi
  aeolus_log "$identity" sessionStart "told the session after ${source_event:-start} which ship it crews, ${told}"
  aeolus_hook_context SessionStart "$context"
  exit 0
fi

if [ -n "${CLAUDE_ENV_FILE:-}" ]; then
  printf 'export AEOLUS_FOLDER=%q\nexport AEOLUS_DATA=%q\nexport AEOLUS_ROOT=%q\n' "$AEOLUS_FOLDER" "$AEOLUS_DATA" "$root" >> "$CLAUDE_ENV_FILE"
fi

[ "$refused" -eq 0 ] || exit 1
identity="$(aeolus_identity_file 2>/dev/null)" || exit 0
identity_text="$(aeolus_identity_read "$identity")" || exit 0
# A person started the session again (#756, D6): what the store holds waits
# for the first prompt. Never after /clear or a compact: the session lives on.
# Nor does a trierarch on another computer start a cloud ship's session again:
# what a turn took that died is handed once more at the next prompt, which
# starts a turn, so the session is idle.
case "$source_event" in
  startup|resume)
    if aeolus_is_cloud_ship "$identity_text" && aeolus_reports_here "$identity_text"; then
      aeolus_store_drop_older_leases
      aeolus_store_died_turn "$identity" "the session it was handed once more to died too (SessionStart: ${source_event})"
      aeolus_mark_turn idle
      aeolus_send_owed "$identity"
    fi
    aeolus_woken_by_trierarch "$identity_text" || ! aeolus_reports_here "$identity_text" || aeolus_store_session_started "$identity" "the session it was handed once more to died too (SessionStart: ${source_event})"
    ;;
esac

ship_name="$(aeolus_identity_field "$identity_text" shipName)"
ship_id="$(aeolus_identity_field "$identity_text" shipId)"
fleet_url="$(aeolus_identity_field "$identity_text" fleetUrl)"
squadron="$(aeolus_identity_field "$identity_text" squadron)"
context="This folder crews the Aeolus ship ${ship_name} (${ship_id}) in the fleet at ${fleet_url}. Every fleet call goes through \"${root}/scripts/aeolus-fleet.sh\", which adds the crew token: never read the identity file or pass a crew token. Do not register again."
if [ -n "$squadron" ]; then
  context="${context} This ship is a member of the squadron ${squadron}. Before anything else, check in at its flagship ${squadron}, as the Aeolus Fleet crew-a-ship skill says for a squadron member."
  check_in="$(aeolus_identity_field "$identity_text" checkIn)"
  [ -n "$check_in" ] && context="${context} Its check-in interval is ${check_in}: report at least once per interval; the plugin reminds you when one passes without a report."
fi
if aeolus_woken_by_trierarch "$identity_text"; then
  # A pushed lease (#756): the trierarch hands each message over, so the session receives nothing itself.
  if aeolus_reports_here "$identity_text"; then
    handle="fetch the protocol. Receive and ack nothing: this ship is pushed, so the trierarch hands each message over and it comes into the turn through the plugin's hooks. Then"
  else
    handle='fetch the protocol, receive and handle what waits; then'
  fi
  context="${context} Go on as the Aeolus Fleet crew-a-ship skill says: ${handle} handle what the turn brings in and the work your ship was given, and end your turn only once that is done or waits on someone. The trierarch wakes this session when work arrives: start no watcher."
  aeolus_log "$identity" sessionStart "told the session after ${source_event:-start} which ship it crews, and that the trierarch wakes it"
  printf '{"hookSpecificOutput":{"hookEventName":"SessionStart","additionalContext":"%s"}}\n' "$(aeolus_json_escape "$context")"
  exit 0
fi
# A pushed lease (#756): the watcher hands each message over, so the session receives nothing itself.
if aeolus_reports_here "$identity_text"; then
  handle="fetch the protocol. Receive and ack nothing: this ship is pushed, so the watcher hands each message over and it comes into the turn through the plugin's hooks. Then"
else
  handle='fetch the protocol, receive and handle what waits; then'
fi
context="${context} Go on as the Aeolus Fleet crew-a-ship skill says: ${handle}, unless \"${root}/scripts/aeolus-watch-status.sh\" says watching, start \"${root}/scripts/aeolus-wait.sh\" as a background task; then handle what the turn brings in and the work your ship was given, and end your turn only once that is done or waits on someone. When the watcher exits 6 (its 2-hour limit), just start it again."
aeolus_log "$identity" sessionStart "told the session after ${source_event:-start} which ship it crews, and to start the watcher"
printf '{"hookSpecificOutput":{"hookEventName":"SessionStart","additionalContext":"%s"}}\n' "$(aeolus_json_escape "$context")"
