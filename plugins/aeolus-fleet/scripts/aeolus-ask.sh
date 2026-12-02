#!/usr/bin/env bash
# Asks the ship's owner a question as the ship protocol says (decisions 0038,
# 0045), or withdraws or replaces one, so a session writes no JSON by hand.
# whoami names the owner's ship (argo when argo owns the ship; argo by name
# for a ship with no owner). A withdrawal or replacement goes to the ship the
# question asked, as the folder kept it, even after the owner changed; the
# owner whoami names for a question the folder did not ask. Sends through
# aeolus-fleet.sh, which adds the crew token, and prints what it prints.
#
#   aeolus-ask.sh ask [--id <uuid>] [--approval <JSON object>] <question> [--model <model>]
#   aeolus-ask.sh withdraw <questionId> [--model <model>]
#   aeolus-ask.sh replace <questionId> <question> [--model <model>]
#   aeolus-ask.sh pass <questionId> [--model <model>]
#
#   pass: an agent owner passes the approval request <questionId>, a question
#   it received, up to its own owner (approval path design, section 4.4): the
#   same request, its own name added to the chain, under a question uuid of
#   its own. The plugin keeps the link, and relays the owner's answer to the
#   child, or the child's withdrawal to the owner: aeolus_store_put runs
#   `intercept` for each delivery it stores, and `aeolus-fleet.sh receive`
#   runs `receive-answer` on what receive answers.
#
#   <question>: --title <title> [--context <context>]
#               --option <label> <detail> (once per option, numbered from 1 in order)
#               --pick <option number> <why>
#
# A question gets a new uuid; the script says it, to withdraw or replace the
# question by. The answer arrives as a reply to the question's message. The
# trierarch asks an approval request (approval path 4.1) under its own uuid,
# --id, so a retry is the same question with the same key, and with its
# approval field, --approval.
#
# Exit codes: 2 when the input is not a question, else those of aeolus-fleet.sh.
set -uo pipefail
. "$(dirname "$0")/aeolus-lib.sh"

WITHDRAWAL_CONTENT_TYPE='application/vnd.aeolus.question-withdrawal+json'
REPLACEMENT_CONTENT_TYPE='application/vnd.aeolus.question-replacement+json'

usage() {
  [ -n "${1:-}" ] && echo "aeolus: $1" >&2
  echo "usage: aeolus-ask.sh ask [--id <uuid>] [--approval <JSON object>] [--selector <ship selector JSON>] --title <title> [--context <context>] --option <label> <detail>... --pick <option number> <why> [--model <model>]" >&2
  echo "       aeolus-ask.sh withdraw <questionId> [--model <model>]" >&2
  echo "       aeolus-ask.sh replace <questionId> --title <title> ... (as ask)" >&2
  echo "       aeolus-ask.sh pass <questionId> [--model <model>]" >&2
  exit 2
}

# A JSON string's contents: aeolus_json_escape, and tabs and carriage returns too.
json() {
  local escaped
  escaped="$(aeolus_json_escape "${1}x")"
  printf '%s' "${escaped%x}" | sed -e "s/$(printf '\t')/\\\\t/g" -e "s/$(printf '\r')/\\\\r/g"
}

new_uuid() {
  if [ -r /proc/sys/kernel/random/uuid ]; then
    cat /proc/sys/kernel/random/uuid
  else
    uuidgen
  fi | tr 'A-F' 'a-f'
}

is_uuid() {
  printf '%s' "$1" | grep -Eqx '[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}'
}

# Whether the text is one JSON object and nothing after it, checked with the
# plugin's standard shell tools before it goes into a question as it is.
is_json_object() {
  printf '%s\n' "$1" | LC_ALL=C awk '
    { text = text (NR > 1 ? "\n" : "") $0 }
    END {
      n = length(text); depth = 0; inString = 0; started = 0
      for (at = 1; at <= n; at++) {
        c = substr(text, at, 1)
        if (inString) {
          if (c == "\\") { at++; continue }
          if (c == "\"") inString = 0
          continue
        }
        if (c ~ /[ \t\r\n]/) continue
        if (depth == 0 && started) exit 1
        if (!started && c != "{") exit 1
        started = 1
        if (c == "\"") inString = 1
        else if (c == "{" || c == "[") depth++
        else if (c == "}" || c == "]") depth--
        if (depth < 0) exit 1
      }
      if (!started || depth != 0 || inString) exit 1
    }'
}

