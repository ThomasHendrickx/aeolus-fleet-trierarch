#!/usr/bin/env bash
# The trierarch's hand-over (#756), for a folder it crews: what the watcher
# does for a session crewed by hand, one call at a time, through the same
# store, so the trierarch never writes the store itself. The plugin's hooks
# then acknowledge each message before they put it into the turn.
#
#   aeolus-push.sh hand   given while the turn marker says idle: hands one
#                         message over and prints the line to type into the
#                         session. A message to hand once more goes first, its
#                         hand-over reported by the prompt the line starts;
#                         then one received or handed and not confirmed, again
#                         with the next number; else one push receive, which
#                         makes the lease pushed, reported handed with its
#                         number. Marks the turn busy, so the next pass waits.
#   aeolus-push.sh force  given while a forced message waits (decision 0040),
#                         idle or busy: hands it over first, before what the
#                         store holds, with one push receive, which answers a
#                         forced delivery first, and prints the line to type.
#                         A plain one it answers instead, as when another ship
#                         of the type took the forced one first, is kept for
#                         the next idle while the turn is busy: nothing is
#                         handed over, so no turn is stopped for it.
#                         While the turn is busy the trierarch then stops it
#                         and types the line as a new prompt: the stop is
#                         marked first, so a stopped turn is not taken as one
#                         that died, and what it confirmed is handled when the
#                         forced turn ends.
#   aeolus-push.sh take   given by the hooks of a cloud ship when a turn starts
#                         or ends: as hand, but a forced message comes before
#                         what the store holds, and a delivery that is dropped
#                         or that the plugin takes itself is followed by the
#                         next, so one wake is enough for all that waits.
#   aeolus-push.sh died   the session died, before the trierarch starts it
#                         again: a confirmed message is kept to hand once more,
#                         one handed once more already is reported not handled,
#                         and one received or handed is reported handed again
#                         with the next number, for the next prompt to confirm.
#                         Marks the turn busy: the trierarch starts the session
#                         again with a prompt, and a marker left idle by the
#                         session that died would let a pass hand a message
#                         into that turn (#890). Its Stop hook marks it idle.
#
# Exit codes:
#   0  hand, force, take: a message is handed over: type the line; died: done
#   1  hand, force, take: nothing is handed over
#   2  this folder crews no ship, or the command is not one of these
#   3  LEASE_ENDED: the store is forgotten
set -uo pipefail
. "$(dirname "$0")/aeolus-lib.sh"
# The store stays the session's plugins' (aeolus_store_version_guard).
aeolus_is_store_claimed=0

identity="$(aeolus_identity_file)" || exit 2
identity_text="$(aeolus_identity_read "$identity")" || { echo "aeolus: this folder crews no ship" >&2; exit 2; }
ship_name="$(aeolus_identity_field "$identity_text" shipName)"

# What handing nothing exits with when the fleet answered a delivery all the same,
# one dropped or taken by the plugin itself: another may wait behind it.
NOTHING_HANDED=1
NEXT_MAY_WAIT=4
delivery_gone="$NOTHING_HANDED"

# Whether a forced stop's mark stays: only once a message is handed over.
is_stop_kept=0
# Whether the turn the message goes into is marked busy already.
is_turn_marked=0

# The message is the session's to confirm: the turn is busy from now, and the
# line goes into the session. It names the delivery and how to read it, for a
# turn the hooks put no body into, as a line that lands mid-turn (#342). The
# read command names the session's own plugin through AEOLUS_ROOT, which its
# SessionStart hook exports for its commands: a container session's plugin is
# not at this script's host path. Without it, the session runs this plugin.
# <deliveryId> <what the log says>
handed_over() {
  is_stop_kept=1
  # The hooks take a message inside a turn they marked busy already.
  [ "$is_turn_marked" = 1 ] || aeolus_mark_turn busy
  aeolus_report_turn "$(aeolus_identity_read "$identity")"
  aeolus_log "$identity" wake "$2"
  echo "Aeolus handed a message for ${ship_name} to this session: it comes into this turn through the plugin's hooks, acknowledged. Do not receive or ack it. $(aeolus_read_hint "$1")"
  exit 0
}

