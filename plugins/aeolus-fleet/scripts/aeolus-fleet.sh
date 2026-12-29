#!/usr/bin/env bash
# The one door of a session's fleet calls, over the fleet's REST API. Register
# takes the crew line's secret and keeps the crew token in the folder's
# identity file; every later call reads it there and sends it as the bearer, so
# the token never reaches the model or its transcript. Prints what the fleet
# answers, as JSON, never the crew token.
#
#   aeolus-fleet.sh register [--wake-by trierarch] <fleetUrl> <shipId> <secret|-> <location> [<squadronId>]
#       location: DEVICE, CLOUD, SERVER or OTHER:<a few words>; the harness is
#       the one aeolus_stated_harness tells, none when it cannot (aeolus-fleet#1408).
#       With - the secret comes on stdin, so no command line holds it. With
#       --wake-by trierarch, a cloud session's crew line from a trierarch: the
#       trierarch wakes the session, a folder whose lease ended is crewed
#       again, and one that crews the ship already goes on as it is
#   aeolus-fleet.sh receive|send|ask|report|inbox|setStatement [<json input>|-]   - reads the input from stdin
#   aeolus-fleet.sh ack|pong <deliveryId>
#   aeolus-fleet.sh delivery <deliveryId>   - a delivery the crew acknowledged, read again whole (#342)
#   aeolus-fleet.sh putMedia <file> <contentType> [<name>] [<idempotencyKey>]
#       - puts a file in the fleet for a message to name; prints {"mediaId":...}
#   aeolus-fleet.sh media <messageId> <mediaId> <path>
#       - fetches a file a message names to a path that holds none; prints {"path","contentType","bytes"}
#   aeolus-fleet.sh openMeeting|openCall|ackMeetingUpTo|meeting|requestMic|withdrawMicRequest|releaseMic|giveMic|takeMic|setMicPattern
#     |addToMeeting|leaveMeeting|rejoinMeeting|revokeFromMeeting|transferMeeting|nameModerator|endMeeting
#       [<json input>|-]   - a meeting's calls (decision 0061), reading the input from stdin with -
#   aeolus-fleet.sh pushReceive|handed|turn <json input>   - the watcher's and the hooks' calls (#756), never the model's
#   aeolus-fleet.sh handled <deliveryId>, notHandled <deliveryId> [<reason>]
#       - the hooks' calls (#756), never the model's; the reason says why (#847)
#   aeolus-fleet.sh whoami|reportLog|discover|deregister
#   aeolus-fleet.sh protocol    the ship protocol, as the fleet states it
#
# While the fleet is busy (503 SERVICE_UNAVAILABLE: nothing was stored), the
# script makes the same call again by itself, with the same input, so a send
# keeps its idempotency key: after each wait in AEOLUS_BUSY_WAITS (seconds,
# 1 2 4 8 by default, as FLEET_BUSY_WAITS_MS in common), each drawn between
# half and all of it so sessions refused together do not call again together,
# then it says the refusal as any other. AEOLUS_BUSY_DRAW (0 to 1) fixes the draw.
#
# Exit codes:
#   0  done: the fleet's answer is printed
#   1  the fleet refused: its code and message are printed
#   2  this folder crews no ship, or the call is not one of these
#   3  LEASE_ENDED: the operator released the ship; the plugin forgot it when the
#      identity file still held the crew token the call used
#   4  register: this folder already crews a ship
#   6  no answer from the fleet
set -uo pipefail
. "$(dirname "$0")/aeolus-lib.sh"

# The longest a REST call may take; wakeups use a separate persistent stream.
# A hook that acknowledges a hand-over bounds it shorter (AEOLUS_CALL_MAX_SECONDS).
MAX_SECONDS="${AEOLUS_CALL_MAX_SECONDS:-60}"

# The waits before each next call while the fleet answers busy: bounded, longer each time.
BUSY_WAITS="${AEOLUS_BUSY_WAITS:-1 2 4 8}"

usage() {
  echo "usage: aeolus-fleet.sh register|receive|ack|pong|send|putMedia|media|report|inbox|setStatement|whoami|reportLog|discover|deregister|protocol|pushReceive|handed|handled|notHandled|turn|openMeeting|meeting|requestMic|withdrawMicRequest|releaseMic|giveMic|takeMic|setMicPattern|addToMeeting|leaveMeeting|rejoinMeeting|revokeFromMeeting|transferMeeting|nameModerator|endMeeting|openCall|ackMeetingUpTo ..." >&2
  exit 2
}