# A selector for ask is a JSON object naming one ship. Parse its string
# members before storing it, using only the plugin's standard shell tools.
is_ship_selector() {
  printf '%s\n' "$1" | LC_ALL=C awk '
    function space() { while (substr(text, at, 1) ~ /^[ \t\r\n]$/) at++ }
    function string(    c, e, hex, n, i) {
      if (substr(text, at++, 1) != "\"") return 0
      value = ""
      while (at <= length(text)) {
        c = substr(text, at++, 1)
        if (c == "\"") return 1
        if (c ~ /[[:cntrl:]]/) return 0
        if (c == "\\") {
          e = substr(text, at++, 1)
          if (e == "u") {
            hex = substr(text, at, 4)
            if (length(hex) != 4 || hex !~ /^[0-9a-fA-F]+$/) return 0
            n = 0
            for (i = 1; i <= 4; i++) n = n * 16 + index("0123456789abcdef", tolower(substr(hex, i, 1))) - 1
            c = n > 0 && n < 128 ? sprintf("%c", n) : "?"
            at += 4
          } else if (e == "\"" || e == "\\" || e == "/") c = e
          else if (e ~ /^[bfnrt]$/) c = "?"
          else return 0
        }
        value = value c
      }
      return 0
    }
    { text = text (NR > 1 ? "\n" : "") $0 }
    END {
      at = 1; space()
      if (substr(text, at++, 1) != "{") exit 1
      space()
      while (substr(text, at, 1) != "}") {
        if (!string()) exit 1
        key = value; space()
        if (substr(text, at++, 1) != ":") exit 1
        space()
        if (!string()) exit 1
        fields[key] = value; space()
        c = substr(text, at++, 1)
        if (c == "}") { at--; break }
        if (c != ",") exit 1
        space()
        if (substr(text, at, 1) == "}") exit 1
      }
      at++; space()
      if (at <= length(text) || fields["kind"] != "ship") exit 1
      for (key in fields) if (key != "kind" && key != "name" && key != "shipId") exit 1
      if (("name" in fields) == ("shipId" in fields)) exit 1
      if ("name" in fields) {
        if (length(fields["name"]) > 48 || fields["name"] !~ /^[a-z0-9:-]+$/) exit 1
      } else {
        id = fields["shipId"]
        if (length(id) != 30 || id !~ /^shp_[0-7][0-9a-hjkmnp-tv-z]+$/) exit 1
      }
    }'
}

model=""
selector=""
selector_input=""
selector_set=0
title=""
context=""
options=()
pick=""
why=""
given_id=""
approval=""

# Reads the question's flags and --model; sets question, as JSON, and id.
read_question() {
  local keys=0 label detail
  while [ "$#" -gt 0 ]; do
    case "$1" in
      --id) [ "$#" -ge 2 ] && is_uuid "$2" || usage "--id takes the question's uuid"; given_id="$(printf '%s' "$2" | tr 'A-F' 'a-f')"; shift 2 ;;
      --approval) [ "$#" -ge 2 ] && is_json_object "$2" || usage "--approval takes one JSON object"; approval="$(printf '%s' "$2" | tr '\n\r' '  ')"; shift 2 ;;
      --selector) [ "$#" -ge 2 ] || usage "--selector takes a ship selector"; selector_input="$2"; selector_set=1; selector="$(printf '%s' "$2" | tr '\n\r' '  ')"; shift 2 ;;
      --title) [ "$#" -ge 2 ] || usage "--title takes the title"; title="$2"; shift 2 ;;
      --context-stdin) context="$(cat; printf x)"; context="${context%x}"; shift ;;
      --context) [ "$#" -ge 2 ] || usage "--context takes the context"; context="$2"; shift 2 ;;
      --option)
        [ "$#" -ge 3 ] || usage "--option takes a label and a detail"
        label="$2" detail="$3"
        [ -n "$label" ] || usage "every option has a label"
        keys=$((keys + 1))
        options+=("{\"key\":${keys},\"label\":\"$(json "$label")\",\"detail\":\"$(json "$detail")\"}")
        shift 3
        ;;
      --pick) [ "$#" -ge 3 ] || usage "--pick takes an option number and why"; pick="$2"; why="$3"; shift 3 ;;
      --model) [ "$#" -ge 2 ] || usage "--model takes the model"; model="$2"; shift 2 ;;
      *) usage "unknown argument: $1" ;;
    esac
  done
  [ -n "$title" ] || usage "a question has a title"
  [ "$keys" -gt 0 ] || usage "a question has at least one option"
  printf '%s' "$pick" | grep -Eqx '[1-9][0-9]*' && [ "$pick" -le "$keys" ] || usage "the pick names one of the options, by its number"
  [ -n "$why" ] || usage "the pick says why"
  id="${given_id:-$(new_uuid)}"
  local joined
  joined="$(IFS=,; printf '%s' "${options[*]}")"
  question="{\"id\":\"${id}\",\"title\":\"$(json "$title")\",\"context\":\"$(json "$context")\",\"options\":[${joined}],\"pick\":{\"option\":${pick},\"why\":\"$(json "$why")\"}${approval:+,\"approval\":${approval}}}"
}

