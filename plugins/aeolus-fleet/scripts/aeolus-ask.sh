#!/usr/bin/env bash
# Asks the ship's owner a question as the ship protocol says (decisions 0038,
# 0045), or withdraws or replaces one, so a session writes no JSON by hand.
# whoami names the owner's ship (argo when argo owns the ship; argo by name
# for a ship with no owner). A withdrawal or replacement goes to the ship the
# question asked, as the folder kept it, even after the owner changed; the
# owner whoami names for a question the folder did not ask. Sends through
# aeolus-fleet.sh, which adds the crew token, and prints what it prints.
#
#   aeolus-ask.sh ask <question> [--model <model>]
#   aeolus-ask.sh withdraw <questionId> [--model <model>]
#   aeolus-ask.sh replace <questionId> <question> [--model <model>]
#   aeolus-ask.sh pass <questionId> [--model <model>]
#
#   pass: an agent owner passes the approval request <questionId>, a question
#   it received, up to its own owner (approval path design, section 4.4): the
#   same request, its own name added to the chain, under a question uuid of
#   its own. The plugin keeps the link, and relays the owner's answer to the
#   child (aeolus_store_put runs `intercept` for each delivery it stores), or
#   the child's withdrawal to the owner.
#
#   <question>: --title <title> [--context <context>]
#               --option <label> <detail> (once per option, numbered from 1 in order)
#               --pick <option number> <why>
#
# A question gets a new uuid; the script says it, to withdraw or replace the
# question by. The answer arrives as a reply to the question's message.
#
# Exit codes: 2 when the input is not a question, else those of aeolus-fleet.sh.
set -uo pipefail
. "$(dirname "$0")/aeolus-lib.sh"

WITHDRAWAL_CONTENT_TYPE='application/vnd.aeolus.question-withdrawal+json'
REPLACEMENT_CONTENT_TYPE='application/vnd.aeolus.question-replacement+json'