# Reports an entry handed: handed over, dropped (nothing to hand), not taken
# (handed again at the next pass) or LEASE_ENDED. <deliveryId> <what the log says>
hand_entry() {
  aeolus_report_handed "$identity" "$1"
  case $? in
    0)
      local delivery sender sender_id
      delivery="$(cat "$(aeolus_store_dir)/$1.json" 2>/dev/null)"
      if [ "$(aeolus_json_string "$delivery" contentType)" = application/vnd.aeolus.answer+json ]; then
        sender="$(aeolus_json_string "$delivery" senderName)"
        sender_id="$(aeolus_json_string "$delivery" senderShipId)"
        aeolus_log "$identity" permission "answer from ${sender} (${sender_id}): ordinary hand-over"
      fi
      handed_over "$1" "$2"
      ;;
    1)
      [ -d "$(aeolus_store_dir)" ] || exit 3
      exit "$delivery_gone"
      ;;
  esac
  exit 1
}

# The oldest entry received or handed and not confirmed, other than an answer
# waiting for the trierarch to count it.
first_to_hand_again() {
  local dir file id state
  aeolus_store_drop_older_leases
  dir="$(aeolus_store_dir)" || return 1
  for file in "$dir"/*.state; do
    [ -f "$file" ] || continue
    id="${file##*/}"
    id="${id%.state}"
    [ ! -e "$dir/$id.shown" ] || continue
    state="$(cut -d ' ' -f 1 "$file" 2>/dev/null)" || continue
    case "$state" in received|handed) ;; *) continue ;; esac
    aeolus_is_approval_answer_waiting "$id" && continue
    printf '%s' "$id"
    return 0
  done
  return 1
}

hand() {
  local id
  aeolus_send_owed "$identity"
  if id="$(aeolus_store_first onceMore)"; then
    handed_over "$id" "woken: ${id} to hand once more"
  fi
  if id="$(first_to_hand_again)"; then
    hand_entry "$id" "woken: handed ${id} over again: it was not confirmed"
  fi
  push_receive
  if aeolus_is_approval_answer_waiting "$id"; then
    # Kept received for the trierarch's approval-receive, even while whoami
    # does not answer it (approval path 4.3).
    aeolus_log "$identity" permission "answer ${id}: kept for the trierarch to count"
    exit 1
  fi
  hand_entry "$id" "woken: handed ${id} over"
}

# One push receive: sets id to the entry of what the fleet answers first, a
# forced delivery before any other. Exits 1 when it answers nothing.
push_receive() {
  local output wait input="${1:-}"
 [ -n "$input" ] || input='{"max":1}'
  # The fleet's key is cut off (decision 0068): not asked again within the wait.
  if aeolus_key_wait_active; then
    exit 1
  fi
  output="$("$(dirname "$0")/aeolus-fleet.sh" pushReceive "$input" 2>/dev/null)"
  case $? in
    0) ;;
    3)
      aeolus_store_forget
      exit 3
      ;;
    *)
      if printf '%s' "$output" | grep -q ': KEY_UNAVAILABLE:'; then
        [ -f "$(aeolus_key_wait_file)" ] || aeolus_report_key blocked
        wait="$(aeolus_key_wait_start)"
        aeolus_log "$identity" wake "waiting: the fleet's key is not reachable (KEY_UNAVAILABLE)" "asks again after ${wait} seconds, longer each time"
        exit 1
      fi
      aeolus_log "$identity" wake "failed: no push receive: ${output:-no answer}" 'the next pass tries again'
      exit 1
      ;;
  esac
  if [ -f "$(aeolus_key_wait_file)" ]; then
    aeolus_key_wait_clear
    aeolus_report_key back
  fi
  aeolus_identity_lease_key "$identity_text" > "$(aeolus_pushed_file)"
  id="$(aeolus_store_put "$(printf '%s' "$output" | tr -d '\n')")"
  case $? in
    0) ;;
    "$AEOLUS_RELAYED") exit "$delivery_gone" ;;
    # Nothing handed, as when another ship of its type took the delivery first.
    *) exit "$NOTHING_HANDED" ;;
  esac
}