# One call to the fleet: <method> <path> <crew token or empty> <body or empty>,
# made again after each of BUSY_WAITS while the fleet answers busy. Sets status
# and body; exits 6 when the fleet does not answer.
call_fleet() {
  local wait
  call_fleet_once "$@"
  for wait in $BUSY_WAITS; do
    fleet_busy || return 0
    sleep "$(busy_wait "$wait")"
    call_fleet_once "$@"
  done
}

# A busy wait drawn between half and all of it: <wait in seconds>.
busy_wait() {
  local draw="${AEOLUS_BUSY_DRAW:-$((RANDOM % 1001))e-3}"
  awk -v wait="$1" -v draw="$draw" 'BEGIN { printf "%.3f", wait / 2 + wait / 2 * draw }'
}

fleet_busy() {
  [ "$status" = 503 ] && [ "$(aeolus_json_string "$body" code)" = SERVICE_UNAVAILABLE ]
}

# A folder a trierarch crews calls over its ship's socket (decision 0026),
# with no bearer: the trierarch adds the crew token and hands back the fleet's
# answer unchanged. A session in a container states its socket token
# (AEOLUS_SOCKET_TOKEN), as one in a VM resolves to no process the trierarch
# sees (#729). Any other calls the fleet with its own crew token.
#
# A put or a fetch sets more of the call: curl_args, more arguments for curl
# (a put's body and headers); answer_file, where curl writes the fleet's
# answer (a fetched file), read back as the body when it is a refusal; and
# write_out, what curl prints before the status (a fetch's content type).
call_fleet_once() {
  local method="$1" path="$2" token="$3" input="$4" answer transfer_status
  local args=(-sS --max-time "$MAX_SECONDS" -w "${write_out:-}"'\n%{http_code}' -X "$method")
  [ -z "${answer_file:-}" ] || args+=(-o "$answer_file")
  args+=(${curl_args[@]+"${curl_args[@]}"})
  if [ -n "${socket:-}" ]; then
    args+=(--unix-socket "$socket" "http://trierarch${path}")
  else
    args+=("${fleet_url}${path}")
  fi
  [ -n "$input" ] && args+=(-H 'content-type: application/json')
  answer="$({ if [ -n "${socket:-}" ]; then aeolus_socket_token_config "${AEOLUS_SOCKET_TOKEN:-}"; else aeolus_bearer_config "$token"; fi; aeolus_body_config "$input"; } | curl -K - "${args[@]}" 2>/dev/null)"
  transfer_status=$?
  status="$(printf '%s' "$answer" | tail -n 1)"
  body="$(printf '%s' "$answer" | sed '$d')"
  if [ -n "${answer_file:-}" ] && [ "$status" != 200 ]; then
    body="$(cat "$answer_file" 2>/dev/null)"
  fi
  # A status or even a whole JSON value may precede a broken transfer. Never
  # accept it or retry it as a busy refusal: the call may already be stored.
  if [ "$transfer_status" -ne 0 ] || [ -z "$status" ] || [ "$status" = 000 ]; then
    if [ -n "${socket:-}" ]; then
      echo "aeolus: no answer from the trierarch at ${socket}"
    else
      echo "aeolus: no answer from ${fleet_url}"
    fi
    exit 6
  fi
}

# LEASE_ENDED, or UNKNOWN_CREW_TOKEN: a crew token the fleet never knew, as after
# a restore of the fleet, which holds no lease for it just the same.
lease_ended() {
  [ "$status" = 401 ] && is_lease_ended_code "$(aeolus_json_string "$body" code)"
}

is_lease_ended_code() {
  [ "$1" = LEASE_ENDED ] || [ "$1" = UNKNOWN_CREW_TOKEN ]
}

# A refusal, as the fleet states it: LEASE_ENDED exits 3, any other 1.
# LEASE_ENDED for the crew token the identity file still holds forgets the
# ship; for another token it says nothing about the folder's crew now.
refused() {
  local call="$1" token="${2:-}" code
  code="$(aeolus_json_string "$body" code)"
  if is_lease_ended_code "$code"; then
    if [ -n "$token" ] && [ "$(aeolus_identity_token "$identity")" = "$token" ]; then
      "$(dirname "$0")/aeolus-identity.sh" delete >/dev/null
      echo "aeolus: LEASE_ENDED: the operator released the ship; this session no longer crews it, and the plugin forgot it"
    else
      echo "aeolus: LEASE_ENDED: the operator released the ship; this session no longer crews it"
    fi
    exit 3
  fi
  echo "aeolus: the fleet refused ${call}: ${code:-HTTP ${status}}: $(aeolus_json_string "$body" message)"
  exit 1
}