usage() {
  [ -n "${1:-}" ] && echo "aeolus: $1" >&2
  echo "usage: aeolus-ask.sh ask [--selector <ship selector JSON>] --title <title> [--context <context>] --option <label> <detail>... --pick <option number> <why> [--model <model>]" >&2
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

# Reads the question's flags and --model; sets question, as JSON, and id.
read_question() {
  local keys=0 label detail
  while [ "$#" -gt 0 ]; do
    case "$1" in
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
  id="$(new_uuid)"
  local joined
  joined="$(IFS=,; printf '%s' "${options[*]}")"
  question="{\"id\":\"${id}\",\"title\":\"$(json "$title")\",\"context\":\"$(json "$context")\",\"options\":[${joined}],\"pick\":{\"option\":${pick},\"why\":\"$(json "$why")\"}}"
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

# The folder's approval requests received (one file per question uuid, the
# delivery as received) and the requests it passed up (one line each:
# <child question> <child message> <child ship> <request id> <passed question>
# <owner ship> <chain sent, as JSON> <model>).
approvals_dir() {
  local dir
  dir="$(aeolus_ships_dir)" || return 1
  printf '%s/%s.approvals' "$dir" "$(aeolus_key "$(aeolus_folder)")"
}

passes_file() {
  printf '%s/passes' "$(approvals_dir)"
}

# whoami as the fleet answers it now, in whoami; exits as aeolus-fleet.sh does.
read_whoami() {
  local status
  whoami="$("$(dirname "$0")/aeolus-fleet.sh" whoami)"
  status=$?
  [ "$status" -eq 0 ] || { printf '%s\n' "$whoami"; exit "$status"; }
}

# Sends the child ship <shipId> the answer to its question <child message>:
# <payload JSON> <child ship id> <child message> <key>.
answer_child() {
  local input output status
  input="{\"selector\":{\"kind\":\"ship\",\"shipId\":\"$2\"},\"contentType\":\"${ANSWER_CONTENT_TYPE}\",\"payload\":\"$(json "$1")\",\"inReplyTo\":\"$3\",\"idempotencyKey\":\"$4\"${model:+,\"model\":\"$(json "$model")\"}}"
  output="$(printf '%s' "$input" | "$(dirname "$0")/aeolus-fleet.sh" send -)"
  status=$?
  printf '%s\n' "$output"
  return "$status"
}

# Rebuilds the request's approval object with <chain JSON> as its chain.
approval_with_chain() {
  printf '{"requestId":%s,"ship":%s,"action":%s,"why":%s,"trigger":%s,"chain":%s}' \
    "$(aeolus_json_value "$1" requestId)" "$(aeolus_json_value "$1" ship)" "$(aeolus_json_value "$1" action)" \
    "$(aeolus_json_value "$1" why)" "$(aeolus_json_value "$1" trigger)" "$2"
}

# The approval request <child question uuid> that was received, as its payload.
received_request() {
  local file
  file="$(approvals_dir)/$1.json"
  [ -f "$file" ] || return 1
  aeolus_json_string "$(cat "$file")" payload
}

# Passes the received request <questionId> up (the pass command).
pass_up() {
  local file delivery payload approval chain own_chain owner_id root name
  file="$(approvals_dir)/$1.json"
  [ -f "$file" ] || usage "no approval request with the uuid $1 was received"
  delivery="$(cat "$file")"
  payload="$(aeolus_json_string "$delivery" payload)"
  approval="$(aeolus_json_value "$payload" approval)"
  read_whoami
  name="$(aeolus_json_string "$whoami" name)"
  owner_id="$(aeolus_json_string "$whoami" ownerShipId)"
  root="$(aeolus_json_string "$whoami" ownerRoot)"
  chain="$(aeolus_json_value "$approval" chain)"
  own_chain="${chain%]},\"$(json "$name")\"]"
  if [ -z "$owner_id" ] || [ "$root" != person ]; then
    answer_child "{\"questionId\":\"$1\",\"option\":3,\"note\":\"$(json "$NO_PERSON_NOTE")\",\"approval\":{\"requestId\":$(aeolus_json_value "$approval" requestId),\"decidedBy\":{\"kind\":\"agent\",\"name\":\"$(json "$name")\"},\"chain\":${chain}}}" \
      "$(aeolus_json_string "$delivery" senderShipId)" "$(aeolus_json_string "$delivery" messageId)" "approval-not-asked-$1" || exit 1
    echo "aeolus: no person at the root of this ship's owner chain: the child is answered, nobody is asked"
    return 0
  fi
  local passed_id context='' options pick
  passed_id="$(new_uuid)"
  [ -z "$(aeolus_json_value "$payload" context)" ] || context=",\"context\":$(aeolus_json_value "$payload" context)"
  options="$(aeolus_json_value "$payload" options)"
  pick="$(aeolus_json_value "$payload" pick)"
  mkdir -p "$(approvals_dir)" || exit 1
  printf '%s %s %s %s %s %s %s %s\n' "$1" "$(aeolus_json_string "$delivery" messageId)" "$(aeolus_json_string "$delivery" senderShipId)" \
    "$(aeolus_json_string "$approval" requestId)" "$passed_id" "$owner_id" "$own_chain" "${model:--}" >> "$(passes_file)" || exit 1
  echo "aeolus: question ${passed_id}"
  local input output status
  input="{\"id\":\"${passed_id}\",\"title\":$(aeolus_json_value "$payload" title)${context},\"options\":${options},\"pick\":${pick},\"approval\":$(approval_with_chain "$approval" "$own_chain"),\"selector\":{\"kind\":\"ship\",\"shipId\":\"${owner_id}\"},\"idempotencyKey\":\"question-${passed_id}\"${model:+,\"model\":\"$(json "$model")\"}}"
  output="$(printf '%s' "$input" | "$(dirname "$0")/aeolus-fleet.sh" ask -)"
  status=$?
  printf '%s\n' "$output"
  [ "$status" -eq 0 ] || exit "$status"
  keep_asked "$passed_id" "{\"kind\":\"ship\",\"shipId\":\"${owner_id}\"}"
  echo "aeolus: passed question $1 up as question ${passed_id}; its answer is relayed to the child, and the child's withdrawal to the owner."
}

# Acknowledges the delivery <id> and ends it handled, so the session never
# sees it. Fails when the fleet did not take the ack.
take_delivery() {
  "$(dirname "$0")/aeolus-fleet.sh" ack "$1" >/dev/null 2>&1 || return 1
  aeolus_store_mark "$1" handled
  aeolus_report_end "$(aeolus_identity_file)" "$1" handled
}

# Whether the answer <payload> to the passed request <link fields...> counts
# (design 4.1), and the decidedBy and chain to relay: sets decided and chain, or
# failure to the reason that it does not count.
count_answer() {
  local delivery="$1" payload="$2" owner_id="$3" request="$4" sent_chain="$5" kind owner_name root answer_approval answer_chain name
  [ "$(aeolus_json_string "$delivery" senderShipId)" = "$owner_id" ] || { failure="its sender is not the owner the request was passed to"; return 1; }
  read_whoami
  [ "$(aeolus_json_string "$whoami" ownerShipId)" = "$owner_id" ] || { failure="its sender is not the owner whoami names now"; return 1; }
  kind="$(aeolus_json_string "$whoami" ownerKind)"
  owner_name="$(aeolus_json_string "$whoami" ownerName)"
  root="$(aeolus_json_string "$whoami" ownerRoot)"
  answer_approval="$(aeolus_json_value "$payload" approval)"
  if [ -n "$answer_approval" ]; then
    [ "$(aeolus_json_string "$answer_approval" requestId)" = "$request" ] || { failure="its requestId is not the request's"; return 1; }
  fi
  if [ "$root" != person ]; then
    decided=none
    return 0
  fi
  case "$kind" in
    person) decided='{"kind":"person"}'; chain="$sent_chain" ;;
    agent|app)
      if [ -z "$answer_approval" ]; then
        decided="{\"kind\":\"${kind}\",\"name\":\"$(json "$owner_name")\"}"
        chain="$sent_chain"
      else
        answer_chain="$(aeolus_json_value "$answer_approval" chain)"
        case "$answer_chain" in "${sent_chain%]}"*) ;; *) failure="its chain does not start with the chain sent up"; return 1 ;; esac
        decided="$(aeolus_json_value "$answer_approval" decidedBy)"
        name="$(aeolus_json_string "$decided" name)"
        if [ "$(aeolus_json_string "$decided" kind)" != person ] && [ "$name" != "$owner_name" ]; then
          case "$answer_chain" in *"\"${name}\""*) ;; *) failure="its decidedBy is not consistent with its chain"; return 1 ;; esac
        fi
        chain="$answer_chain"
      fi
      ;;
    *) failure="the owner's kind is not known"; return 1 ;;
  esac
  return 0
}