read_model() {
  while [ "$#" -gt 0 ]; do
    case "$1" in
      --model) [ "$#" -ge 2 ] || usage "--model takes the model"; model="$2"; shift 2 ;;
      *) usage "unknown argument: $1" ;;
    esac
  done
}

# Sets owner to the selector of the ship's owner, as whoami names it now;
# argo by name when the ship has none. Exits as aeolus-fleet.sh does when the
# fleet does not answer whoami, so nothing is sent to a guessed ship.
read_owner() {
  local output status ownerShipId
  output="$("$(dirname "$0")/aeolus-fleet.sh" whoami)"
  status=$?
  [ "$status" -eq 0 ] || { printf '%s\n' "$output"; exit "$status"; }
  ownerShipId="$(aeolus_json_string "$output" ownerShipId)"
  if [ -n "$ownerShipId" ]; then
    owner="{\"kind\":\"ship\",\"shipId\":\"$(json "$ownerShipId")\"}"
  else
    owner='{"kind":"ship","name":"argo"}'
  fi
}

# Sets asked to the selector of the ship the question <questionId> asked, as
# the folder kept it; the owner whoami names now for a question it did not ask.
read_asked() {
  local file line
  file="$(aeolus_questions_file)" && line="$(grep -m 1 "^$1 " "$file" 2>/dev/null)"
  if [ -n "${line:-}" ]; then
    asked="${line#* }"
  else
    read_owner
    asked="$owner"
  fi
}

# Keeps that question <questionId> asked the ship <selector>. Never fails its
# caller: the question is sent already.
keep_asked() {
  local file
  file="$(aeolus_questions_file)" || return 0
  printf '%s %s\n' "$1" "$2" >> "$file" 2>/dev/null || true
}

# Sends the ship <selector> <content type> <payload as JSON> <idempotency key>;
# prints what aeolus-fleet.sh prints, and sets sent to the message's id.
send_to() {
  local input output status
  input="{\"selector\":$1,\"contentType\":\"$2\",\"payload\":\"$(json "$3")\",\"idempotencyKey\":\"$4\"${model:+,\"model\":\"$(json "$model")\"}}"
  output="$(printf '%s' "$input" | "$(dirname "$0")/aeolus-fleet.sh" send -)"
  status=$?
  printf '%s\n' "$output"
  [ "$status" -eq 0 ] || exit "$status"
  sent="$(aeolus_json_string "$output" messageId)"
}

ANSWER_CONTENT_TYPE='application/vnd.aeolus.answer+json'
QUESTION_CONTENT_TYPE='application/vnd.aeolus.question+json'
NO_PERSON_NOTE="no person at the root of this ship's owner chain: nobody is asked"

# The folder's approval path state (approval path design, section 4.4):
# received/<child question>.json, each open approval request received, the
# delivery as received; links/<child question>, each request passed up, one
# line: <child message> <child ship> <request id> <passed question> <its
# message, - until asked> <owner ship> <chain sent, as JSON> <model, ->; and
# closed/<passed question>, each passed question no longer open, holding its
# child question.
approvals_dir() {
  local dir
  dir="$(aeolus_ships_dir)" || return 1
  printf '%s/%s.approvals' "$dir" "$(aeolus_key "$(aeolus_folder)")"
}

received_file() { printf '%s/received/%s.json' "$(approvals_dir)" "$1"; }
link_file() { printf '%s/links/%s' "$(approvals_dir)" "$1"; }
closed_file() { printf '%s/closed/%s' "$(approvals_dir)" "$1"; }

