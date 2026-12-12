import { execFileSync, spawn } from 'node:child_process';
import { createHash } from 'node:crypto';
import { mkdirSync, mkdtempSync, readFileSync, realpathSync, rmSync, statSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { createServer } from 'node:net';
import { join } from 'node:path';
import { fileURLToPath } from 'node:url';

import { FLEET_BUSY_WAITS_MS } from '@aeolus-fleet/common';
import { afterEach, beforeEach, describe, expect, it } from 'vitest';

import { startStubFleet, type StubAnswer, type StubFleet } from './stub-fleet.js';
import { scriptEnvironment } from './script-environment.js';

// aeolus-fleet.sh, the one door of a session's fleet calls: it registers with
// the crew line's secret and keeps the crew token in the folder's identity
// file, and every later call reads the token there, so the model never sees it.

const SCRIPTS = fileURLToPath(new URL('../scripts/', import.meta.url));
const CREW_TOKEN = 'aeolus_ct_v1_kept_out_of_sight';
const NEW_CREW_TOKEN = 'aeolus_ct_v1_of_the_new_crew';
const SECRET = 'aeolus_sk_v1_from_the_crew_line';
const SHIP_ID = 'shp_01m3tbfspe96yf1rnr4ank9h1a';
const DELIVERY_ID = 'dlv_01m3tbfspe96yf1rnr4ank9h1b';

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

/** Runs a script as a session's command does, without blocking the stub fleet in this process. */
function run(script: string, options: { args?: string[]; env?: Record<string, string>; stdin?: string } = {}): Promise<Run> {
  const child = spawn('bash', [join(SCRIPTS, script), ...(options.args ?? [])], {
    env: scriptEnvironment({ HOME: home, AEOLUS_FOLDER: folder, AEOLUS_DATA: data, ...options.env }),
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

async function crewedAt(answers: readonly StubAnswer[], squadron?: string): Promise<StubFleet> {
  const started = await startStubFleet(answers);
  const args = ['write', started.url, SHIP_ID, 'scout', ...(squadron === undefined ? [] : [squadron])];
  expect((await run('aeolus-identity.sh', { args, stdin: CREW_TOKEN })).status).toBe(0);
  return started;
}

async function identityFile(): Promise<string> {
  return (await run('aeolus-identity.sh', { args: ['path'] })).stdout.trim();
}

/** A Claude Code session's command: Claude Code sets CLAUDECODE in every shell it starts. */
const AS_CLAUDE_CODE = { CLAUDECODE: '1', CLAUDE_PLUGIN_ROOT: '', PLUGIN_ROOT: '', AEOLUS_HARNESS: '' };
/** A Codex skill's command that left out AEOLUS_HARNESS: no hook's plugin root, and none of Claude Code's variables. */
const AS_CODEX_COMMAND = { CLAUDECODE: '', CLAUDE_PLUGIN_ROOT: '', PLUGIN_ROOT: '', AEOLUS_HARNESS: '' };

const registered = { status: 200, body: { crewToken: CREW_TOKEN } };
/** The fleet's refusal while every pool connection is taken: nothing was stored (#542). */
const busy = { status: 503, body: { code: 'SERVICE_UNAVAILABLE', message: 'The fleet is busy; nothing was stored. Make the same call again (for send, with the same idempotency key).' } };
const whoami = { status: 200, body: { shipId: SHIP_ID, fleetId: 'flt_01m3tbfspe96yf1rnr4ank9h1c', name: 'scout', type: 'implementer' } };

function expectNoToken(result: Run): void {
  expect(result.stdout).not.toContain(CREW_TOKEN);
  expect(result.stderr).not.toContain(CREW_TOKEN);
}

describe('aeolus-fleet register', () => {
  it('registers from a Claude Code command with the secret, the location and the harness claude-code, and keeps the crew token in the identity file', async () => {
    fleet = await startStubFleet([registered, whoami]);

    const result = await run('aeolus-fleet.sh', { args: ['register', `${fleet.url}/`, SHIP_ID, SECRET, 'SERVER'], env: AS_CLAUDE_CODE });

    expect(result.status).toBe(0);
    expect(fleet.calls[0]).toEqual({
      method: 'POST',
      path: '/api/v1/ship/register',
      authorization: undefined,
      body: JSON.stringify({ shipId: SHIP_ID, secret: SECRET, location: { kind: 'SERVER' }, harness: 'claude-code' }),
    });
    expect(fleet.calls[1]).toMatchObject({ method: 'GET', path: '/api/v1/ship/whoami', authorization: `Bearer ${CREW_TOKEN}` });
    const identity = readFileSync(await identityFile(), 'utf8');
    expect(identity).toContain(`fleetUrl=${fleet.url}\n`);
    expect(identity).toContain(`shipId=${SHIP_ID}\nshipName=scout\ncrewToken=${CREW_TOKEN}\n`);
    expect(statSync(await identityFile()).mode & 0o777).toBe(0o600);
  });

  it('says which ship the folder now crews, and never shows the crew token or the secret', async () => {
    fleet = await startStubFleet([registered, whoami]);

    const result = await run('aeolus-fleet.sh', { args: ['register', fleet.url, SHIP_ID, SECRET, 'DEVICE'] });

    expect(result.stdout).toContain(`this folder now crews scout (${SHIP_ID})`);
    expectNoToken(result);
    expect(result.stdout).not.toContain(SECRET);
  });

  it('states a location of another kind with its words', async () => {
    fleet = await startStubFleet([registered, whoami]);

    await run('aeolus-fleet.sh', { args: ['register', fleet.url, SHIP_ID, SECRET, 'OTHER:a "lab" box'] });

    expect(JSON.parse(fleet.calls[0]?.body ?? '')).toMatchObject({ location: { kind: 'OTHER', description: 'a "lab" box' } });
  });

  it('states words with a tab and control characters as valid JSON', async () => {
    fleet = await startStubFleet([registered, whoami]);
    const description = 'a\tlab\rbox\u0001\u001f\nby the door';

    await run('aeolus-fleet.sh', { args: ['register', fleet.url, SHIP_ID, SECRET, `OTHER:${description}`] });

    expect(JSON.parse(fleet.calls[0]?.body ?? '')).toMatchObject({ location: { kind: 'OTHER', description } });
  });

  it('states the harness AEOLUS_HARNESS names, as a Codex session sets it', async () => {
    fleet = await startStubFleet([registered, whoami]);

    await run('aeolus-fleet.sh', { args: ['register', fleet.url, SHIP_ID, SECRET, 'DEVICE'], env: { AEOLUS_HARNESS: 'codex' } });

    expect(JSON.parse(fleet.calls[0]?.body ?? '')).toMatchObject({ harness: 'codex' });
  });

  it("states no harness from a command that cannot tell it, never a guess, and keeps the identity in the codex crews folder (#711, aeolus-fleet#1408)", async () => {
    fleet = await startStubFleet([registered, whoami]);
    const key = createHash('sha256').update(realpathSync(folder)).digest('hex').slice(0, 32);

    const result = await run('aeolus-fleet.sh', { args: ['register', fleet.url, SHIP_ID, SECRET, 'DEVICE'], env: AS_CODEX_COMMAND });

    expect(result.status).toBe(0);
    expect(JSON.parse(fleet.calls[0]?.body ?? '')).toEqual({ shipId: SHIP_ID, secret: SECRET, location: { kind: 'DEVICE' } });
    expect(readFileSync(join(home, '.aeolus', 'crews', 'codex', `${key}.identity`), 'utf8')).toContain(`crewToken=${CREW_TOKEN}\n`);
  });

  it("keeps a squadron member's squadron", async () => {
    fleet = await startStubFleet([registered, whoami]);

    await run('aeolus-fleet.sh', { args: ['register', fleet.url, SHIP_ID, SECRET, 'DEVICE', 'team-one'] });

    expect(readFileSync(await identityFile(), 'utf8')).toContain('squadron=team-one\n');
  });

  it('refuses a location that is not DEVICE, CLOUD, SERVER or OTHER with words, calling nothing', async () => {
    fleet = await startStubFleet([registered, whoami]);

    const result = await run('aeolus-fleet.sh', { args: ['register', fleet.url, SHIP_ID, SECRET, 'LAPTOP'] });

    expect(result.status).toBe(2);
    expect(fleet.calls).toEqual([]);
  });

  it('refuses while the folder already crews a ship, calling nothing', async () => {
    fleet = await crewedAt([registered, whoami]);

    const result = await run('aeolus-fleet.sh', { args: ['register', fleet.url, SHIP_ID, SECRET, 'DEVICE'], env: AS_CLAUDE_CODE });

    expect(result.status).toBe(4);
    expect(result.stdout).toContain('this folder already crews scout');
    expect(fleet.calls).toEqual([]);
  });

  it("says what the fleet refused, such as a ship another session crews, and keeps no identity", async () => {
    fleet = await startStubFleet([{ status: 409, body: { code: 'CONFLICT', message: 'This ship is crewed' } }]);

    const result = await run('aeolus-fleet.sh', { args: ['register', fleet.url, SHIP_ID, SECRET, 'DEVICE'] });

    expect(result.status).toBe(1);
    expect(result.stdout).toContain('CONFLICT: This ship is crewed');
    expect(statSync(await identityFile(), { throwIfNoEntry: false })).toBeUndefined();
  });

  it('keeps the crew token even when whoami then fails, named by the ship id, so the lease is not lost', async () => {
    fleet = await startStubFleet([registered, { status: 500, body: { code: 'INTERNAL_SERVER_ERROR', message: 'Failed' } }]);

    const result = await run('aeolus-fleet.sh', { args: ['register', fleet.url, SHIP_ID, SECRET, 'DEVICE'] });

    expect(result.status).toBe(0);
    expect(readFileSync(await identityFile(), 'utf8')).toContain(`shipName=${SHIP_ID}\ncrewToken=${CREW_TOKEN}\n`);
  });
});

describe('aeolus-fleet calls', () => {
  it('receives with the crew token from the identity file and prints what the fleet answers', async () => {
    const answer = { deliveries: [{ deliveryId: DELIVERY_ID, payload: 'hello' }] };
    fleet = await crewedAt([{ status: 200, body: answer }]);

    const result = await run('aeolus-fleet.sh', { args: ['receive', '{"max":10}'] });

    expect(result.status).toBe(0);
    expect(JSON.parse(result.stdout)).toEqual(answer);
    expect(fleet.calls).toEqual([{ method: 'POST', path: '/api/v1/ship/receive', authorization: `Bearer ${CREW_TOKEN}`, body: '{"max":10}' }]);
    expectNoToken(result);
  });

  it('receives one delivery when given no input', async () => {
    fleet = await crewedAt([{ status: 200, body: { deliveries: [] } }]);

    await run('aeolus-fleet.sh', { args: ['receive'] });

    expect(fleet.calls[0]?.body).toBe('{}');
  });

  it('acks and pongs a delivery by its id', async () => {
    fleet = await crewedAt([{ status: 200, body: {} }]);

    await run('aeolus-fleet.sh', { args: ['ack', DELIVERY_ID] });
    await run('aeolus-fleet.sh', { args: ['pong', DELIVERY_ID] });

    expect(fleet.calls.map((call) => [call.path, call.body])).toEqual([
      ['/api/v1/ship/ack', `{"deliveryId":"${DELIVERY_ID}"}`],
      ['/api/v1/ship/pong', `{"deliveryId":"${DELIVERY_ID}"}`],
    ]);
  });

  it('reads a delivery it acknowledged again by its id, so a pushed session can read a body its hooks did not put into its turn (#342)', async () => {
    fleet = await crewedAt([{ status: 200, body: { deliveryId: DELIVERY_ID, payload: 'Stop: take issue 343 instead' } }]);

    const result = await run('aeolus-fleet.sh', { args: ['delivery', DELIVERY_ID] });

    expect(result.status).toBe(0);
    expect(result.stdout).toContain('Stop: take issue 343 instead');
    expect(fleet.calls.map((call) => [call.path, call.body])).toEqual([['/api/v1/ship/delivery', `{"deliveryId":"${DELIVERY_ID}"}`]]);
  });

  it("sends the input it reads from stdin with -, so a payload's quotes and newlines need no shell quoting", async () => {
    fleet = await crewedAt([{ status: 200, body: { messageId: 'msg_01m3tbfspe96yf1rnr4ank9h1d' } }]);
    const input = JSON.stringify({ selector: { kind: 'ship', name: 'orchestrator-1' }, payload: "It's \"done\"\nPR 12", idempotencyKey: 'send-1', model: 'claude-opus-5-5' });

    const result = await run('aeolus-fleet.sh', { args: ['send', '-'], stdin: input });

    expect(result.status).toBe(0);
    expect(fleet.calls[0]).toMatchObject({ path: '/api/v1/ship/send', body: input });
  });

  it('states the model a hook recorded on every send, over one the input states, as the Codex hook records it', async () => {
    fleet = await crewedAt([{ status: 200, body: { messageId: 'msg_01m3tbfspe96yf1rnr4ank9h1d' } }]);
    writeFileSync((await identityFile()).replace(/\.identity$/, '.model'), 'gpt-6-astra\n');

    await run('aeolus-fleet.sh', { args: ['send', '-'], stdin: '{"payload":"a \\"model\\": in the text","model":"stale"}\n' });
    await run('aeolus-fleet.sh', { args: ['send', '{ }'] });

    expect(fleet.calls.map((call): unknown => JSON.parse(call.body))).toEqual([
      { payload: 'a "model": in the text', model: 'gpt-6-astra' },
      { model: 'gpt-6-astra' },
    ]);
  });

  it('reports, checks the inbox and deregisters as POST, and asks whoami and the report log as GET', async () => {
    fleet = await crewedAt([{ status: 200, body: {} }]);

    await run('aeolus-fleet.sh', { args: ['report', '{"state":"idle"}'] });
    await run('aeolus-fleet.sh', { args: ['inbox'] });
    await run('aeolus-fleet.sh', { args: ['whoami'] });
    await run('aeolus-fleet.sh', { args: ['reportLog'] });
    await run('aeolus-fleet.sh', { args: ['deregister'] });

    expect(fleet.calls.map((call) => `${call.method} ${call.path} ${call.body}`)).toEqual([
      'POST /api/v1/ship/report {"state":"idle"}',
      'POST /api/v1/ship/inbox {}',
      'GET /api/v1/ship/whoami ',
      'GET /api/v1/ship/reportLog ',
      'POST /api/v1/ship/deregister ',
    ]);
    expect(fleet.calls.every((call) => call.authorization === `Bearer ${CREW_TOKEN}`)).toBe(true);
  });

  it('states the statement as POST, from its argument or stdin, and discovers as GET (decision 0047)', async () => {
    fleet = await crewedAt([{ status: 200, body: {} }]);

    await run('aeolus-fleet.sh', { args: ['setStatement', '-'], stdin: '{"summary":"Reviews PRs.","capabilities":[]}\n' });
    await run('aeolus-fleet.sh', { args: ['setStatement', '{"summary":"Plans.","capabilities":[]}'] });
    await run('aeolus-fleet.sh', { args: ['discover'] });

    expect(fleet.calls.map((call) => `${call.method} ${call.path} ${call.body}`)).toEqual([
      'POST /api/v1/ship/setStatement {"summary":"Reviews PRs.","capabilities":[]}',
      'POST /api/v1/ship/setStatement {"summary":"Plans.","capabilities":[]}',
      'GET /api/v1/ship/discover ',
    ]);
    expect(fleet.calls.every((call) => call.authorization === `Bearer ${CREW_TOKEN}`)).toBe(true);
  });

  it('makes every meeting call as POST with its input, from its argument or stdin (decision 0061)', async () => {
    fleet = await crewedAt([{ status: 200, body: {} }]);
    const calls = [
      'openMeeting', 'meeting', 'requestMic', 'withdrawMicRequest', 'releaseMic', 'giveMic', 'takeMic', 'setMicPattern',
      'addToMeeting', 'leaveMeeting', 'rejoinMeeting', 'revokeFromMeeting', 'transferMeeting', 'nameModerator', 'endMeeting',
    ];

    for (const call of calls) {
      await run('aeolus-fleet.sh', { args: [call, '{"meetingId":"mtg_01m5qbm1q6rsy6gf15c9w4a8s5"}'] });
    }
    await run('aeolus-fleet.sh', { args: ['requestMic', '-'], stdin: '{"meetingId":"mtg_01m5qbm1q6rsy6gf15c9w4a8s5"}\n' });

    expect(fleet.calls.map((call) => `${call.method} ${call.path} ${call.body}`)).toEqual([
      ...calls.map((call) => `POST /api/v1/ship/${call} {"meetingId":"mtg_01m5qbm1q6rsy6gf15c9w4a8s5"}`),
      'POST /api/v1/ship/requestMic {"meetingId":"mtg_01m5qbm1q6rsy6gf15c9w4a8s5"}',
    ]);
    expect(fleet.calls.every((call) => call.authorization === `Bearer ${CREW_TOKEN}`)).toBe(true);
  });

  it('offers calls and marking meeting contributions read, and preserves queued words', async () => {
    fleet = await crewedAt([{ status: 200, body: {} }]);
    await run('aeolus-fleet.sh', { args: ['openCall', '{"meetingId":"mtg_01m5qbm1q6rsy6gf15c9w4a8s5","question":"Ready?","idempotencyKey":"call-1"}'] });
    await run('aeolus-fleet.sh', { args: ['ackMeetingUpTo', '{"meetingId":"mtg_01m5qbm1q6rsy6gf15c9w4a8s5","messageId":"msg_01m5qbm1q6rsy6gf15c9w4a8s5"}'] });
    await run('aeolus-fleet.sh', { args: ['requestMic', '{"meetingId":"mtg_01m5qbm1q6rsy6gf15c9w4a8s5","payload":"Hello","model":"gpt-6-astra"}'] });
    expect(fleet.calls.map((call) => `${call.path} ${call.body}`)).toEqual([
      '/api/v1/ship/openCall {"meetingId":"mtg_01m5qbm1q6rsy6gf15c9w4a8s5","question":"Ready?","idempotencyKey":"call-1"}',
      '/api/v1/ship/ackMeetingUpTo {"meetingId":"mtg_01m5qbm1q6rsy6gf15c9w4a8s5","messageId":"msg_01m5qbm1q6rsy6gf15c9w4a8s5"}',
      '/api/v1/ship/requestMic {"meetingId":"mtg_01m5qbm1q6rsy6gf15c9w4a8s5","payload":"Hello","model":"gpt-6-astra"}',
    ]);
  });

  it('states the model a hook recorded when it opens a meeting or adds to one, as on a send, since the added notices state it', async () => {
    fleet = await crewedAt([{ status: 200, body: { meetingId: 'mtg_01m5qbm1q6rsy6gf15c9w4a8s5' } }]);
    writeFileSync((await identityFile()).replace(/\.identity$/, '.model'), 'gpt-6-astra\n');

    await run('aeolus-fleet.sh', { args: ['openMeeting', '-'], stdin: '{"ships":[{"name":"scout"}],"idempotencyKey":"open-1"}\n' });
    await run('aeolus-fleet.sh', { args: ['addToMeeting', '{"meetingId":"mtg_01m5qbm1q6rsy6gf15c9w4a8s5","model":"stale"}'] });
    await run('aeolus-fleet.sh', { args: ['requestMic', '{"meetingId":"mtg_01m5qbm1q6rsy6gf15c9w4a8s5"}'] });

    expect(fleet.calls.map((call): unknown => JSON.parse(call.body))).toEqual([
      { ships: [{ name: 'scout' }], idempotencyKey: 'open-1', model: 'gpt-6-astra' },
      { meetingId: 'mtg_01m5qbm1q6rsy6gf15c9w4a8s5', model: 'gpt-6-astra' },
      { meetingId: 'mtg_01m5qbm1q6rsy6gf15c9w4a8s5' },
    ]);
  });

  it('states the recorded model on calls and queued mic words', async () => {
    fleet = await crewedAt([{ status: 200, body: {} }]);
    writeFileSync((await identityFile()).replace(/\.identity$/, '.model'), 'gpt-6-astra\n');
    await run('aeolus-fleet.sh', { args: ['openCall', '{"meetingId":"mtg_01m5qbm1q6rsy6gf15c9w4a8s5","question":"Ready?","idempotencyKey":"call-1"}'] });
    await run('aeolus-fleet.sh', { args: ['requestMic', '{"meetingId":"mtg_01m5qbm1q6rsy6gf15c9w4a8s5","payload":"Hello"}'] });
    await run('aeolus-fleet.sh', { args: ['requestMic', '{"meetingId":"mtg_01m5qbm1q6rsy6gf15c9w4a8s5"}'] });
    expect(fleet.calls.map((call): unknown => JSON.parse(call.body))).toEqual([
      { meetingId: 'mtg_01m5qbm1q6rsy6gf15c9w4a8s5', question: 'Ready?', idempotencyKey: 'call-1', model: 'gpt-6-astra' },
      { meetingId: 'mtg_01m5qbm1q6rsy6gf15c9w4a8s5', payload: 'Hello', model: 'gpt-6-astra' },
      { meetingId: 'mtg_01m5qbm1q6rsy6gf15c9w4a8s5' },
    ]);
  });

  it('names every call it makes in its usage, the meeting calls among them', async () => {
    const result = await run('aeolus-fleet.sh');

    expect(result.status).toBe(2);
    expect(result.stderr).toContain(
      'openMeeting|meeting|requestMic|withdrawMicRequest|releaseMic|giveMic|takeMic|setMicPattern|addToMeeting|leaveMeeting|rejoinMeeting|revokeFromMeeting|transferMeeting|nameModerator|endMeeting',
    );
  });

  it('says LEASE_ENDED, and exits 3, when the operator released the ship', async () => {
    fleet = await crewedAt([{ status: 401, body: { code: 'LEASE_ENDED', message: 'This ship was released' } }]);

    const result = await run('aeolus-fleet.sh', { args: ['receive'] });

    expect(result.status).toBe(3);
    expect(result.stdout).toContain('LEASE_ENDED');
    expectNoToken(result);
  });

  it('treats UNKNOWN_CREW_TOKEN as LEASE_ENDED: exits 3 and forgets the ship, as a crew token the fleet never knew (aeolus-fleet#1793)', async () => {
    fleet = await crewedAt([{ status: 401, body: { code: 'UNKNOWN_CREW_TOKEN', message: 'No such crew token' } }]);

    const result = await run('aeolus-fleet.sh', { args: ['receive'] });

    expect(result.status).toBe(3);
    expect(result.stdout).toContain('LEASE_ENDED');
    expect(statSync(await identityFile(), { throwIfNoEntry: false })).toBeUndefined();
  });

  it('forgets the ship on LEASE_ENDED with the crew token the identity file still holds', async () => {
    fleet = await crewedAt([{ status: 401, body: { code: 'LEASE_ENDED', message: 'This ship was released' } }]);

    const result = await run('aeolus-fleet.sh', { args: ['receive'] });

    expect(result.stdout).toContain('the plugin forgot it');
    expect(statSync(await identityFile(), { throwIfNoEntry: false })).toBeUndefined();
  });

  it('keeps the identity file, and calls again with its crew token, when the folder was crewed again during the call', async () => {
    let answerLeaseEnded = (): void => undefined;
    const held = new Promise<void>((resolve) => {
      answerLeaseEnded = resolve;
    });
    fleet = await crewedAt([
      { status: 401, body: { code: 'LEASE_ENDED', message: 'This ship was released' }, hold: held },
      { status: 200, body: { deliveries: [] } },
    ]);
    const stub = fleet;
    const call = run('aeolus-fleet.sh', { args: ['receive'] });
    await expect.poll(() => stub.calls.length).toBe(1);
    expect((await run('aeolus-identity.sh', { args: ['write', stub.url, SHIP_ID, 'scout'], stdin: NEW_CREW_TOKEN })).status).toBe(0);
    answerLeaseEnded();

    const result = await call;

    expect(result.status).toBe(0);
    expect(result.stdout).toBe('{"deliveries":[]}\n');
    expect(stub.calls[1]).toMatchObject({ path: '/api/v1/ship/receive', authorization: `Bearer ${NEW_CREW_TOKEN}` });
    expect(readFileSync(await identityFile(), 'utf8')).toContain(`crewToken=${NEW_CREW_TOKEN}\n`);
    expect(result.stdout).not.toContain(NEW_CREW_TOKEN);
  });

  it("says what the fleet refused, and exits 1, for any other refusal", async () => {
    fleet = await crewedAt([{ status: 400, body: { code: 'BAD_REQUEST', message: 'model: Required' } }]);

    const result = await run('aeolus-fleet.sh', { args: ['send', '{}'] });

    expect(result.status).toBe(1);
    expect(result.stdout).toContain('BAD_REQUEST: model: Required');
  });

  it('makes the same call again by itself while the fleet is busy, so a send keeps its idempotency key', async () => {
    fleet = await crewedAt([busy, busy, { status: 200, body: { messageId: 'msg_01m3tbfspe96yf1rnr4ank9h1d' } }]);
    const input = JSON.stringify({ selector: { kind: 'ship', name: 'orchestrator-1' }, payload: 'done', idempotencyKey: 'send-1', model: 'claude-opus-5-5' });

    const result = await run('aeolus-fleet.sh', { args: ['send', '-'], stdin: input, env: { AEOLUS_BUSY_WAITS: '0.01 0.01 0.01 0.01' } });

    expect(result.status).toBe(0);
    expect(JSON.parse(result.stdout)).toEqual({ messageId: 'msg_01m3tbfspe96yf1rnr4ank9h1d' });
    expect(fleet.calls.map((call) => [call.path, call.body])).toEqual([
      ['/api/v1/ship/send', input],
      ['/api/v1/ship/send', input],
      ['/api/v1/ship/send', input],
    ]);
  });

  it('waits longer before each next call while the fleet stays busy', async () => {
    fleet = await crewedAt([busy, busy, { status: 200, body: {} }]);
    const stub = fleet;
    const calledAt: number[] = [];
    const watching = setInterval(() => {
      if (calledAt.length < stub.calls.length) {
        calledAt.push(Date.now());
      }
    }, 5);

    await run('aeolus-fleet.sh', { args: ['whoami'], env: { AEOLUS_BUSY_WAITS: '0.2 0.6', AEOLUS_BUSY_DRAW: '1' } });
    clearInterval(watching);

    const [first = 0, second = 0, third = 0] = calledAt;
    expect(second - first).toBeGreaterThanOrEqual(150);
    expect(third - second).toBeGreaterThanOrEqual(550);
  });

  it('says the fleet is busy, and exits 1, once every wait is spent, calling once more than it waits', async () => {
    fleet = await crewedAt([busy]);

    const result = await run('aeolus-fleet.sh', { args: ['receive'], env: { AEOLUS_BUSY_WAITS: '0.01 0.01 0.01' } });

    expect(result.status).toBe(1);
    expect(result.stdout).toContain('SERVICE_UNAVAILABLE: The fleet is busy');
    expect(fleet.calls).toHaveLength(4);
  });

  it('draws each wait between half and all of it, so callers refused together do not call again together (#610)', async () => {
    fleet = await crewedAt([busy, { status: 200, body: {} }]);
    const stub = fleet;
    const calledAt: number[] = [];
    const watching = setInterval(() => {
      if (calledAt.length < stub.calls.length) {
        calledAt.push(Date.now());
      }
    }, 5);

    await run('aeolus-fleet.sh', { args: ['whoami'], env: { AEOLUS_BUSY_WAITS: '0.8', AEOLUS_BUSY_DRAW: '0' } });
    clearInterval(watching);

    const [first = 0, second = 0] = calledAt;
    expect(second - first).toBeGreaterThanOrEqual(350);
    expect(second - first).toBeLessThan(700);
  });

  it("waits common's busy waits while the fleet stays busy, unless AEOLUS_BUSY_WAITS says otherwise", () => {
    const seconds = FLEET_BUSY_WAITS_MS.map((waitMs) => String(waitMs / 1000)).join(' ');

    expect(readFileSync(join(SCRIPTS, 'aeolus-fleet.sh'), 'utf8')).toContain(`BUSY_WAITS="\${AEOLUS_BUSY_WAITS:-${seconds}}"`);
  });

  it('calls once, without waiting, on any other refusal', async () => {
    fleet = await crewedAt([{ status: 500, body: { code: 'INTERNAL_SERVER_ERROR', message: 'Failed' } }]);

    await run('aeolus-fleet.sh', { args: ['whoami'], env: { AEOLUS_BUSY_WAITS: '0.01' } });

    expect(fleet.calls).toHaveLength(1);
  });

  it('says the fleet did not answer, and exits 6, when it cannot be reached', async () => {
    fleet = await crewedAt([]);
    const unreachable = fleet.url;
    await fleet.close();
    fleet = undefined;

    const result = await run('aeolus-fleet.sh', { args: ['whoami'] });

    expect(result.status).toBe(6);
    expect(result.stdout).toContain(`no answer from ${unreachable}`);
    expectNoToken(result);
  });

  it('says the folder crews no ship, and exits 2, calling nothing', async () => {
    const result = await run('aeolus-fleet.sh', { args: ['receive'] });

    expect(result.status).toBe(2);
    expect(result.stdout).toContain('this folder crews no ship');
  });

  it('refuses a call it does not know, calling nothing', async () => {
    fleet = await crewedAt([{ status: 200, body: {} }]);

    const result = await run('aeolus-fleet.sh', { args: ['commission'] });

    expect(result.status).toBe(2);
    expect(fleet.calls).toEqual([]);
  });
});

describe("a folder whose fleet calls go over its trierarch's socket (decision 0026)", () => {
  let sockets: string;
  let socket: string;

  beforeEach(() => {
    // Short, in the run's short folder: a Unix socket path is at most 104 bytes on macOS.
    sockets = mkdtempSync(join(process.env.TRIERARCH_TEST_SHORT_FOLDER ?? '', 's-'));
    socket = join(sockets, 'fleet.sock');
  });

  afterEach(() => {
    rmSync(sockets, { recursive: true, force: true });
  });

  /** The folder's identity as the trierarch writes it: its socket and the crew token on stdin, which it keeps only as its lease. */
  async function crewedOverTheSocket(answers: readonly StubAnswer[], crewToken = CREW_TOKEN): Promise<StubFleet> {
    const started = await startStubFleet(answers, { socket });
    const written = await run('aeolus-identity.sh', { args: ['write', '--wake-by', 'trierarch', '--socket', socket, 'https://fleet.example.com', SHIP_ID, 'scout'], stdin: crewToken });
    expect(written.status).toBe(0);
    return started;
  }

  function identityText(): Promise<string> {
    return run('aeolus-identity.sh', { args: ['path'] }).then(({ stdout }) => readFileSync(stdout.trim(), 'utf8'));
  }

  it('keeps the socket and the lease of the crew token in the identity file, never the crew token', async () => {
    fleet = await crewedOverTheSocket([]);

    const text = await identityText();

    expect(text).toContain(`socket=${socket}\n`);
    expect(text).toMatch(/^lease=[0-9a-f]{16}$/m);
    expect(text).not.toContain(CREW_TOKEN);
    expect(text).not.toContain('crewToken=');
  });

  it('keeps another lease once a new crew token reaches the folder', async () => {
    fleet = await crewedOverTheSocket([]);
    const first = /^lease=(.*)$/m.exec(await identityText())?.[1];
    await fleet.close();

    fleet = await crewedOverTheSocket([], NEW_CREW_TOKEN);

    const next = /^lease=(.*)$/m.exec(await identityText())?.[1];
    expect(next).toBeDefined();
    expect(next).not.toBe(first);
  });

  it('refuses a socket without the crew token on stdin', async () => {
    const written = await run('aeolus-identity.sh', { args: ['write', '--wake-by', 'trierarch', '--socket', socket, 'https://fleet.example.com', SHIP_ID, 'scout'] });

    expect(written.status).toBe(2);
  });

  it('refuses a socket for a folder no trierarch crews', async () => {
    const written = await run('aeolus-identity.sh', { args: ['write', '--socket', socket, 'https://fleet.example.com', SHIP_ID, 'scout'] });

    expect(written.status).toBe(2);
  });

  it('calls over the socket with no bearer, and prints what it answers', async () => {
    fleet = await crewedOverTheSocket([{ status: 200, body: { shipId: SHIP_ID, name: 'scout' } }]);

    const result = await run('aeolus-fleet.sh', { args: ['whoami'] });

    expect(result.status).toBe(0);
    expect(JSON.parse(result.stdout)).toEqual({ shipId: SHIP_ID, name: 'scout' });
    expect(fleet.calls).toEqual([{ method: 'GET', path: '/api/v1/ship/whoami', authorization: undefined, body: '' }]);
  });

  it("states the session's socket token on every call over the socket, so a session in a container reaches its own ship's socket (#729)", async () => {
    fleet = await crewedOverTheSocket([{ status: 200, body: { shipId: SHIP_ID, name: 'scout' } }]);

    const result = await run('aeolus-fleet.sh', { args: ['whoami'], env: { AEOLUS_SOCKET_TOKEN: 'scouts-socket-token' } });

    expect(result.status).toBe(0);
    expect(fleet.calls).toEqual([{ method: 'GET', path: '/api/v1/ship/whoami', authorization: undefined, socketToken: 'scouts-socket-token', body: '' }]);
  });

  it('never puts the socket token on a command line, which any process of the same user reads', async () => {
    const calls = join(sockets, 'curl-arguments');
    const bin = mkdtempSync(join(sockets, 'bin-'));
    writeFileSync(join(bin, 'curl'), `#!/bin/bash\nprintf '%s\\n' "$@" >> '${calls}'\nexec '${execFileSync('which', ['curl'], { encoding: 'utf8' }).trim()}' "$@"\n`, { mode: 0o755 });
    fleet = await crewedOverTheSocket([{ status: 200, body: { shipId: SHIP_ID, name: 'scout' } }]);

    const result = await run('aeolus-fleet.sh', { args: ['whoami'], env: { AEOLUS_SOCKET_TOKEN: 'scouts-socket-token', PATH: `${bin}:${process.env.PATH ?? ''}` } });

    expect(result.status).toBe(0);
    expect(fleet.calls.map(({ socketToken }) => socketToken)).toEqual(['scouts-socket-token']);
    expect(readFileSync(calls, 'utf8')).not.toContain('scouts-socket-token');
  });

  it('states no socket token where the session holds none, as on the host', async () => {
    fleet = await crewedOverTheSocket([{ status: 200, body: { shipId: SHIP_ID, name: 'scout' } }]);

    await run('aeolus-fleet.sh', { args: ['whoami'] });

    expect(fleet.calls.map(({ socketToken }) => socketToken)).toEqual([undefined]);
  });

  it('sends its input over the socket as it would to the fleet', async () => {
    fleet = await crewedOverTheSocket([{ status: 200, body: { messageId: 'msg_01m3tbfspe96yf1rnr4ank9h1c' } }]);
    const input = JSON.stringify({ selector: { kind: 'ship', name: 'argo' }, payload: 'hello', idempotencyKey: 'k-1', model: 'claude-opus-5-5' });

    const result = await run('aeolus-fleet.sh', { args: ['send', '-'], stdin: input });

    expect(result.status).toBe(0);
    expect(fleet.calls).toEqual([{ method: 'POST', path: '/api/v1/ship/send', authorization: undefined, body: input }]);
  });

  it('says LEASE_ENDED and exits 3, and keeps the identity: the trierarch owns the folder', async () => {
    fleet = await crewedOverTheSocket([{ status: 401, body: { code: 'LEASE_ENDED', message: 'This ship was released' } }]);

    const result = await run('aeolus-fleet.sh', { args: ['whoami'] });

    expect(result.status).toBe(3);
    expect(result.stdout).toContain('LEASE_ENDED');
    await expect(identityText()).resolves.toContain(`socket=${socket}\n`);
  });

  it('says there is no answer, and exits 6, while nothing listens on the socket', async () => {
    fleet = await crewedOverTheSocket([]);
    await fleet.close();
    fleet = undefined;

    const result = await run('aeolus-fleet.sh', { args: ['whoami'] });

    expect(result.status).toBe(6);
    expect(result.stdout).toContain('no answer');
  });

  it.each([200, 503])('refuses a truncated %s answer without replaying an uncertain send', async (status) => {
    const written = await run('aeolus-identity.sh', { args: ['write', '--wake-by', 'trierarch', '--socket', socket, 'https://fleet.example.com', SHIP_ID, 'scout'], stdin: CREW_TOKEN });
    expect(written.status).toBe(0);
    let calls = 0;
    // A whole JSON value is still an incomplete HTTP answer when bytes are
    // missing. A truncated busy refusal must not trigger another send either.
    const server = createServer((connection) => {
      connection.once('data', () => {
        calls += 1;
        connection.end(`HTTP/1.1 ${String(status)} Answer\r\nContent-Length: 1000\r\nContent-Type: application/json\r\n\r\n${JSON.stringify(status === 200 ? { messageId: 'msg_accepted' } : busy.body)}`);
      });
    });
    await new Promise<void>((resolve) => server.listen(socket, resolve));
    try {
      const result = await run('aeolus-fleet.sh', { args: ['send', '-'], stdin: JSON.stringify({ selector: { kind: 'ship', name: 'argo' }, payload: 'hello', idempotencyKey: 'one-send', model: 'gpt-6.1-sol' }), env: { AEOLUS_BUSY_WAITS: '0 0' } });

      expect(result.status).toBe(6);
      expect(result.stdout).toContain('no answer');
      expect(result.stdout).not.toContain('msg_accepted');
      expect(calls).toBe(1);
      expectNoToken(result);
    } finally {
      await new Promise<void>((resolve, reject) => server.close((error) => { if (error === undefined) { resolve(); } else { reject(error); } }));
    }
  });
});

describe('aeolus-fleet protocol', () => {
  it("prints the ship protocol from the fleet's OpenAPI description, with no crew token", async () => {
    const description = 'Aeolus carries messages between ships.\n\n1. Call "register" once.\n2. Loop: receive.';
    fleet = await crewedAt([{ status: 200, body: { openapi: '3.1.1', info: { title: 'Aeolus ship API', version: '1', description }, paths: { '/ship/send': { post: { description: 'Sends.' } } } } }]);

    const result = await run('aeolus-fleet.sh', { args: ['protocol'] });

    expect(result.status).toBe(0);
    expect(result.stdout).toBe(`${description}\n`);
    expect(fleet.calls).toEqual([{ method: 'GET', path: '/api/v1/openapi.json', authorization: undefined, body: '' }]);
  });
});

describe('aeolus-identity show', () => {
  it('names the identity file without pointing at the crew token in it', async () => {
    fleet = await crewedAt([]);

    const shown = await run('aeolus-identity.sh', { args: ['show'] });

    expect(shown.stdout).not.toContain('crewToken');
    expect(shown.stdout).not.toContain('crew token');
  });
});

describe('a crew outlives the plugin (#658)', () => {
  it("answers whoami after the plugin's data folder is deleted, as uninstalling the plugin does", async () => {
    fleet = await crewedAt([whoami]);

    rmSync(data, { recursive: true, force: true });
    const result = await run('aeolus-fleet.sh', { args: ['whoami'] });

    expect(result.status).toBe(0);
    expect(fleet.calls).toEqual([{ method: 'GET', path: '/api/v1/ship/whoami', authorization: `Bearer ${CREW_TOKEN}`, body: '' }]);
  });

  it("answers whoami for a session on the old layout, once the next session start moved it, after the plugin's data folder is deleted", async () => {
    fleet = await startStubFleet([whoami]);
    const name = `${createHash('sha256').update(realpathSync(folder)).digest('hex').slice(0, 32)}.identity`;
    mkdirSync(join(data, 'ships'), { mode: 0o700 });
    writeFileSync(join(data, 'ships', name), `fleetUrl=${fleet.url}\nshipId=${SHIP_ID}\nshipName=scout\ncrewToken=${CREW_TOKEN}\nfolder=${folder}\n`, { mode: 0o600 });
    await run('aeolus-session-start.sh', {
      stdin: JSON.stringify({ cwd: folder, hook_event_name: 'SessionStart', source: 'startup' }),
      env: { AEOLUS_FOLDER: '', AEOLUS_DATA: '', CLAUDE_PROJECT_DIR: folder, CLAUDE_PLUGIN_DATA: data, CLAUDE_PLUGIN_ROOT: '/plugin' },
    });

    rmSync(data, { recursive: true, force: true });
    const result = await run('aeolus-fleet.sh', { args: ['whoami'] });

    expect(result.status).toBe(0);
    expect(fleet.calls).toEqual([{ method: 'GET', path: '/api/v1/ship/whoami', authorization: `Bearer ${CREW_TOKEN}`, body: '' }]);
  });
});
