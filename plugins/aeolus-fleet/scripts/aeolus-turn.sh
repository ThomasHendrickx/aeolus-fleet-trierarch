#!/usr/bin/env bash
# UserPromptSubmit hook: in a crewed folder, marks the turn busy, with when, so
# the trierarch, or else the watcher, wakes the session only once it is idle
# again (the Stop hook marks that). Never fails the session.
#
# The prompt that starts a turn confirms a message handed to the session
# (#756): in Codex the prompt the wake bridge queues, in either harness a
# person's. It acknowledges the message, and only if that succeeded adds it to
# the turn's context. On a pushed lease it also reports the turn busy, and puts
# in a message a died turn left to hand once more, as handed before (D3).
# Claude Code also fires it for a prompt injected into a running turn (a queued
# command or task notification), so a prompt never closes a turn: only Stop
# ends one, and StopFailure or Interrupt (aeolus-turn-died.sh) a died one
# (#846). Otherwise silent.
#
# In a Claude Code cloud session the prompt may be the crew line of a trierarch
# on another computer: the hook registers the ship from it, before the model
# sees the prompt, and says what came of it. The hook of a cloud ship then takes
# its messages itself, one at a time: a prompt that starts a turn takes the next
# that waits, one that reaches a session at work takes nothing.
set -uo pipefail
. "$(dirname "$0")/aeolus-lib.sh"

payload="$(cat)"
aeolus_hook_folder "$payload" || exit 1
root="${PLUGIN_ROOT:-${CLAUDE_PLUGIN_ROOT:-$(cd "$(dirname "$0")/.." && pwd)}}"
# 0: registered from the crew line, 1: no crew line, 2: a crew line that registered nothing.
line_text="$(aeolus_take_crew_line "$(aeolus_cloud_prompt "$payload")" "$root")"
line_outcome=$?
[ "$line_outcome" = 1 ] || aeolus_hook_context UserPromptSubmit "$line_text"
[ "$line_outcome" != 0 ] || exit 0
identity="$(aeolus_identity_file 2>/dev/null)" || exit 0
identity_text="$(aeolus_identity_read "$identity")" || exit 0
was_busy=0
[ "$(cut -d ' ' -f 1 "$(aeolus_turn_file)" 2>/dev/null)" != busy ] || was_busy=1
if aeolus_reports_here "$identity_text"; then
  aeolus_store_drop_older_leases
  aeolus_send_owed "$identity"
fi
# The forced turn starts: a stop after this one is a died turn again.
rm -f "$(aeolus_forced_stop_file)"
aeolus_mark_turn busy
aeolus_log "$identity" turn 'busy: a prompt was submitted'
aeolus_report_turn "$identity_text"

ship_name="$(aeolus_identity_field "$identity_text" shipName)"
if aeolus_is_cloud_ship "$identity_text"; then
  [ "$was_busy" = 0 ] || exit 0
  rm -f "$(aeolus_kept_open_file)"
  # A crew line's own turn takes its first message when it ends.
  [ "$line_outcome" = 1 ] || exit 0
  export AEOLUS_CALL_MAX_SECONDS="$AEOLUS_PROMPT_CALL_SECONDS"
  if ! text="$(aeolus_take_message "$identity" "$ship_name" "$root")"; then
    # Released: the plugin forgot the ship, and its turn marker with it.
    [ -f "$identity" ] || rm -f "$(aeolus_turn_file)"
    exit 0
  fi
  aeolus_hook_context UserPromptSubmit "${text%x}"
  exit 0
fi
# The hook answers once, and it said what came of the crew line.
[ "$line_outcome" = 1 ] || exit 0
text="$(aeolus_put_into_turn "$identity" "$ship_name" "$root" '')" \
  || { aeolus_reports_here "$identity_text" && text="$(aeolus_put_once_more "$identity" "$ship_name" "$root" '')"; } \
  || exit 0
printf '{"hookSpecificOutput":{"hookEventName":"UserPromptSubmit","additionalContext":"%s"}}\n' "$(aeolus_json_escape "${text%x}")"