# Reads the link of the child question <q> into link_*; fails without one.
read_link() {
  local line
  line="$(cat "$(link_file "$1")" 2>/dev/null)" && [ -n "$line" ] || return 1
  read -r link_message link_child link_request link_passed link_passed_message link_owner link_chain link_model <<< "$line"
  [ "$link_model" != - ] || link_model=''
}

# Writes the link of <child question> with the fields read_link reads, in order.
write_link() {
  local file
  file="$(link_file "$1")"
  mkdir -p "${file%/*}" || return 1
  shift
  printf '%s %s %s %s %s %s %s %s\n' "$@" > "$file.tmp" && mv "$file.tmp" "$file"
}

# The child question whose passed question is <passed>, from the open links.
child_of_passed() {
  local file child message ship request passed rest
  for file in "$(approvals_dir)"/links/*; do
    [ -f "$file" ] || continue
    read -r message ship request passed rest < "$file"
    [ "$passed" != "$1" ] || { printf '%s' "${file##*/}"; return 0; }
  done
  return 1
}

# The passed question <passed> of <child question> is no longer open.
close_passed() {
  mkdir -p "$(approvals_dir)/closed" && printf '%s\n' "$2" > "$(closed_file "$1")"
}

# The request <child question> is answered or withdrawn: nothing is open for it.
end_request() {
  rm -f "$(link_file "$1")" "$(received_file "$1")"
}

# whoami as the fleet answers it now, in whoami; returns as aeolus-fleet.sh does.
whoami_now() {
  whoami="$("$(dirname "$0")/aeolus-fleet.sh" whoami)"
}

# As whoami_now, but exits as aeolus-fleet.sh does: for the pass command.
read_whoami() {
  local status
  whoami_now
  status=$?
  [ "$status" -eq 0 ] || { printf '%s\n' "$whoami"; exit "$status"; }
}

# Calls aeolus-fleet.sh <call> with <input> on stdin; sets answered, returns its status.
fleet_call() {
  answered="$(printf '%s' "$2" | "$(dirname "$0")/aeolus-fleet.sh" "$1" -)"
}

# Sends <ship id> <content type> <payload JSON> <key> [<inReplyTo>]; returns as aeolus-fleet.sh does.
send_ship() {
  fleet_call send "{\"selector\":{\"kind\":\"ship\",\"shipId\":\"$1\"},\"contentType\":\"$2\",\"payload\":\"$(json "$3")\"${5:+,\"inReplyTo\":\"$5\"},\"idempotencyKey\":\"$4\"${model:+,\"model\":\"$(json "$model")\"}}"
}

# Withdraws the passed question <passed> at the owner <owner ship>.
withdraw_passed() {
  send_ship "$2" "$WITHDRAWAL_CONTENT_TYPE" "{\"questionId\":\"$1\"}" "approval-withdrawal-$1"
}

# Answers the child's question: <child question> <payload JSON> <key>, from its received request.
answer_child() {
  local delivery
  delivery="$(cat "$(received_file "$1")" 2>/dev/null)" || return 1
  send_ship "$(aeolus_json_string "$delivery" senderShipId)" "$ANSWER_CONTENT_TYPE" "$2" "$3" "$(aeolus_json_string "$delivery" messageId)"
}

# Answers the child's question <child question> with the denial no person at
# the root gives, decided by this ship <name>, with the chain it received.
deny_not_asked() {
  local payload approval
  payload="$(aeolus_json_string "$(cat "$(received_file "$1")" 2>/dev/null)" payload)"
  approval="$(aeolus_json_value "$payload" approval)"
  answer_child "$1" "{\"questionId\":\"$1\",\"option\":3,\"note\":\"$(json "$NO_PERSON_NOTE")\",\"approval\":{\"requestId\":$(aeolus_json_value "$approval" requestId),\"decidedBy\":{\"kind\":\"agent\",\"name\":\"$(json "$2")\"},\"chain\":$(aeolus_json_value "$approval" chain)}}" "approval-not-asked-$1"
}

# Rebuilds the request's approval object with <chain JSON> as its chain.
approval_with_chain() {
  printf '{"requestId":%s,"ship":%s,"action":%s,"why":%s,"trigger":%s,"chain":%s}' \
    "$(aeolus_json_value "$1" requestId)" "$(aeolus_json_value "$1" ship)" "$(aeolus_json_value "$1" action)" \
    "$(aeolus_json_value "$1" why)" "$(aeolus_json_value "$1" trigger)" "$2"
}

