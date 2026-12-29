import { spawn, type ChildProcess } from 'node:child_process';
import { appendFileSync, chmodSync, copyFileSync, existsSync, mkdirSync, readdirSync, readFileSync, rmSync, symlinkSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { dirname, join, relative } from 'node:path';
import { fileURLToPath } from 'node:url';
import { setTimeout as wait } from 'node:timers/promises';

import { onTestFinished, TestRunner } from 'vitest';

import { aShortFolder } from '../../scripts/support/test-folders.js';
import { descendantsOf, liveTreesOf, PROCESS_RECORD_VARIABLE, procfs, readRecord, recordTestProcess, startOf, stopDescendants, stopProcess, stopRecordedProcesses, stopTree, type RecordedProcess as StartedProcess } from '../../scripts/support/test-process.js';
import { timingVariablesOf, type Timings } from './timings.js';
import { TRIERARCH_UNDER_TEST } from './trierarch-under-test.js';

/**
 * A machine for the trierarch under test, as a program sees one: a home of
 * its own, a PATH whose harnesses are the stand-ins of
 * the contract suite behind the commands a real harness answers
 * (`claude`, `codex`, `copilot`), and a systemd user manager stand-in
 * (`systemctl`) that runs the service's program line as systemd would. The
 * environment holds nothing of the shell that runs the suite, so a crewed
 * session's variables never reach the trierarch.
 *
 * What the stand-ins were asked is kept in `machine` for the test to read:
 * each harness command line (`<harness>-calls.txt`), the service's log
 * (`systemd/trierarch.log`). A file there changes their answers:
 * `claude-signed-out` makes `claude auth status` fail, `claude-help-names-no-alias` makes
 * `claude --help` name no model alias, `claude-plugin-fails`
 * makes every `claude plugin` command fail, and `claude-rate-limit-event` is
 * the rate limit event a stream-json print-mode turn streams. `claude --cloud`, also
 * after `--settings`, and `claude -p --cloud` reach the stand-in of Claude Code cloud
 * (fake-claude-code-cloud.ts), whose sessions are in `claude-cloud`, apart from the
 * home: `claude-cloud-refuses-start` holds the reason it refuses every start with, and
 * with `claude-cloud-names-no-session` a start names no session. Codex's plugin commands keep
 * its plugin cache as Codex does: `plugin marketplace upgrade` replaces every
 * version folder with the version of the release tag the marketplace was added
 * at, or the one `codex-marketplace-version` holds, when there is one to
 * update, and `plugin add` installs that version;
 * `codex-plugin-fails` makes the upgrade fail once it deleted them,
 * `codex-deletes-plugin-data` makes `plugin marketplace remove` delete the
 * plugin data folders of its Codex home, and `codex-untrusted-hook` makes the
 * app server list one aeolus-fleet hook to trust. `podman` runs each container's
 * command on this machine (`containers/<name>.run` its words), rootful with
 * `podman-rootful`; `id -Gn` names the docker group with `user-in-docker-group`.
 */
export interface Machine {
  readonly home: string;
  /** The stand-ins' own files, apart from the home. */
  readonly machine: string;
  /** The trierarch's files, as docs/architecture.md names them. */
  readonly trierarchHome: string;
  /** A git repository with one commit, to make worktrees of. */
  readonly repository: string;
  /** The aeolus-fleet plugin's data folder for Claude Code. */
  readonly pluginData: string;
  /** The trierarch under test as this machine runs it: a copy of its file in the home's ~/.local/bin, as an install puts it, so an upgrade replaces this machine's alone; a supplied command with arguments is run as it is. */
  readonly underTest: readonly string[];
  /** Runs the trierarch under test with the words given, from the home, to its end; another trierarch's command when `as` names one, with more variables when `env` gives them. */
  trierarch(words: readonly string[], at?: { input?: string; as?: readonly string[]; env?: Readonly<Record<string, string>> }): Promise<CommandOutcome>;
  /** Starts the trierarch under test with the words given, from the home, and leaves it running: for a command that runs until it is stopped. */
  start(words: readonly string[]): RunningCommand;
  /** Makes the stand-in answer otherwise, as the file of that name says. */
  toggle(name: StandInSwitch, isOn: boolean): void;
  /** Makes every Claude Code session's turn fail as when the model is not found, naming the model; none makes them answer again. */
  refuseModel(model: string | undefined): void;
  /** Makes Claude Code cloud refuse every start with the reason; none makes it start sessions again. */
  refuseCloudStarts(reason: string | undefined): void;
  /** Makes every stream-json print-mode turn of Claude Code stream the rate limit event, as one on its subscription does; none streams none. */
  streamRateLimitEvent(event: string | undefined): void;
  /** Takes the identity out of the session's folder, as the aeolus-fleet plugin's own script does when a plugin is uninstalled. */
  removeIdentity(folder: string, identityEnv?: Readonly<Record<string, string>>): Promise<void>;
  /** The pid of the trierarch the service runs now, none when it is stopped. */
  servicePid(): number | undefined;
  /** What the service's trierarch wrote, for a failing test to show. */
  serviceLog(): string;
  /** Each command line a harness's stand-in was given outside a session, in order; Podman's, every one. */
  callsOf(harness: 'claude' | 'codex' | 'copilot' | 'podman'): string[];
  /** The words of the last `podman run` of the container, none before one ran. */
  containerRunOf(container: string): string[] | undefined;
  /** Stops every session and the service, then removes the machine. */
  remove(): Promise<void>;
}

export interface RunningCommand {
  /** Everything it wrote to stdout so far. */
  readonly stdout: () => string;
  /** Ends it as an operator does (SIGINT) and says its exit status. */
  readonly interrupt: () => Promise<number>;
}

export type StandInSwitch = 'claude-signed-out' | 'claude-help-names-no-alias' | 'claude-plugin-fails' | 'claude-cloud-names-no-session' | 'codex-plugin-fails' | 'codex-deletes-plugin-data' | 'codex-untrusted-hook' | 'podman-rootful' | 'podman-no-pasta' | 'podman-in-a-vm' | 'user-in-docker-group';

export interface CommandOutcome {
  readonly status: number;
  readonly stdout: string;
  readonly stderr: string;
}

const REPOSITORY_ROOT = fileURLToPath(new URL('../..', import.meta.url));
export const PLUGIN_ROOT = join(REPOSITORY_ROOT, 'plugins', 'aeolus-fleet');
const CONTRACT_SUPPORT = join(REPOSITORY_ROOT, 'contract', 'support');
/** The Copilot CLI version the stand-in says: one the trierarch proves its plugin's hooks on. */
const COPILOT_VERSION = '1.0.105';
const GIT_ENV = { GIT_AUTHOR_NAME: 'Test', GIT_AUTHOR_EMAIL: 't@example.com', GIT_COMMITTER_NAME: 'Test', GIT_COMMITTER_EMAIL: 't@example.com' };
/** The Claude Code version the stand-in says, as the captures of fake-claude-code.ts. */
export const CLAUDE_CODE_VERSION = '2.1.306';
/** The folder, in the machine's own, that holds the sessions of the stand-in of Claude Code cloud. */
export const CLAUDE_CLOUD_FOLDER = 'claude-cloud';
/** How long the stand-in systemd waits for a stopped trierarch to end. */
const STOP_WAIT_SECONDS = 10;
/** How long teardown gives uninstall before stopping its command. */
const UNINSTALL_WAIT_MS = 15_000;

/** A recorded PID and its start time, so a reused PID is never signalled. */
interface RecordedProcess { readonly pid: number; readonly start: string }

function recordProcess(pid: number | undefined): RecordedProcess | undefined {
  if (pid === undefined || !Number.isInteger(pid) || pid <= 1) return undefined;
  try {
    const stat = readFileSync(`/proc/${String(pid)}/stat`, 'utf8');
    const fields = stat.slice(stat.lastIndexOf(')') + 2).split(' ');
    const start = fields[19];
    return fields[0] === 'Z' || start === undefined ? undefined : { pid, start };
  } catch { return undefined; }
}

/** Stops only the same process the machine recorded. */
async function stopRecorded(recorded: RecordedProcess | undefined): Promise<void> {
  if (recorded === undefined) return;
  const isRunning = (): boolean => recordProcess(recorded.pid)?.start === recorded.start;
  if (!isRunning()) return;
  try { process.kill(recorded.pid, 'SIGTERM'); } catch { return; }
  for (let attempt = 0; attempt < 100 && isRunning(); attempt++) await wait(50);
  if (isRunning()) {
    try { process.kill(recorded.pid, 'SIGKILL'); } catch { return; }
  }
  for (let attempt = 0; attempt < 100 && isRunning(); attempt++) await wait(50);
}

/** Stops a recorded process and its descendants only while its PID still names it, and waits until they ended. */
async function stopRecordedTree(recorded: RecordedProcess): Promise<void> {
  let parent: number;
  try {
    const stat = readFileSync(`/proc/${String(recorded.pid)}/stat`, 'utf8');
    const fields = stat.slice(stat.lastIndexOf(')') + 2).split(' ');
    if (fields[19] !== recorded.start) return;
    parent = Number(fields[1]);
  } catch { return; /* The process already ended. */ }
  await stopTree(recorded.pid, parent);
}

/** Stops holds whose PID files and command lines identify this machine's sessions, and waits until they ended. */
async function stopHolds(home: string): Promise<void> {
  const sessions = join(home, '.aeolus', 'trierarch', 'sessions');
  if (!existsSync(sessions)) return;
  const holds = readdirSync(sessions).flatMap((entry) => {
    try {
      const pid = Number(readFileSync(join(sessions, entry, 'hold.pid'), 'utf8'));
      const recorded = recordProcess(pid);
      if (recorded === undefined) return [];
      const words = readFileSync(`/proc/${String(pid)}/cmdline`, 'utf8').split('\0');
      return words.includes('hold') && words[words.indexOf('--sessions') + 1] === sessions ? [recorded] : [];
    } catch { return []; /* The hold already ended or has no PID file. */ }
  });
  await Promise.all(holds.map(stopRecordedTree));
}

/** Ends what a test started once it finishes; outside a test, such as a script making a machine, its caller ends it. */
function whenTestFinishes(end: () => unknown): void {
  if (TestRunner.getCurrentTest() !== undefined) onTestFinished(async () => { await end(); });
}

/** Runs a program to its end, never blocking this process: the fleet in it must answer meanwhile. */
export function runProgram(command: readonly string[], at: { cwd: string; env: Readonly<Record<string, string>>; input?: string; onStarted?: (child: ChildProcess) => void; shouldRegisterCleanup?: boolean }): Promise<CommandOutcome> {
  const [program = '', ...args] = command;
  return new Promise((resolve, reject) => {
    const child = spawn(program, args, { cwd: at.cwd, env: at.env, stdio: ['pipe', 'pipe', 'pipe'] });
    recordTestProcess(child.pid);
    at.onStarted?.(child);
    if (at.shouldRegisterCleanup !== false) {
      whenTestFinishes(async () => {
        if (child.pid !== undefined && child.exitCode === null && child.signalCode === null) await stopTree(child.pid, process.pid);
      });
    }
    let stdout = '';
    let stderr = '';
    child.stdout.on('data', (chunk: Buffer) => (stdout += chunk.toString()));
    child.stderr.on('data', (chunk: Buffer) => (stderr += chunk.toString()));
    child.on('error', reject);
    child.on('close', (code) => {
      resolve({ status: code ?? 1, stdout, stderr });
    });
    // A program that ends without reading its input fails the write (EPIPE): its outcome says what happened.
    child.stdin.on('error', () => undefined);
    child.stdin.end(at.input ?? '');
  });
}

/** Where the machine's own programs are: git, ss, bash, curl and the rest the trierarch and the plugin's scripts run. */
const SYSTEM_FOLDERS = ['/usr/local/bin', '/usr/bin', '/bin', '/usr/sbin', '/sbin'];
/** The harnesses and service managers a real install of this machine may hold: only the stand-ins answer to them. */
const STOOD_IN = new Set(['claude', 'codex', 'copilot', 'systemctl', 'journalctl', 'systemd-run', 'launchctl', 'npm', 'npx', 'podman', 'id']);

/** The stand-in machine reaches nothing beyond its loopback: an HTTPS proxy that answers no one, so any download a trierarch tries fails at once. */
export const NO_NETWORK_PROXY = 'http://127.0.0.1:9';

/** Links each of the machine's programs into `tools`, but for the ones stood in for, so a real Claude Code or Codex on this machine is never found. */
function linkSystemPrograms(tools: string): void {
  mkdirSync(tools);
  const linked = new Set<string>();
  for (const folder of SYSTEM_FOLDERS) {
    for (const name of existsSync(folder) ? readdirSync(folder) : []) {
      if (!STOOD_IN.has(name) && !linked.has(name)) {
        linked.add(name);
        symlinkSync(join(folder, name), join(tools, name));
      }
    }
  }
}

/**
 * The shell line that adds a process to the run's record, none when the run keeps none. The stand-ins run in a clean
 * environment, so the record's path is written into them rather than passed on.
 */
function runRecordLine(pid: string, start: string): string {
  const record = process.env[PROCESS_RECORD_VARIABLE] ?? '';
  return record === '' ? '' : `printf '%s %s\\n' ${pid} ${start} >> '${record}'`;
}

function script(path: string, text: string): void {
  writeFileSync(path, text);
  chmodSync(path, 0o755);
}

/** `ssh`: a remote that is this machine's own folder, as git's ssh transport reaches it: the command git sends runs here. */
function sshStandIn(): string {
  return `#!/bin/sh
for command; do :; done
exec sh -c "$command"
`;
}

/** `claude`: the commands init, detection and upgrade run answered as Claude Code answers them, and a session run by fake-claude-code.ts with the plugin's hooks. */
function claudeStandIn(at: { machine: string; home: string; pluginData: string }): string {
  return `#!/bin/sh
machine='${at.machine}'
case "$1" in
  --version) echo '${CLAUDE_CODE_VERSION} (Claude Code)'; exit 0 ;;
  --help)
    echo "$*" >> "$machine/claude-calls.txt"
    model="  --model <model>                 Model for the current session. Provide an alias for the latest model (e.g. 'sonnet' or 'opus')"
    [ -e "$machine/claude-help-names-no-alias" ] && model='  --model <model>                 Model for the current session'
    printf '%s\\n' 'Usage: claude [options] [command] [prompt]' \\
      "$model" \\
      '  --effort <level>                Effort level for the current session (low, medium, high)' \\
      '  --permission-mode <mode>        Permission mode to use for the session (choices: "acceptEdits", "bypassPermissions", "default", "plan")'
    exit 0 ;;
  auth)
    echo "$*" >> "$machine/claude-calls.txt"
    if [ -e "$machine/claude-signed-out" ]; then echo 'Not logged in' >&2; exit 1; fi
    echo '{"loggedIn":true,"authMethod":"claude.ai"}'; exit 0 ;;
  plugin)
    echo "$*" >> "$machine/claude-calls.txt"
    if [ -e "$machine/claude-plugin-fails" ]; then echo 'Failed to reach the marketplace' >&2; exit 1; fi
    if [ "$2" = list ]; then echo '[{"id":"aeolus-fleet@aeolus-fleet"}]'; fi
    exit 0 ;;
esac
if [ "$1" = --cloud ] || { [ "$1" = --settings ] && { [ "$3" = --cloud ] || { [ "$3" = --model ] && [ "$5" = --cloud ]; }; }; } || { [ "$1" = --model ] && [ "$3" = --cloud ]; } || { [ "$1" = -p ] && [ "$2" = --cloud ]; }; then
  echo "$*" >> "$machine/claude-calls.txt"
  exec '${process.execPath}' '${join(CONTRACT_SUPPORT, 'fake-claude-code-cloud.ts')}' "$machine/${CLAUDE_CLOUD_FOLDER}" "$machine" '${PLUGIN_ROOT}' "$@"
fi
if [ "$1" = -p ] && [ "$2" = --model ]; then
  echo "$*" >> "$machine/claude-calls.txt"
  case "$*" in *'--output-format stream-json'*) [ -s "$machine/claude-rate-limit-event" ] && cat "$machine/claude-rate-limit-event" ;; esac
  # This stand-in knows sonnet and opus only, and none when its help names no alias.
  case "$3" in
    sonnet|opus) [ -e "$machine/claude-help-names-no-alias" ] || { echo "{\\"modelUsage\\":{\\"claude-$3-5\\":{}}}"; exit 0; } ;;
  esac
  echo "[claude-code:unrecognized_model] {\\"model\\":\\"$3\\"}" >&2; exit 1
fi
[ -s "$machine/claude-refuses-model" ] && export FAKE_CLAUDE_REFUSES_MODEL="$(cat "$machine/claude-refuses-model")"
exec '${process.execPath}' '${join(CONTRACT_SUPPORT, 'fake-claude-code.ts')}' --plugin '${PLUGIN_ROOT}' "$HOME/${relative(at.home, at.pluginData)}" "$@"
`;
}

/** The home a container session sees, as the session image has it (decision 0039). */
const SESSION_HOME = '/home/ubuntu';

/**
 * `podman`, rootless unless `podman-rootful`, with pasta unless
 * `podman-no-pasta`: `info` as Podman says how it runs; `run` writes down its words (`containers/<name>.run`, one per line)
 * and runs the command after the image as the container would, after its
 * `--entrypoint` when it names one, in its workdir when it names one, with nothing of the caller's environment but its PATH, the env
 * file's variables and the ones passed on, and the folder mounted at
 * /home/ubuntu as its HOME; its first process's pid is the container's
 * (`containers/<name>.pid`), which `inspect`, `ps`, `kill` and `rm` read; with `podman-in-a-vm`, as with Colima on a Mac,
 * `inspect` answers its pid in the VM, which names no process of the host, so no caller of a socket resolves to it;
 * `ps` filtered on a volume lists only the containers that mount a folder there.
 */
function podmanStandIn(at: { machine: string }): string {
  return `#!/bin/bash
machine='${at.machine}'
containers="$machine/containers"
mkdir -p "$containers"
echo "$*" >> "$machine/podman-calls.txt"
name="\${@: -1}"
pid() { [ -f "$containers/$1.pid" ] && kill -0 "$(cat "$containers/$1.pid")" 2>/dev/null && cat "$containers/$1.pid"; }
case "$1" in
  info)
    rootless=true; [ -e "$machine/podman-rootful" ] && rootless=false
    pasta=/usr/bin/pasta; [ -e "$machine/podman-no-pasta" ] && pasta=
    echo "{\\"host\\":{\\"security\\":{\\"rootless\\":$rootless},\\"pasta\\":{\\"executable\\":\\"$pasta\\"}}}"; exit 0 ;;
  ps)
    volume= previous=
    for argument; do [ "$previous" = --filter ] && [ "\${argument#volume=}" != "$argument" ] && volume="\${argument#volume=}"; previous="$argument"; done
    for file in "$containers"/*.pid; do
      [ -e "$file" ] || continue
      container="$(basename "$file" .pid)"
      [ -z "$volume" ] || grep -qxF -e "$volume:$volume" "$containers/$container.run" 2>/dev/null || continue
      if pid "$container" > /dev/null; then echo "$container running"; else echo "$container exited"; fi
    done
    exit 0 ;;
  inspect) pid "$name" > /dev/null || exit 1; if [ -e "$machine/podman-in-a-vm" ]; then echo 4242424; else pid "$name"; fi; exit 0 ;;
  kill) running="$(pid "$name")" && kill -KILL "$running"; exit 0 ;;
  rm) rm -f "$containers/$name.pid"; exit 0 ;;
  run) ;;
  *) echo "podman stand-in: no $1" >&2; exit 125 ;;
esac
words=("$@")
shift
environment=(PATH="$PATH")
home= workdir= envFile= container= entrypoint=
while [ $# -gt 0 ]; do
  case "$1" in
    --rm|-i|--read-only|--*=*) shift ;;
    --name) container="$2"; shift 2 ;;
    --entrypoint) entrypoint="$2"; shift 2 ;;
    --volume) [ "\${2#*:}" = '${SESSION_HOME}' ] && home="\${2%%:*}"; shift 2 ;;
    --env) if [[ "$2" == *=* ]]; then environment+=("$2"); else environment+=("$2=\${!2}"); fi; shift 2 ;;
    --workdir) workdir="$2"; shift 2 ;;
    --env-file) envFile="$2"; shift 2 ;;
    --*) shift 2 ;;
    *) shift; break ;;
  esac
done
printf '%s\\n' "\${words[@]}" > "$containers/$container.run"
[ -n "$envFile" ] && while IFS= read -r line; do environment+=("$line"); done < "$envFile"
[ -n "$home" ] && environment+=(HOME="$home")
echo $$ > "$containers/$container.pid"
[ -z "$workdir" ] || cd "$workdir" || exit 125
[ -z "$entrypoint" ] || set -- "$entrypoint" "$@"
exec env -i "\${environment[@]}" "$@"
`;
}

/** `id`: the user's groups are `user`, and `docker` too with `user-in-docker-group`; anything else as the machine's own id answers it. */
function idStandIn(at: { machine: string }): string {
  return `#!/bin/sh
if [ "$1" = -Gn ]; then
  if [ -e '${at.machine}/user-in-docker-group' ]; then echo 'user docker'; else echo user; fi
  exit 0
fi
exec /usr/bin/id "$@"
`;
}

/** Records the exact proxy and hold PIDs as this machine launches them. */
function shStandIn(at: { machine: string; home: string }): string {
  const proxy = join(at.home, '.aeolus', 'trierarch', 'proxy');
  const sessions = join(at.home, '.aeolus', 'trierarch', 'sessions');
  const proxyRecords = join(at.machine, 'proxy-started-pids');
  const holdRecords = join(at.machine, 'hold-started-pids');
  return `#!/bin/bash
if [ "$1" = -c ] && [ "$2" = '"$@" < /dev/null > /dev/null 2>&1 &' ]; then
  is_proxy=false; is_folder=false; is_hold=false; is_sessions=false; previous=
  for word; do
    [ "$word" = proxy ] && is_proxy=true
    [ "$word" = hold ] && is_hold=true
    [ "$previous" = --folder ] && [ "$word" = '${proxy}' ] && is_folder=true
    [ "$previous" = --sessions ] && [ "$word" = '${sessions}' ] && is_sessions=true
    previous="$word"
  done
  recorded=
  if $is_proxy && $is_folder; then recorded='${proxyRecords}'; fi
  if $is_hold && $is_sessions; then recorded='${holdRecords}'; fi
  if [ -n "$recorded" ]; then
    shift 3
    "$@" < /dev/null > /dev/null 2>&1 &
    pid=$!
    if IFS= read -r stat < "/proc/$pid/stat"; then
      stat="\${stat##*) }"
      set -- $stat
      if [ "$2" = "$$" ]; then
        printf '%s %s\\n' "$pid" "\${20}" >> "$recorded"
        ${runRecordLine('"$pid"', '"${20}"')}
      fi
    fi
    exit 0
  fi
fi
exec /bin/sh "$@"
`;
}

/**
 * `systemctl --user` for the trierarch's unit, as systemd runs it: restart
 * and start run the unit's ExecStart with its Environment, detached, in a
 * clean environment with the user's HOME; stop ends that process alone
 * (KillMode=process); show answers its state and MainPID.
 */
function systemctlStandIn(at: { machine: string; home: string; nodeOptions?: string }): string {
  const state = join(at.machine, 'systemd');
  return `#!/bin/bash
state='${state}'
mkdir -p "$state"
echo "$*" >> "$state/calls.txt"
[ "$1" = --user ] && shift
command="$1"; shift
unit="\${1:-aeolus-trierarch.service}"
file='${join(at.home, '.config', 'systemd', 'user')}'/"$unit"
start_time() {
  local stat
  [ -r "/proc/$1/stat" ] || return 1
  IFS= read -r stat < "/proc/$1/stat"
  stat="\${stat##*) }"
  set -- $stat
  printf '%s' "\${20}"
}
pid() {
  local running started
  [ -f "$state/pid" ] && [ -f "$state/started" ] || return 1
  running="$(cat "$state/pid")"
  started="$(start_time "$running")" || return 1
  grep -qxF "$running $started" "$state/started" && kill -0 "$running" 2>/dev/null && echo "$running"
}
stop() {
  local running; running="$(pid)" || return 0
  kill -TERM "$running"
  for _ in $(seq ${String(STOP_WAIT_SECONDS * 10)}); do kill -0 "$running" 2>/dev/null || break; sleep 0.1; done
  rm -f "$state/pid"
}
start() {
  [ -f "$file" ] || { echo "Unit $unit not found." >&2; exit 5; }
  local line words=() environment=(HOME='${at.home}' PATH='${join(at.machine, 'bin')}:${join(at.machine, 'tools')}' USER="$USER" LANG=C.UTF-8 HTTPS_PROXY='${NO_NETWORK_PROXY}'${at.nodeOptions === undefined ? '' : ` NODE_OPTIONS='${at.nodeOptions}'`})
  while IFS= read -r line; do
    case "$line" in
      ExecStart=*) eval "words=(\${line#ExecStart=})" ;;
      Environment=*) eval "environment+=(\${line#Environment=})" ;;
    esac
  done < "$file"
  cd '${at.home}' || exit 1
  env -i "\${environment[@]}" setsid "\${words[@]}" < /dev/null >> "$state/trierarch.log" 2>&1 &
  local running=$!
  echo "$running" > "$state/pid"
  local started; started="$(start_time "$running")"
  printf '%s %s\n' "$running" "$started" >> "$state/started"
  ${runRecordLine('"$running"', '"$started"')}
}
case "$command" in
  daemon-reload|enable) ;;
  start) pid > /dev/null || start ;;
  restart) stop; start ;;
  stop) stop ;;
  disable) [ "$1" = --now ] && stop ;;
  show)
    if running="$(pid)"; then echo ActiveState=active; echo "MainPID=$running"; else echo ActiveState=inactive; echo MainPID=0; fi ;;
  *) echo "systemctl stand-in: no $command" >&2; exit 1 ;;
esac
`;
}

/** `journalctl` for the trierarch's unit: the journal is the file the stand-in systemd writes the service's output to. */
function journalctlStandIn(at: { machine: string }): string {
  return `#!/bin/bash
log='${join(at.machine, 'systemd', 'trierarch.log')}'
mkdir -p "$(dirname "$log")"
touch "$log"
lines=10
follow=
unit=
while [ $# -gt 0 ]; do
  case "$1" in
    --unit) unit="$2"; shift ;;
    --lines) lines="$2"; shift ;;
    --follow) follow=-F ;;
  esac
  shift
done
[ "$unit" = aeolus-trierarch.service ] || { echo "journalctl stand-in: no unit $unit" >&2; exit 1; }
exec tail -n "$lines" $follow "$log"
`;
}

/** `codex`: the commands init, detection and setup run answered as Codex answers them; `codex exec` runs fake-codex.ts in the folder. */
function codexStandIn(at: { machine: string; pluginData: string }): string {
  return `#!/bin/sh
machine='${at.machine}'
case "$1" in
  --version) echo 'codex-cli 0.163.0'; exit 0 ;;
  login) echo "$*" >> "$machine/codex-calls.txt"; echo 'Logged in using ChatGPT'; exit 0 ;;
  debug) echo "$*" >> "$machine/codex-calls.txt"; echo '{"models":[{"slug":"gpt-5.6-terra","visibility":"list"}]}'; exit 0 ;;
  app-server)
    [ -e "$machine/codex-untrusted-hook" ] && export FAKE_CODEX_UNTRUSTED_HOOK=1
    exec '${process.execPath}' '${join(CONTRACT_SUPPORT, 'fake-codex-app-server.ts')}' ;;
  plugin)
    echo "$*" >> "$machine/codex-calls.txt"
    codexHome="\${CODEX_HOME:-$HOME/.codex}"
    cache="$codexHome/plugins/cache/aeolus-fleet/aeolus-fleet"
    ref="$(cat "$machine/codex-marketplace-version" 2>/dev/null || cat "$machine/codex-ref" 2>/dev/null || echo 0.0.0)"
    versions() { ls "$cache" 2>/dev/null | grep -E '^[0-9]+\\.[0-9]+\\.[0-9]+$'; }
    install() { mkdir -p "$cache/$ref/.codex-plugin" && echo "{\\"name\\":\\"aeolus-fleet\\",\\"version\\":\\"$ref\\"}" > "$cache/$ref/.codex-plugin/plugin.json"; }
    case "$2 $3" in
      'marketplace add') [ "$5" = --ref ] && echo "\${6#v}" > "$machine/codex-ref" ;;
      'marketplace remove') [ -e "$machine/codex-deletes-plugin-data" ] && rm -rf "$codexHome/plugins/data" ;;
      'marketplace upgrade')
        if [ -n "$(versions)" ]; then
          for version in $(versions); do rm -rf "\${cache:?}/$version"; done
          if [ -e "$machine/codex-plugin-fails" ]; then echo 'Failed to reach github.com' >&2; exit 1; fi
          install
        fi ;;
      'add aeolus-fleet@aeolus-fleet') install ;;
    esac
    exit 0 ;;
esac
exec '${process.execPath}' '${join(CONTRACT_SUPPORT, 'fake-codex.ts')}' "$@" --plugin '${PLUGIN_ROOT}' '${at.pluginData}'
`;
}

/** `copilot`: a proven version, its models as its help on config lists them, no MCP server of its own, and a session run by fake-copilot.ts. */
function copilotStandIn(at: { machine: string; pluginData: string }): string {
  return `#!/bin/sh
machine='${at.machine}'
case "$1" in
  --version) echo 'GitHub Copilot CLI ${COPILOT_VERSION}.'; exit 0 ;;
  help)
    echo "$*" >> "$machine/copilot-calls.txt"
    printf '%s\\n' 'Configuration settings:' '' '  \`model\`: AI model to use for Copilot CLI.' '    - "claude-sonnet-4.5"' '    - "gpt-5"' ''
    exit 0 ;;
  mcp) echo '{"mcpServers":{}}'; exit 0 ;;
esac
exec '${process.execPath}' '${join(CONTRACT_SUPPORT, 'fake-copilot.ts')}' "$@" --plugin '${PLUGIN_ROOT}' '${at.pluginData}'
`;
}

async function git(args: readonly string[]): Promise<void> {
  const ran = await runProgram(['git', ...args], { cwd: tmpdir(), env: { ...GIT_ENV, PATH: '/usr/bin:/bin', HOME: tmpdir() } });
  if (ran.status !== 0) {
    throw new Error(`git ${args.join(' ')}: ${ran.stderr}`);
  }
}

/** The harnesses a machine may have installed, besides Claude Code, which every machine has. */
export type OtherHarness = 'codex' | 'copilot';

/** A machine with Claude Code installed and signed in, and the other harnesses given, a repository checked out, and no trierarch running. The command and timings default to the contract suite's choices. */
export async function aMachine(at: { others?: readonly OtherHarness[]; shouldDiagnoseHolds?: boolean; timings?: Timings; underTest?: readonly string[] } = {}): Promise<Machine> {
  const others = at.others ?? [];
  // In the run's short folder: the ship sockets under the machine's home are within the system's limit only for a short path.
  const root = aShortFolder(process.env);
  let remove: () => Promise<void> = () => { rmSync(root, { recursive: true, force: true }); return Promise.resolve(); };
  // A test that removes its machine itself is told what teardown found: the end of the test does not tell it twice.
  let isRemovedByTest = false;
  whenTestFinishes(() => (isRemovedByTest ? remove().catch(() => undefined) : remove()));
  const home = join(root, 'h');
  const machine = join(root, 'machine');
  const bin = join(machine, 'bin');
  mkdirSync(home);
  mkdirSync(bin, { recursive: true });
  const tools = join(machine, 'tools');
  linkSystemPrograms(tools);
  const pluginData = join(home, '.claude', 'plugins', 'data', 'aeolus-fleet-aeolus-fleet');
  const codexPluginData = join(home, '.codex', 'plugins', 'data', 'aeolus-fleet-aeolus-fleet');
  script(join(bin, 'claude'), claudeStandIn({ machine, home, pluginData }));
  script(join(bin, 'sh'), shStandIn({ machine, home }));
  script(join(bin, 'systemctl'), systemctlStandIn({ machine, home, ...(at.shouldDiagnoseHolds === true && { nodeOptions: `--import="${fileURLToPath(new URL('./hold-diagnostics.ts', import.meta.url))}"` }) }));
  script(join(bin, 'journalctl'), journalctlStandIn({ machine }));
  script(join(bin, 'ssh'), sshStandIn());
  script(join(bin, 'podman'), podmanStandIn({ machine }));
  script(join(bin, 'id'), idStandIn({ machine }));
  if (others.includes('codex')) {
    script(join(bin, 'codex'), codexStandIn({ machine, pluginData: codexPluginData }));
  }
  if (others.includes('copilot')) {
    script(join(bin, 'copilot'), copilotStandIn({ machine, pluginData: join(home, '.copilot', 'plugin-data', 'aeolus-fleet', 'aeolus-fleet') }));
    // The aeolus-fleet plugin as Copilot installs it: this repository's own.
    const installed = join(home, '.copilot', 'installed-plugins', 'aeolus-fleet');
    mkdirSync(installed, { recursive: true });
    symlinkSync(PLUGIN_ROOT, join(installed, 'aeolus-fleet'));
  }
  const repository = join(home, 'aeolus-fleet');
  await git(['init', '-q', '-b', 'main', repository]);
  writeFileSync(join(repository, 'README.md'), 'hello\n');
  await git(['-C', repository, 'add', '.']);
  await git(['-C', repository, 'commit', '-q', '-m', 'init']);
  const env = {
    HOME: home,
    XDG_CONFIG_HOME: join(home, '.config'),
    PATH: `${bin}:${tools}`,
    LANG: 'C.UTF-8',
    HTTPS_PROXY: NO_NETWORK_PROXY,
    ...GIT_ENV,
    // The aeolus-fleet plugin as Claude Code would have installed it: this repository's own.
    AEOLUS_PLUGIN_ROOT: PLUGIN_ROOT,
    AEOLUS_PLUGIN_DATA: pluginData,
    AEOLUS_CODEX_PLUGIN_ROOT: PLUGIN_ROOT,
    AEOLUS_CODEX_PLUGIN_DATA: codexPluginData,
    // init writes it into the service's unit, so the service runs at these timings too.
    ...timingVariablesOf(at.timings ?? 'shortened'),
  };
  const servicePid = (): number | undefined => {
    const file = join(machine, 'systemd', 'pid');
    return existsSync(file) ? Number(readFileSync(file, 'utf8').trim()) : undefined;
  };
  // A trierarch that is one file is copied, as an install puts it in the user's own folder; one run by an interpreter is run as it is.
  const command = at.underTest ?? TRIERARCH_UNDER_TEST;
  const [program = '', ...programWords] = command;
  const installed = join(home, '.local', 'bin', 'aeolus-trierarch');
  const isOneFile = programWords.length === 0;
  const underTest = isOneFile ? [installed] : command;
  if (isOneFile) {
    mkdirSync(dirname(installed), { recursive: true });
    copyFileSync(program, installed);
    chmodSync(installed, 0o755);
  }
  const programs = new Set<ChildProcess>();
  // The machine's record of each process it starts, by PID and start time: what its teardown may stop (#734).
  const startedRecord = join(machine, 'started-pids');
  const recordStarted = (pid: number | undefined): void => {
    const start = pid === undefined ? undefined : startOf(pid);
    if (pid !== undefined && start !== undefined) appendFileSync(startedRecord, `${String(pid)} ${start}\n`);
  };
  // Once teardown began, a command a timed-out test still launches would start after what teardown stops (#734): it starts none.
  let isTornDown = false;
  const refusal = (): Error => new Error('The machine\'s teardown began, as its test ended: it starts no command any more.');
  const launch = (words: readonly string[], at: { input?: string; as?: readonly string[]; env?: Readonly<Record<string, string>>; shouldRegisterCleanup?: boolean } = {}) =>
    runProgram([...(at.as ?? underTest), ...words], { cwd: home, env: { ...env, ...at.env }, ...(at.input !== undefined && { input: at.input }), ...(at.shouldRegisterCleanup === false && { shouldRegisterCleanup: false }), onStarted: (child) => { recordStarted(child.pid); programs.add(child); child.once('close', () => programs.delete(child)); } });
  const trierarch = (words: readonly string[], at: { input?: string; as?: readonly string[]; env?: Readonly<Record<string, string>>; shouldRegisterCleanup?: boolean } = {}) =>
    isTornDown ? Promise.reject(refusal()) : launch(words, at);
  const running = new Set<{ stop(): Promise<number> }>();
  const start = (words: readonly string[]): RunningCommand => {
    if (isTornDown) throw refusal();
    const [program = '', ...args] = [...underTest, ...words];
    const child = spawn(program, args, { cwd: home, env, stdio: ['ignore', 'pipe', 'pipe'] });
    recordTestProcess(child.pid);
    recordStarted(child.pid);
    let stdout = '';
    child.stdout.on('data', (chunk: Buffer) => {
      stdout += chunk.toString();
    });
    const ended = new Promise<number>((resolve) => {
      child.on('close', (code) => {
        resolve(code ?? 1);
      });
    });
    const command = {
      stop: () => {
        if (child.pid !== undefined && child.exitCode === null && child.signalCode === null) stopProcess(child.pid, process.pid);
        return ended;
      },
      stdout: () => stdout,
      interrupt: async () => {
        const descendants = child.pid === undefined ? [] : descendantsOf(child.pid);
        if (child.exitCode === null && child.signalCode === null) child.kill('SIGINT');
        const status = await Promise.race([ended, wait(1_000).then(() => undefined)]);
        if (status === undefined && child.pid !== undefined && child.exitCode === null && child.signalCode === null) stopProcess(child.pid, process.pid);
        stopDescendants(descendants);
        return status ?? ended;
      },
    };
    running.add(command);
    void ended.then(() => running.delete(command));
    return command;
  };
  let removing: Promise<void> | undefined;
  remove = () => {
    removing ??= (async () => {
      isTornDown = true;
      let left: string[];
      // What the machine's records name and what descends from it, as teardown goes: a process its stopped parent leaves is still the machine's.
      const records = ['started-pids', 'systemd/started', 'proxy-started-pids', 'hold-started-pids'].map((file) => join(machine, file));
      const seen = new Map<number, StartedProcess>();
      const look = (): void => {
        for (const process of liveTreesOf(records.flatMap(readRecord), procfs)) seen.set(process.pid, process);
      };
      look();
      const looking = setInterval(look, 50);
      const proxyFile = join(home, '.aeolus', 'trierarch', 'proxy', 'proxy.pid');
      const proxyPid = (): RecordedProcess | undefined => {
        const pid = existsSync(proxyFile) ? Number(readFileSync(proxyFile, 'utf8')) : 0;
        const recorded = recordProcess(pid);
        if (recorded === undefined) return undefined;
        try {
          const words = readFileSync(`/proc/${String(pid)}/cmdline`, 'utf8').split('\0');
          const folder = join(home, '.aeolus', 'trierarch', 'proxy');
          return words.includes('proxy') && words[words.indexOf('--folder') + 1] === folder ? recorded : undefined;
        } catch { return undefined; }
      };
      const started = join(machine, 'systemd', 'started');
      const proxy = proxyPid();
      try {
        await Promise.all([...running].map((command) => command.stop()));
        await Promise.all([...programs].map(async (child) => {
          const isGoing = (): boolean => child.pid !== undefined && child.exitCode === null && child.signalCode === null;
          if (!isGoing()) return;
          const ended = new Promise<void>((resolve) => { child.once('exit', () => { resolve(); }); });
          if (child.pid !== undefined) stopProcess(child.pid, process.pid);
          await ended;
        }));
        const uninstall = launch(['uninstall'], { shouldRegisterCleanup: false });
        let timer: NodeJS.Timeout | undefined;
        try {
          const didFinish = await Promise.race([
            uninstall.then(() => true),
            new Promise<false>((resolve) => { timer = setTimeout(() => { resolve(false); }, UNINSTALL_WAIT_MS); }),
          ]);
          if (!didFinish) {
            for (const child of programs) if (child.pid !== undefined) stopProcess(child.pid, process.pid);
            await uninstall;
          }
        } finally {
          clearTimeout(timer);
        }
      } finally {
        const services = existsSync(started) ? readFileSync(started, 'utf8').trim().split('\n').flatMap((line) => {
          const [pid = '', start = ''] = line.split(' ');
          const recorded = recordProcess(Number(pid));
          return recorded?.start === start ? [recorded] : [];
        }) : [];
        await Promise.all(services.map(stopRecorded));
        const holdRecords = join(machine, 'hold-started-pids');
        const holds = existsSync(holdRecords) ? readFileSync(holdRecords, 'utf8').trim().split('\n').flatMap((line) => {
          const [pid = '', start = ''] = line.split(' ');
          const recorded = recordProcess(Number(pid));
          return recorded?.start === start ? [recorded] : [];
        }) : [];
        await Promise.all(holds.map(stopRecordedTree));
        await stopHolds(home);
        const proxyRecords = join(machine, 'proxy-started-pids');
        const proxies = existsSync(proxyRecords) ? readFileSync(proxyRecords, 'utf8').trim().split('\n').flatMap((line) => {
          const [pid = '', start = ''] = line.split(' ');
          const recorded = recordProcess(Number(pid));
          return recorded?.start === start ? [recorded] : [];
        }) : [];
        await Promise.all([...proxies, proxy, proxyPid()].map(stopRecorded));
        // What the machine started and still runs once all the above ended was left by the test (#734): it fails.
        clearInterval(looking);
        look();
        left = await stopRecordedProcesses([...seen.values()], procfs);
        rmSync(root, { recursive: true, force: true });
      }
      if (left.length > 0) {
        throw new Error(`The test left ${String(left.length)} ${left.length === 1 ? 'process' : 'processes'} running under its machine, now stopped:\n${left.map((item) => `- ${item}`).join('\n')}`);
      }
    })();
    return removing;
  };
  return {
    home,
    machine,
    start,
    trierarchHome: join(home, '.aeolus', 'trierarch'),
    repository,
    pluginData,
    underTest,
    trierarch,
    toggle: (name, isOn) => {
      const file = join(machine, name);
      if (isOn) {
        writeFileSync(file, '');
      } else {
        rmSync(file, { force: true });
      }
    },
    refuseModel: (model) => {
      const file = join(machine, 'claude-refuses-model');
      if (model === undefined) {
        rmSync(file, { force: true });
      } else {
        writeFileSync(file, model);
      }
    },
    refuseCloudStarts: (reason) => {
      const file = join(machine, 'claude-cloud-refuses-start');
      if (reason === undefined) {
        rmSync(file, { force: true });
      } else {
        writeFileSync(file, `${reason}\n`);
      }
    },
    removeIdentity: async (folder, identityEnv = {}) => {
      const ran = await runProgram(['bash', join(PLUGIN_ROOT, 'scripts', 'aeolus-identity.sh'), 'delete'], { cwd: folder, env: { ...env, ...identityEnv } });
      if (ran.status !== 0) {
        throw new Error(`aeolus-identity.sh delete failed: ${ran.stdout}${ran.stderr}`);
      }
    },
    streamRateLimitEvent: (event) => {
      const file = join(machine, 'claude-rate-limit-event');
      if (event === undefined) {
        rmSync(file, { force: true });
      } else {
        writeFileSync(file, `${event}\n`);
      }
    },
    servicePid,
    serviceLog: () => readFileSync(join(machine, 'systemd', 'trierarch.log'), { encoding: 'utf8', flag: 'a+' }),
    containerRunOf: (container) => {
      const file = join(machine, 'containers', `${container}.run`);
      return existsSync(file) ? readFileSync(file, 'utf8').split('\n').slice(0, -1) : undefined;
    },
    callsOf: (harness) =>
      readFileSync(join(machine, `${harness}-calls.txt`), { encoding: 'utf8', flag: 'a+' })
        .split('\n')
        .filter((line) => line !== ''),
    remove: () => {
      isRemovedByTest = true;
      return remove();
    },
  };
}