force() {
  local mark
  aeolus_send_owed "$identity"
  mark="$(aeolus_forced_stop_file)" || exit 2
  : > "$mark"
  trap '[ "$is_stop_kept" = 1 ] || rm -f "$mark"' EXIT
  push_receive
  if ! aeolus_is_idle && ! aeolus_store_is_forced "$id"; then
    aeolus_log "$identity" wake "forced: the push receive answered ${id}, not forced: kept for the next idle"
    exit 1
  fi
  hand_entry "$id" "forced: handed ${id} over"
}

# Whether a forced message waits while the store holds one to hand over before
# the next push receive, which would answer the forced one first.
does_forced_wait_behind_store() {
  local answer
  aeolus_store_first onceMore received handed >/dev/null || return 1
  answer="$("$(dirname "$0")/aeolus-fleet.sh" inbox 2>/dev/null)" || return 1
  [ "$(aeolus_inbox_forced "$answer")" -gt 0 ]
}

take_one() {
  if does_forced_wait_behind_store; then
    push_receive
    hand_entry "$id" "taken: handed ${id} over"
  fi
  hand
}

take() {
  local code gone
  delivery_gone="$NEXT_MAY_WAIT"
  is_turn_marked=1
  for ((gone = 0; gone < AEOLUS_GONE_IN_A_ROW_MAX; gone++)); do
    (take_one)
    code=$?
    [ "$code" = "$NEXT_MAY_WAIT" ] || exit "$code"
  done
  exit "$NOTHING_HANDED"
}

# Answers to approval requests stay received until the trierarch checks them
# against the current owner (approval path 4.3); taking one produces no
# hand-over and no busy marker.
approval_candidate() {
  local dir file state delivery question
  dir="$(aeolus_store_dir)" || return 1
  for file in "$dir"/*.state; do
    [ -f "$file" ] || continue
    id="${file##*/}"; id="${id%.state}"
    state="$(aeolus_store_state "$id")"
    [ "$state" = received ] || continue
    [ ! -e "$dir/$id.permission-seen" ] || continue
    delivery="$(cat "$dir/$id.json")"
    if [ "$(aeolus_json_string "$delivery" contentType)" = application/vnd.aeolus.answer+json ]; then
      question="$(aeolus_json_string "$(aeolus_json_string "$delivery" payload)" questionId)"
      # An answer to another open ask belongs to that wait, even when this
      # ask's poll received it first. Never mark it ordinary or consume it.
      case " $* " in *" ${question} "*) continue ;; esac
      printf '%s\n' "$delivery"
      return 0
    fi
  done
  return 1
}

# Whether the delivery just stored, if unmarked as seen, is a received answer
# to one of the asks named.
approval_others_answer() {
  local dir id="$1" delivery question
  shift
  dir="$(aeolus_store_dir)" || return 1
  [ -f "$dir/$id.state" ] || return 1
  [ "$(aeolus_store_state "$id")" = received ] || return 1
  [ ! -e "$dir/$id.permission-seen" ] || return 1
  delivery="$(cat "$dir/$id.json")"
  [ "$(aeolus_json_string "$delivery" contentType)" = application/vnd.aeolus.answer+json ] || return 1
  question="$(aeolus_json_string "$(aeolus_json_string "$delivery" payload)" questionId)"
  case " $* " in *" ${question} "*) return 0 ;; esac
  return 1
}