# Asks the owner <owner ship> the received request <child question>, as this
# ship <name> passing it up, under the passed question <passed>, new when
# empty. The link is kept before the ask, so a retry asks with the same uuid
# and key. Returns as aeolus-fleet.sh does.
ask_owner() {
  local delivery payload approval chain passed="$4" context='' status
  delivery="$(cat "$(received_file "$1")" 2>/dev/null)" || return 1
  payload="$(aeolus_json_string "$delivery" payload)"
  approval="$(aeolus_json_value "$payload" approval)"
  chain="$(aeolus_json_value "$approval" chain)"
  chain="${chain%]},\"$(json "$3")\"]"
  [ -n "$passed" ] || passed="$(new_uuid)"
  write_link "$1" "$(aeolus_json_string "$delivery" messageId)" "$(aeolus_json_string "$delivery" senderShipId)" \
    "$(aeolus_json_string "$approval" requestId)" "$passed" - "$2" "$chain" "${model:--}" || return 1
  [ -z "$(aeolus_json_value "$payload" context)" ] || context=",\"context\":$(aeolus_json_value "$payload" context)"
  fleet_call ask "{\"id\":\"${passed}\",\"title\":$(aeolus_json_value "$payload" title)${context},\"options\":$(aeolus_json_value "$payload" options),\"pick\":$(aeolus_json_value "$payload" pick),\"approval\":$(approval_with_chain "$approval" "$chain"),\"selector\":{\"kind\":\"ship\",\"shipId\":\"$2\"},\"idempotencyKey\":\"question-${passed}\"${model:+,\"model\":\"$(json "$model")\"}}"
  status=$?
  [ "$status" -eq 0 ] || return "$status"
  write_link "$1" "$(aeolus_json_string "$delivery" messageId)" "$(aeolus_json_string "$delivery" senderShipId)" \
    "$(aeolus_json_string "$approval" requestId)" "$passed" "$(aeolus_json_string "$answered" messageId)" "$2" "$chain" "${model:--}" || return 1
  passed_id="$passed"
}

# Passes the received request <questionId> up (the pass command).
pass_up() {
  local name owner_id root reuse=''
  [ -f "$(received_file "$1")" ] || usage "no approval request with the uuid $1 is open: none was received, or its child withdrew it"
  # The sender is the ship the chain lists last: the asking ship, or the relay
  # that added itself. Core answers no ship whether another is its direct
  # child, so this checks the request is consistent, not who owns its sender.
  local delivery
  delivery="$(cat "$(received_file "$1")")"
  [ "$(chain_names "$(aeolus_json_value "$(aeolus_json_value "$(aeolus_json_string "$delivery" payload)" approval)" chain)" | tail -n 1)" = "$(aeolus_json_string "$delivery" senderName)" ] \
    || usage "the approval request $1 came from a ship its chain does not list last: it is not passed"
  read_whoami
  name="$(aeolus_json_string "$whoami" name)"
  owner_id="$(aeolus_json_string "$whoami" ownerShipId)"
  root="$(aeolus_json_string "$whoami" ownerRoot)"
  if read_link "$1"; then
    [ -n "$model" ] || model="$link_model"
    if [ "$link_owner" = "$owner_id" ] && [ "$root" = person ]; then
      reuse="$link_passed"
    else
      withdraw_passed "$link_passed" "$link_owner" || { printf '%s\n' "$answered"; exit 1; }
      close_passed "$link_passed" "$1"
    fi
  fi
  if [ -z "$owner_id" ] || [ "$root" != person ]; then
    deny_not_asked "$1" "$name" || { printf '%s\n' "$answered"; exit 1; }
    end_request "$1"
    echo "aeolus: no person at the root of this ship's owner chain: the child is answered, nobody is asked"
    return 0
  fi
  local status passed_id=''
  ask_owner "$1" "$owner_id" "$name" "$reuse"
  status=$?
  printf '%s\n' "$answered"
  [ "$status" -eq 0 ] || exit "$status"
  echo "aeolus: question ${passed_id}"
  echo "aeolus: passed question $1 up as question ${passed_id}; its answer is relayed to the child, and the child's withdrawal to the owner."
}

# The names a chain <JSON array> lists, one per line. Ship names hold no quote.
chain_names() {
  printf '%s' "$1" | grep -o '"[^"]*"' | tr -d '"'
}