# JSON string contents undone: \n, \t, \", \/ and \\ (the protocol holds no other escapes).
json_unescape() {
  awk '{
    out = ""
    for (i = 1; i <= length($0); i++) {
      c = substr($0, i, 1)
      if (c == "\\" && i < length($0)) {
        i++
        c = substr($0, i, 1)
        if (c == "n") c = "\n"
        else if (c == "t") c = "\t"
      }
      out = out c
    }
    printf "%s", out
  }'
}

# Text as a header value takes it: each byte but the unreserved ones as %XX, so UTF-8 too.
percent_encode() {
  local LC_ALL=C text="$1" out="" char code i
  for ((i = 0; i < ${#text}; i++)); do
    char="${text:i:1}"
    case "$char" in
      [A-Za-z0-9._~-]) out+="$char" ;;
      # macOS bash 3.2 gives a byte of 0x80 or over as a negative number (a
      # signed char): kept to one byte, it encodes the same as on bash 5.
      *) code="$(printf '%d' "'$char")"; out+="$(printf '%%%02X' "$((code & 0xFF))")" ;;
    esac
  done
  printf '%s' "$out"
}

# A put's arguments: <file> <content type> [<name>] [<idempotency key>]. The
# file goes as the body, its length as stated. Without a key, a random one: the
# fleet keeps the key, so one made from the file would let a copy of the
# database confirm a guessed sealed file (media design R5). A put made again
# by this call while the fleet is busy keeps it; to put again on purpose and
# store once, give the key.
put_media() {
  { [ "$#" -ge 2 ] && [ "$#" -le 4 ]; } || usage
  local file="$1" content_type="$2" name="${3:-}" key="${4:-}"
  case "${content_type}${key}" in
    *[[:cntrl:]]*) echo "aeolus: a content type or key holds no control characters" >&2; exit 2 ;;
  esac
  [ -n "$content_type" ] || usage
  if [ ! -f "$file" ] || [ ! -r "$file" ]; then
    echo "aeolus: no file to read at ${file}" >&2
    exit 2
  fi
  [ -n "$key" ] || key="media-$(od -An -N16 -tx1 /dev/urandom | tr -d ' \n')"
  curl_args=(-H "content-type: ${content_type}" -H "idempotency-key: ${key}" --data-binary "@${file}")
  [ -z "$name" ] || curl_args+=(-H "aeolus-media-name: $(percent_encode "$name")")
}

# A fetch's arguments: <message id> <media id> <path>. The answer goes to a
# file beside the path, moved there only once it is whole; a refusal leaves none.
fetch_media() {
  [ "$#" -eq 3 ] || usage
  media_path="$3"
  if [ -e "$media_path" ] || [ -L "$media_path" ]; then
    echo "aeolus: ${media_path} holds a file already; fetch into another path" >&2
    exit 2
  fi
  if [ ! -d "$(dirname "$media_path")" ]; then
    echo "aeolus: no folder for ${media_path}" >&2
    exit 2
  fi
  answer_file="$(mktemp "$(dirname "$media_path")/.aeolus-media.XXXXXX")" || exit 2
  trap 'rm -f "$answer_file"' EXIT
  write_out='%{content_type}'
  input="{\"messageId\":\"$(aeolus_json_escape "$1")\",\"mediaId\":\"$(aeolus_json_escape "$2")\"}"
}

# Forgets the ship of a folder whose lease ended, as after its trierarch asked
# a new crew for a lost one. Exits 6 when the fleet does not say whether the
# lease holds, so a crew is never given up for a fleet that is away.
forget_ended_lease() {
  local answer
  aeolus_identity_read "$identity" >/dev/null || return 0
  answer="$("${BASH_SOURCE[0]}" whoami)"
  case $? in
    0|3) ;;
    *) echo "$answer"; exit 6 ;;
  esac
}

