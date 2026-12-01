import { spawn } from 'node:child_process';
import { mkdtempSync, readdirSync, rmSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { fileURLToPath } from 'node:url';

import {
  ANSWER_CONTENT_TYPE,
  QUESTION_CONTENT_TYPE,
  WITHDRAWAL_CONTENT_TYPE,
  approvalRequestSchema,
  askInputSchema,
  questionSchema,
  withdrawalSchema,
} from '@aeolus-fleet/common';
import { afterEach, beforeEach, describe, expect, it } from 'vitest';
import { z } from 'zod';

import { startRoutedStubFleet, type StubAnswer, type StubFleet } from './stub-fleet.js';
import { scriptEnvironment } from './script-environment.js';

// An agent owner passes an approval request up (approval path design, section
// 4.4): aeolus-ask.sh pass asks its own owner the same request with its name
// added to the chain, and the plugin relays the owner's answer, or the
// child's withdrawal, as the handover receives it.

const SCRIPTS = fileURLToPath(new URL('../scripts/', import.meta.url));
const CREW_TOKEN = 'aeolus_ct_v1_kept_out_of_sight';
const SHIP_ID = 'shp_01m3tbfspe96yf1rnr4ank9h1a';
const OWNER_ID = 'shp_01m3tbfspe96yf1rnr4ank9h1d';
const CHILD_ID = 'shp_01m3tbfspe96yf1rnr4ank9h1g';
const OTHER_ID = 'shp_01m3tbfspe96yf1rnr4ank9h1h';
const CHILD_QUESTION = '5b0d6a1e-3c2f-4a7b-8d9e-0f1a2b3c4d5e';
const CHILD_MESSAGE = 'msg_01m3tbfspe96yf1rnr4ank9h1c';
const REQUEST_ID = '9a8b7c6d-5e4f-4a3b-8c2d-1e0f9a8b7c6d';
const OWNER_MESSAGE = 'msg_01m3tbfspe96yf1rnr4ank9h1j';
const WHOAMI_PATH = '/api/v1/ship/whoami';
const SEND_PATH = '/api/v1/ship/send';
const ASK_PATH = '/api/v1/ship/ask';
const ACK_PATH = '/api/v1/ship/ack';
const sent: StubAnswer = { status: 200, body: { messageId: OWNER_MESSAGE } };
const empty: StubAnswer = { status: 200, body: {} };
const NO_WAITS = { AEOLUS_BUSY_WAITS: '0 0 0 0' };

/** whoami of a ship whose owner is the given kind, under a person. */
const ownedBy = (ownerKind: 'agent' | 'person', ownerRoot: 'person' | 'argo' = 'person'): StubAnswer => ({
  status: 200,
  body: { shipId: SHIP_ID, fleetId: 'flt_01m3tbfspe96yf1rnr4ank9h1e', name: 'scout', type: 'reviewer', ownerShipId: OWNER_ID, ownerName: 'lead', ownerKind, ownerRoot },
});

const request = {
  requestId: REQUEST_ID,
  ship: { id: CHILD_ID, name: 'builder' },
  action: { harness: 'claude-code', tool: 'Bash', input: { command: 'rm -rf build' }, cutBytes: 0 },
  why: { task: null },
  trigger: { kind: 'harness-permission' },
  chain: ['builder'],
};
const childQuestion = {
  id: CHILD_QUESTION,
  title: 'Approve: Run `rm -rf build` (ship builder)',
  context: 'builder wants to run rm -rf build',
  options: [
    { key: 1, label: 'Allow once', detail: 'This exact action, one time.' },
    { key: 2, label: 'Allow for this session', detail: 'This exact action, until released.' },
    { key: 3, label: 'Deny', detail: 'Refuse.' },
  ],
  pick: { option: 3, why: 'Nothing runs without your yes.' },
  approval: request,
};

let deliveryCount = 0;
/** A delivery as the fleet's push receive answers it. */
function aDelivery(spec: { contentType: string; payload: unknown; overrides?: Record<string, unknown> }) {
  const { contentType, payload, overrides = {} } = spec;
  deliveryCount += 1;
  return {
    deliveryId: `dlv_01m4rb7cq8m6d0x3ycsn1f4${String(deliveryCount).padStart(3, '0')}`,
    messageId: `msg_01m4rb7cq8m6d0x3ycsn1f4${String(deliveryCount).padStart(3, '0')}`,
    senderShipId: CHILD_ID,
    senderName: 'builder',
    senderType: 'implementer',
    recipient: { kind: 'ship', shipId: SHIP_ID },
    payload: JSON.stringify(payload),
    contentType,
    model: 'claude-opus-5-5',
    inReplyTo: null,
    sentAt: '2026-12-01T10:00:00.000Z',
    attempts: 1,
    ...overrides,
  };
}
const receiving = (delivery: unknown): StubAnswer => ({ status: 200, body: { deliveries: [delivery] } });

let data: string;
let folder: string;
let home: string;
let fleet: StubFleet | undefined;

/** The stub fleet a test started. */
function theFleet(): StubFleet {
  if (fleet === undefined) throw new Error('the test started no fleet');
  return fleet;
}

beforeEach(() => {
  data = mkdtempSync(join(tmpdir(), 'aeolus-data-'));
  home = mkdtempSync(join(tmpdir(), 'aeolus-home-'));
  folder = mkdtempSync(join(tmpdir(), 'aeolus-folder-'));
});

afterEach(async () => {
  await fleet?.close();
  fleet = undefined;
  for (const path of [data, home, folder]) rmSync(path, { recursive: true, force: true });
});

function run(call: { script: string; args: string[]; stdin?: string }): Promise<{ status: number | null; stdout: string }> {
  const child = spawn('bash', [join(SCRIPTS, call.script), ...call.args], { env: scriptEnvironment({ HOME: home, AEOLUS_FOLDER: folder, AEOLUS_DATA: data, ...NO_WAITS }) });
  child.stdin.end(call.stdin ?? '');
  let stdout = '';
  child.stdout.on('data', (chunk: Buffer) => {
    stdout += chunk.toString('utf8');
  });
  return new Promise((resolve) => {
    child.on('close', (status) => {
      resolve({ status, stdout });
    });
  });
}

/** The session ended its turn: what the store holds is gone, as the handled messages are. */
function clearStore(): void {
  const crews = join(home, '.aeolus', 'crews', 'claude-code');
  for (const name of readdirSync(crews).filter((entry) => entry.endsWith('.store'))) rmSync(join(crews, name), { recursive: true, force: true });
}

/** A crewed folder whose fleet answers whoami as given, and whose push receive hands these deliveries over, one per call. */
async function crewed(whoami: StubAnswer, deliveries: readonly unknown[]): Promise<StubFleet> {
  const started = await startRoutedStubFleet({
    [WHOAMI_PATH]: [whoami],
    [SEND_PATH]: [sent],
    [ASK_PATH]: [sent],
    [ACK_PATH]: [empty],
    '/api/v1/ship/handed': [{ status: 200, body: { state: 'handed' } }],
    '/api/v1/ship/pushReceive': deliveries.map(receiving),
  });
  expect((await run({ script: 'aeolus-identity.sh', args: ['write', started.url, SHIP_ID, 'scout'], stdin: CREW_TOKEN })).status).toBe(0);
  return started;
}

const bodiesTo = (stub: StubFleet, path: string): unknown[] => stub.calls.filter((call) => call.path === path).map((call) => z.unknown().parse(JSON.parse(call.body)));

const sendInput = z.object({
  selector: z.object({ kind: z.literal('ship'), shipId: z.string() }),
  contentType: z.string(),
  payload: z.string().transform((text): unknown => JSON.parse(text)),
  inReplyTo: z.string().optional(),
  model: z.string().optional(),
});

/** The sends the stub received, as parsed. */
const sendsOf = (stub: StubFleet) => bodiesTo(stub, SEND_PATH).map((body) => sendInput.parse(body));

/** The approval question reaches the session as an ordinary message, then the session passes it up. */
async function passedUp(whoami: StubAnswer, later: readonly unknown[]): Promise<{ stub: StubFleet; passedId: string }> {
  const stub = await crewed(whoami, [aDelivery({ contentType: QUESTION_CONTENT_TYPE, payload: childQuestion, overrides: { messageId: CHILD_MESSAGE } }), ...later]);
  fleet = stub;
  expect((await run({ script: 'aeolus-push.sh', args: ['hand'] })).status).toBe(0);
  clearStore();
  const passed = await run({ script: 'aeolus-ask.sh', args: ['pass', CHILD_QUESTION, '--model', 'claude-opus-5-5'] });
  expect(passed.status).toBe(0);
  return { stub, passedId: askInputSchema.parse(bodiesTo(stub, ASK_PATH)[0]).id };
}

describe('aeolus-ask.sh pass', () => {
  it("asks the ship's own owner the same request, with its own name added to the chain, under a question uuid of its own", async () => {
    const { stub, passedId } = await passedUp(ownedBy('agent'), []);

    const input = askInputSchema.parse(bodiesTo(stub, ASK_PATH)[0]);
    expect(input.selector).toEqual({ kind: 'ship', shipId: OWNER_ID });
    expect(input.model).toBe('claude-opus-5-5');
    const { selector: _unused, ...question } = input;
    expect(_unused).toEqual({ kind: 'ship', shipId: OWNER_ID });
    expect(questionSchema.parse(question)).toMatchObject({ title: childQuestion.title, context: childQuestion.context, options: childQuestion.options, pick: childQuestion.pick });
    expect(passedId).not.toBe(CHILD_QUESTION);
    expect(approvalRequestSchema.parse(question.approval)).toEqual({ ...request, chain: ['builder', 'scout'] });
  });

  it('refuses a question it never received, and sends nothing', async () => {
    fleet = await crewed(ownedBy('agent'), []);

    const result = await run({ script: 'aeolus-ask.sh', args: ['pass', CHILD_QUESTION] });

    expect(result.status).toBe(2);
    expect(bodiesTo(fleet, ASK_PATH)).toEqual([]);
  });
});

describe('the owner answers a passed request', () => {
  const answerFrom = (passedId: string, { overrides = {}, payload = {} }: { overrides?: Record<string, unknown>; payload?: Record<string, unknown> } = {}) =>
    aDelivery({
      contentType: ANSWER_CONTENT_TYPE,
      payload: { questionId: passedId, option: 1, note: 'go ahead', ...payload },
      overrides: { senderShipId: OWNER_ID, senderName: 'lead', senderType: 'orchestrator', inReplyTo: OWNER_MESSAGE, ...overrides },
    });

  /** The passed question's uuid is not known before it is asked, so the answer is built once it is. */
  async function answered(setup: { whoami: StubAnswer; answer: (passedId: string) => unknown; whoamiLater?: StubAnswer }) {
    const { whoami, answer } = setup;
    const whoamiLater = setup.whoamiLater ?? whoami;
    const stub = await crewed(whoami, [aDelivery({ contentType: QUESTION_CONTENT_TYPE, payload: childQuestion, overrides: { messageId: CHILD_MESSAGE } })]);
    fleet = stub;
    await run({ script: 'aeolus-push.sh', args: ['hand'] });
    clearStore();
    await run({ script: 'aeolus-ask.sh', args: ['pass', CHILD_QUESTION, '--model', 'claude-opus-5-5'] });
    const passedId = askInputSchema.parse(bodiesTo(stub, ASK_PATH)[0]).id;
    await stub.close();
    fleet = await startRoutedStubFleet({
      [WHOAMI_PATH]: [whoamiLater],
      [SEND_PATH]: [sent],
      [ACK_PATH]: [empty],
      '/api/v1/ship/handed': [{ status: 200, body: { state: 'handed' } }],
      '/api/v1/ship/pushReceive': [receiving(answer(passedId))],
    });
    expect((await run({ script: 'aeolus-identity.sh', args: ['write', fleet.url, SHIP_ID, 'scout'], stdin: CREW_TOKEN })).status).toBe(0);
    return { passedId, hand: () => run({ script: 'aeolus-push.sh', args: ['hand'] }) };
  }

  it('relays it to the child as its answer, with the option, the note and the agent that decided', async () => {
    const { hand } = await answered({ whoami: ownedBy('agent'), answer: (passedId) => answerFrom(passedId) });

    const result = await hand();

    expect(result.status).toBe(1);
    const sends = sendsOf(theFleet());
    expect(sends).toHaveLength(1);
    expect(sends[0]).toMatchObject({ selector: { shipId: CHILD_ID }, contentType: ANSWER_CONTENT_TYPE, inReplyTo: CHILD_MESSAGE });
    expect(sends[0]?.payload).toEqual({
      questionId: CHILD_QUESTION,
      option: 1,
      note: 'go ahead',
      approval: { requestId: REQUEST_ID, decidedBy: { kind: 'agent', name: 'lead' }, chain: ['builder', 'scout'] },
    });
    expect(bodiesTo(theFleet(), ACK_PATH)).toHaveLength(1);
  });

  it('relays a person owner answer as decided by a person, never named', async () => {
    const { hand } = await answered({ whoami: ownedBy('person'), answer: (passedId) => answerFrom(passedId) });

    await hand();

    expect(sendsOf(theFleet())[0]?.payload).toMatchObject({ approval: { decidedBy: { kind: 'person' } } });
  });

  it('does not count an answer from a ship that is not its owner, and relays nothing', async () => {
    const { hand } = await answered({ whoami: ownedBy('agent'), answer: (passedId) => answerFrom(passedId, { overrides: { senderShipId: OTHER_ID, senderName: 'stranger' } }) });

    await hand();

    expect(sendsOf(theFleet())).toEqual([]);
  });

  it('does not count an answer to another request id', async () => {
    const { hand } = await answered({ whoami: ownedBy('agent'), answer: (passedId) =>
      answerFrom(passedId, { payload: { approval: { requestId: '11111111-2222-4333-8444-555555555555', decidedBy: { kind: 'person' }, chain: ['builder', 'scout'] } } }) });

    await hand();

    expect(sendsOf(theFleet())).toEqual([]);
  });

  it('answers the child with a denial when no person is at the root, deciding itself', async () => {
    const { hand } = await answered({ whoami: ownedBy('agent'), answer: (passedId) => answerFrom(passedId), whoamiLater: ownedBy('agent', 'argo') });

    await hand();

    expect(sendsOf(theFleet())[0]?.payload).toMatchObject({
      questionId: CHILD_QUESTION,
      option: 3,
      note: "no person at the root of this ship's owner chain: nobody is asked",
      approval: { decidedBy: { kind: 'agent', name: 'scout' } },
    });
  });
});

describe('the child withdraws a passed request', () => {
  it('withdraws the passed question at the owner it went to', async () => {
    const withdrawal = aDelivery({ contentType: WITHDRAWAL_CONTENT_TYPE, payload: { questionId: CHILD_QUESTION } });
    const { stub, passedId } = await passedUp(ownedBy('agent'), []);
    await stub.close();
    fleet = await startRoutedStubFleet({
      [WHOAMI_PATH]: [ownedBy('agent')],
      [SEND_PATH]: [sent],
      [ACK_PATH]: [empty],
      '/api/v1/ship/handed': [{ status: 200, body: { state: 'handed' } }],
      '/api/v1/ship/pushReceive': [receiving(withdrawal)],
    });
    expect((await run({ script: 'aeolus-identity.sh', args: ['write', fleet.url, SHIP_ID, 'scout'], stdin: CREW_TOKEN })).status).toBe(0);
    clearStore();

    const result = await run({ script: 'aeolus-push.sh', args: ['hand'] });

    expect(result.status).toBe(1);
    const sends = sendsOf(fleet);
    expect(sends).toHaveLength(1);
    expect(sends[0]).toMatchObject({ selector: { shipId: OWNER_ID }, contentType: WITHDRAWAL_CONTENT_TYPE });
    expect(withdrawalSchema.parse(sends[0]?.payload)).toEqual({ questionId: passedId });
    expect(bodiesTo(fleet, ACK_PATH)).toHaveLength(1);
  });
});

const FORMER_OWNER_ID = OWNER_ID;
const NEW_OWNER_ID = 'shp_01m3tbfspe96yf1rnr4ank9h1k';
const failing: StubAnswer = { status: 500, body: { code: 'INTERNAL_SERVER_ERROR', message: 'the send was not stored' } };

/** whoami of the ship after its owner changed to another agent, or to a chain with argo at its root. */
const ownedAfterChange = (ownerRoot: 'person' | 'argo'): StubAnswer => ({
  status: 200,
  body: { shipId: SHIP_ID, fleetId: 'flt_01m3tbfspe96yf1rnr4ank9h1e', name: 'scout', type: 'reviewer', ownerShipId: NEW_OWNER_ID, ownerName: 'chief', ownerKind: 'agent', ownerRoot },
});

/** The owner's answer to the passed question, as the fleet delivers it. */
const ownerAnswer = (passedId: string, { overrides = {}, payload = {} }: { overrides?: Record<string, unknown>; payload?: Record<string, unknown> } = {}) =>
  aDelivery({
    contentType: ANSWER_CONTENT_TYPE,
    payload: { questionId: passedId, option: 1, note: 'go ahead', ...payload },
    overrides: { senderShipId: OWNER_ID, senderName: 'lead', senderType: 'orchestrator', inReplyTo: OWNER_MESSAGE, ...overrides },
  });

/** After the pass, a fresh fleet: whoami, send and ack answer as given, and the push receive hands these deliveries over, one per call. */
async function thenFleet(setup: { whoami: StubAnswer; deliveries: readonly unknown[]; sends?: readonly StubAnswer[]; acks?: readonly StubAnswer[] }): Promise<StubFleet> {
  await fleet?.close();
  fleet = await startRoutedStubFleet({
    [WHOAMI_PATH]: [setup.whoami],
    [SEND_PATH]: setup.sends ?? [sent],
    [ASK_PATH]: [{ status: 200, body: { messageId: 'msg_01m3tbfspe96yf1rnr4ank9h1m' } }],
    [ACK_PATH]: setup.acks ?? [empty],
    '/api/v1/ship/handed': [{ status: 200, body: { state: 'handed' } }],
    '/api/v1/ship/handled': [empty],
    '/api/v1/ship/pushReceive': setup.deliveries.map(receiving),
    '/api/v1/ship/receive': [{ status: 200, body: { deliveries: setup.deliveries } }],
  });
  expect((await run({ script: 'aeolus-identity.sh', args: ['write', fleet.url, SHIP_ID, 'scout'], stdin: CREW_TOKEN })).status).toBe(0);
  clearStore();
  return fleet;
}

const hand = () => run({ script: 'aeolus-push.sh', args: ['hand'] });

describe('an answer counts only as a reply to the passed question while it is open (4.1 check 1)', () => {
  it('does not count an answer that replies to another message, and relays nothing', async () => {
    const { passedId } = await passedUp(ownedBy('agent'), []);
    const stub = await thenFleet({ whoami: ownedBy('agent'), deliveries: [ownerAnswer(passedId, { overrides: { inReplyTo: 'msg_01m3tbfspe96yf1rnr4ank9h1n' } })] });

    await hand();

    expect(sendsOf(stub)).toEqual([]);
  });

  it('does not count an answer that arrives after the child withdrew its question', async () => {
    const { passedId } = await passedUp(ownedBy('agent'), []);
    const withdrawal = aDelivery({ contentType: WITHDRAWAL_CONTENT_TYPE, payload: { questionId: CHILD_QUESTION } });
    await thenFleet({ whoami: ownedBy('agent'), deliveries: [withdrawal] });
    await hand();
    const stub = await thenFleet({ whoami: ownedBy('agent'), deliveries: [ownerAnswer(passedId)] });

    await hand();

    expect(sendsOf(stub)).toEqual([]);
  });

  it('relays one answer only: a second answer to the same passed question is not counted', async () => {
    const { passedId } = await passedUp(ownedBy('agent'), []);
    await thenFleet({ whoami: ownedBy('agent'), deliveries: [ownerAnswer(passedId)] });
    await hand();
    const stub = await thenFleet({ whoami: ownedBy('agent'), deliveries: [ownerAnswer(passedId, { payload: { option: 2 } })] });

    await hand();

    expect(sendsOf(stub)).toEqual([]);
  });
});

describe('decidedBy names the owner or a ship above it (4.1 check 4)', () => {
  const decidedAbove = (name: string) => ({ approval: { requestId: REQUEST_ID, decidedBy: { kind: 'agent', name }, chain: ['builder', 'scout', 'lead', 'chief'] } });

  it('relays an answer decided by a ship the chain lists after the owner', async () => {
    const { passedId } = await passedUp(ownedBy('agent'), []);
    const stub = await thenFleet({ whoami: ownedBy('agent'), deliveries: [ownerAnswer(passedId, { payload: decidedAbove('chief') })] });

    await hand();

    expect(sendsOf(stub)[0]?.payload).toMatchObject({ approval: { decidedBy: { kind: 'agent', name: 'chief' }, chain: ['builder', 'scout', 'lead', 'chief'] } });
  });

  it('does not count an answer that names the asking child as its decider', async () => {
    const { passedId } = await passedUp(ownedBy('agent'), []);
    const stub = await thenFleet({ whoami: ownedBy('agent'), deliveries: [ownerAnswer(passedId, { payload: decidedAbove('builder') })] });

    await hand();

    expect(sendsOf(stub)).toEqual([]);
  });

  it('does not count an answer that names the relaying ship itself as its decider', async () => {
    const { passedId } = await passedUp(ownedBy('agent'), []);
    const stub = await thenFleet({ whoami: ownedBy('agent'), deliveries: [ownerAnswer(passedId, { payload: decidedAbove('scout') })] });

    await hand();

    expect(sendsOf(stub)).toEqual([]);
  });

  it('does not count an answer whose chain only shares a prefix of a name with the chain sent up', async () => {
    const { passedId } = await passedUp(ownedBy('agent'), []);
    const stub = await thenFleet({
      whoami: ownedBy('agent'),
      deliveries: [ownerAnswer(passedId, { payload: { approval: { requestId: REQUEST_ID, decidedBy: { kind: 'person' }, chain: ['builder', 'scouting', 'lead'] } } })],
    });

    await hand();

    expect(sendsOf(stub)).toEqual([]);
  });
});

describe("the relay's owner changes while the passed question is open (4.4)", () => {
  it('withdraws the passed question at the former owner and passes the request afresh to the new owner', async () => {
    const { passedId } = await passedUp(ownedBy('agent'), []);
    const stub = await thenFleet({ whoami: ownedAfterChange('person'), deliveries: [ownerAnswer(passedId)] });

    await hand();

    const sends = sendsOf(stub);
    expect(sends).toHaveLength(1);
    expect(sends[0]).toMatchObject({ selector: { shipId: FORMER_OWNER_ID }, contentType: WITHDRAWAL_CONTENT_TYPE });
    expect(withdrawalSchema.parse(sends[0]?.payload)).toEqual({ questionId: passedId });
    const asked = askInputSchema.parse(bodiesTo(stub, ASK_PATH)[0]);
    expect(asked.selector).toEqual({ kind: 'ship', shipId: NEW_OWNER_ID });
    expect(asked.id).not.toBe(passedId);
    expect(approvalRequestSchema.parse(asked.approval)).toEqual({ ...request, chain: ['builder', 'scout'] });
  });

  it('withdraws the passed question and answers the child with the no-person denial when the new root is argo', async () => {
    const { passedId } = await passedUp(ownedBy('agent'), []);
    const stub = await thenFleet({ whoami: ownedAfterChange('argo'), deliveries: [ownerAnswer(passedId)] });

    await hand();

    const sends = sendsOf(stub);
    expect(sends.map((send) => send.contentType)).toEqual([WITHDRAWAL_CONTENT_TYPE, ANSWER_CONTENT_TYPE]);
    expect(sends[1]).toMatchObject({ selector: { shipId: CHILD_ID }, inReplyTo: CHILD_MESSAGE });
    expect(sends[1]?.payload).toMatchObject({ questionId: CHILD_QUESTION, option: 3, note: "no person at the root of this ship's owner chain: nobody is asked" });
    expect(bodiesTo(stub, ASK_PATH)).toEqual([]);
  });

  it('counts the new owner answering the question passed afresh', async () => {
    const { passedId } = await passedUp(ownedBy('agent'), []);
    const repassing = await thenFleet({ whoami: ownedAfterChange('person'), deliveries: [ownerAnswer(passedId)] });
    await hand();
    const freshId = askInputSchema.parse(bodiesTo(repassing, ASK_PATH)[0]).id;
    const stub = await thenFleet({
      whoami: ownedAfterChange('person'),
      deliveries: [ownerAnswer(freshId, { overrides: { senderShipId: NEW_OWNER_ID, senderName: 'chief', inReplyTo: 'msg_01m3tbfspe96yf1rnr4ank9h1m' } })],
    });

    await hand();

    expect(sendsOf(stub)[0]?.payload).toMatchObject({ questionId: CHILD_QUESTION, option: 1, approval: { decidedBy: { kind: 'agent', name: 'chief' } } });
  });
});

describe('pass checks the request is still open and the root afresh (4.4)', () => {
  it('refuses to pass a request the child withdrew, and asks nobody', async () => {
    const withdrawal = aDelivery({ contentType: WITHDRAWAL_CONTENT_TYPE, payload: { questionId: CHILD_QUESTION } });
    fleet = await crewed(ownedBy('agent'), [aDelivery({ contentType: QUESTION_CONTENT_TYPE, payload: childQuestion, overrides: { messageId: CHILD_MESSAGE } }), withdrawal]);
    await hand();
    clearStore();
    await hand();
    clearStore();

    const result = await run({ script: 'aeolus-ask.sh', args: ['pass', CHILD_QUESTION] });

    expect(result.status).toBe(2);
    expect(bodiesTo(fleet, ASK_PATH)).toEqual([]);
  });

  it('answers the child with the no-person denial when its root reads argo now, and asks nobody', async () => {
    fleet = await crewed(ownedBy('agent', 'argo'), [aDelivery({ contentType: QUESTION_CONTENT_TYPE, payload: childQuestion, overrides: { messageId: CHILD_MESSAGE } })]);
    await hand();
    clearStore();

    await run({ script: 'aeolus-ask.sh', args: ['pass', CHILD_QUESTION] });

    expect(bodiesTo(fleet, ASK_PATH)).toEqual([]);
    expect(sendsOf(fleet)[0]?.payload).toMatchObject({ questionId: CHILD_QUESTION, option: 3, approval: { decidedBy: { kind: 'agent', name: 'scout' } } });
  });
});

describe('a relay the fleet does not take is kept to be relayed again', () => {
  it('neither acknowledges an answer whose relay failed, nor shows it to the session, and relays it at the next hand-over', async () => {
    const { passedId } = await passedUp(ownedBy('agent'), []);
    const answer = ownerAnswer(passedId);
    const stub = await thenFleet({ whoami: ownedBy('agent'), deliveries: [answer, answer], sends: [failing, sent] });

    const first = await hand();
    expect(first.status).toBe(1);
    expect(bodiesTo(stub, ACK_PATH)).toEqual([]);
    await hand();

    const relayed = sendsOf(stub).filter((send) => send.contentType === ANSWER_CONTENT_TYPE);
    expect(relayed).toHaveLength(2);
    expect(relayed[1]).toMatchObject({ selector: { shipId: CHILD_ID }, inReplyTo: CHILD_MESSAGE });
    expect(bodiesTo(stub, ACK_PATH)).toHaveLength(1);
  });

  it('neither acknowledges a withdrawal whose relay failed, and relays it at the next hand-over', async () => {
    const { passedId } = await passedUp(ownedBy('agent'), []);
    const withdrawal = aDelivery({ contentType: WITHDRAWAL_CONTENT_TYPE, payload: { questionId: CHILD_QUESTION } });
    const stub = await thenFleet({ whoami: ownedBy('agent'), deliveries: [withdrawal, withdrawal], sends: [failing, sent] });

    await hand();
    expect(bodiesTo(stub, ACK_PATH)).toEqual([]);
    await hand();

    const relayed = sendsOf(stub);
    expect(relayed).toHaveLength(2);
    expect(withdrawalSchema.parse(relayed[1]?.payload)).toEqual({ questionId: passedId });
    expect(bodiesTo(stub, ACK_PATH)).toHaveLength(1);
  });
});

describe('the pull receive path keeps and relays approval requests as the push path does', () => {
  const receive = () => run({ script: 'aeolus-fleet.sh', args: ['receive'] });

  it('lets the ship pass up an approval request it received with receive', async () => {
    fleet = await thenFleet({ whoami: ownedBy('agent'), deliveries: [aDelivery({ contentType: QUESTION_CONTENT_TYPE, payload: childQuestion, overrides: { messageId: CHILD_MESSAGE } })] });
    expect((await receive()).status).toBe(0);

    const passed = await run({ script: 'aeolus-ask.sh', args: ['pass', CHILD_QUESTION] });

    expect(passed.status).toBe(0);
    expect(askInputSchema.parse(bodiesTo(fleet, ASK_PATH)[0]).selector).toEqual({ kind: 'ship', shipId: OWNER_ID });
  });

  it("relays the owner's answer it received with receive, acknowledges it, and leaves it out of what receive prints", async () => {
    const { passedId } = await passedUp(ownedBy('agent'), []);
    const stub = await thenFleet({ whoami: ownedBy('agent'), deliveries: [ownerAnswer(passedId)] });

    const result = await receive();

    expect(JSON.parse(result.stdout)).toEqual({ deliveries: [] });
    expect(sendsOf(stub)[0]).toMatchObject({ selector: { shipId: CHILD_ID }, contentType: ANSWER_CONTENT_TYPE, inReplyTo: CHILD_MESSAGE });
    expect(bodiesTo(stub, ACK_PATH)).toHaveLength(1);
  });

  it("relays the child's withdrawal it received with receive to the owner", async () => {
    const { passedId } = await passedUp(ownedBy('agent'), []);
    const other = aDelivery({ contentType: 'text/plain', payload: 'hello' });
    const withdrawal = aDelivery({ contentType: WITHDRAWAL_CONTENT_TYPE, payload: { questionId: CHILD_QUESTION } });
    const stub = await thenFleet({ whoami: ownedBy('agent'), deliveries: [other, withdrawal] });

    const result = await receive();

    expect(z.object({ deliveries: z.array(z.object({ deliveryId: z.string() })) }).parse(JSON.parse(result.stdout)).deliveries.map((delivery) => delivery.deliveryId)).toEqual([other.deliveryId]);
    expect(withdrawalSchema.parse(sendsOf(stub)[0]?.payload)).toEqual({ questionId: passedId });
  });
});

describe('pass takes a request only from the ship the chain names last (4.4, until core says who a direct child is)', () => {
  it('refuses to pass a request whose sender is not the ship its chain lists last, and asks nobody', async () => {
    const relayedBySomeoneElse = aDelivery({
      contentType: QUESTION_CONTENT_TYPE,
      payload: childQuestion,
      overrides: { messageId: CHILD_MESSAGE, senderShipId: OTHER_ID, senderName: 'stranger' },
    });
    fleet = await crewed(ownedBy('agent'), [relayedBySomeoneElse]);
    await hand();
    clearStore();

    const result = await run({ script: 'aeolus-ask.sh', args: ['pass', CHILD_QUESTION] });

    expect(result.status).toBe(2);
    expect(bodiesTo(fleet, ASK_PATH)).toEqual([]);
    expect(sendsOf(fleet)).toEqual([]);
  });
});