# Whether the answer <payload> to the passed request counts (design 4.1,
# checks 1 to 3 done by the caller), and the decidedBy and chain to relay:
# sets decided and chain, or failure to the reason it does not count.
count_answer() {
  local payload="$1" kind owner_name answer_approval answer_chain sent_names answer_names name position
  kind="$(aeolus_json_string "$whoami" ownerKind)"
  owner_name="$(aeolus_json_string "$whoami" ownerName)"
  answer_approval="$(aeolus_json_value "$payload" approval)"
  if [ -n "$answer_approval" ] && [ "$(aeolus_json_string "$answer_approval" requestId)" != "$link_request" ]; then
    failure="its requestId is not the request's"
    return 1
  fi
  chain="$link_chain"
  case "$kind" in
    person) decided='{"kind":"person"}' ;;
    agent|app)
      if [ -z "$answer_approval" ]; then
        decided="{\"kind\":\"${kind}\",\"name\":\"$(json "$owner_name")\"}"
        return 0
      fi
      answer_chain="$(aeolus_json_value "$answer_approval" chain)"
      sent_names="$(chain_names "$link_chain")"
      answer_names="$(chain_names "$answer_chain")"
      [ "$(printf '%s\n' "$answer_names" | head -n "$(printf '%s\n' "$sent_names" | wc -l)")" = "$sent_names" ] \
        || { failure="its chain does not start with the chain sent up"; return 1; }
      decided="$(aeolus_json_value "$answer_approval" decidedBy)"
      case "$(aeolus_json_string "$decided" kind)" in
        person) decided='{"kind":"person"}' ;;
        agent|app)
          name="$(aeolus_json_string "$decided" name)"
          if [ "$name" != "$owner_name" ]; then
            # A ship the answer's chain lists after the sender: the sender's claim for the ships above it.
            position="$(printf '%s\n' "$answer_names" | grep -n -x -F -- "$owner_name" | head -n 1 | cut -d: -f1)"
            [ -n "$position" ] && printf '%s\n' "$answer_names" | tail -n "+$((position + 1))" | grep -q -x -F -- "$name" \
              || { failure="its decidedBy is not its sender or a ship its chain lists after it"; return 1; }
          fi
          decided="{\"kind\":\"$(aeolus_json_string "$decided" kind)\",\"name\":\"$(json "$name")\"}"
          ;;
        *) failure="its decidedBy is not a person, an agent or an app"; return 1 ;;
      esac
      chain="$answer_chain"
      ;;
    *) failure="the owner's kind is not known"; return 1 ;;
  esac
  return 0
}

# Acknowledges the delivery <JSON> taken on the <push|pull> path; on the push
# path also ends it handled, so the session never sees it. Fails when the
# fleet did not take the ack.
take_delivery() {
  local id
  id="$(aeolus_json_string "$1" deliveryId)"
  "$(dirname "$0")/aeolus-fleet.sh" ack "$id" >/dev/null 2>&1 || return 1
  [ "$2" = push ] || return 0
  aeolus_store_mark "$id" handled
  aeolus_report_end "$(aeolus_identity_file)" "$id" handled
}

# Takes the delivery <JSON> <path> without relaying it: <why not counted>.
not_counted() {
  take_delivery "$1" "$2" || return 4
  aeolus_log "$(aeolus_identity_file)" approval "answer not counted: $3"
  return 0
}

