/**
 * A stand-in for Claude Code cloud as the claude program reaches it, run by
 * Node as a program:
 *
 *   claude [--settings <json>] [--model <model>] --cloud <first message>
 *     starts a session on the repository and branch of the folder it runs in.
 *     As the claude program does, it starts one only from a terminal and in a
 *     folder its `.claude.json` trusts, and takes the cloud environment from
 *     `remote.defaultEnvironmentId` of the settings. The session runs on the
 *     model named, on its own default without one
 *   claude -p --cloud <session id> --output-format json
 *     puts one message from standard input into the session
 *
 * No capture stands behind it: it answers as docs/trierarch.md, "Claude Code
 * cloud", says the program does, which names what a run against a real cloud
 * environment showed and what is still assumed. Where the program waits for a
 * person (the trust question), the stand-in ends with a failure.
 *
 * Its first three arguments are the cloud's folder, the machine's folder and
 * the aeolus-fleet plugin's root. The cloud is apart from the computer that
 * runs the trierarch: `sessions.jsonl` holds each start (the session's id, the
 * repository and branch it started on, the environment and the model named), and each
 * session's folder holds its VM (`vm/`, with a home of its own) and the
 * messages that entered it (`turns.jsonl`: the message, what the plugin's
 * hooks added to its turn, and each message a hook kept the turn open with).
 *
 * A message is one turn, run to its end before the program answers: the
 * plugin's hooks run in the VM as Claude Code runs them there
 * (CLAUDE_CODE_REMOTE, CLAUDE_CODE_REMOTE_SESSION_ID): SessionStart in a new
 * VM, UserPromptSubmit with the message, then Stop until it lets the turn end.
 *
 * A session's own VM states its id as `cse_`; the start names it by its page,
 * `session_`, and a message is taken for either.
 *
 * A file in the machine's folder changes its answers:
 * `claude-cloud-refuses-start` holds the reason every start is refused with,
 * and with `claude-cloud-names-no-session` a start names neither the session's
 * id nor its page. A session whose `vm/` folder a test removed got a new VM:
 * its messages stay and nothing of the VM does.
 */
import { spawnSync } from 'node:child_process';
import { randomBytes } from 'node:crypto';
import { appendFileSync, existsSync, mkdirSync, readFileSync, realpathSync } from 'node:fs';
import { dirname, join } from 'node:path';

/** How often a Stop hook may keep one turn open before the stand-in ends it, so a hook that always does cannot hang a test. */
const STOPS_MAX = 20;

const [cloud = '', machine = '', plugin = '', ...words] = process.argv.slice(2);

/** A session's id as its VM states it; its page on claude.ai names the same session as `session_`. */
const pageOf = (sessionId: string): string => `https://claude.ai/code/${sessionId.replace(/^cse_/, 'session_')}`;

/** What git says of the folder the program runs in, or nothing when it fails. */
function git(args: readonly string[]): string {
  const ran = spawnSync('git', args, { encoding: 'utf8' });
  return ran.status === 0 ? ran.stdout.trim() : '';
}

/** A member of a hook's JSON answer that is text, read without trusting its shape. */
function textAt(answer: string, path: readonly string[]): string | undefined {
  let value: unknown;
  try {
    value = JSON.parse(answer);
  } catch {
    return undefined;
  }
  for (const name of path) {
    value = typeof value === 'object' && value !== null ? Reflect.get(value, name) : undefined;
  }
  return typeof value === 'string' ? value : undefined;
}

/** Runs one of the plugin's hooks in the session's VM, as Claude Code runs it there, and answers what it printed. */
function hook(at: { readonly sessionId: string; readonly script: string }, payload: Readonly<Record<string, unknown>>): string {
  const { sessionId, script } = at;
  const vm = join(cloud, sessionId, 'vm');
  const home = join(vm, 'home');
  const workspace = join(vm, 'workspace');
  const ran = spawnSync('bash', [join(plugin, 'scripts', script)], {
    cwd: workspace,
    input: JSON.stringify({ session_id: sessionId, cwd: workspace, ...payload }),
    // The VM is another computer: nothing of the trierarch's environment is in it but where its programs are.
    env: {
      PATH: process.env.PATH ?? '',
      LANG: 'C.UTF-8',
      HOME: home,
      CLAUDECODE: '1',
      CLAUDE_CODE_REMOTE: 'true',
      CLAUDE_CODE_REMOTE_SESSION_ID: sessionId,
      CLAUDE_PLUGIN_ROOT: plugin,
      CLAUDE_PLUGIN_DATA: join(home, '.claude', 'plugins', 'data', 'aeolus-fleet-aeolus-fleet'),
      CLAUDE_PROJECT_DIR: workspace,
    },
    encoding: 'utf8',
  });
  return ran.stdout;
}

