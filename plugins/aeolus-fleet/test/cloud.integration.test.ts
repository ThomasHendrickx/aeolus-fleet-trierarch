import { spawn } from 'node:child_process';
import { mkdtempSync, rmSync } from 'node:fs';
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

/** The first message of the trierarch: the crew line with a fresh secret, then the first prompt, when there is one. */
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
