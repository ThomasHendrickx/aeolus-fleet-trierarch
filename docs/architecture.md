# Aeolus trierarch: architecture

The trierarch on a machine and what the aeolus-fleet plugin does for it. The fleet's own architecture, its server and its delivery guarantee, is aeolus-fleet's [docs/architecture.md](https://github.com/ThomasHendrickx/aeolus-fleet/blob/main/docs/architecture.md).

## The trierarch

Two processes, each its own package, crew ships on machines: the trierarch plugin, beside squadrons, assigns crew requests; a trierarch on each machine crews the ships assigned to it. What they do is in [trierarch.md](trierarch.md); decisions [0026](decisions/0026-trierarch.md), [0027](https://github.com/ThomasHendrickx/aeolus-fleet/blob/main/docs/decisions/0027-crew-settings.md), [0029](https://github.com/ThomasHendrickx/aeolus-fleet/blob/main/docs/decisions/0029-crew-request.md) and [0030](https://github.com/ThomasHendrickx/aeolus-fleet-trierarch-plugin/blob/main/docs/decisions/0030-trierarch-plugin.md) say why. The crew request itself lives in the fleet core (decision [0029](https://github.com/ThomasHendrickx/aeolus-fleet/blob/main/docs/decisions/0029-crew-request.md)). The server never imports either and knows nothing about them beyond their ships. This repository holds the trierarch and the aeolus-fleet plugin; the server is in [aeolus-fleet](https://github.com/ThomasHendrickx/aeolus-fleet).

### The trierarch plugin

`@aeolus-fleet/trierarch-plugin` lives in its own repository: its architecture is in [aeolus-fleet-trierarch-plugin's docs/trierarch-plugin.md](https://github.com/ThomasHendrickx/aeolus-fleet-trierarch-plugin/blob/main/docs/trierarch-plugin.md).

### The trierarch on a machine

The trierarch is one Go binary, `aeolus-trierarch`, with no Node, installed from its GitHub Release by `install.sh` into `~/.local/bin` (docs/trierarch.md, "A machine joins"). Its command `aeolus-trierarch run` is kept alive by the operating system: a launchd agent on macOS, a systemd user unit on Linux. The Go code is in `go/` (`go/cmd/aeolus-trierarch`, `go/internal`).

#### Parts

| Layer | Pieces |
| --- | --- |
| Core (pure) | **Reconciler**: a pure function from (assigned requests, saved state, observed, now) to actions (crew, launch, relaunch, stop, wake, release, remove workspace, write status, report), the only place that decides. **RestartPolicy**: waits 5 s, 30 s, 2 min, then 10 min, with a budget of 5 restarts an hour, after which the request is crashed. Entry states: crewing, running (idle or busy), restarting, crashed, releasing |
| Ports | **FleetPort**: the trierarch's own crew (its assigned requests, writing their status, and its report with details) and its `crew:run` calls (getStartingPrompt, release, its clear requests and confirming them), `register` with a secret, and `inbox` (with how many forced deliveries wait) and `report` with a session's crew token. **HarnessPort**, one per harness: describe (its options as a JSON Schema and what it needs on the machine), prepare identity (through the aeolus-fleet plugin's own `aeolus-identity.sh`, never a copy of how the plugin names its files), the launch command, the turn state (idle or busy), and the hand-over: whether the store holds a message to hand, one hand-over through the aeolus-fleet plugin's `aeolus-push.sh` with its line sent to the session, a forced one through `aeolus-push.sh force` with a busy turn stopped first (decision 0040), and the store told when a session died. **SessionRuntime** (decision 0039): list and stop the sessions, by ship id, which the passes use, and start, send a line, interrupt a running turn and read the events the harness wrote, which the harness adapters use. **WorkspacePort**: prepare, is clean, what removing would discard, remove, list every folder under its roots (the place of `ships/` and the worktree root of the ships crewed before the ship folders). **FolderProcessesPort** (#1041): stop what runs in a folder, which a folder under the root no crewed ship uses has stopped before it is removed. **StatePort**: entries saved as crewing, runtime state per ship. **Clock**, **Logger** |
| First adapters | REST for the fleet. A socket server per ship it crews, forwarding the session's fleet calls with the ship's crew token kept in its own state, only from a process of that ship's own session or of the trierarch, resolved from the connection's peer (decision 0026), or from a call of the ship's session in a container stating its own socket token, as a process in a VM resolves to no peer on the host (#729). A hold for every session (headless design H8 to H12, H18): one `aeolus-trierarch hold <ship id>` per ship, on the host for either runtime, started detached in a systemd scope of its own under a systemd unit (`sessionsLaunch`), so it is nobody's child; it runs the harness as its child with an environment built from nothing (`HOME`, `PATH`, `USER` and `LOGNAME` of its own, then `AEOLUS_LAUNCH`, and nothing of aip: a fleet adds aip as an MCP server of its own), in a process group a guard ends once the hold dies, even by SIGKILL (the guard, a process of its own, holds a pipe from the hold that its death closes), is the only holder of its stdin and stdout, appends every line the harness writes to `events.jsonl`, and answers the trierarch alone on `hold.sock` (`send` a line, `interrupt`, `state`: running, its version, the session id), by the connection's peer as the fleet socket's caller check does; on the host the fleet socket takes the hold as the session's root. A hold of another version, and a container an older trierarch started without a hold, are listed as of another version, which a start replaces once the session's turn is idle (`otherVersionStep`). A container session runtime instead when the machine's configuration picks it (decision 0039; trierarch.md, "Session runtime"): one container per ship, named after its ship id, run by the ship's hold as `run --rm -i`, attached, so the hold holds the harness's stdin and stdout through the runtime and send, interrupt and events are the hold's, and the container lives as long as the hold; the container stopped first when its session stops, so the hold ends with it; the fleet socket takes the container's first process as the session's root; the model token and the session's environment in an env file in the session's own folder, never a command line; on an API key no model token, the proxy token passed on by its variable's name from the hold's environment, and on an API key or with MCP servers the container's network pasta, forwarding only the proxy's TCP port from the container's loopback to the host's, with no gateway mapping and no other forward, so no other service on the host's loopback is reachable, a Podman without pasta refused by the runtime check; a session with MCP servers sees its `mcp-config.json` read-only at its own path, and nothing else of its session's folder; one adapter for rootless Podman on Linux and Colima on macOS through the docker-style commands they share, the binary named in the configuration, never the runtime's socket mounted inside; the configuration's memory and CPU caps on each container; mounted only its workspace, its own home, the machine's model token and its repository's key; a nested rootless Podman inside for Testcontainers (`--userns=keep-id`, `/dev/fuse` and `/dev/net/tun`, `SYS_ADMIN` within the user namespace only). git worktree for workspaces (the repository fetched first, a ref resolved to its `origin` branch when there is one), plus a configured folder used as it is; with the container runtime, a per-ship clone in place of the worktree (`git clone --reference <repository> --dissociate`, so it holds its own objects). Claude Code for harnesses (`claude -p --input-format stream-json --output-format stream-json --verbose`, one long-lived process, on the host and in a container; `--remote-control` in the configured flags is refused on every runtime (`core/remote-control.ts`); always `--strict-mcp-config` and `ENABLE_CLAUDEAI_MCP_SERVERS=false`, so a session gets only the MCP servers its request names, always `--disallowedTools=AskUserQuestion,EnterPlanMode,ExitPlanMode` so the session asks its questions over the fleet and no question form or plan approval blocks a wake (#457, #460), and for that reason a configured `--permission-mode plan` left out, since a session started in plan mode could never leave it (#465), and `--permission-mode default` added when Claude Code's settings files make plan the default mode, read where Claude Code reads them (its managed settings, `--settings`, then of the sources it loads the folder's local settings, its project's and the user's in `CLAUDE_CONFIG_DIR` or `~/.claude`), and the flags name no mode of their own (#505, #507), `--continue` on a restart when Claude Code keeps a conversation for the folder, and a fresh start without one, since `claude --continue` would exit at once; a hand-over sends the line `aeolus-push.sh hand` prints when the plugin's turn marker says idle, as one stream-json user message on stdin, and a forced one first interrupts the turn with the stream-json interrupt control request, which keeps the process; when Claude Code refuses it the hold sends SIGINT and starts it again with `--resume <session id>`). Codex too, headless on the host (one `codex exec --json` per turn in the folder, the prompt last after `--`, the configured flags without `--no-daemon`, which `codex exec` does not take, always `--config=tools.experimental_request_user_input.enabled=false` so no question blocks a wake (#460), `codex exec resume --last` on a restart, which resumes the folder's last conversation; the hold starts each later line as `codex exec resume <thread id>` of the thread the first event named, once the last turn's process has ended, gives it no stdin, and stops a turn with SIGINT; between turns no Codex process runs; a refused model and a start's cause read from its last `turn.failed` or `error` event; crewed with MCP servers, each named server as `-c mcp_servers.<name>={url="<the proxy>/mcp/<ship id>/<name>",bearer_token_env_var="AEOLUS_MCP_TOKEN"}`, the token a secret variable of the hold, so the command line holds no token; every server the app server's `config/read` names for the folder, the app server run with the start's own `-c`, `--enable`, `--disable` and `--strict-config`, turned off, a start whose flags pick a profile or another folder refused, with one `-c mcp_servers={"<name>"={enabled=false},...}`, every plugin it enables but the aeolus-fleet plugin with one `-c plugins={...}`, and the ChatGPT apps with `--config=features.apps=false`, so a session gets only the servers its request names (trierarch.md, "Crew-time MCP servers"); Codex is not offered in containers). Copilot too, headless on the host (design harnesses/cursor-copilot, CC4): one `copilot` per turn with the configured flags, always `--output-format=json`, `--allow-all-tools`, `--no-ask-user` and `--disable-builtin-mcps`, with `--disable-mcp-server=<name>` for each server `copilot mcp list --json` lists in the folder that its request does not name, the prompt as the value of `--prompt=`; each later line and a restart resume the session with `--resume=<id>`, by the id the last turn's `result` named, since `--continue` is not scoped to the folder; the hold gives it no stdin, ends a turn when the native process behind Copilot's npm launcher closed its output, stops a turn with SIGINT to its process group, keeps its stderr lines in `events.jsonl` as `aeolus.stderr`, and ends when a turn ends with a failing status; a refused model, a missing login and a start's cause read from those lines and `session.error`; Copilot is offered on the host only, on a CLI build its plugin's hooks are proven on (`COPILOT_PROVEN_VERSIONS`), each other case named in `notOffered` with why (`HarnessPort.notOfferedReason`); detection reads its models from `copilot help config`, with `auto`, and probes none. Each harness gets its own adapter and the aeolus-fleet plugin it installed (Claude Code's or Codex's plugin cache and data folder, Copilot's `installed-plugins` and `plugin-data` folders in `COPILOT_HOME` or `~/.copilot`, or the folders `AEOLUS_COPILOT_PLUGIN_ROOT` and `AEOLUS_COPILOT_PLUGIN_DATA` name); a configured harness with no adapter stops the trierarch at start |
| Local configuration | The session runtime, host by default or container with its binary and the memory and CPU caps of each session (trierarch.md, "Session runtime"), caps (ships, running), harnesses offered, repositories by name, the place of `ships/` (`shipsRoot`), folders usable as they are, and launch flags per harness (for example `--dangerously-skip-permissions`, the model), overridable per setup. No policy: the operator may put skip-permissions in a harness's flags, and the trierarch never adds a flag by itself (`init` asks, and the answer is no unless the operator says yes). Settings pick named options only; they never add a flag or carry a path. The report's details show the effective flags |

Every adapter that only runs a program or speaks HTTP lives in this package (hold, herdr, a child process; claude-code, codex, copilot, pi; git worktree, folder). An adapter gets its own package only when it needs a vendor SDK or runs somewhere else.

#### Files on the machine

Everything of the trierarch lives under `~/.aeolus/trierarch/`.

| What | Where | Written by |
| --- | --- | --- |
| Configuration, JSON with a `$schema` line, checked by the same schema in `common` | `~/.aeolus/trierarch/config.json` (or `--config`, `AEOLUS_TRIERARCH_CONFIG`) | The operator |
| The configuration's JSON Schema, for an editor | `~/.aeolus/trierarch/config.schema.json` | `aeolus-trierarch init` |
| The fleet's URL, the trierarch's own ship id, the trierarch plugin's ship the trusted repositories come from, and its crew token, mode 600 | `~/.aeolus/trierarch/crew-token` | `aeolus-trierarch init` |
| The trusted repositories the trierarch plugin sent last (aeolus-fleet#384) | `~/.aeolus/trierarch/trusted-repositories.json` | The trierarch, as the list arrives |
| The fleet's MCP configuration the trierarch applied last, mode 600: its fleet and plugin ship, its version, the key its secrets were sealed to, the server definitions and the secrets, opened, which only the MCP proxy reads; never in the configuration, a report, a log, a session or the fleet | `~/.aeolus/trierarch/mcp-configuration.json` | The trierarch, as a configuration of its fleet arrives; cleared at start when its fleet or plugin ship is not the trierarch's |
| The trierarch's sealing key, mode 600: the private key that opens the MCP configuration's secrets, sealed to the public key its report states | `~/.aeolus/trierarch/sealing-key` | `aeolus-trierarch init`, or the trierarch's start when there is none |
| The clones of the trusted repositories, one folder per repository, each made before its first workspace | `~/.aeolus/trierarch/repositories/<name>/` | The trierarch |
| With the container runtime, the machine's long-lived model token (`claude setup-token`), mode 600, handed to each container (decision 0039); never in the configuration | `~/.aeolus/trierarch/model-token` | The operator |
| Each harness's API key, one file per harness (`claude-code`, `codex`), mode 600 in a folder of mode 700, written only once the vendor took it; never in the configuration, a report, a log or the fleet (api keys K5, K7) | `~/.aeolus/trierarch/keys/<harness>` | `aeolus-trierarch login <harness> --api-key` |
| State, mode 600: entries saved as crewing, runtime state and crew token per ship, what argo was told the machine is low on. Declared state lives in the fleet; written atomically. The ship view uses its own decoder with no crew token field | `~/.aeolus/trierarch/state.json` | The trierarch |
| The last end of each ship's session, mode 600: reason, end and start times, harness and session id, latest activity and up to 200 whole lines, masked before the hold files go. Replaced at the next end, kept across starts, removed with the ship | `~/.aeolus/trierarch/ended/<shipId>.json` | The run pass, before cleanup |
| The end of each session given back, mode 600, as the last end holds it with the give-back's reason: kept past the ship's removal, so why it was given back can be read after (#728); the newest 100 kept | `~/.aeolus/trierarch/given-back/<shipId>.json` | The run pass, before a give-back stops the session |
| What the last successful pass saw: `passAt`, and watched ships' inbox counts and turns with their observation times, mode 600, written whole and atomically; no message content or credential | `~/.aeolus/trierarch/seen.json` | The trierarch, at the end of a successful pass |
| What detection found per harness: its version, when it was detected and its models last confirmed, and its options (#365) | `~/.aeolus/trierarch/detected.json` | The trierarch: `init`, a start after a harness updated, `aeolus-trierarch detect` |
| The running trierarch's pid and version, so `status` tells the running version from the installed one | `~/.aeolus/trierarch/running.json` | The trierarch, as it starts |
| The cloud trierarch's files, none shared with the computer's own trierarch (trierarch.md, "Claude Code cloud"): `crew-token` (mode 600), `config.json`, `state.json` (per cloud ship its settings version, status, when its start and its crew line were asked, its session's id and link, its new crews, its last wake with what waits since and when that last dropped, and since when its crew holds a delivery it did not confirm; never a secret or a crew token), `running.json`, `running.lock` (the lock its running process holds, so no second one runs beside it), `trusted-repositories.json`, `detected.json` (the models confirmed for its sessions) and its clones in `repositories/<name>/`, each checked out at the ref a session starts on | `~/.aeolus/trierarch/cloud/` | `aeolus-trierarch init --cloud`, then the cloud process |
| Logs | `~/.aeolus/trierarch/logs/` on macOS; the user journal on Linux (`journalctl --user -u aeolus-trierarch`) | The trierarch's service |
| A session's hold, one folder per ship: `hold.pid`, `hold.sock`, the harness's `session-id`, `harness-sessions`, the pid of each harness process the hold started, whose process session it leads, `events.jsonl` and its one rotated backup `events.jsonl.1`, holding harness output (for Copilot and Codex their stderr lines too, as `aeolus.stderr`), for a session on an API key its `proxy-token` (mode 600), the token the model proxy takes from it while its hold runs, for a session crewed with MCP servers its `mcp-access` (mode 600), its token at the MCP proxy, the servers it may reach and the fleet and plugin ship of the MCP configuration it started under, and for Claude Code and Copilot on the host its `mcp-config.json` (mode 600), the configuration `--mcp-config` or Copilot's `--additional-mcp-config` names (a container sees it read-only at the same path, the one file of that folder it sees), for a session given secret variables (Codex's token at the MCP proxy) on the host its `secret-env.json` (mode 600), whose values its hold hands the harness, and for a session in a container its `session.env` (mode 600), the model token and the session's environment, its secret variables too, its container is run with | `~/.aeolus/trierarch/sessions/<shipId>/` | The hold of that session |
| The model proxy's `proxy.pid` and `port`: it listens on loopback on the same port across its starts (headless H16), the MCP proxy on the same port; and `key-states.json`, each harness's key state the vendor's answers set, for the key file it was said of (api keys K8), never a key | `~/.aeolus/trierarch/proxy/` | The model proxy |
| Every ship's files, one folder per ship, mode 700, holding no secret (trierarch.md, "The ship's folder"): `<shipId>/repositories/`, its ship folder, where its session starts: the root AGENTS.md and CLAUDE.md a link to it and one link per skill of its repositories in `.claude/skills` and `.agents/skills`, written at every start, `main/` and each `sub-repos/<repository>/`, each a worktree, or a clone with the container runtime, mounted at its own path into its container; `<shipId>/home/`, with the container runtime its home, mounted as its container's home: its identity, Claude Code's files and its conversations (decision 0039); `<shipId>/sockets/fleet.sock`, its fleet socket, the folder mounted at its own path into its container. Kept in its entry as it is crewed fresh, and removed whole through the trash beside it on every path its workspace goes; a repository a new settings version no longer names goes into that trash alone | `~/.aeolus/trierarch/ships/` (the configuration's `shipsRoot` overrides it) | The trierarch, and the ship's session |
| Each ship's guard folder, mode 700, apart from the ship folders so a ship folder's removal or sweep never takes its rules: `rules.json`, the rules the trierarch plugin's ship sent; `settings.json`, the session's settings with the guard hook; `refusals.jsonl`, its refusals (trierarch.md, "Guarded sessions"); `approvals/approvals.json`, its approvals ("Approval check"). Every write to it is refused by guard check, and it is removed with the request on release | `~/.aeolus/trierarch/guard/<shipId>/` | The trierarch, and guard check for the refusals |
| On macOS, a short link per host session to its ship's scratch folder, `ships/<shipId>/.scratch/`, under a new name of six random characters, which its session's `TMPDIR` names, so a Unix socket made there fits macOS's 104-byte path (trierarch.md, "A scratch folder per ship"); the session's stop removes it, a release among them, and a start removes each link whose scratch folder is gone | `~/.aeolus/t/` | The trierarch |
| The worktrees of the ships crewed before the ship folders, one folder per ship: `<root>/<repository>/<ship>`; removed on the same paths, the root swept for strays beside `ships/` | `~/.aeolus/trierarch/worktrees/`, or under a configured `shipsRoot` | The trierarch |
| With the container runtime, the home of a ship crewed before the ship folders, mode 700, mounted as its container's home; removed with its identity, as on a release, through the trash beside it (decision 0039) | `~/.aeolus/trierarch/homes/<shipId>/` | The trierarch, and the ship's session in its container |
| The socket of a ship crewed before the ship folders, in a folder only its owner opens, which goes with it | `~/.aeolus/trierarch/sockets/<shipId>/fleet.sock` | The trierarch |
| The trash, mode 700, beside the ships' folders, a ship's home, the clones of each repository and the homes of the ships crewed before: a ship's folder, a clone or a ship's home renamed aside when it is removed, `<name>.<unix milliseconds>`, with `.left` once it could not be removed and `.told` once argo was told; emptied every pass (trierarch.md, "Session runtime") | `~/.aeolus/trierarch/ships/.trash/`, `ships/<shipId>/.trash/`, `<worktree root>/<repository>/.trash/`, `~/.aeolus/trierarch/homes/.trash/` | The trierarch |

Each session's crew token lives only in the trierarch's state, beside `ships/`, never in a ship's folder (decision 0026). The aeolus-fleet plugin's identity file for its folder names its ship, its socket and its lease, never the token: in `~/.aeolus/crews/<claude-code|codex|copilot>/` (decision 0015), or for a session in a container in its ship's home, at the same place under `~/.aeolus/trierarch/ships/<shipId>/home/`. The model token, the proxy tokens, the keys and the hold's files stay beside `ships/` too, so removing `ships/` removes no credential.

`aeolus-trierarch init` is the whole setup, asking for what is missing (the fleet URL, ship id and secret, which the setup line the trierarch plugin gave for this machine passes as flags with the trierarch plugin's ship, kept in the crew file; the secret without echo when asked): it registers, writes the configuration, answers Claude Code's one-time questions in Claude Code's own files when the configuration offers Claude Code, touching them not otherwise (`hasTrustDialogAccepted` in `.claude.json`, in `CLAUDE_CONFIG_DIR` when it is set and the home folder otherwise, for the place of `ships/`, each configured repository and each configured folder, its onboarding completed without asking, and `skipDangerousModePermissionPrompt` in `settings.json` in `CLAUDE_CONFIG_DIR` or `~/.claude` where Claude Code's flags hold `--dangerously-skip-permissions`, which the trierarch also writes before every launch; docs/trierarch.md, Unattended), answers Codex's when the configuration offers Codex (through `codex app-server`, as Codex's own dialogs do: each configured repository and folder trusted in `config.toml` in `CODEX_HOME` or `~/.codex`, since trusting a repository covers its worktrees but a parent folder covers no repository under it, and the aeolus-fleet plugin's new or changed hooks trusted with the hash Codex gives them), and offers to install the service. It asks about Codex only where `codex` runs or Codex is configured already. On a machine set up already it never registers again, with one exception: its setup line run again, naming the ship and fleet the crew file holds, goes on with a setup that did not finish while the kept crew token holds the lease (`whoami`), and registers the ship again with the secret given or asked once it was released, restarting an installed trierarch so it runs with the new crew token (aeolus-fleet#1236). A ship crewed already while this machine holds no crew token (an earlier setup here stopped before it saved it, or its setup line ran on another computer), a secret the fleet no longer takes, and a fleet that cannot be reached while the lease is checked are each refused with what happened and what to run next. `status`, `list` and `logs` read the machine (the state, the sessions, the service, the log); `status` calls `whoami` once for the lease, and reads `running.json` for the version the service runs. `add repository|folder <name> <path>` adds a place and trusts it for every configured harness in one step, then restarts the service and waits until the new process says its version in `running.json` (adding a place is what trusts it; one written into `config.json` by hand is never offered or crewed). `start`, `stop`, `restart`, `install` and `uninstall` drive the service; `restart`, like init when it installs or restarts the service, reports once the new process says its version in `running.json` (at most 30 seconds); and `upgrade` installs a pinned version, updates the aeolus-fleet plugin for each offered harness to the plugin of that version, from its release tag, with the harness's own command (putting back the Codex version folders that Codex's upgrade deletes and running sessions still use, removing those none can use any more, then trusting the plugin's new or changed Codex hooks), and restarts it, leaving the sessions to the new process, and reports once the new process says its version in `running.json` (at most 30 seconds); `uninstall` deletes no worktree and none of the trierarch's files. Every command answers JSON with `--json`. The package README lists them.

### A machine joins

```mermaid
sequenceDiagram
  participant O as Operator
  participant P as Trierarch plugin
  participant F as Fleet server
  participant T as Trierarch (init, then run)
  O->>P: machines.join, with the machine's name
  P->>F: commission ship, type trierarch, crew:run (fleet:commission)
  P-->>O: starting prompt and setup line
  O->>T: the setup line: install.sh ... --fleet-url --ship-id --secret-stdin <<< '<secret>'
  T->>F: register with the secret, gets the crew token
  T->>F: report {details: harnesses, workspaces, caps, kept, orphans, version}
  P->>F: read the report, assign labels
```

### A crew request and its first crew

```mermaid
sequenceDiagram
  participant R as Requester
  participant F as Fleet server
  participant P as Trierarch plugin
  participant T as Trierarch
  participant W as Ship folder
  participant X as hold and harness
  R->>F: commission ship (fleet:commission), request crew {settings} (fleet:manage)
  P->>F: read unassigned requests, oldest first, and trierarch reports
  P->>P: placement picks a trierarch
  P->>F: assign, only if still unassigned (crew:assign)
  T->>F: read requests assigned to me (crew:run)
  T->>T: save the entry as crewing
  T->>F: status crewing
  T->>F: getStartingPrompt(shipId) (crew:run)
  T->>F: register with the secret, gets the crew token
  T->>W: git worktree add main/ and each sub-repos/<repository>/, write identity (wakeBy=trierarch, squadron?)
  T->>W: write the root AGENTS.md and CLAUDE.md, trust the ship folder
  T->>X: start the harness in the ship folder, first prompt /aeolus-fleet:wake
  T->>F: status running
  X->>F: whoami, receive, report (its crew token)
```

The secret lives only in the trierarch's memory, between getting the starting prompt and registering.

`status <ship>` reads these files through `internal/shipview`: the state for identity, state, restart times and workspace paths; the configuration's runtime for host or container; `hold.pid`, `session-id` and `exit-reason` for the session; the hold's `events.jsonl` through the harness activity reader; and `seen.json` for the inbox counts and turn marker with their observation times. One scan retains its last 200 lines and latest activity. Host working folders come through `folderprocess`, container processes through `container`, with pids, elapsed times and whole commands. `internal/mask` alone reads credential values, including those of every other local ship, and returns masked text; a failed credential read suppresses lines and commands. It opens no hold socket and writes nothing. Unreadable sources stay attached to their facts, with path and error; only the state prevents the whole read. See [Reading one ship](trierarch.md#reading-one-ship-on-this-machine) for credential sources and masking limits.

`tui` uses the same `internal/shipview` reader. Its list reads shared state and observations once, then each ship's activity tail, retaining no session content or process commands. The opened ship reads the full local view. `internal/tui` holds the last read facts in a Bubble Tea model and lays them out with Lip Gloss, using the tones of `internal/style`; its view functions perform no I/O. A five-second tick rereads the files. The terminal cut follows masking, while plain status keeps each masked line whole. The live command writes no files and reaches no fleet or hold socket.

The ship standing combines the service manager with local pass files through `shipview.ReadStanding`, shared by the status commands. It produces independent warnings in service, failure, stale order, and marks passes older than one minute stale. The plain status command uses the same snapshot time for the last success age.

### A session dies, and the machine restarts

```mermaid
sequenceDiagram
  participant OS as launchd
  participant T as Trierarch
  participant F as Fleet
  participant X as hold
  T->>X: list: hold exited
  T->>F: status restarting
  T->>T: restart policy: wait, attempt n
  T->>T: aeolus-push.sh died: the store marks what the session held, the turn busy
  T->>X: start again in the same folder (claude --continue)
  Note over T,X: same crew token, lease still held, no new secret
  alt budget spent
    T->>F: status crashed
  end
  OS->>T: start at login
  T->>F: read requests assigned to me
  loop each assigned request
    T->>F: inbox with the ship's crew token
    T->>T: aeolus-push.sh died
    T->>X: start again in its folder, /aeolus-fleet:wake
  end
```

### A delivery for an idle ship, and release

```mermaid
sequenceDiagram
  participant S as Sender
  participant R as Requester
  participant F as Fleet
  participant T as Trierarch
  participant X as Session
  participant H as Plugin hooks
  participant W as Ship folder
  S->>F: send to ship
  T->>F: inbox wait with the ship's crew token
  F-->>T: waiting 1
  alt session idle
    T->>F: aeolus-push.sh hand: push receive, handed (no. 1)
    T->>X: hold send: the hand-over line
    X->>H: UserPromptSubmit
    H->>F: ack, turn busy
    H->>X: the message into the turn
  else busy
    T->>T: hand over once it turns idle
  end
  X->>F: work, reply
  X->>H: Stop
  H->>F: handled, turn idle
  R->>F: remove crew request (fleet:manage): releasing
  T->>F: read requests assigned to me: releasing
  T->>X: stop the session
  T->>F: release(shipId) (crew:run)
  T->>W: stop what runs in it
  T->>F: the ship's last usage, to the plugin's ship
  T->>W: remove the identity, then the ship's folder whatever it holds, what each repository held logged
  T->>F: confirm: the request is gone
```

One message per hand-over, given only while the turn marker says idle, whenever deliveries wait or the store holds one to hand (decision 0040, trierarch.md "Crewing a ship"). A line that lands mid-turn is confirmed by the first tool call (PreToolUse) or the Stop hook instead. A message to hand once more is reported handed once more by the UserPromptSubmit hook of the turn the line starts, not by the trierarch. While the inbox says a forced message waits, it goes first, idle or busy: the plugin's `aeolus-push.sh force` marks the stop and hands it over, a busy turn is stopped first (the hold's interrupt, waiting at most 10 seconds for the turn's result), and the line goes in as a new prompt (decision 0040, trierarch.md "Crewing a ship").

### A cloud ship, from request to release

A cloud trierarch is the same binary as a second process: `run` keeps `aeolus-trierarch cloud` once `cloud/` holds a crew token, on a pipe, so the cloud process ends when `run` stops it or is gone. Its pass is the `cloud` package, a function of the crew requests assigned to it, its saved state and what `fleet/ship` answers for each ship; `cloudsession` is its one adapter on the `claude` program (signed in, start a session in a terminal of its own, send into a session on standard input), and `cloud`'s clones check a trusted repository out before a start. It runs no hold, no socket, no proxy and no worktree: the session is Anthropic's, and the aeolus-fleet plugin's hooks in its VM hold the ship's crew token and take its messages.

```mermaid
sequenceDiagram
  participant R as Requester
  participant P as Trierarch plugin
  participant F as Fleet
  participant T as Cloud trierarch
  participant C as claude program
  participant X as Cloud session
  participant H as Plugin hooks in the VM
  participant O as Ship's owner
  R->>F: crew request: harness claude-code-cloud, one trusted GitHub repository
  P->>F: assign to the cloud trierarch, while it has room of its own
  T->>F: read requests assigned to me
  alt names another harness, sub-repositories, switched off, or not signed in to claude.ai
    T->>F: give back, with the reason
  end
  T->>F: status crewing
  T->>T: check its clone out at the request's ref
  T->>C: claude --cloud in a terminal of its own, a first message that holds no secret
  alt the program refuses, the third time in a row
    T->>F: give back, with the program's reason
  end
  C->>X: start on the clone's repository and branch
  C->>T: the session
  T->>F: getStartingPrompt(shipId) (crew:run)
  T->>C: claude -p --cloud with the session's id, the crew line and the first prompt on standard input
  C->>X: the second message
  X->>H: UserPromptSubmit: the crew line
  H->>F: register with the secret (location CLOUD), report details cloudSession.id
  loop each pass
    T->>F: fleet/ship(shipId)
  end
  alt crewed by the cloud trierarch, with a session id
    T->>F: status running
  else not registered within 10 minutes
    T->>F: give back
    T->>O: not crewed, with the session's link
  end
  R->>F: send to ship
  T->>F: fleet/ship: 1 waiting
  T->>C: claude -p --cloud with the session's id, the wake line on standard input
  C->>X: the wake line, restoring a paused VM
  X->>H: UserPromptSubmit
  H->>F: push receive, ack
  H->>X: the message into the turn
  X->>H: Stop
  H->>F: push receive, ack, or turn idle when none waits
  H->>X: the next message, keeping the turn open
  alt something still waits 10 minutes after the wake, and the fleet did not see the ship
    T->>F: fleet/recrew(shipId) (crew:run): status restarting
    T->>C: the crew line alone, into the same session
    H->>F: register again: status running
  else 5 new crews within 60 minutes, or the fleet refuses fleet/recrew
    T->>F: status crashed
    T->>O: crashed, or no new crew possible
  end
  R->>F: crew request again: a new settings version
  T->>F: fleet/recrew(shipId)
  T->>C: claude --cloud: a new session, with the new settings and their first prompt
  T->>C: the release line, into the session before
  R->>F: remove crew request (fleet:manage): releasing
  T->>F: release(shipId) (crew:run)
  T->>C: the release line, into the session
  T->>F: confirm with the release report notListed: the request is gone
```

The cloud trierarch saves a ship as crewing, with when it asked the start, before it starts a session, and a start whose outcome it does not know is never asked twice: after a stop of its process it reads the ship first and takes the session from the ship's report. Each step does its fleet call first and saves after, as every call it makes can be made again. It tells the owner each event once, by the ship, the settings version and the event.

### Dependencies

```mermaid
flowchart LR
  common[(common: schemas, scopes, crew settings, trierarch report details)]
  server[server] --> common
  web[web console] --> common
  squadrons[squadrons] --> common
  plugin[trierarch-plugin] --> common
  trierarch[trierarch] --> common
  web -- tRPC --> server
  web -- tRPC --> plugin
  squadrons -- REST --> server
  plugin -- REST with fleet:read, fleet:commission, crew:assign and crew:run --> server
  trierarch -- REST with crew:run --> server
  trierarch -- runs --> hold[hold]
  trierarch -- runs --> git[git]
  trierarch -- runs --> aeolusplugin[aeolus-fleet plugin scripts]
  hold --> session[Claude Code, Codex or Copilot session]
  hold -- run --rm -i --> container[a container of its own, with the container runtime]
  container --> session
  session -- its own crew token --> server
  cloudtrierarch[cloud trierarch, the same binary] -- REST with crew:run --> server
  cloudtrierarch -- runs --> claude[the claude program]
  cloudtrierarch -- runs --> git
  claude -- starts, sends text into --> cloudsession[Claude Code cloud session]
  cloudsession -- its own crew token, kept by the plugin's hooks --> server
```

Every arrow is code or an API call: no fleet message carries crew state. The trierarch plugin and the trierarch never call each other; they meet in the fleet's crew requests and reports.

### What the aeolus-fleet plugin does for it

The identity file of a folder a trierarch crews says `wakeBy=trierarch` and names the trierarch's socket instead of a crew token: `aeolus-fleet.sh` makes the same REST calls over that socket with no bearer (decision 0026). It keeps the key of the lease, a hash of the crew token, so the plugin's store and reports still tell the folder's crews apart. The plugin then asks for no watcher of its own: the SessionStart and Stop hooks and the watcher guard leave waking to the trierarch. A turn marker (busy or idle, with when), written by the plugin's UserPromptSubmit and Stop hooks in every crewed folder, tells the trierarch when a message may be handed over, in Claude Code and Codex alike. The trierarch hands it over through the plugin's `aeolus-push.sh`, which keeps the store and makes the fleet calls (push receive, handed with its number), and sends the line it prints; the plugin's hooks acknowledge the message before they put it into the turn and, on the lease the push receive made pushed, report the turn, handled, handed once more after a died turn and not handled, as for a session crewed by hand. Before it starts a session again it calls `aeolus-push.sh died`, which marks the store as SessionStart does for a session a person starts again. A launch marker beside it, written by the plugin's SessionStart, PreToolUse and StopFailure hooks only for a session started with a launch id (`AEOLUS_LAUNCH`), says what the session did in that launch: started (with its transcript), active at its first tool call, or its model refused (#490); Codex has no hook for a failed turn, so the trierarch reads its refusal from that transcript, Codex's session log. Without the line, the plugin's own watcher reads the same marker: in Claude Code, in Copilot as a detached background shell whose completion starts a turn (design harnesses/cursor-copilot, CC12), and run by the Codex wake bridge, it takes one message with a push receive whenever deliveries wait while the session is idle, which makes the lease pushed, and reports it handed with its hand-over number; the plugin's hooks acknowledge it before they put it into the turn, and on that pushed lease the hooks and the watcher report the turn, handled, handed once more after a died turn and not handled (decision 0040, #756, the plugin README); the Codex wake bridge then queues a prompt, which the UserPromptSubmit hook confirms, and Codex's Interrupt hook is a died turn. `/aeolus-fleet:wake` (Codex: `$aeolus-fleet-wake`) is the first prompt; on a pushed lease it receives nothing. In Codex the plugin arms no wake bridge of its own for such a folder.


## Claude Code permission tool

Every Claude Code session without `--dangerously-skip-permissions` or
`--permission-mode bypassPermissions` (including the equals form) gets the
`aeolus-permissions` server in its session's `mcp-config.json` and
`--permission-prompt-tool mcp__aeolus-permissions__ask`. The MCP proxy runs
whenever Claude Code is offered, including sessions on subscriptions with no
remote MCP servers. The server name is reserved: remote definitions using it
are rejected. Claude Code keeps the permission tool out of the model's tool list.

The MCP proxy is detached, so it cannot use the ship's fleet socket: it is
neither the session nor a descendant of the current trierarch. It hands each
permission call to the trierarch through `proxy/permissions.sock`, a private Unix
socket (mode 600), outside the folders mounted into sessions. The channel
checks the ship's running hold and its session's MCP token and permission-server
access. The proxy receives the decision, never a crew token. While the
trierarch is down, the call is denied with
`the approval check could not be reached: nobody is asked`.

The permission tool is one entrance of the approval check (below): each call is
answered at once, one text content with an allow or deny JSON decision, with no
hold, no progress stream and nothing asked while the call waits, whatever the
owner's kind. A grant allows with `updatedInput` unchanged; every other outcome
denies with the check's reason. No native session rule is added: a session
grant answers allow each time Claude Code asks. Claude Code lists refused
actions in `permission_denials`.

## Approval check

One check in the trierarch answers every "may this session do X?" from the
ship's state alone, and never calls the fleet while a call waits (aeolus-fleet
`docs/design/approval-path`, sections 4.2 and 4.3). For a call (harness, tool
and its whole, unmasked input, compared whatever the input's key order) it
answers, in this order:

1. A grant for the exact call allows; a once-grant is used up.
2. With the owner chain's root not read yet: `the approvals of this ship could not be read: nobody is asked`,
   and `whoami` is read in the background. With `argo` as the owner chain's root, as the last `whoami` the trierarch
   read stored it: `no person at the root of this ship's owner chain: nobody is asked`,
   recorded `not-asked`. The refusal reads `whoami` again in the background, so
   a root turned `person` lets the next retry be asked.
3. An open request for the exact call: `still waiting for your owner on this exact action`.
4. Otherwise the request is recorded and refused:
   `asked your owner; a yes lets you retry this exact action`.

A ship's approvals (its open requests, its grants, the lines its session is to
be told, its last 20 outcomes and its last 20 problems) live in `approvals/approvals.json` in its
guard folder: outside the worktree, kept across restarts, and protected as the
guard's own state is. Nothing expires by time.

The trierarch reads the owner root before a session starts. Each pass, before
any hand-over, it runs each running ship's approvals: it reads `whoami` (core
0.50.0: `ownerKind`, `ownerRoot`) at its first run after a start and at every
run while a request is open, since it sees no owner change of an ancestor. With
`argo` at the root every open request ends `not-asked`, its question withdrawn
when it may have reached the owner; a request sent to a former owner is
withdrawn there and asked of the current owner afresh; otherwise it
asks the direct owner `whoami` names with `aeolus-ask.sh ask`, under the
request's own uuid and with its `approval` field (the ship, the action with its
known credentials masked and cut at 4 KB, why from the handed task, the
trigger and the chain), stating the session's model. The question is built
once and sent again unchanged, same uuid and key, until a send succeeds; the
fleet not answering `whoami` counts as a failed send. Proposed: an input over
4 KB is disclosed as `{"text": "<its JSON, cut>"}`, since a cut object is no
object.

`aeolus-push.sh approval-receive` receives an answer into the plugin's store
without handing a line, and `approval-finish` acknowledges it, taking a counted
answer out before hand-over or leaving another for ordinary hand-over. An
answer counts only when it answers a request the ship holds open (its question
and message), comes from the direct owner `whoami` names when it arrives, the
root still reads `person`, and who decided agrees with the owner's kind: a
person owner's answer is a person's, a bare agent or app answer is that
owner's, and a relayed one names a person or a ship its chain lists after the
owner. An answer from the former owner is not counted: its question is
withdrawn and the current owner asked afresh. `whoami` not answering leaves the
answer in the store, uncounted: the run reads no answer until it does, and
`aeolus-push.sh hand` never hands over an answer to an approval question the
plugin keeps (asked with `--approval`, not withdrawn) until `approval-finish`
leaves it for ordinary hand-over. Option 1 makes a once-grant, option 2 a session
grant, option 3 or a note alone denies.

The session is told the outcome in one line through `aeolus-push.sh tell`,
which marks its turn busy, typed in only while its turn marker says idle; a
busy turn gets it after: `Your owner allowed once: <action>. Retry this exact
action.` (or `for this session`), `Your owner denied: <action>. <note>`, or
`No person at the root of this ship's owner chain: <action> was not asked.`
Each send and each counted answer is the session's `asked` or `answered`
activity with the tool's name, and every running crew status states
`approvals` (core 0.52.0): the open count, the last 20 outcomes, and the last
20 problems, newest first and kept after their request moves on. A problem is
`asking-failed` when a send or the `whoami` before it fails, its cause the
trierarch's reading masked and cut at 500 characters, or `answer-not-counted`
when an answer fails a check, its cause the check (`question`, which an answer
naming no option fails too, `owner`, `root` or `decided-by`) and its
`messageId` the answer's; no problem names a ship or a person. A request keeps
one entry per kind: `at` the latest time, `firstAt` the first, `count` how
often, and the latest cause. When the ship is
released or its request given back, every question that may have reached the
owner is withdrawn, a send whose answer was lost too, and every grant removed,
while its identity still holds; a withdrawal that fails keeps its request and
the lease, and the next pass tries again. When the ship is retired, released
elsewhere or no longer assigned here, its crew token can no longer withdraw:
what it can is withdrawn and every request and grant removed. A session restart
keeps them.

`internal/ended` atomically keeps the last end beside `ships/`. The pass captures it while the exited hold's token files remain, using the same masked lines as `shipview`. A failure is logged without blocking restart. The reader includes the kept end even after the hold files are gone; a malformed or unreadable end leaves the remaining facts available.
