import { readdirSync, readFileSync, statSync, writeFileSync } from 'node:fs';
import { join } from 'node:path';
import { setTimeout as wait } from 'node:timers/promises';

import type { ShipId } from '@aeolus-fleet/common';
import { unwrap } from '@aeolus-fleet/core/testing';
import { afterEach, beforeEach, describe, expect, it } from 'vitest';
import { z } from 'zod';

import { aCloudTrierarch, aRunningCloudShip, aTrierarchShip, claudeCloudOf, CLOUD_HARNESS, CLOUD_WITHIN_MS, crewInTheCloud, gitHubRepositoryOf, OTHER_BRANCH, reportOf, shipOf, WEBSITE, writeTheCloudRequestAgain } from './support/cloud.js';
import { aCrewingMachine, listedEntryOf, REPOSITORY } from './support/crewing.js';
import { aFleet, type Fleet } from './support/fleet.js';
import { aMachine, CLAUDE_CODE_VERSION, type Machine } from './support/machine.js';
import { PASSES_MS } from './support/timings.js';

// A cloud trierarch crews the ships of crew requests for Claude Code cloud in cloud sessions, through the claude program of
// the computer it runs on, and wakes and releases them by text sent into their sessions (docs/trierarch.md, "Claude Code cloud").

/** The name the fleet's trierarch ship was commissioned with. */
const CLOUD_TRIERARCH = 'test-machine';
const START_LINE = 'aeolus: this session is started to crew scout. Its crew line comes in the next message. End your turn and wait for it.';
const WAKE_LINE = 'aeolus: a message waits for scout. The plugin hands it into this turn. If none came in, end your turn.';
const RELEASE_LINE = 'aeolus: scout is released and this session no longer crews it. Stop here.';

let fleet: Fleet;
let machine: Machine;
let scout: ShipId;

beforeEach(async () => {
  fleet = await aFleet();
  machine = await aMachine();
  scout = await fleet.commission('scout');
});

afterEach(async ({ task }) => {
  if (task.result?.state === 'fail') {
    console.log(`The service's log:\n${machine.serviceLog()}`);
  }
  await machine.remove();
  await fleet.close();
});

/** Every file under the folder, but for what is under the folders left out; a link is not followed. */
function filesUnder(folder: string, leftOut: readonly string[]): string[] {
  return readdirSync(folder, { withFileTypes: true }).flatMap((entry) => {
    const path = join(folder, entry.name);
    if (leftOut.includes(path)) {
      return [];
    }
    return entry.isDirectory() ? filesUnder(path, leftOut) : entry.isFile() ? [path] : [];
  });
}

const cloudStatusSchema = z.object({
  cloud: z.object({
    process: z.object({ isRunning: z.boolean() }),
    isEnabled: z.boolean(),
    caps: z.object({ used: z.number(), cap: z.number() }),
    ships: z.array(z.object({ shipId: z.string(), name: z.string().optional(), status: z.string(), sessionLink: z.string().optional() })),
  }),
});

/** The cloud trierarch as `status --json` says it on its computer. */
async function cloudStatus() {
  const ran = await machine.trierarch(['status', '--json']);
  expect(ran.status, ran.stdout + ran.stderr).toBe(0);
  return cloudStatusSchema.parse(JSON.parse(ran.stdout)).cloud;
}

/** The service's command, which must succeed. */
async function service(word: 'stop' | 'start' | 'restart'): Promise<void> {
  const ran = await machine.trierarch([word]);
  expect(ran.status, ran.stdout + ran.stderr).toBe(0);
}