# Relays the owner's answer <delivery> <path> to the passed question of the
# child question <child>, whose link read_link read (design 4.1 and 4.4).
relay_answer() {
  local delivery="$1" path="$2" child="$3" payload owner_id root name result failure='' decided='' chain='' passed_id=''
  payload="$(aeolus_json_string "$delivery" payload)"
  [ "$link_passed_message" != - ] && [ "$(aeolus_json_string "$delivery" inReplyTo)" = "$link_passed_message" ] \
    || { not_counted "$delivery" "$path" "it does not reply to the passed question"; return; }
  [ "$(aeolus_json_string "$delivery" senderShipId)" = "$link_owner" ] \
    || { not_counted "$delivery" "$path" "its sender is not the owner the request was passed to"; return; }
  whoami_now || return 4
  owner_id="$(aeolus_json_string "$whoami" ownerShipId)"
  root="$(aeolus_json_string "$whoami" ownerRoot)"
  name="$(aeolus_json_string "$whoami" name)"
  if [ "$owner_id" != "$link_owner" ]; then
    # The owner changed while the passed question was open: withdraw it, and
    # pass afresh to the owner whoami names now, or deny with no person at the root.
    withdraw_passed "$link_passed" "$link_owner" || return 4
    close_passed "$link_passed" "$child" || return 4
    if [ -z "$owner_id" ] || [ "$root" != person ]; then
      deny_not_asked "$child" "$name" || return 4
      end_request "$child"
    else
      ask_owner "$child" "$owner_id" "$name" '' || return 4
    fi
    not_counted "$delivery" "$path" "its sender is not the owner whoami names now"
    return
  fi
  if [ "$root" != person ]; then
    deny_not_asked "$child" "$name" || return 4
    take_delivery "$delivery" "$path" || return 4
    close_passed "$link_passed" "$child"
    end_request "$child"
    aeolus_log "$(aeolus_identity_file)" approval "answer not counted: no person at the root of this ship's owner chain"
    return 0
  fi
  if ! count_answer "$payload"; then
    not_counted "$delivery" "$path" "$failure"
    return
  fi
  result="{\"questionId\":\"${child}\""
  [ -z "$(aeolus_json_value "$payload" option)" ] || result="${result},\"option\":$(aeolus_json_value "$payload" option)"
  [ -z "$(aeolus_json_value "$payload" note)" ] || result="${result},\"note\":$(aeolus_json_value "$payload" note)"
  result="${result},\"approval\":{\"requestId\":\"${link_request}\",\"decidedBy\":${decided},\"chain\":${chain}}}"
  answer_child "$child" "$result" "approval-answer-${link_passed}" || return 4
  take_delivery "$delivery" "$path" || return 4
  close_passed "$link_passed" "$child"
  end_request "$child"
  return 0
}

# What the plugin does with a delivery <JSON> received on the <push|pull>
# path: keeps an approval request, relays an answer to a passed request or a
# withdrawal of one. Returns 0 when it took the delivery (the session sees
# none), 1 when the delivery is the session's, and 4 when a fleet call failed:
# the delivery is not acknowledged, so the fleet hands it over again.
relay() {
  local delivery="$1" path="$2" content_type payload question sender child
  content_type="$(aeolus_json_string "$delivery" contentType)"
  payload="$(aeolus_json_string "$delivery" payload)"
  sender="$(aeolus_json_string "$delivery" senderShipId)"
  question="$(aeolus_json_string "$payload" questionId)"
  case "$content_type" in
    "$QUESTION_CONTENT_TYPE")
      question="$(aeolus_json_string "$payload" id)"
      [ -n "$(aeolus_json_value "$payload" approval)" ] && is_uuid "$question" || return 1
      mkdir -p "$(approvals_dir)/received" || return 1
      [ -f "$(received_file "$question")" ] || printf '%s' "$delivery" > "$(received_file "$question")"
      return 1
      ;;
    "$WITHDRAWAL_CONTENT_TYPE")
      is_uuid "$question" || return 1
      if read_link "$question"; then
        [ "$sender" = "$link_child" ] || return 1
        model="$link_model"
        withdraw_passed "$link_passed" "$link_owner" || return 4
        take_delivery "$delivery" "$path" || return 4
        close_passed "$link_passed" "$question"
        end_request "$question"
        return 0
      fi
      # Withdrawn before it was passed: it can no longer be passed; the session sees the withdrawal.
      if [ "$(aeolus_json_string "$(cat "$(received_file "$question")" 2>/dev/null)" senderShipId)" = "$sender" ]; then
        rm -f "$(received_file "$question")"
      fi
      return 1
      ;;
    "$ANSWER_CONTENT_TYPE")
      is_uuid "$question" || return 1
      if [ -f "$(closed_file "$question")" ]; then
        # An answer to a passed question no longer open. Its request may wait
        # on a fresh pass the fleet did not take yet: ask again, same uuid and key.
        child="$(cat "$(closed_file "$question")")"
        if read_link "$child" && [ "$link_passed_message" = - ]; then
          model="$link_model"
          whoami_now || return 4
          ask_owner "$child" "$link_owner" "$(aeolus_json_string "$whoami" name)" "$link_passed" || return 4
        fi
        not_counted "$delivery" "$path" "the passed question is no longer open"
        return
      fi
      child="$(child_of_passed "$question")" || return 1
      read_link "$child" || return 1
      model="$link_model"
      relay_answer "$delivery" "$path" "$child"
      return
      ;;
  esac
  return 1
}