register() {
  local wake_by=''
  if [ "${1:-}" = --wake-by ]; then
    [ "${2:-}" = trierarch ] || usage
    wake_by=trierarch
    shift 2
  fi
  [ "$#" -eq 4 ] || [ "$#" -eq 5 ] || usage
  local ship_id="$2" secret="$3" location squadron="${5:-}" token name crewed stated harness=
  [ "$secret" != - ] || IFS= read -r secret || true
  fleet_url="${1%/}"
  case "$4" in
    DEVICE|CLOUD|SERVER) location="{\"kind\":\"$4\"}" ;;
    OTHER:?*) location="{\"kind\":\"OTHER\",\"description\":\"$(aeolus_json_escape "${4#OTHER:}")\"}" ;;
    *) echo "aeolus: the location is DEVICE, CLOUD, SERVER or OTHER:<a few words>" >&2; exit 2 ;;
  esac
  # The fleet is told the harness only when the plugin can tell it: an unknown one stays unknown (aeolus-fleet#1408).
  stated="$(aeolus_stated_harness)"
  [ -z "$stated" ] || harness=",\"harness\":\"$(aeolus_json_escape "$stated")\""
  # Every later call of the session finds the identity in this harness's crews folder.
  AEOLUS_HARNESS="$(aeolus_register_harness)"
  export AEOLUS_HARNESS
  identity="$(aeolus_identity_file)" || exit 2
  [ -z "$wake_by" ] || forget_ended_lease
  if crewed="$(aeolus_identity_read "$identity")"; then
    if [ -n "$wake_by" ] && [ "$(aeolus_identity_field "$crewed" shipId)" = "$ship_id" ]; then
      echo "aeolus: this folder already crews $(aeolus_identity_field "$crewed" shipName) (${ship_id}): go on, there is nothing to register"
      return 0
    fi
    echo "aeolus: this folder already crews $(aeolus_identity_field "$crewed" shipName) ($(aeolus_identity_field "$crewed" shipId)); one folder crews one ship, and deregistering frees it"
    exit 4
  fi
  call_fleet POST /api/v1/ship/register "" "{\"shipId\":\"$(aeolus_json_escape "$ship_id")\",\"secret\":\"$(aeolus_json_escape "$secret")\",\"location\":${location}${harness}}"
  [ "$status" = 200 ] || refused register
  token="$(aeolus_json_string "$body" crewToken)"
  [ -n "$token" ] || { echo "aeolus: the fleet answered register without a crew token"; exit 1; }
  # The lease is claimed now: keep the token whatever whoami answers, named by the ship id if need be.
  name="$ship_id"
  call_fleet GET /api/v1/ship/whoami "$token" ""
  [ "$status" = 200 ] && name="$(aeolus_json_string "$body" name)"
  [ -n "$name" ] || name="$ship_id"
  # printf is a builtin: the token reaches the identity script on stdin, on no command line (#822).
  printf '%s\n' "$token" | "$(dirname "$0")/aeolus-identity.sh" write ${wake_by:+--wake-by "$wake_by"} "$fleet_url" "$ship_id" "$name" ${squadron:+"$squadron"} >/dev/null || exit 1
  # A session registers inside a turn: no prompt that reaches it before that turn ends starts one.
  if [ -n "$wake_by" ]; then
    aeolus_mark_turn busy
    aeolus_mark_called
  fi
  # The trierarch reads the session's id in the ship's report, to wake it.
  if [ -n "$(aeolus_cloud_session_details "$(aeolus_identity_read "$identity")")" ]; then
    : > "$(aeolus_session_unreported_file)"
    aeolus_report_cloud_session
  fi
  echo "aeolus: this folder now crews ${name} (${ship_id})"
}

identity="$(aeolus_identity_file)" || exit 2
command="${1:-}"
[ -n "$command" ] || usage

if [ "$command" = register ]; then
  shift
  register "$@"
  exit 0
fi

if ! identity_text="$(aeolus_identity_read "$identity")"; then
  echo "aeolus: this folder crews no ship; crew one with its crew line first"
  exit 2
fi
fleet_url="$(aeolus_identity_field "$identity_text" fleetUrl)"
socket="$(aeolus_identity_field "$identity_text" socket)"

if [ "$command" = protocol ]; then
  call_fleet GET /api/v1/openapi.json "" ""
  [ "$status" = 200 ] || refused protocol
  printf '%s' "$body" | tr -d '\n' \
    | sed -E -n 's/^.*"info"[[:space:]]*:[[:space:]]*\{"title":"([^"\\]|\\.)*","version":"([^"\\]|\\.)*","description":"(([^"\\]|\\.)*)".*$/\3/p' \
    | json_unescape
  echo
  exit 0