describe('a cloud trierarch, alone on its computer', () => {
  beforeEach(async () => {
    await aCloudTrierarch({ fleet, machine });
  });

  it('crews a request for Claude Code cloud in a cloud session on the trusted repository: the ship is crewed by the cloud trierarch at CLOUD, runs, and its first prompt ran once', async () => {
    const session = await aRunningCloudShip({ fleet, machine }, { shipId: scout, firstPrompt: 'Review PR 12' });

    expect(await shipOf(fleet, scout)).toMatchObject({ status: 'crewed', location: { kind: 'CLOUD' }, crewRequest: { status: 'running', crewedBy: { id: fleet.trierarchShip.shipId } } });
    expect(claudeCloudOf(machine).sessions()).toEqual([{ id: session.id, repository: gitHubRepositoryOf(machine), branch: 'main' }]);
    // The start is a word of a command line, so it holds no secret; the crew line and the first prompt are the second message.
    expect(machine.callsOf('claude').filter((line) => line.startsWith('--cloud '))).toEqual([`--cloud ${START_LINE}`]);
    const messages = claudeCloudOf(machine).turnsOf(session.id).map((turn) => turn.message.split('\n'));
    expect(messages).toHaveLength(2);
    expect(messages[0]).toEqual([START_LINE]);
    const [crewLine = '', ...rest] = messages[1] ?? [];
    const words = crewLine.split(' ');
    expect([...words.slice(0, 3), ...words.slice(4)]).toEqual(['/aeolus-fleet:crew', fleet.url, scout, '--wake-by', 'trierarch']);
    expect(rest).toEqual(['', 'Review PR 12']);
  });

  it('starts the session on the ref the request names', async () => {
    const session = await aRunningCloudShip({ fleet, machine }, { shipId: scout, ref: OTHER_BRANCH });

    expect(session.branch).toBe(OTHER_BRANCH);
  });

  it('starts the session on the model the request names', async () => {
    const session = await aRunningCloudShip({ fleet, machine }, { shipId: scout, model: 'claude-opus-5' });

    expect(session.model).toBe('claude-opus-5');
  });

  it('leaves the starting secret on no command line, in no file and in no log line of its computer', async () => {
    const session = await aRunningCloudShip({ fleet, machine }, { shipId: scout });
    const secret = claudeCloudOf(machine).turnsOf(session.id)[1]?.message.split('\n')[0]?.split(' ')[3] ?? '';
    expect(secret).toMatch(/^aeolus_sk_/);

    // The cloud's own folder is Anthropic's side, where the crew line is part of the session's conversation: every other file is the computer's.
    const files = [...filesUnder(machine.home, []), ...filesUnder(machine.machine, [claudeCloudOf(machine).folder, join(machine.machine, 'tools')])];

    expect(files).toContain(join(machine.machine, 'claude-calls.txt'));
    expect(files).toContain(join(machine.machine, 'systemd', 'trierarch.log'));
    expect(files.filter((file) => statSync(file).size > 0 && readFileSync(file).includes(secret))).toEqual([]);
  });

  it("shows a cloud ship with its status and its session's link in status and list", async () => {
    const session = await aRunningCloudShip({ fleet, machine }, { shipId: scout });

    const page = claudeCloudOf(machine).pageOf(session.id);
    // The pass writes the status to the fleet first and saves it on the computer right after.
    await expect
      .poll(() => cloudStatus(), { timeout: 3 * PASSES_MS })
      .toMatchObject({ process: { isRunning: true }, isEnabled: true, caps: { used: 1, cap: 10 }, ships: [{ shipId: scout, name: 'scout', status: 'running', sessionLink: page }] });
    const list = await machine.trierarch(['list', '--json']);
    expect(JSON.parse(list.stdout)).toEqual([expect.objectContaining({ shipId: scout, state: 'running', harness: CLOUD_HARNESS, session: page })]);
    const status = await machine.trierarch(['status']);
    expect(status.stdout).toContain(page);
  });

  it('starts no second session and sends no crew line when the start named no session, also after the service started again', async () => {
    machine.toggle('claude-cloud-names-no-session', true);

    await crewInTheCloud(fleet, { shipId: scout });

    await expect.poll(() => claudeCloudOf(machine).sessions(), { timeout: CLOUD_WITHIN_MS }).toHaveLength(1);
    await service('restart');
    await wait(3 * PASSES_MS);
    const sessions = claudeCloudOf(machine).sessions();
    expect(sessions).toHaveLength(1);
    expect(claudeCloudOf(machine).turnsOf(sessions[0]?.id ?? '').map((turn) => turn.message)).toEqual([START_LINE]);
    expect(await shipOf(fleet, scout)).toMatchObject({ status: 'awaitingCrew', crewRequest: { status: 'crewing' } });
  });

  it('gives a request back that names another harness, with why, and starts no session for it', async () => {
    await crewInTheCloud(fleet, { shipId: scout, harness: 'claude-code' });

    await expect.poll(() => fleet.givenBackReasonOf(scout), { timeout: CLOUD_WITHIN_MS }).toBe('a cloud session is crewed only for a request that names harness claude-code-cloud');
    expect(claudeCloudOf(machine).sessions()).toEqual([]);
  });

  it('gives a request with sub-repositories back, with why', async () => {
    await crewInTheCloud(fleet, { shipId: scout, subRepositories: ['docs'] });

    await expect.poll(() => fleet.givenBackReasonOf(scout), { timeout: CLOUD_WITHIN_MS }).toBe('a cloud session starts on one GitHub repository of the trusted list, without sub-repositories');
  });

  it('gives a request back with the reason of the claude program once it refused the start three times in a row', async () => {
    machine.refuseCloudStarts('No cloud environment was found for this account.');

    await crewInTheCloud(fleet, { shipId: scout });

    await expect.poll(() => fleet.givenBackReasonOf(scout), { timeout: CLOUD_WITHIN_MS }).toBe('Claude Code cloud refused the start 3 times: No cloud environment was found for this account.');
    expect(machine.callsOf('claude').filter((line) => line.startsWith('--cloud '))).toHaveLength(3);
  });

  it('offers nothing and says why while the claude program is not signed in to claude.ai, gives a request back, and offers itself again once it is', async () => {
    machine.toggle('claude-signed-out', true);
    await expect
      .poll(async () => (await fleet.reportOfTrierarch())?.details, { timeout: CLOUD_WITHIN_MS })
      .toMatchObject({ harnesses: [], workspaces: { repositories: [] }, notOffered: [{ harness: CLOUD_HARNESS, reason: 'not signed in to claude.ai' }] });
    await crewInTheCloud(fleet, { shipId: scout });
    await expect.poll(() => fleet.givenBackReasonOf(scout), { timeout: CLOUD_WITHIN_MS }).toBe(`not signed in to claude.ai on ${CLOUD_TRIERARCH}`);

    machine.toggle('claude-signed-out', false);

    await expect
      .poll(async () => (await fleet.reportOfTrierarch())?.details, { timeout: CLOUD_WITHIN_MS })
      .toMatchObject({ harnesses: [{ harness: CLOUD_HARNESS }], workspaces: { repositories: [WEBSITE] } });
    expect(claudeCloudOf(machine).sessions()).toEqual([]);
  });

  it('wakes an idle cloud ship once when a message is sent to it: the message is acknowledged and enters its session', async () => {
    const session = await aRunningCloudShip({ fleet, machine }, { shipId: scout });

    const messageId = await fleet.send('scout', 'alpha-7391');

    // Handled is acknowledged, then the turn it entered ended; the session's turn is written down once it ended.
    await expect.poll(() => fleet.deliveryStateOf(messageId), { timeout: CLOUD_WITHIN_MS }).toBe('handled');
    await expect.poll(() => claudeCloudOf(machine).turnsOf(session.id).length, { timeout: CLOUD_WITHIN_MS }).toBe(3);
    await wait(PASSES_MS);
    const wakes = claudeCloudOf(machine).turnsOf(session.id).slice(2);
    expect(wakes.map((turn) => turn.message)).toEqual([WAKE_LINE]);
    expect(wakes[0]?.context).toContain('alpha-7391');
    // The session is named as its start named it, by its page: its crew line went in so, then the one wake.
    const sent = `-p --cloud ${session.id.replace(/^cse_/, 'session_')} --output-format json`;
    expect(machine.callsOf('claude').filter((line) => line.startsWith('-p --cloud'))).toEqual([sent, sent]);
  });

  it('hands over what came in while it was stopped once it is back: one wake, one message after the other, in order, and no second session', async () => {
    const session = await aRunningCloudShip({ fleet, machine }, { shipId: scout });
    await service('stop');
    await fleet.send('scout', 'alpha-7391');
    await fleet.send('scout', 'bravo-7392');
    const last = await fleet.send('scout', 'charlie-7393');
    await wait(PASSES_MS);
    expect(claudeCloudOf(machine).turnsOf(session.id)).toHaveLength(2);

    await service('start');

    await expect.poll(() => fleet.deliveryStateOf(last), { timeout: CLOUD_WITHIN_MS }).toBe('handled');
    await expect.poll(() => claudeCloudOf(machine).turnsOf(session.id).length, { timeout: CLOUD_WITHIN_MS }).toBe(3);
    await wait(PASSES_MS);
    const wakes = claudeCloudOf(machine).turnsOf(session.id).slice(2);
    expect(wakes.map((turn) => turn.message)).toEqual([WAKE_LINE]);
    expect(wakes[0]?.context).toContain('alpha-7391');
    expect(wakes[0]?.keptOpenWith).toEqual([expect.stringContaining('bravo-7392'), expect.stringContaining('charlie-7393')]);
    expect(claudeCloudOf(machine).sessions()).toHaveLength(1);
  });

  it("ends the lease of a ship whose crew request is removed, tells its session it is released, and confirms the release as not listed", async () => {
    const session = await aRunningCloudShip({ fleet, machine }, { shipId: scout });

    await fleet.removeCrewRequest(scout);

    await expect.poll(async () => unwrap(await fleet.useCases.getShip(fleet.argo, { shipId: scout })), { timeout: CLOUD_WITHIN_MS }).toMatchObject({
      crewRequest: null,
      releaseReport: { state: 'notListed', reason: 'the session ran on Claude Code cloud: its VM is not read' },
    });
    expect(await fleet.leasesOf(scout)).toBe(0);
    await expect.poll(() => claudeCloudOf(machine).turnsOf(session.id).at(-1)?.message, { timeout: CLOUD_WITHIN_MS }).toBe(RELEASE_LINE);
    expect((await cloudStatus()).ships).toEqual([]);
  });

  it('switched off, it still wakes a ship it crewed before, gives a new request back and says it offers nothing', async () => {
    const session = await aRunningCloudShip({ fleet, machine }, { shipId: scout });
    writeFileSync(join(machine.trierarchHome, 'cloud', 'config.json'), JSON.stringify({ enabled: false, caps: { ships: 10 } }));
    await service('restart');
    const other = await fleet.commission('other');

    await crewInTheCloud(fleet, { shipId: other });
    const messageId = await fleet.send('scout', 'alpha-7391');

    await expect.poll(() => fleet.givenBackReasonOf(other), { timeout: CLOUD_WITHIN_MS }).toBe(`switched off in the configuration of ${CLOUD_TRIERARCH}`);
    await expect.poll(() => fleet.deliveryStateOf(messageId), { timeout: CLOUD_WITHIN_MS }).toBe('handled');
    // The session's turn is written down once it ended, after the message was acknowledged in it.
    await expect.poll(() => claudeCloudOf(machine).turnsOf(session.id).at(-1)?.message, { timeout: CLOUD_WITHIN_MS }).toBe(WAKE_LINE);
    await expect.poll(async () => (await fleet.reportOfTrierarch())?.details, { timeout: CLOUD_WITHIN_MS }).toMatchObject({ harnesses: [], notOffered: [{ harness: CLOUD_HARNESS, reason: 'switched off in its configuration' }] });
  });

  it('reports what placement reads and nothing it cannot know: no activity, usage, machine or runtime', async () => {
    await aRunningCloudShip({ fleet, machine }, { shipId: scout });

    await expect.poll(async () => (await fleet.reportOfTrierarch())?.note, { timeout: CLOUD_WITHIN_MS }).toBe('1 of 10 running');
    // The models are confirmed next to the passes, so the first reports can come before them.
    await expect.poll(async () => (await fleet.reportOfTrierarch())?.details, { timeout: CLOUD_WITHIN_MS }).toHaveProperty('harnesses.0.modelsConfirmedAt');
    const { version, harnesses, ...details } = z
      .looseObject({ version: z.string(), harnesses: z.array(z.looseObject({ modelsConfirmedAt: z.iso.datetime() })) })
      .parse((await fleet.reportOfTrierarch())?.details);
    expect(version).not.toBe('');
    expect(harnesses).toEqual([
      {
        harness: CLOUD_HARNESS,
        options: { type: 'object', properties: { model: { enum: ['claude-sonnet-5', 'claude-opus-5'] } }, additionalProperties: false },
        modelsConfirmedAt: harnesses[0]?.modelsConfirmedAt,
        flags: [],
        version: CLAUDE_CODE_VERSION,
      },
    ]);
    expect(details).toEqual({
      workspaces: { repositories: [WEBSITE], folders: [] },
      caps: { ships: 10, running: 10 },
      kept: [],
      orphans: [],
    });
    expect(await fleet.activityOf(scout)).toBeUndefined();
    expect(await fleet.usageSentByTrierarch()).toEqual([]);
  });

  it('tells the owner once and lets the ship go on when the request is written again and its fleet lets a trierarch give no new crew', async () => {
    const session = await aRunningCloudShip({ fleet, machine }, { shipId: scout });

    await writeTheCloudRequestAgain(fleet, { shipId: scout, ref: OTHER_BRANCH });

    const told = `${CLOUD_TRIERARCH}: scout on Claude Code cloud needs a new crew (its crew was lost, or its settings changed) and this fleet does not let a trierarch give one. Remove its crew request and make it again.`;
    await expect.poll(async () => (await fleet.toldByTrierarch()).map((message) => message.text), { timeout: CLOUD_WITHIN_MS }).toEqual([told]);
    await wait(PASSES_MS);
    expect((await fleet.toldByTrierarch()).map((message) => message.text)).toEqual([told]);
    expect(await fleet.leasesOf(scout)).toBe(1);
    expect(claudeCloudOf(machine).sessions().map((started) => started.id)).toEqual([session.id]);
  });
});