approval_receive() {
  approval_candidate "$@" && return 0
  # Leave locally held messages out of the next receive, so one plain
  # message cannot keep the owner's later answer behind it indefinitely.
  local dir file held='' separator='' stored
  dir="$(aeolus_store_dir)" || return 1
  for file in "$dir"/*.state; do
    [ -f "$file" ] || continue
    id="${file##*/}"; id="${id%.state}"
    aeolus_is_delivery_id "$id" || continue
    held="${held}${separator}\"${id}\""; separator=','
  done
  # push_receive's exit on an empty inbox belongs to this subshell only.
  (push_receive "{\"max\":1,\"excluding\":[${held}]}") >/dev/null
  approval_candidate "$@" && return 0
  # What it stored is another open ask's answer: read on at once, for this
  # ask's own may follow it, rather than answer empty and wait out a backoff.
  # Only that delivery counts: queued plain messages must not keep it going.
  for file in "$dir"/*.state; do
    [ -f "$file" ] || continue
    stored="${file##*/}"; stored="${stored%.state}"
    aeolus_is_delivery_id "$stored" || continue
    case ",${held}," in *",\"${stored}\","*) continue ;; esac
    if approval_others_answer "$stored" "$@"; then
      approval_receive "$@"
      return
    fi
  done
  printf '{}\n'
}

approval_finish() {
  local dir output sender
  id="${2:-}"
  aeolus_is_delivery_id "$id" || exit 2
  case "${3:-}" in take|keep) ;; *) exit 2 ;; esac
  dir="$(aeolus_store_dir)" || exit 2
  [ "$(aeolus_store_state "$id")" = received ] || exit 1
  output="$(AEOLUS_CALL_MAX_SECONDS="${AEOLUS_CONFIRM_SECONDS:-3}" "$(dirname "$0")/aeolus-fleet.sh" ack "$id" 2>/dev/null)" || exit 1
  sender="$(aeolus_json_string "$(cat "$dir/$id.json")" senderName)"
  if [ "$3" = take ]; then
    # Mark before reporting: a lost handled response cannot hand this answer.
    aeolus_store_mark "$id" handled || exit 1
    aeolus_approval_question_forget "$(aeolus_json_string "$(aeolus_json_string "$(cat "$dir/$id.json")" payload)" questionId)"
    aeolus_report_end "$identity" "$id" handled
    aeolus_log "$identity" permission "answer from ${sender}: taken before hand-over"
  else
    : > "$dir/$id.permission-seen"
    aeolus_log "$identity" permission "answer from ${sender}: left for ordinary hand-over"
  fi
}

# Tells the idle session one line of the trierarch's own, read from stdin, such
# as an approval's outcome (approval path 4.7): the turn is marked busy, as a
# hand-over marks it, and the line printed for the trierarch to type. Exits 1,
# printing nothing, while the turn is not idle: the line waits for the next.
tell() {
  local line
  line="$(cat)"
  [ -n "$line" ] || exit 2
  aeolus_is_idle || exit 1
  aeolus_mark_turn busy
  aeolus_report_turn "$(aeolus_identity_read "$identity")"
  aeolus_log "$identity" wake "told the session a line of the trierarch's own"
  printf '%s\n' "$line"
}

case "${1:-}" in
  approval-receive) shift; approval_receive "$@" ;;
  approval-finish) approval_finish "$@" ;;
  tell) tell ;;
  permission-context)
    if id="$(aeolus_store_first confirmed handed onceMore)"; then
      cat "$(aeolus_store_dir)/$id.json"
    else
      printf '{}\n'
    fi
    ;;
  hand) hand ;;
  force) force ;;
  take) take ;;
  died)
    aeolus_store_session_started "$identity" 'the session it was handed once more to died too (the trierarch starts it again)'
    aeolus_mark_turn busy
    aeolus_report_turn "$(aeolus_identity_read "$identity")"
    exit 0
    ;;
  *)
    echo "usage: aeolus-push.sh hand|force|take|died|tell|permission-context|approval-receive|approval-finish" >&2
    exit 2
    ;;
esac
