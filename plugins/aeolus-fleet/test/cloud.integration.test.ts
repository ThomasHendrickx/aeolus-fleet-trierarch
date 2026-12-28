import { spawn } from 'node:child_process';
import { mkdtempSync, rmSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { fileURLToPath } from 'node:url';

import type { ShipId } from '@aeolus-fleet/common';
import { beforeEach, describe, expect, it, onTestFinished } from 'vitest';
import { z } from 'zod';

import { createApp, createMigratedDatabase, createPrismaClient, createUseCases, FLEET_URL, newKey, OPERATOR, operatorCaller, secretOf, unwrap, type PrismaClient, type ShipCaller, type UseCases } from '@aeolus-fleet/core/testing';

import { scriptEnvironment } from './script-environment.js';

// A cloud ship against a real fleet: the trierarch it is assigned to is on
// another computer and sends text into the session; everything else is the
// plugin's hooks, run as Claude Code runs them in the VM.

const SCRIPTS = fileURLToPath(new URL('../scripts/', import.meta.url));
const SESSION_ID = 'cse_01Dw3PXhzqVbFSm8E2yGKT5a';

let database: PrismaClient;
let useCases: UseCases;
let argo: ShipCaller;
/** The trierarch the ship is assigned to: it holds crew:run and nothing more. */
let trierarch: ShipCaller;
let shipId: ShipId;
let fleetUrl: string;
let data: string;
let folder: string;
let home: string;

function aFolder(name: string): string {
  const made = mkdtempSync(join(tmpdir(), name));
  onTestFinished(() => {
    rmSync(made, { recursive: true, force: true });
  });
  return made;
}

beforeEach(async () => {
  const databaseUrl = await createMigratedDatabase();
  database = createPrismaClient(databaseUrl);
  const client = database;
  onTestFinished(() => client.$disconnect());
  useCases = createUseCases({ prisma: database });
  argo = operatorCaller(unwrap(await useCases.initialiseFleet({ name: 'home fleet', ...OPERATOR })));
  const machine = unwrap(await useCases.commissionShip(argo, { idempotencyKey: newKey(), name: 'cloud', type: 'trierarch', kind: 'trierarch', scopes: ['crew:run'] }));
  trierarch = { shipId: machine.shipId, fleetId: argo.fleetId, kind: 'trierarch', scopes: ['crew:run'] };
  ({ shipId } = unwrap(await useCases.commissionShip(argo, { idempotencyKey: newKey(), name: 'scout', type: 'reviewer' })));
  const settings = { harness: 'claude-code-cloud', workspace: { kind: 'repositories' as const, main: { repository: 'website' }, subRepositories: [] }, options: {} };
  const { settingsVersion } = unwrap(await useCases.requestCrew(argo, { shipId, settings }));
  unwrap(await useCases.assignCrew(argo, { shipId, trierarchShipId: machine.shipId, settingsVersion }));
  const app = createApp({ databaseUrl, publicUrl: FLEET_URL, logger: false });
  onTestFinished(async () => {
    await app.close();
  });
  fleetUrl = await app.listen({ host: '127.0.0.1', port: 0 });
  data = aFolder('aeolus-data-');
  home = aFolder('aeolus-home-');
  folder = aFolder('aeolus-folder-');
});

/** Runs a script in the VM; answers what it printed. */
function start(script: string, options: { args?: string[]; stdin?: string; env: Record<string, string> }): Promise<string> {
  const child = spawn('bash', [join(SCRIPTS, script), ...(options.args ?? [])], {
    env: scriptEnvironment({ HOME: home, CLAUDE_CODE_REMOTE: 'true', CLAUDE_CODE_REMOTE_SESSION_ID: SESSION_ID, ...options.env }),
  });
  child.stdin.end(options.stdin ?? '');
  child.stderr.resume();
  let stdout = '';
  child.stdout.on('data', (chunk: Buffer) => {
    stdout += chunk.toString('utf8');
  });
  return new Promise((resolve) => {
    child.on('close', () => {
      resolve(stdout);
    });
  });
}

const aCommand = (...args: string[]) => start('aeolus-fleet.sh', { args, env: { CLAUDECODE: '1', AEOLUS_FOLDER: folder, AEOLUS_DATA: data } });
const aHook = (script: string, payload: Record<string, unknown>) =>
  start(script, {
    stdin: JSON.stringify({ session_id: 'c5858406-be86-46cd-8591-f4fb39b1fa61', cwd: folder, ...payload }),
    env: { CLAUDE_PROJECT_DIR: folder, CLAUDE_PLUGIN_DATA: data, CLAUDE_PLUGIN_ROOT: '/plugin' },
  });

const promptOutput = z.object({ hookSpecificOutput: z.object({ hookEventName: z.literal('UserPromptSubmit'), additionalContext: z.string() }) });

/** A prompt reaches the session: answers what the hook adds to the turn, or nothing. */
async function aPrompt(prompt: string): Promise<string> {
  const stdout = await aHook('aeolus-turn.sh', { hook_event_name: 'UserPromptSubmit', prompt });
  return stdout === '' ? '' : promptOutput.parse(JSON.parse(stdout)).hookSpecificOutput.additionalContext;
}

/** The message of the trierarch that crews the ship: the crew line with a fresh secret, then the first prompt, when there is one. */
function crewLine(secret: string, firstPrompt?: string): string {
  return `/aeolus-fleet:crew ${fleetUrl} ${shipId} ${secret} --wake-by trierarch${firstPrompt === undefined ? '' : `\n\n${firstPrompt}`}`;
}

async function aSecret(): Promise<string> {
  const prompt = unwrap(await useCases.getStartingPrompt(trierarch, { shipId }));
  return secretOf(prompt.secret);
}

/** The ship as `fleet/ship` answers its trierarch. */
const theShip = async () => unwrap(await useCases.getShip(trierarch, { shipId }));

/** The ship's report as `fleet/ship` answers its trierarch, details included. */
async function theReport() {
  const ship = await theShip();
  return 'report' in ship ? ship.report : undefined;
}

describe('a cloud ship on a real fleet: crewed from the crew line alone (scenario 1)', () => {
  it('registers once from the crew line with location CLOUD, crewed by its trierarch, and leaves the first prompt to run', async () => {
    const context = await aPrompt(crewLine(await aSecret(), 'Review PR 12'));

    expect(context).toContain('the plugin registered this session from the crew line');
    expect(await database.lease.count({ where: { shipId } })).toBe(1);
    expect(await theShip()).toMatchObject({ status: 'crewed', location: { kind: 'CLOUD' }, harness: 'claude-code', crewRequest: { crewedBy: { id: trierarch.shipId, name: 'cloud' } } });
  });

  it("answers the session's id to the trierarch in the ship's report, and keeps it when the session sets its details whole", async () => {
    await aPrompt(crewLine(await aSecret()));
    expect(await theReport()).toMatchObject({ state: 'working', note: 'crewed on Claude Code cloud', details: { cloudSession: { id: SESSION_ID } } });

    await aCommand('report', '{"state":"working","note":"reviewing PR 12","details":{"branch":"main"}}');

    expect(await theReport()).toMatchObject({ note: 'reviewing PR 12', details: { branch: 'main', cloudSession: { id: SESSION_ID } } });
  });
});

const WAKE = 'aeolus: a message waits for scout. The plugin hands it into this turn. If none came in, end your turn.';
const REVIEW = 'Review PR 12 and say what you found';
const MERGE = 'Then merge PR 13 once it is green';
const TIDY = 'Then tidy the labels';

const stopOutput = z.object({ decision: z.literal('block'), reason: z.string() });

/** The turn comes to its end: answers what the Stop hook keeps it open with, or nothing when it ends. */
async function aTurnEnd(): Promise<string> {
  const stdout = await aHook('aeolus-stop.sh', { hook_event_name: 'Stop', stop_hook_active: false });
  return stdout === '' ? '' : stopOutput.parse(JSON.parse(stdout)).reason;
}

const aToolCall = () => aHook('aeolus-handover.sh', { hook_event_name: 'PreToolUse', tool_name: 'Read', tool_input: { file_path: '/tmp/x' } });

async function aMessage(payload: string, isForced = false): Promise<void> {
  unwrap(await useCases.sendMessage(argo, { selector: { kind: 'ship', shipId }, payload, idempotencyKey: newKey(), ...(isForced && { isForced }) }));
}

/** What the fleet holds of each message of the ship, in the order they were sent. */
const states = async () => (await database.delivery.findMany({ where: { recipientShipId: shipId }, orderBy: { id: 'asc' } })).map(({ state }) => state);

/** A running cloud ship whose first turn ended: idle, with nothing waiting. */
async function anIdleCloudShip(): Promise<void> {
  await aPrompt(crewLine(await aSecret(), 'Review PR 12'));
  expect(await aTurnEnd()).toBe('');
}

describe('a cloud ship on a real fleet: its messages', () => {
  it('puts a message into the turn the wake line starts, acknowledged before it enters (scenario 14)', async () => {
    await anIdleCloudShip();
    await aMessage(REVIEW);

    expect(await aPrompt(WAKE)).toContain(REVIEW);

    expect(await states()).toEqual(['acknowledged']);
    expect(await aTurnEnd()).toBe('');
    expect(await theShip()).toMatchObject({ openDeliveries: 0, inFlightDeliveries: 0 });
  });

  it('takes three waiting messages one at a time, in order, each after the work on the one before ended, with one wake (scenario 15)', async () => {
    await anIdleCloudShip();
    await aMessage(REVIEW);
    await aMessage(MERGE);
    await aMessage(TIDY);

    expect(await aPrompt(WAKE)).toContain(REVIEW);
    expect(await states()).toEqual(['acknowledged', 'pending', 'pending']);
    expect(await aTurnEnd()).toContain(MERGE);
    expect(await states()).toEqual(['handled', 'acknowledged', 'pending']);
    expect(await aTurnEnd()).toContain(TIDY);
    expect(await aTurnEnd()).toBe('');
    expect(await states()).toEqual(['handled', 'handled', 'handled']);
  });

  it('keeps a message that arrives while the ship is at work out of the running turn, and takes it when that turn ends (scenario 16)', async () => {
    await anIdleCloudShip();
    await aPrompt('Go on with PR 12');
    await aMessage(REVIEW);

    expect(await aPrompt(WAKE)).toBe('');
    expect(await aToolCall()).toBe('');
    expect(await states()).toEqual(['pending']);

    expect(await aTurnEnd()).toContain(REVIEW);
  });

  it('keeps a message that arrives during the first task out of the turn the crew line started, and takes it when that turn ends (scenario 16)', async () => {
    await aPrompt(crewLine(await aSecret(), 'Review PR 12'));
    await aMessage(MERGE);

    expect(await aPrompt(WAKE)).toBe('');
    expect(await aToolCall()).toBe('');
    expect(await states()).toEqual(['pending']);

    expect(await aTurnEnd()).toContain(MERGE);
    expect(await states()).toEqual(['acknowledged']);
  });

  it('does not stop the turn for a forced message, and takes it first when the turn ends (scenario 17)', async () => {
    await anIdleCloudShip();
    await aPrompt('Go on with PR 12');
    await aMessage(REVIEW);
    await aMessage(MERGE, true);

    expect(await aPrompt(WAKE)).toBe('');
    expect(await aToolCall()).toBe('');

    expect(await aTurnEnd()).toContain(MERGE);
    expect(await aTurnEnd()).toContain(REVIEW);
  });

  it('crews a lost ship again from the crew line alone, in the same session, which gets the waiting message (4.7)', async () => {
    await anIdleCloudShip();
    await aMessage(REVIEW);
    const recrewed = unwrap(await useCases.recrewShip(argo, { shipId }));

    expect(await aPrompt(crewLine(secretOf(recrewed.secret)))).toContain('the plugin registered this session from the crew line');

    expect(await aTurnEnd()).toContain(REVIEW);
    expect(await theShip()).toMatchObject({ status: 'crewed', location: { kind: 'CLOUD' } });
    expect(await theReport()).toMatchObject({ details: { cloudSession: { id: SESSION_ID } } });
  });

  it('crews a lost ship again when its VM was replaced and no file of the crew before is left (4.7)', async () => {
    await anIdleCloudShip();
    await aMessage(REVIEW);
    home = aFolder('aeolus-home-');
    data = aFolder('aeolus-data-');
    const recrewed = unwrap(await useCases.recrewShip(argo, { shipId }));

    await aPrompt(crewLine(secretOf(recrewed.secret)));

    expect(await aTurnEnd()).toContain(REVIEW);
  });
});

describe('a cloud ship on a real fleet: at work it is seen', () => {
  it('moves when the fleet last saw it at a tool call, once its last call is older than 5 minutes', async () => {
    await aPrompt(crewLine(await aSecret(), 'Review PR 12'));
    const tenMinutesAgo = new Date(Date.now() - 10 * 60_000);
    await database.lease.updateMany({ where: { shipId }, data: { lastSeenAt: tenMinutesAgo } });
    await aToolCall();
    expect(await theShip()).toMatchObject({ lastSeenAt: tenMinutesAgo });

    // The plugin keeps when it last called beside the turn marker.
    const identity = (await start('aeolus-identity.sh', { args: ['path'], env: { AEOLUS_FOLDER: folder, AEOLUS_DATA: data } })).trim();
    writeFileSync(identity.replace(/\.identity$/, '.called'), `${String(Math.floor(tenMinutesAgo.getTime() / 1000))}\n`);
    await aToolCall();

    const { lastSeenAt } = z.object({ lastSeenAt: z.date() }).parse(await theShip());
    expect(lastSeenAt.getTime()).toBeGreaterThan(Date.now() - 60_000);
  });
});