describe("a cloud trierarch beside its computer's own trierarch", () => {
  it("crews and wakes nothing once its own ship is released, while the computer's own trierarch goes on", async () => {
    await aCrewingMachine({ fleet, machine });
    const cloudTrierarch = await aTrierarchShip(fleet, 'cloud');
    await aCloudTrierarch({ fleet, machine, as: cloudTrierarch });
    const session = await aRunningCloudShip({ fleet, machine }, { shipId: scout, trierarchShipId: cloudTrierarch.shipId });
    const other = await fleet.commission('other');
    const local = await fleet.commission('local');

    await fleet.releaseElsewhere(cloudTrierarch.shipId);
    await expect.poll(() => reportOf(fleet, cloudTrierarch.shipId), { timeout: CLOUD_WITHIN_MS }).toBeUndefined();
    await crewInTheCloud(fleet, { shipId: other, trierarchShipId: cloudTrierarch.shipId });
    await fleet.send('scout', 'alpha-7391');
    await fleet.crewInRepositories(local, { main: REPOSITORY, harness: 'claude-code' });

    await expect.poll(async () => (await listedEntryOf(machine, local))?.state, { timeout: CLOUD_WITHIN_MS }).toBe('running');
    await wait(PASSES_MS);
    expect(claudeCloudOf(machine).sessions().map((started) => started.id)).toEqual([session.id]);
    expect(claudeCloudOf(machine).turnsOf(session.id)).toHaveLength(2);
    expect(await fleet.leasesOf(fleet.trierarchShip.shipId)).toBe(1);
  });
});
