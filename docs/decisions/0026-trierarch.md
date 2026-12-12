# 0026 Trierarch: a reconciling launcher on a machine

- The trierarch (`aeolus-trierarch`) crews ships on its machine. It is a plain process, not an AI, kept alive by the operating system. It crews its own ship of type `trierarch`, one per machine: a normal ship that receives messages such as pings, with `crew:run` (0029) beside sending and receiving, nothing more. The trierarch plugin commissions that ship and gives the operator its starting prompt and a setup line for `aeolus-trierarch init` (0030); a trierarch never registers or labels itself.
- A trierarch on a human's computer joins for their account: its ship is owned by the account's person ship, so disabling the account releases it and every lease it crewed (0055). A shared server's trierarch is argo's.
- It reconciles from the crew requests assigned to it, read from the fleet, each check-in returning the latest full state: a loop compares them with what runs, and starts, restarts or stops to match. It writes each request's status. It never picks, commissions or retires.
- A request is the desired state: a ship released elsewhere while its request stands is crewed again. A ship crewed by hand first counts as crewed, its status showing argo crewed it.
- A dying session is restarted on its own; when the restart budget is spent, it writes crashed and sends a report to the ship's owner (0045), argo as fallback. The operator's Restart writes the request again as an exact copy, and Edit with new settings: a new settings version, on which the trierarch stops the session and crews the ship again with that version, in its worktree, with a fresh restart budget.
- It reports what it can do (harnesses with their options as a JSON Schema, workspaces, caps, kept worktrees, orphans) in its report's details, with no entry per ship: each request carries its own status.
- It gets the starting prompt and registers itself, so a session never sees a secret. It keeps the crew token in its own state and writes the folder's identity, with no token, through the aeolus-fleet plugin.
- A session it crews holds no fleet credential. Its fleet calls go over a Unix socket of its ship's own to the trierarch, which adds the ship's crew token and forwards the call unchanged, then hands back the fleet's answer unchanged. It answers only a process of its ship's own session or of the trierarch, resolved from the connection's peer, or a call stating the socket token its ship's running session holds (0039). It checks only the path (the fleet's API, never `register` or `deregister`) and the size, and logs one line per call without the body. It queues nothing: while it is down a call gets no answer, as when the fleet is down. It never judges content; moderation, if ever wanted, is a server-side hook for every ship.
- It saves an entry as crewing before it registers. On resume, its own entry still crewing with the ship crewed means the register reply was lost: it releases the ship (`crew:run`) and crews it again.
- It owns wake and liveness for the sessions it starts. The plugin's in-session watcher is not used there.
- A removed request is released: it stops the session, ends the lease, removes the worktree whatever it holds, telling argo first what that discards (work no branch, tag or remote keeps), and confirms. A ship released elsewhere has its worktree removed the same way before it is crewed again. A ship crewed again starts from a fresh worktree: a released ship holds no state on the machine. Retire stays separate.
- Each harness is one adapter (Claude Code, Codex), so none bends the design.

Why: a machine is a launcher (kubelet): it runs sessions, reports status, holds no authority. Declared state lives in the fleet, not in a file on one machine, so controllers reconcile from state instead of reacting to messages, and no fleet is bound to one machine.

Rejected:
- An AI dispatcher;
- `fleet:manage`, or any scope crewing every ship, for a trierarch (it would crew any ship);
- a list of ships kept on the machine and edited by messages to its ship;
- a trierarch that commissions its own ships or picks its own work;
- keeping a released ship's worktree when it has changes: the next crew of the ship found the old crew's work in it.