fi

case "$command" in
  receive|send|ask|report|inbox|setStatement|pushReceive|handed|turn \
    | openMeeting|openCall|ackMeetingUpTo|meeting|requestMic|withdrawMicRequest|releaseMic|giveMic|takeMic|setMicPattern \
    | addToMeeting|leaveMeeting|rejoinMeeting|revokeFromMeeting|transferMeeting|nameModerator|endMeeting)
    input="${2:-}"
    [ -n "$input" ] || input='{}'
    [ "$input" = - ] && input="$(cat)"
    method=POST
    ;;
  ack|pong|handled|delivery)
    [ "$#" -eq 2 ] || usage
    input="{\"deliveryId\":\"$(aeolus_json_escape "$2")\"}"
    method=POST
    ;;
  notHandled)
    [ "$#" -eq 2 ] || [ "$#" -eq 3 ] || usage
    input="{\"deliveryId\":\"$(aeolus_json_escape "$2")\"${3:+,\"reason\":\"$(aeolus_json_escape "$3")\"}}"
    method=POST
    ;;
  putMedia)
    shift
    put_media "$@"
    input=""
    method=POST
    ;;
  media)
    shift
    fetch_media "$@"
    method=POST
    ;;
  whoami|reportLog|discover)
    input=""
    method=GET
    ;;
  deregister)
    input=""
    method=POST
    ;;
  *)
    usage
    ;;
esac

# A send, an ask, an open and an add state the model a hook recorded, when one did (an
# open's and an add's notices state it): it is added last, so it wins over a
# model the input states (the last of two keys counts).
model_file="$(aeolus_model_file)"
if { [ "$command" = send ] || [ "$command" = ask ] || [ "$command" = openMeeting ] || [ "$command" = openCall ] || [ "$command" = addToMeeting ] || { [ "$command" = requestMic ] && printf '%s' "$input" | grep -Eq '"payload"[[:space:]]*:'; }; } && model="$(head -n 1 "$model_file" 2>/dev/null)"; then
  input="$(aeolus_json_with "$input" "\"model\":\"$(aeolus_json_escape "$model")\"")"
fi

# Every report of a cloud ship names its session, so one that sets the details
# whole, or clears them, does not lose it.
session_details=''
if [ "$command" = report ] && session_details="$(aeolus_cloud_session_details "$identity_text")" && [ -n "$session_details" ]; then
  input="$(aeolus_report_with "$input" "$session_details")"
fi

token="$(aeolus_identity_field "$identity_text" crewToken)"
call_fleet "$method" "/api/v1/ship/${command}" "$token" "$input"
# Crewed again during the call: the file holds a new crew token, so the call
# is made once more with it.
current="$(aeolus_identity_token "$identity")"
if lease_ended && [ -n "$current" ] && [ "$current" != "$token" ]; then
  token="$current"
  fleet_url="$(aeolus_identity_get "$identity" fleetUrl)"
  call_fleet "$method" "/api/v1/ship/${command}" "$token" "$input"
fi
[ "$status" = 200 ] || refused "$command" "$token"
! aeolus_is_cloud_ship "$identity_text" || aeolus_mark_called
# A fetched file is whole: it goes to its path, and the call says where.
if [ "$command" = media ]; then
  mv "$answer_file" "$media_path" || exit 2
  printf '{"path":"%s","contentType":"%s","bytes":%s}\n' "$(aeolus_json_escape "$media_path")" "$(aeolus_json_escape "$body")" "$(wc -c <"$media_path" | tr -d ' ')"
  exit 0
fi
[ -z "$session_details" ] || rm -f "$(aeolus_session_unreported_file)"
# A ping the watcher handed over is handled once pong answered it.
[ "$command" != pong ] || aeolus_store_ponged "$2"
# What receive answers goes through the approval path as the push receive's
# store does (aeolus-ask.sh): requests kept, answers and withdrawals relayed.
if [ "$command" = receive ]; then
  case "$body" in
    *application/vnd.aeolus.question+json*|*application/vnd.aeolus.answer+json*|*application/vnd.aeolus.question-withdrawal+json*)
      body="$(printf '%s' "$body" | "$(dirname "${BASH_SOURCE[0]}")/aeolus-ask.sh" receive-answer)"
      ;;
  esac
fi
printf '%s\n' "$body"
