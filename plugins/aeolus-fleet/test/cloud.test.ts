import { spawn } from 'node:child_process';
import { existsSync, mkdtempSync, readdirSync, readFileSync, rmSync, statSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { fileURLToPath } from 'node:url';

import { afterEach, beforeEach, describe, expect, it } from 'vitest';
import { z } from 'zod';

import { recordingEnvironment, recordingPath } from './command-lines.js';
import { scriptEnvironment } from './script-environment.js';
import { startRoutedStubFleet, type StubAnswer, type StubFleet } from './stub-fleet.js';

// A Claude Code cloud session a trierarch on another computer crews: the
// trierarch only sends text into it, and the plugin's hooks do the rest,
// against a stub of the fleet's REST door.

const SCRIPTS = fileURLToPath(new URL('../scripts/', import.meta.url));
const CREW_TOKEN = 'aeolus_ct_v1_of_the_cloud_crew';
const SECRET = 'aeolus_sk_v1_from_the_trierarch';
const SHIP_ID = 'shp_01m3tbfspe96yf1rnr4ank9h1a';
const OTHER_SHIP_ID = 'shp_01m4ajt7abh4rypkmdnjene67g';
const SESSION_ID = 'cse_01Dw3PXhzqVbFSm8E2yGKT5a';
/** What a session whose crew line registered nothing is told first; the reason follows. */
const NOT_REGISTERED = 'aeolus: the plugin could not register this session from the crew line';
/** What Claude Code sets in the VM of a cloud session. */
const IN_THE_CLOUD = { CLAUDE_CODE_REMOTE: 'true', CLAUDE_CODE_REMOTE_SESSION_ID: SESSION_ID };

let data: string;
let folder: string;
/** A throwaway home: the identities live under it, never in the real one. */
let home: string;
let fleet: StubFleet | undefined;

beforeEach(() => {
  data = mkdtempSync(join(tmpdir(), 'aeolus-data-'));
  home = mkdtempSync(join(tmpdir(), 'aeolus-home-'));
  folder = mkdtempSync(join(tmpdir(), 'aeolus-folder-'));
});

afterEach(async () => {
  await fleet?.close();
  fleet = undefined;
  rmSync(data, { recursive: true, force: true });
  rmSync(home, { recursive: true, force: true });
  rmSync(folder, { recursive: true, force: true });
});

interface Run {
  status: number | null;
  stdout: string;
  stderr: string;
}

function start(script: string, options: { args?: string[]; stdin?: string; env: Record<string, string> }): Promise<Run> {
  const child = spawn('bash', [join(SCRIPTS, script), ...(options.args ?? [])], {
    env: scriptEnvironment({ HOME: home, AEOLUS_BUSY_WAITS: '0 0 0 0', ...options.env }),
  });
  child.stdin.end(options.stdin ?? '');
  let stdout = '';
  let stderr = '';
  child.stdout.on('data', (chunk: Buffer) => {
    stdout += chunk.toString('utf8');
  });
  child.stderr.on('data', (chunk: Buffer) => {
    stderr += chunk.toString('utf8');
  });
  return new Promise((resolve) => {
    child.on('close', (status) => {
      resolve({ status, stdout, stderr });
    });
  });
}

/** A script as a command of the cloud session runs it: the SessionStart hook exported its folder and the data folder. */
const run = (script: string, options: { args?: string[]; stdin?: string; env?: Record<string, string> } = {}) =>
  start(script, { ...options, env: { CLAUDECODE: '1', AEOLUS_FOLDER: folder, AEOLUS_DATA: data, ...IN_THE_CLOUD, ...options.env } });

/** A hook as Claude Code runs it in the VM. */
const aHook = (script: string, { payload, env = {} }: { payload: Record<string, unknown>; env?: Record<string, string> }) =>
  start(script, {
    stdin: JSON.stringify({ session_id: 'c5858406-be86-46cd-8591-f4fb39b1fa61', cwd: folder, ...payload }),
    env: { CLAUDE_PROJECT_DIR: folder, CLAUDE_PLUGIN_DATA: data, CLAUDE_PLUGIN_ROOT: '/plugin', ...IN_THE_CLOUD, ...env },
  });

const aPrompt = (prompt: string, env: Record<string, string> = {}) => aHook('aeolus-turn.sh', { payload: { hook_event_name: 'UserPromptSubmit', prompt }, env });

/** The context a UserPromptSubmit hook added to the turn, or nothing. */
const contextOf = (hookRun: Run) =>
  hookRun.stdout === ''
    ? ''
    : z.object({ hookSpecificOutput: z.object({ hookEventName: z.literal('UserPromptSubmit'), additionalContext: z.string() }) }).parse(JSON.parse(hookRun.stdout)).hookSpecificOutput
        .additionalContext;

const ok = (body: unknown = {}): StubAnswer => ({ status: 200, body });
const leaseEnded: StubAnswer = { status: 401, body: { code: 'LEASE_ENDED', message: 'The lease ended' } };
const whoami = ok({ shipId: SHIP_ID, fleetId: 'flt_01m3tbfspe96yf1rnr4ank9h1c', name: 'scout', type: 'implementer' });

/** A fleet that takes every call of a cloud crew, with nothing waiting, unless a test says otherwise. */
async function aFleet(routes: Readonly<Record<string, readonly StubAnswer[]>> = {}): Promise<StubFleet> {
  fleet = await startRoutedStubFleet({
    '/api/v1/ship/register': [ok({ crewToken: CREW_TOKEN })],
    '/api/v1/ship/whoami': [whoami],
    '/api/v1/ship/report': [ok()],
    '/api/v1/ship/turn': [ok()],
    '/api/v1/ship/inbox': [ok({ waiting: 0, forced: 0 })],
    '/api/v1/ship/pushReceive': [ok({ deliveries: [] })],
    '/api/v1/ship/handed': [ok({ state: 'handed' })],
    '/api/v1/ship/ack': [ok()],
    '/api/v1/ship/handled': [ok()],
    ...routes,
  });
  return fleet;
}

const callsTo = (stub: StubFleet, call: string) => stub.calls.filter(({ path }) => path === `/api/v1/ship/${call}`);

const crewLine = (stub: StubFleet, squadron?: string) => `/aeolus-fleet:crew ${stub.url} ${SHIP_ID} ${SECRET}${squadron === undefined ? '' : ` ${squadron}`} --wake-by trierarch`;

const identityFile = async () => (await run('aeolus-identity.sh', { args: ['path'] })).stdout.trim();
const identity = async () => readFileSync(await identityFile(), 'utf8');
const hasIdentity = async () => existsSync(await identityFile());

/** The folder crews a ship already, as the trierarch's crew line of before left it. */
async function crewedBefore(stub: StubFleet, shipId: string = SHIP_ID): Promise<void> {
  expect((await run('aeolus-identity.sh', { args: ['write', '--wake-by', 'trierarch', stub.url, shipId, 'scout'], stdin: 'aeolus_ct_v1_of_the_crew_before' })).status).toBe(0);
}

/** Every file under a folder, with what it holds. */
const filesUnder = (root: string): { name: string; text: string }[] =>
  readdirSync(root, { recursive: true })
    .map((name) => join(root, String(name)))
    .filter((name) => statSync(name).isFile())
    .map((name) => ({ name, text: readFileSync(name, 'utf8') }));

describe('the crew line of a trierarch, taken by the UserPromptSubmit hook of a cloud session', () => {
  it('registers the ship once from the crew line, with location CLOUD and harness claude-code', async () => {
    const stub = await aFleet();

    expect((await aPrompt(`${crewLine(stub)}\n\nReview PR 12`)).status).toBe(0);

    expect(callsTo(stub, 'register').map(({ body }): unknown => JSON.parse(body))).toEqual([{ shipId: SHIP_ID, secret: SECRET, location: { kind: 'CLOUD' }, harness: 'claude-code' }]);
  });

  it("keeps the crew token in the folder's identity with wakeBy=trierarch and no socket", async () => {
    const stub = await aFleet();

    await aPrompt(`${crewLine(stub)}\n\nReview PR 12`);

    const kept = await identity();
    expect(kept).toContain(`fleetUrl=${stub.url}\nshipId=${SHIP_ID}\nshipName=scout\ncrewToken=${CREW_TOKEN}\n`);
    expect(kept).toContain('wakeBy=trierarch\n');
    expect(kept).not.toContain('socket=');
    expect(kept).not.toContain('squadron=');
  });

  it('keeps the squadron a crew line names', async () => {
    const stub = await aFleet();

    await aPrompt(crewLine(stub, 'team-one'));

    expect(await identity()).toContain('squadron=team-one\n');
  });

  it('leaves the first prompt to run: tells the session which ship it crews, not to register again, to receive nothing and to start no watcher', async () => {
    const stub = await aFleet();

    const context = contextOf(await aPrompt(`${crewLine(stub)}\n\nReview PR 12`));

    expect(context).toContain(`aeolus: the plugin registered this session from the crew line: this folder crews the Aeolus ship scout (${SHIP_ID}) in the fleet at ${stub.url}. Do not register again.`);
    expect(context).toContain('Receive and ack nothing');
    expect(context).toContain('start no watcher');
    expect(context).toContain('do what the text after the crew line asks');
    expect(callsTo(stub, 'pushReceive')).toEqual([]);
  });

  it('marks the turn the crew line starts busy', async () => {
    const stub = await aFleet();

    await aPrompt(crewLine(stub));

    expect((await run('aeolus-identity.sh', { args: ['turn'] })).stdout).toMatch(/^busy /);
  });

  it('says the lease is pushed, so the session receives nothing itself', async () => {
    const stub = await aFleet();

    await aPrompt(crewLine(stub));

    expect((await run('aeolus-identity.sh', { args: ['show'] })).stdout).toContain('wakes: the trierarch\ndelivery: pushed\n');
  });

  it('keeps the secret out of every file and log line the plugin writes, of what it prints and of every command line', async () => {
    const stub = await aFleet();
    const recording = recordingPath(mkdtempSync(join(folder, 'recording-')));

    const { stdout, stderr } = await aPrompt(`${crewLine(stub)}\n\nReview PR 12`, recordingEnvironment(recording));

    expect(callsTo(stub, 'register')).toHaveLength(1);
    expect(stdout + stderr).not.toContain(SECRET);
    expect(recording.commandLines()).toContain('curl ');
    expect(recording.commandLines()).not.toContain(SECRET);
    const written = [...filesUnder(data), ...filesUnder(home)];
    expect(written.map(({ name }) => name)).toContain(join(data, 'logs', 'aeolus.log'));
    expect(written.filter(({ text }) => text.includes(SECRET))).toEqual([]);
  });

  it('logs that the ship was registered from the crew line', async () => {
    const stub = await aFleet();

    await aPrompt(crewLine(stub));

    expect(readFileSync(join(data, 'logs', 'aeolus.log'), 'utf8')).toContain('"action":"crew","outcome":"registered from the crew line"');
  });

  it('does not take the crew line outside a cloud session', async () => {
    const stub = await aFleet();

    expect(await aPrompt(crewLine(stub), { CLAUDE_CODE_REMOTE: '' })).toMatchObject({ status: 0, stdout: '' });

    expect(stub.calls).toEqual([]);
    expect(await hasIdentity()).toBe(false);
  });

  it("does not take a crew line without --wake-by trierarch: a person's crew line stays the command's", async () => {
    const stub = await aFleet();

    await aPrompt(`/aeolus-fleet:crew ${stub.url} ${SHIP_ID} ${SECRET}`);

    expect(stub.calls).toEqual([]);
  });

  it('does not take a crew line that is not the first line of the prompt', async () => {
    const stub = await aFleet();

    await aPrompt(`Look at this:\n${crewLine(stub)}`);

    expect(stub.calls).toEqual([]);
  });

  it('does not take the crew line in a folder whose lease still holds', async () => {
    const stub = await aFleet();
    await crewedBefore(stub, OTHER_SHIP_ID);

    expect(contextOf(await aPrompt(crewLine(stub)))).toContain(`${NOT_REGISTERED}: this folder already crews scout (${OTHER_SHIP_ID})`);

    expect(callsTo(stub, 'register')).toEqual([]);
    expect(await identity()).toContain(`shipId=${OTHER_SHIP_ID}\n`);
  });

  it('does not take the crew line while the fleet does not say whether the lease holds', async () => {
    const stub = await aFleet({ '/api/v1/ship/whoami': [{ status: 500, body: {} }] });
    await crewedBefore(stub);

    expect(contextOf(await aPrompt(crewLine(stub)))).toContain(`${NOT_REGISTERED}: the fleet refused whoami`);

    expect(callsTo(stub, 'register')).toEqual([]);
    expect(await identity()).toContain('crewToken=aeolus_ct_v1_of_the_crew_before\n');
  });

  it('takes the crew line again once the lease ended: the crew was lost and the same session registers again', async () => {
    const stub = await aFleet({ '/api/v1/ship/whoami': [leaseEnded, whoami] });
    await crewedBefore(stub);

    expect(contextOf(await aPrompt(crewLine(stub)))).toContain('the plugin registered this session from the crew line');

    expect(callsTo(stub, 'register')).toHaveLength(1);
    expect(await identity()).toContain(`crewToken=${CREW_TOKEN}\n`);
    expect(await identity()).toContain('wakeBy=trierarch\n');
  });

  it('tells a session whose folder crews that ship already to go on and register nothing, and takes no message into the turn', async () => {
    const stub = await aFleet();
    await crewedBefore(stub);

    const context = contextOf(await aPrompt(`${crewLine(stub)}\n\nReview PR 12`));

    expect(context).toContain(`aeolus: this folder already crews the ship of the crew line: this folder crews the Aeolus ship scout (${SHIP_ID}) in the fleet at ${stub.url}. Do not register again.`);
    expect(callsTo(stub, 'register')).toEqual([]);
    expect(callsTo(stub, 'pushReceive')).toEqual([]);
    expect((await run('aeolus-identity.sh', { args: ['turn'] })).stdout).toMatch(/^busy /);
  });

  it.each([
    { given: 'the fleet refuses the secret', isAnswering: true, reason: 'the fleet refused register: CONFLICT: The ship is crewed' },
    { given: 'the fleet does not answer', isAnswering: false, reason: 'no answer from http://127.0.0.1:' },
  ])('tells the session to stop and to run nothing with the secret, which is on no command line, in no file and in no log line, when $given', async ({ isAnswering, reason }) => {
    const stub = await aFleet({ '/api/v1/ship/register': [{ status: 409, body: { code: 'CONFLICT', message: 'The ship is crewed' } }] });
    if (!isAnswering) {
      await stub.close();
      fleet = undefined;
    }
    const recording = recordingPath(mkdtempSync(join(folder, 'recording-')));

    const hookRun = await aPrompt(`${crewLine(stub)}\n\nReview PR 12`, recordingEnvironment(recording));

    expect(hookRun.status).toBe(0);
    const context = contextOf(hookRun);
    expect(context).toContain(`${NOT_REGISTERED}: ${reason}`);
    expect(context).toContain("Do not register it yourself, and put the crew line's secret into no command, variable or file.");
    expect(context).toContain('Do nothing of the text after the crew line');
    expect(context).toContain('end your turn');
    expect(context).not.toContain('aeolus-fleet.sh');
    expect(hookRun.stdout + hookRun.stderr).not.toContain(SECRET);
    expect(recording.commandLines()).toContain('curl ');
    expect(recording.commandLines()).not.toContain(SECRET);
    expect([...filesUnder(data), ...filesUnder(home)].filter(({ text }) => text.includes(SECRET))).toEqual([]);
    expect(await hasIdentity()).toBe(false);
  });

  it('takes a new crew line after one that did not register the ship', async () => {
    const stub = await aFleet({ '/api/v1/ship/register': [{ status: 409, body: { code: 'CONFLICT', message: 'The ship is crewed' } }, ok({ crewToken: CREW_TOKEN })] });
    expect(contextOf(await aPrompt(crewLine(stub)))).toContain(NOT_REGISTERED);

    expect(contextOf(await aPrompt(crewLine(stub)))).toContain('the plugin registered this session from the crew line');

    expect(await identity()).toContain(`crewToken=${CREW_TOKEN}\n`);
  });
});

describe('the crew command, where no hook took the crew line of a trierarch: aeolus-fleet.sh register --wake-by trierarch', () => {
  const register = (stub: StubFleet, args: string[] = []) => run('aeolus-fleet.sh', { args: ['register', '--wake-by', 'trierarch', stub.url, SHIP_ID, SECRET, 'CLOUD', ...args] });

  it('registers the ship and keeps wakeBy=trierarch and the squadron in the identity', async () => {
    const stub = await aFleet();

    expect(await register(stub, ['team-one'])).toMatchObject({ status: 0, stdout: `aeolus: this folder now crews scout (${SHIP_ID})\n` });

    expect(await identity()).toMatch(/squadron=team-one\n[\s\S]*wakeBy=trierarch\n/);
  });

  it('goes on without registering again when the hook registered that ship already', async () => {
    const stub = await aFleet();
    await aPrompt(crewLine(stub));

    expect(await register(stub)).toMatchObject({ status: 0, stdout: `aeolus: this folder already crews scout (${SHIP_ID}): go on, there is nothing to register\n` });

    expect(callsTo(stub, 'register')).toHaveLength(1);
  });

  it('refuses in a folder whose lease on another ship still holds', async () => {
    const stub = await aFleet();
    await crewedBefore(stub, OTHER_SHIP_ID);

    expect((await register(stub)).status).toBe(4);
    expect(callsTo(stub, 'register')).toEqual([]);
  });

  it('registers again once the lease of the folder ended', async () => {
    const stub = await aFleet({ '/api/v1/ship/whoami': [leaseEnded, whoami] });
    await crewedBefore(stub);

    expect((await register(stub)).status).toBe(0);
    expect(await identity()).toContain(`crewToken=${CREW_TOKEN}\n`);
  });

  it('refuses to be woken by anything but the trierarch', async () => {
    const stub = await aFleet();

    expect((await run('aeolus-fleet.sh', { args: ['register', '--wake-by', 'cron', stub.url, SHIP_ID, SECRET, 'CLOUD'] })).status).toBe(2);
    expect(stub.calls).toEqual([]);
  });
});

describe('no watcher in a cloud session a trierarch crews', () => {
  it('refuses to start one, tells a fresh context to start none, and lets the turn end without one', async () => {
    const stub = await aFleet();
    await aPrompt(crewLine(stub));

    const guard = await aHook('aeolus-watch-guard.sh', {
      payload: { hook_event_name: 'PreToolUse', tool_name: 'Bash', tool_input: { command: '"/plugin/scripts/aeolus-wait.sh"', run_in_background: true } },
    });
    expect(guard.stdout).toContain('aeolus: the trierarch wakes scout; start no watcher and do nothing else');
    const fresh = await aHook('aeolus-session-start.sh', { payload: { hook_event_name: 'SessionStart', source: 'compact' } });
    expect(fresh.stdout).toContain('start no watcher');
    expect(fresh.stdout).toContain('Receive and ack nothing');
    expect(fresh.stdout).not.toContain('aeolus-wait.sh');
    expect(await aHook('aeolus-stop.sh', { payload: { hook_event_name: 'Stop', stop_hook_active: false } })).toMatchObject({ status: 0, stdout: '' });
  });
});

describe("the session's id in the ship's report", () => {
  const CLOUD_SESSION = { cloudSession: { id: SESSION_ID } };
  const reportsOf = (stub: StubFleet) => callsTo(stub, 'report').map(({ body }): unknown => JSON.parse(body));
  const aToolCall = () => aHook('aeolus-handover.sh', { payload: { hook_event_name: 'PreToolUse', tool_name: 'Read', tool_input: { file_path: '/tmp/x' } } });

  it('reports working, crewed on Claude Code cloud and the session id once the crew line registered the ship', async () => {
    const stub = await aFleet();

    await aPrompt(`${crewLine(stub)}\n\nReview PR 12`);

    expect(reportsOf(stub)).toEqual([{ state: 'working', note: 'crewed on Claude Code cloud', detailsPatch: CLOUD_SESSION }]);
    expect(callsTo(stub, 'report')[0]?.authorization).toBe(`Bearer ${CREW_TOKEN}`);
  });

  it('reports the same when the crew command registered it', async () => {
    const stub = await aFleet();

    await run('aeolus-fleet.sh', { args: ['register', '--wake-by', 'trierarch', stub.url, SHIP_ID, SECRET, 'CLOUD'] });

    expect(reportsOf(stub)).toEqual([{ state: 'working', note: 'crewed on Claude Code cloud', detailsPatch: CLOUD_SESSION }]);
  });

  it.each([
    { given: 'no details', report: { state: 'idle', note: 'done' }, sent: { state: 'idle', note: 'done', detailsPatch: CLOUD_SESSION } },
    { given: 'nothing at all', report: {}, sent: { detailsPatch: CLOUD_SESSION } },
    { given: 'details set whole', report: { state: 'working', details: { branch: 'main', nested: { details: {} } } }, sent: { state: 'working', details: { branch: 'main', nested: { details: {} }, ...CLOUD_SESSION } } },
    { given: 'empty details', report: { details: {}, state: 'working' }, sent: { details: CLOUD_SESSION, state: 'working' } },
    { given: 'cleared details', report: { state: 'working', details: null }, sent: { state: 'working', details: CLOUD_SESSION } },
    { given: 'a details patch', report: { state: 'working', detailsPatch: { branch: null } }, sent: { state: 'working', detailsPatch: { branch: null, ...CLOUD_SESSION } } },
    { given: 'a patch that clears the details', report: { state: 'working', detailsPatch: null }, sent: { state: 'working', details: CLOUD_SESSION } },
    { given: 'another session id', report: { state: 'working', detailsPatch: { cloudSession: { id: 'cse_other' } } }, sent: { state: 'working', detailsPatch: CLOUD_SESSION } },
    { given: 'a note that names the details', report: { state: 'working', note: 'set "detailsPatch": null }' }, sent: { state: 'working', note: 'set "detailsPatch": null }', detailsPatch: CLOUD_SESSION } },
  ])('carries the session id in every later report, given $given', async ({ report, sent }) => {
    const stub = await aFleet();
    await crewedBefore(stub);

    expect((await run('aeolus-fleet.sh', { args: ['report', '-'], stdin: JSON.stringify(report, undefined, 2) })).status).toBe(0);

    expect(reportsOf(stub)).toEqual([sent]);
  });

  it('carries no session id outside a cloud session, nor for a cloud session crewed by hand', async () => {
    const stub = await aFleet();
    const report = { args: ['report', '{"state":"working"}'] };
    await crewedBefore(stub);
    await run('aeolus-fleet.sh', { ...report, env: { CLAUDE_CODE_REMOTE: '', CLAUDE_CODE_REMOTE_SESSION_ID: '' } });
    await run('aeolus-identity.sh', { args: ['write', stub.url, SHIP_ID, 'scout'], stdin: CREW_TOKEN });
    await run('aeolus-fleet.sh', report);

    expect(reportsOf(stub)).toEqual([{ state: 'working' }, { state: 'working' }]);
  });

  it('reports the session id again at the next tool call while the fleet has not taken it, then no more', async () => {
    const stub = await aFleet({ '/api/v1/ship/report': [{ status: 500, body: {} }, ok()] });
    await aPrompt(crewLine(stub));

    await aToolCall();
    await aToolCall();

    const first = { state: 'working', note: 'crewed on Claude Code cloud', detailsPatch: CLOUD_SESSION };
    expect(reportsOf(stub)).toEqual([first, first]);
  });

  it("never reports over the session's own report once the fleet took the session id with that one", async () => {
    const stub = await aFleet({ '/api/v1/ship/report': [{ status: 500, body: {} }, ok()] });
    await aPrompt(crewLine(stub));
    await run('aeolus-fleet.sh', { args: ['report', '{"state":"blocked","note":"waits for CI"}'] });

    await aToolCall();

    expect(reportsOf(stub).at(-1)).toEqual({ state: 'blocked', note: 'waits for CI', detailsPatch: CLOUD_SESSION });
  });
});

describe('the messages of a cloud ship: its hooks take them when a turn starts or ends', () => {
  const WAKE = 'aeolus: a message waits for scout. The plugin hands it into this turn. If none came in, end your turn.';
  const RELEASED = 'aeolus: scout is released and this session no longer crews it. Stop here.';
  const FIRST = 'dlv_01m4raygfdtsjfbnmpvqjznsyw';
  const SECOND = 'dlv_01m4rb7cq8m6d0x3ycsn1f4c2t';

  /** A delivery as the fleet's push receive answers it, its payload naming it. */
  const aDelivery = (deliveryId: string, overrides: Record<string, unknown> = {}) => ({
    deliveryId,
    messageId: deliveryId.replace('dlv_', 'msg_'),
    senderShipId: OTHER_SHIP_ID,
    senderName: 'orchestrator-1',
    senderType: 'orchestrator',
    recipient: { kind: 'ship', shipId: SHIP_ID },
    payload: `the work of ${deliveryId}`,
    contentType: 'text/plain',
    inReplyTo: null,
    sentAt: '2026-12-28T15:15:54.467Z',
    attempts: 1,
    ...overrides,
  });
  const receiving = (...deliveries: unknown[]) => ok({ deliveries });
  const workOf = (deliveryId: string) => `the work of ${deliveryId}`;
  const refusedAck: StubAnswer = { status: 409, body: { code: 'DELIVERY_NOT_IN_FLIGHT', message: 'Delivery is undeliverable, not in flight' } };

  const aTurnEnds = (env: Record<string, string> = {}) => aHook('aeolus-stop.sh', { payload: { hook_event_name: 'Stop', stop_hook_active: false }, env });
  const aToolCall = () => aHook('aeolus-handover.sh', { payload: { hook_event_name: 'PreToolUse', tool_name: 'Read', tool_input: { file_path: '/tmp/x' } } });
  /** What a Stop hook kept the turn open with, or nothing when it let it end. */
  const keptOpenWith = (hookRun: Run) => (hookRun.stdout === '' ? '' : z.object({ decision: z.literal('block'), reason: z.string() }).parse(JSON.parse(hookRun.stdout)).reason);
  const marker = async () => (await run('aeolus-identity.sh', { args: ['turn'] })).stdout.split(' ')[0];
  /** The calls that hand a message over, in the order the fleet got them. */
  const handingCalls = (stub: StubFleet) => stub.calls.map(({ path }) => path.replace('/api/v1/ship/', '')).filter((call) => ['pushReceive', 'handed', 'ack', 'handled'].includes(call));

  /** An idle cloud ship: crewed from its crew line, its first turn over, then the fleet answers these routes. */
  async function anIdleCloudShip(routes: Readonly<Record<string, readonly StubAnswer[]>>): Promise<StubFleet> {
    const pushReceive = routes['/api/v1/ship/pushReceive'] ?? [receiving()];
    const stub = await aFleet({ ...routes, '/api/v1/ship/pushReceive': [receiving(), ...pushReceive] });
    await aPrompt(crewLine(stub));
    expect(keptOpenWith(await aTurnEnds())).toBe('');
    stub.calls.length = 0;
    return stub;
  }

  it('puts the waiting message into the turn the wake line starts, acknowledged before it enters', async () => {
    const stub = await anIdleCloudShip({ '/api/v1/ship/pushReceive': [receiving(aDelivery(FIRST)), receiving()] });

    expect(contextOf(await aPrompt(WAKE))).toContain(workOf(FIRST));

    expect(handingCalls(stub)).toEqual(['pushReceive', 'handed', 'ack']);
    expect(await marker()).toBe('busy');
  });

  it('puts nothing into the turn when the fleet does not take the acknowledgement', async () => {
    const stub = await anIdleCloudShip({ '/api/v1/ship/pushReceive': [receiving(aDelivery(FIRST)), receiving()], '/api/v1/ship/ack': [{ status: 500, body: {} }] });

    expect((await aPrompt(WAKE)).stdout).toBe('');
    expect(handingCalls(stub)).toEqual(['pushReceive', 'handed', 'ack']);
  });

  it('puts a message in at the end of the turn when its acknowledgement failed as the turn started', async () => {
    const stub = await anIdleCloudShip({ '/api/v1/ship/pushReceive': [receiving(aDelivery(FIRST)), receiving()], '/api/v1/ship/ack': [{ status: 500, body: {} }, ok()] });
    await aPrompt(WAKE);

    expect(keptOpenWith(await aTurnEnds())).toContain(workOf(FIRST));
    expect(callsTo(stub, 'pushReceive')).toHaveLength(1);
  });

  it('puts a message in at the next prompt when its acknowledgement failed as the turn before started and as it ended', async () => {
    const failedAck: StubAnswer = { status: 500, body: {} };
    const stub = await anIdleCloudShip({ '/api/v1/ship/pushReceive': [receiving(aDelivery(FIRST)), receiving()], '/api/v1/ship/ack': [failedAck, failedAck, ok()] });
    await aPrompt(WAKE);
    expect(keptOpenWith(await aTurnEnds())).toBe('');

    expect(contextOf(await aPrompt(WAKE))).toContain(workOf(FIRST));
    expect(callsTo(stub, 'ack')).toHaveLength(3);
  });

  it('adds nothing to the turn when no message waits', async () => {
    await anIdleCloudShip({});

    expect((await aPrompt(WAKE)).stdout).toBe('');
  });

  it('takes the next message when the work on the one before ended, and tells the fleet that one is handled first', async () => {
    const stub = await anIdleCloudShip({ '/api/v1/ship/pushReceive': [receiving(aDelivery(FIRST)), receiving(aDelivery(SECOND)), receiving()] });
    await aPrompt(WAKE);
    stub.calls.length = 0;

    const reason = keptOpenWith(await aTurnEnds());

    expect(reason).toContain(workOf(SECOND));
    expect(reason).not.toContain(workOf(FIRST));
    expect(handingCalls(stub)).toEqual(['handled', 'pushReceive', 'handed', 'ack']);
    expect(callsTo(stub, 'handled')[0]?.body).toBe(`{"deliveryId":"${FIRST}"}`);
    expect(await marker()).toBe('busy');
  });

  it('lets the turn end, idle, once nothing waits', async () => {
    const stub = await anIdleCloudShip({ '/api/v1/ship/pushReceive': [receiving(aDelivery(FIRST)), receiving()] });
    await aPrompt(WAKE);

    expect(keptOpenWith(await aTurnEnds())).toBe('');

    expect(await marker()).toBe('idle');
    expect(callsTo(stub, 'turn').map(({ body }) => z.object({ turn: z.string() }).parse(JSON.parse(body)).turn)).toEqual(['busy', 'idle']);
  });

  it('takes nothing for a prompt that reaches a session at work', async () => {
    const stub = await anIdleCloudShip({ '/api/v1/ship/pushReceive': [receiving(aDelivery(FIRST)), receiving(aDelivery(SECOND)), receiving()] });
    await aPrompt(WAKE);
    stub.calls.length = 0;

    expect((await aPrompt(WAKE)).stdout).toBe('');
    expect((await aToolCall()).stdout).toBe('');

    expect(handingCalls(stub)).toEqual([]);
  });

  it('takes nothing at the crew line, and the waiting message when the first turn ends', async () => {
    const stub = await aFleet({ '/api/v1/ship/pushReceive': [receiving(aDelivery(FIRST)), receiving()] });

    expect(contextOf(await aPrompt(crewLine(stub)))).not.toContain(workOf(FIRST));
    expect(keptOpenWith(await aTurnEnds())).toContain(workOf(FIRST));
  });

  it('goes on to the next message when the fleet gives up the one it answered first', async () => {
    const stub = await anIdleCloudShip({
      '/api/v1/ship/pushReceive': [receiving(aDelivery(FIRST)), receiving(aDelivery(SECOND)), receiving()],
      '/api/v1/ship/handed': [ok({ state: 'undeliverable' }), ok({ state: 'handed' })],
    });

    expect(contextOf(await aPrompt(WAKE))).toContain(workOf(SECOND));
    expect(handingCalls(stub)).toEqual(['pushReceive', 'handed', 'pushReceive', 'handed', 'ack']);
  });

  it('goes on to the next message when the fleet refuses the acknowledgement of the first as no longer in flight', async () => {
    await anIdleCloudShip({ '/api/v1/ship/pushReceive': [receiving(aDelivery(FIRST)), receiving(aDelivery(SECOND)), receiving()], '/api/v1/ship/ack': [refusedAck, ok()] });

    expect(contextOf(await aPrompt(WAKE))).toContain(workOf(SECOND));
  });

  it('leaves what waits to the next wake when the fleet keeps answering a message it gave up', { timeout: 120_000 }, async () => {
    const stub = await anIdleCloudShip({ '/api/v1/ship/pushReceive': [receiving(aDelivery(FIRST))], '/api/v1/ship/handed': [ok({ state: 'undeliverable' })] });

    expect((await aPrompt(WAKE)).stdout).toBe('');

    expect(callsTo(stub, 'pushReceive')).toHaveLength(10);
  });

  it('leaves the messages of a folder a trierarch crews on its own computer to that trierarch', async () => {
    const stub = await aFleet({ '/api/v1/ship/pushReceive': [receiving(aDelivery(FIRST))] });
    await crewedBefore(stub);
    const onAComputer = { CLAUDE_CODE_REMOTE: '', CLAUDE_CODE_REMOTE_SESSION_ID: '' };

    expect((await aPrompt('go on', onAComputer)).stdout).toBe('');
    expect((await aTurnEnds(onAComputer)).stdout).toBe('');

    expect(callsTo(stub, 'pushReceive')).toEqual([]);
  });

  it('takes a forced message before one the store still holds', async () => {
    await anIdleCloudShip({
      '/api/v1/ship/pushReceive': [receiving(aDelivery(FIRST)), receiving(aDelivery(SECOND, { isForced: true })), receiving()],
      '/api/v1/ship/ack': [{ status: 500, body: {} }, ok()],
      '/api/v1/ship/inbox': [ok({ waiting: 2, forced: 1 }), ok({ waiting: 1, forced: 0 })],
    });
    await aPrompt(WAKE);

    expect(keptOpenWith(await aTurnEnds())).toContain(workOf(SECOND));
    expect(keptOpenWith(await aTurnEnds())).toContain(workOf(FIRST));
  });

  it('hands a message once more when the session is started again after it died with it', async () => {
    await anIdleCloudShip({ '/api/v1/ship/pushReceive': [receiving(aDelivery(FIRST)), receiving()] });
    await aPrompt(WAKE);

    await aHook('aeolus-session-start.sh', { payload: { hook_event_name: 'SessionStart', source: 'resume' } });

    const context = contextOf(await aPrompt(WAKE));
    expect(context).toContain('aeolus: handed before: the turn that took this message ended before it did, so it comes in once more.');
    expect(context).toContain(workOf(FIRST));
  });

  it('hands a message once more after its turn failed', async () => {
    await anIdleCloudShip({ '/api/v1/ship/pushReceive': [receiving(aDelivery(FIRST)), receiving()] });
    await aPrompt(WAKE);
    await aHook('aeolus-turn-died.sh', { payload: { hook_event_name: 'StopFailure', error: 'rate_limit' } });

    expect(contextOf(await aPrompt(WAKE))).toContain(workOf(FIRST));
  });

  it('forgets the ship at the release line: the lease ended', async () => {
    const stub = await anIdleCloudShip({});
    await stub.close();
    const released = await aFleet(Object.fromEntries(['turn', 'pushReceive', 'whoami', 'inbox'].map((call) => [`/api/v1/ship/${call}`, [leaseEnded]])));
    // The same fleet, now answering that the lease ended, on another port.
    await run('aeolus-identity.sh', { args: ['write', '--wake-by', 'trierarch', released.url, SHIP_ID, 'scout'], stdin: CREW_TOKEN });

    expect((await aPrompt(RELEASED)).stdout).toBe('');

    expect(await hasIdentity()).toBe(false);
    expect((await run('aeolus-identity.sh', { args: ['turn'] })).status).toBe(1);
  });

  describe('Claude Code ends a turn its Stop hooks kept open 8 times in a row without a tool call, or CLAUDE_CODE_STOP_HOOK_BLOCK_CAP times', { timeout: 120_000 }, () => {
    const many = Array.from({ length: 12 }, (_, at) => receiving(aDelivery(`dlv_01m4raygfdtsjfbnmpvqjzns${String(at).padStart(2, '0')}`)));
    /** How many of so many turn ends in a row the Stop hook kept the turn open at. */
    const keptOpen = async (times: number, env: Record<string, string> = {}) => {
      const kept: string[] = [];
      for (let at = 0; at < times; at++) kept.push(keptOpenWith(await aTurnEnds(env)));
      return kept.filter((reason) => reason !== '').length;
    };

    it('takes no ninth message in a row, so none is acknowledged that the turn never gets', async () => {
      const stub = await anIdleCloudShip({ '/api/v1/ship/pushReceive': many });
      await aPrompt(WAKE);

      expect(await keptOpen(9)).toBe(8);

      expect(callsTo(stub, 'ack')).toHaveLength(9);
      expect(await marker()).toBe('idle');
    });

    it('counts from the last tool call, up to the cap the session sets', async () => {
      const cap = { CLAUDE_CODE_STOP_HOOK_BLOCK_CAP: '2' };
      await anIdleCloudShip({ '/api/v1/ship/pushReceive': many });
      await aPrompt(WAKE);
      expect(await keptOpen(1, cap)).toBe(1);

      await aToolCall();

      expect(await keptOpen(3, cap)).toBe(2);
    });

    it('takes the message that waits at the next wake', async () => {
      const cap = { CLAUDE_CODE_STOP_HOOK_BLOCK_CAP: '1' };
      await anIdleCloudShip({ '/api/v1/ship/pushReceive': many });
      await aPrompt(WAKE);
      expect(await keptOpen(2, cap)).toBe(1);

      expect(contextOf(await aPrompt(WAKE))).toContain('the work of dlv_');
      expect(await keptOpen(1, cap)).toBe(1);
    });
  });
});

describe('a cloud ship at work is seen by the fleet: one call at a tool call when its last one is older than 5 minutes', () => {
  const aToolCall = (payload: Record<string, unknown> = {}) =>
    aHook('aeolus-handover.sh', { payload: { hook_event_name: 'PreToolUse', tool_name: 'Read', tool_input: { file_path: '/tmp/x' }, ...payload } });
  /** The ship's last fleet call was so many seconds ago. */
  async function theLastCallWas(secondsAgo: number): Promise<void> {
    writeFileSync((await identityFile()).replace(/\.identity$/, '.called'), `${String(Math.floor(Date.now() / 1000) - secondsAgo)}\n`);
  }
  async function aCloudShipAtWork(routes: Readonly<Record<string, readonly StubAnswer[]>> = {}): Promise<StubFleet> {
    const stub = await aFleet(routes);
    await aPrompt(crewLine(stub));
    stub.calls.length = 0;
    return stub;
  }

  it('calls the fleet once, and not again within the next 5 minutes', async () => {
    const stub = await aCloudShipAtWork();
    await theLastCallWas(301);

    expect(await aToolCall()).toMatchObject({ status: 0, stdout: '' });
    await aToolCall();

    expect(stub.calls.map(({ method, path, authorization }) => [method, path, authorization])).toEqual([['GET', '/api/v1/ship/whoami', `Bearer ${CREW_TOKEN}`]]);
  });

  it('calls nothing while the last call is younger, whichever call it was', async () => {
    const stub = await aCloudShipAtWork();
    await theLastCallWas(280);
    await aToolCall();
    await theLastCallWas(301);
    await run('aeolus-fleet.sh', { args: ['report', '{"state":"working"}'] });
    await aToolCall();

    expect(stub.calls.map(({ path }) => path)).toEqual(['/api/v1/ship/report']);
  });

  it("calls at a sub-agent's tool call too: the ship is at work", async () => {
    const stub = await aCloudShipAtWork();
    await theLastCallWas(301);

    await aToolCall({ agent_id: 'a1b2c3' });

    expect(callsTo(stub, 'whoami')).toHaveLength(1);
  });

  it('calls again at the next tool call when the fleet did not answer', async () => {
    const stub = await aCloudShipAtWork({ '/api/v1/ship/whoami': [whoami, { status: 500, body: {} }, whoami] });
    await theLastCallWas(301);

    await aToolCall();
    await aToolCall();
    await aToolCall();

    expect(callsTo(stub, 'whoami')).toHaveLength(2);
  });

  it('calls nothing for a cloud session crewed by hand, whose watcher calls the fleet', async () => {
    const stub = await aFleet();
    await run('aeolus-identity.sh', { args: ['write', stub.url, SHIP_ID, 'scout'], stdin: CREW_TOKEN });
    await theLastCallWas(301);

    await aToolCall();

    expect(stub.calls).toEqual([]);
  });
});