/** One message into the session, as a turn run to its end. */
function turn(sessionId: string, message: string): void {
  const workspace = join(cloud, sessionId, 'vm', 'workspace');
  if (!existsSync(workspace)) {
    const isFirst = !existsSync(join(cloud, sessionId, 'turns.jsonl'));
    mkdirSync(workspace, { recursive: true });
    mkdirSync(join(cloud, sessionId, 'vm', 'home'), { recursive: true });
    hook({ sessionId, script: 'aeolus-session-start.sh' }, { hook_event_name: 'SessionStart', source: isFirst ? 'startup' : 'resume' });
  }
  const context = textAt(hook({ sessionId, script: 'aeolus-turn.sh' }, { hook_event_name: 'UserPromptSubmit', prompt: message }), ['hookSpecificOutput', 'additionalContext']) ?? '';
  const keptOpenWith: string[] = [];
  for (let stops = 0; stops < STOPS_MAX; stops++) {
    const answer = hook({ sessionId, script: 'aeolus-stop.sh' }, { hook_event_name: 'Stop', stop_hook_active: stops > 0 });
    const reason = textAt(answer, ['decision']) === 'block' ? textAt(answer, ['reason']) : undefined;
    if (reason === undefined) {
      break;
    }
    keptOpenWith.push(reason);
  }
  appendFileSync(join(cloud, sessionId, 'turns.jsonl'), `${JSON.stringify({ message, context, keptOpenWith })}\n`);
}

/** The real path of a folder, or the path itself where there is none. */
function realOf(folder: string): string {
  return existsSync(folder) ? realpathSync(folder) : folder;
}

/** The members of a value that is an object, read without trusting its shape; none of any other value. */
function membersOf(value: unknown): [string, unknown][] {
  return typeof value === 'object' && value !== null ? Object.entries(value) : [];
}

/** Whether the claude program's `.claude.json` trusts the folder: it has its trust question accepted, or a folder above it has and none between them, itself included, is a git repository, as Claude Code 2.1.358 reads it. */
function isTrusted(folder: string): boolean {
  const file = join(process.env.CLAUDE_CONFIG_DIR ?? process.env.HOME ?? '', '.claude.json');
  let claude: unknown;
  try {
    claude = JSON.parse(readFileSync(file, 'utf8'));
  } catch {
    return false;
  }
  const projects = membersOf(claude).find(([name]) => name === 'projects')?.[1];
  const accepted = membersOf(projects)
    .filter(([, project]) => membersOf(project).some(([name, value]) => name === 'hasTrustDialogAccepted' && value === true))
    .map(([path]) => realOf(path));
  for (let at = realOf(folder); ; at = dirname(at)) {
    if (accepted.includes(at)) {
      return true;
    }
    if (at === dirname(at) || existsSync(join(at, '.git'))) {
      return false;
    }
  }
}

/** Ends the start with a failure, saying why. */
function refuseStart(reason: string): never {
  process.stderr.write(`${reason}\n`);
  process.exit(1);
}

function start(message: string, named: { readonly settings: string | undefined; readonly model: string | undefined }): void {
  const { settings, model } = named;
  if (!process.stdin.isTTY || !process.stdout.isTTY) {
    refuseStart('Error: a cloud session is started from a terminal.');
  }
  if (!isTrusted(process.cwd())) {
    refuseStart('Do you trust the files in this folder?');
  }
  const refusal = join(machine, 'claude-cloud-refuses-start');
  if (existsSync(refusal)) {
    refuseStart(readFileSync(refusal, 'utf8').trimEnd());
  }
  const environment = settings === undefined ? undefined : textAt(settings, ['remote', 'defaultEnvironmentId']);
  const sessionId = `cse_${randomBytes(12).toString('hex')}`;
  mkdirSync(join(cloud, sessionId), { recursive: true });
  appendFileSync(
    join(cloud, 'sessions.jsonl'),
    `${JSON.stringify({
      id: sessionId,
      repository: git(['remote', 'get-url', 'origin']),
      branch: git(['rev-parse', '--abbrev-ref', 'HEAD']),
      ...(environment !== undefined && { environment }),
      ...(model !== undefined && { model }),
    })}\n`,
  );
  turn(sessionId, message);
  process.stdout.write(existsSync(join(machine, 'claude-cloud-names-no-session')) ? 'Created a cloud session.\n' : `Created a cloud session.\nView: ${pageOf(sessionId)}\n`);
}

function send(named: string, message: string): void {
  const sessionId = named.replace(/^session_/, 'cse_');
  if (!existsSync(join(cloud, sessionId))) {
    process.stderr.write(`No cloud session ${named} was found.\n`);
    process.exit(1);
  }
  turn(sessionId, message);
  process.stdout.write(`${JSON.stringify({ type: 'result', subtype: 'success', is_error: false, session_id: sessionId, url: pageOf(sessionId) })}\n`);
}

const cloudAt = words.indexOf('--cloud');
if (words[0] === '-p' && words[1] === '--cloud') {
  send(words[2] ?? '', readFileSync(0, 'utf8'));
} else if (cloudAt !== -1 && cloudAt === words.length - 2) {
  const named = (flag: string): string | undefined => {
    const at = words.indexOf(flag);
    return at !== -1 && at < cloudAt ? words[at + 1] : undefined;
  };
  start(words[cloudAt + 1] ?? '', { settings: named('--settings'), model: named('--model') });
} else {
  process.stderr.write(`claude cloud stand-in: no ${words.join(' ')}\n`);
  process.exit(2);
}