# What the plugin does with the delivery <id> just stored: records an approval
# request, relays an answer to a passed request or a withdrawal of one. Exits 0
# when it took the delivery (the session sees none), else 1.
intercept() {
  local delivery content_type payload question line link_question
  delivery="$(cat "$(aeolus_store_dir)/$1.json" 2>/dev/null)" || return 1
  content_type="$(aeolus_json_string "$delivery" contentType)"
  payload="$(aeolus_json_string "$delivery" payload)"
  case "$content_type" in
    "$QUESTION_CONTENT_TYPE")
      [ -n "$(aeolus_json_value "$payload" approval)" ] || return 1
      mkdir -p "$(approvals_dir)" || return 1
      printf '%s' "$delivery" > "$(approvals_dir)/$(aeolus_json_string "$payload" id).json"
      return 1
      ;;
    "$ANSWER_CONTENT_TYPE")
      question="$(aeolus_json_string "$payload" questionId)"
      line="$(grep -m 1 " ${question} " "$(passes_file)" 2>/dev/null)" || return 1
      ;;
    "$WITHDRAWAL_CONTENT_TYPE")
      question="$(aeolus_json_string "$payload" questionId)"
      line="$(grep -m 1 "^${question} " "$(passes_file)" 2>/dev/null)" || return 1
      ;;
    *) return 1 ;;
  esac
  local child_message child_ship request passed owner_id sent_chain
  read -r link_question child_message child_ship request passed owner_id sent_chain model <<< "$line"
  [ "$model" != - ] || model=''
  if [ "$content_type" = "$WITHDRAWAL_CONTENT_TYPE" ]; then
    [ "$(aeolus_json_string "$delivery" senderShipId)" = "$child_ship" ] || return 1
    take_delivery "$1" || return 1
    send_to "{\"kind\":\"ship\",\"shipId\":\"${owner_id}\"}" "$WITHDRAWAL_CONTENT_TYPE" "{\"questionId\":\"${passed}\"}" "approval-withdrawal-${passed}" >/dev/null
    return 0
  fi
  [ "$question" = "$passed" ] || return 1
  take_delivery "$1" || return 1
  local failure='' decided='' chain=''
  if ! count_answer "$delivery" "$payload" "$owner_id" "$request" "$sent_chain"; then
    aeolus_log "$(aeolus_identity_file)" approval "answer not counted: ${failure}"
    return 0
  fi
  local result
  if [ "$decided" = none ]; then
    name="$(aeolus_json_string "$whoami" name)"
    result="{\"questionId\":\"${link_question}\",\"option\":3,\"note\":\"$(json "$NO_PERSON_NOTE")\",\"approval\":{\"requestId\":\"${request}\",\"decidedBy\":{\"kind\":\"agent\",\"name\":\"$(json "$name")\"},\"chain\":${sent_chain}}}"
  else
    result="{\"questionId\":\"${link_question}\""
    [ -z "$(aeolus_json_value "$payload" option)" ] || result="${result},\"option\":$(aeolus_json_value "$payload" option)"
    [ -z "$(aeolus_json_value "$payload" note)" ] || result="${result},\"note\":$(aeolus_json_value "$payload" note)"
    result="${result},\"approval\":{\"requestId\":\"${request}\",\"decidedBy\":${decided},\"chain\":${chain}}}"
  fi
  answer_child "$result" "$child_ship" "$child_message" "approval-answer-${passed}" >/dev/null
  return 0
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
    intercept "$1"
    exit $?
    ;;
  ask)
    read_question "$@"
    if [ "$selector_set" -eq 1 ]; then is_ship_selector "$selector_input" || usage "--selector takes a ship selector"; fi
    if [ -z "$selector" ]; then read_owner; selector="$owner"; fi
    # Keep the recipient and expose the uuid before sending: a lost response
    # must still let the permission tool withdraw what may have reached it.
    keep_asked "$id" "$selector"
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
    echo "aeolus: withdrew question ${questionId} (message ${sent})"
    ;;
  replace)
    questionId="${1:-}"
    is_uuid "$questionId" || usage "replace takes the question's uuid"
    shift
    read_question "$@"
    [ -z "$selector" ] || usage "--selector applies only to ask"
    read_asked "$questionId"
    send_to "$asked" "$REPLACEMENT_CONTENT_TYPE" "{\"questionId\":\"${questionId}\",\"question\":${question}}" "question-replacement-${id}"
    keep_asked "$id" "$asked"
    echo "aeolus: replaced question ${questionId} with question ${id} (message ${sent}); its answer arrives as a reply to that message. Withdraw or replace the question by its uuid ${id}."
    ;;
  *)
    usage
    ;;
esac