# Each element of the JSON array <JSON>, one per line.
json_elements() {
  printf '%s' "$1" | tr -d '\n' | LC_ALL=C awk '
    {
      text = $0; depth = 0; start = 0
      for (at = 1; at <= length(text); at++) {
        character = substr(text, at, 1)
        if (character == "\"") {
          for (at++; at <= length(text); at++) {
            if (substr(text, at, 1) == "\\") { at++; continue }
            if (substr(text, at, 1) == "\"") break
          }
          continue
        }
        if (character == "{" || character == "[") { if (depth++ == 1) start = at; continue }
        if (character == "}" || character == "]") { if (--depth == 1) print substr(text, start, at - start + 1); continue }
      }
    }'
}

# A receive answer <JSON> as the session gets it: each delivery relay took
# left out, and each delivery whose relay the fleet did not take too, as the
# fleet hands it over again.
receive_answer() {
  local deliveries delivery kept='' status
  deliveries="$(aeolus_json_value "$1" deliveries)"
  while IFS= read -r delivery; do
    [ -n "$delivery" ] || continue
    ( relay "$delivery" pull ) >/dev/null 2>&1
    status=$?
    [ "$status" -ne 1 ] || kept="${kept:+${kept},}${delivery}"
  done <<< "$(json_elements "$deliveries")"
  printf '%s\n' "${1/"$deliveries"/[${kept}]}"
}

command="${1:-}"
[ "$#" -gt 0 ] && shift
case "$command" in
  pass)
    questionId="${1:-}"
    is_uuid "$questionId" || usage "pass takes the approval request's uuid"
    shift
    read_model "$@"
    pass_up "$questionId"
    ;;
  intercept)
    aeolus_is_delivery_id "${1:-}" || usage "intercept takes a delivery id"
    relay "$(cat "$(aeolus_store_dir)/$1.json" 2>/dev/null)" push
    exit $?
    ;;
  receive-answer)
    receive_answer "$(cat)"
    ;;
  ask)
    read_question "$@"
    if [ "$selector_set" -eq 1 ]; then is_ship_selector "$selector_input" || usage "--selector takes a ship selector"; fi
    if [ -z "$selector" ]; then read_owner; selector="$owner"; fi
    # Keep the recipient and expose the uuid before sending: a lost response
    # must still let the permission tool withdraw what may have reached it.
    keep_asked "$id" "$selector"
    # An approval request's answer waits for the trierarch to count it.
    [ -z "$approval" ] || aeolus_approval_question_keep "$id"
    echo "aeolus: question ${id}"
    input="${question%\}},\"selector\":${selector},\"idempotencyKey\":\"question-${id}\"${model:+,\"model\":\"$(json "$model")\"}}"
    output="$(printf '%s' "$input" | "$(dirname "$0")/aeolus-fleet.sh" ask -)"
    status=$?
    printf '%s\n' "$output"
    [ "$status" -eq 0 ] || exit "$status"
    sent="$(aeolus_json_string "$output" messageId)"
    echo "aeolus: asked question ${id} (message ${sent}); its answer arrives as a reply to that message. Withdraw or replace the question by its uuid ${id}."
    ;;
  withdraw)
    questionId="${1:-}"
    is_uuid "$questionId" || usage "withdraw takes the question's uuid"
    shift
    read_model "$@"
    read_asked "$questionId"
    send_to "$asked" "$WITHDRAWAL_CONTENT_TYPE" "{\"questionId\":\"${questionId}\"}" "question-withdrawal-${questionId}"
    aeolus_approval_question_forget "$questionId"
    echo "aeolus: withdrew question ${questionId} (message ${sent})"
    ;;
  replace)
    questionId="${1:-}"
    is_uuid "$questionId" || usage "replace takes the question's uuid"
    shift
    read_question "$@"
    [ -z "$selector" ] || usage "--selector applies only to ask"
    [ -z "$given_id" ] && [ -z "$approval" ] || usage "--id and --approval apply only to ask"
    read_asked "$questionId"
    send_to "$asked" "$REPLACEMENT_CONTENT_TYPE" "{\"questionId\":\"${questionId}\",\"question\":${question}}" "question-replacement-${id}"
    keep_asked "$id" "$asked"
    echo "aeolus: replaced question ${questionId} with question ${id} (message ${sent}); its answer arrives as a reply to that message. Withdraw or replace the question by its uuid ${id}."
    ;;
  *)
    usage
    ;;
esac
