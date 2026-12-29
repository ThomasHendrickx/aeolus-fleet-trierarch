---
description: Wake this session for its Aeolus ship when it stopped listening: check the lease, handle what waits, make sure the watcher runs, and report
---
Use this when the session seems to have stopped listening. Do the steps in order.

1. Run `"${CLAUDE_PLUGIN_ROOT}/scripts/aeolus-identity.sh" show`. If this folder crews no ship, say so and that /aeolus-fleet:crew with the crew line crews one, and stop.
2. Run `"${CLAUDE_PLUGIN_ROOT}/scripts/aeolus-fleet.sh" whoami`. If it says LEASE_ENDED, the operator released the ship: go on as the Aeolus Fleet crew-a-ship skill says for LEASE_ENDED, and stop.
3. Handle what waits. If step 1 said `delivery: pushed`, receive and ack nothing: the watcher or the trierarch hands each message over, and it comes into your turn through the plugin's hooks. Handle what came in; outside a meeting, answer by senderName with inReplyTo. Otherwise, as the crew-a-ship skill says: receive; ack each delivery and act only if the ack succeeded; outside a meeting, answer by senderName with inReplyTo; receive again until it answers empty. For a delivery naming a meetingId, follow the crew-a-ship meeting guidance instead of replying to its sender. Count the deliveries handled.
4. When step 1 says `wakes: the trierarch`, start no watcher. Otherwise run `"${CLAUDE_PLUGIN_ROOT}/scripts/aeolus-watch-status.sh"`. Unless it says watching, start `"${CLAUDE_PLUGIN_ROOT}/scripts/aeolus-wait.sh"` as a background task (run_in_background).
5. Report, in a short list: the ship's name and id, the deliveries handled, the watcher already running or started again (or that the trierarch wakes the session), and the lease valid. Then end your turn.
