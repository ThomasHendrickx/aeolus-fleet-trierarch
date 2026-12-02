import { createServer } from 'node:http';
import { readFileSync, writeFileSync } from 'node:fs';
import { join } from 'node:path';

import { approvalsStatusSchema, idSchema, questionSchema, type ApprovalProblem, type ShipId } from '@aeolus-fleet/common';
import { afterAll, afterEach, beforeAll, beforeEach, describe, expect, it } from 'vitest';
import { z } from 'zod';
import { newKey, unwrap, type ShipCaller } from '@aeolus-fleet/core/testing';

import { aCrewingMachine, listedEntryOf, REPOSITORY, sessionOf } from './support/crewing.js';
import { aFleet, type Fleet } from './support/fleet.js';
import { aMachine, type Machine } from './support/machine.js';

// The fleet's MCP configuration from the trierarch plugin's ship: asked for, applied, confirmed and offered (docs/trierarch.md, "Crew-time MCP servers").

const CONFIGURATION_TYPE = 'application/vnd.aeolus.trierarch.mcp-configuration+json';
const REQUEST_TYPE = 'application/vnd.aeolus.trierarch.mcp-configuration-request+json';
const APPLIED_TYPE = 'application/vnd.aeolus.trierarch.mcp-configuration-applied+json';

/** A pass runs every 5 seconds. */
const ANSWERED_WITHIN_MS = 30_000;

/** The local server needs no credential, so the configuration carries no sealed secret. */
let graphUrl: string;

let fleet: Fleet;
let machine: Machine;
let plugin: ShipId;

beforeEach(async () => {
  fleet = await aFleet();
  machine = await aMachine();
  plugin = await fleet.commission('trierarch-plugin');
  await aCrewingMachine({ fleet, machine, pluginShip: plugin });
});

afterEach(async ({ task }) => {
  if (task.result?.state === 'fail') {
    console.log(`The service's log:\n${machine.serviceLog()}`);
  }
  await machine.remove();
  await fleet.close();
});

const reportSchema = z.object({ sealingKey: z.object({ publicKey: z.string() }), harnesses: z.array(z.object({ harness: z.string(), mcpServers: z.array(z.string()).optional(), mcpServersNotSignedIn: z.array(z.string()).optional() })) });

/** The key the trierarch reports, which a configuration is sealed to. */
async function reportedKey(): Promise<string> {
  await expect.poll(async () => reportSchema.safeParse((await fleet.reportOfTrierarch())?.details).success, { timeout: ANSWERED_WITHIN_MS }).toBe(true);
  return reportSchema.parse((await fleet.reportOfTrierarch())?.details).sealingKey.publicKey;
}

/** The MCP servers the trierarch reports Claude Code offers. */
async function offeredByClaudeCode(): Promise<readonly string[]> {
  const report = reportSchema.safeParse((await fleet.reportOfTrierarch())?.details);
  return report.success ? (report.data.harnesses.find(({ harness }) => harness === 'claude-code')?.mcpServers ?? []) : [];
}

/** The payloads the trierarch sent the plugin ship, of the content type, oldest first. */
async function sentToPlugin(contentType: string): Promise<readonly unknown[]> {
  const messages = await fleet.database.message.findMany({ where: { senderShipId: fleet.trierarchShip.shipId, selectorShipId: plugin, contentType }, orderBy: { createdAt: 'asc' }, select: { payload: true } });
  return messages.map(({ payload }) => z.unknown().parse(JSON.parse(payload ?? 'null')));
}

function aConfiguration(at: { version: number; publicKey: string; fleetId?: string; servers?: readonly unknown[] }): { payload: string; contentType: string } {
  return { payload: JSON.stringify({ fleetId: at.fleetId ?? fleet.argo.fleetId, pluginShipId: plugin, version: at.version, publicKey: at.publicKey, servers: at.servers ?? [{ name: 'company-graph', url: graphUrl, transport: 'streamable-http', tools: ['read_neo4j_cypher'] }], secrets: [] }), contentType: CONFIGURATION_TYPE };
}

describe("the fleet's MCP configuration", () => {
  let graphStatus = 401;
  const graph = createServer((_request, response) => { response.writeHead(graphStatus).end(); });

  beforeAll(async () => {
    await new Promise<void>((resolve) => graph.listen(0, '127.0.0.1', resolve));
    const address = graph.address();
    if (address === null || typeof address === 'string') throw new Error('graph did not listen');
    graphUrl = `http://127.0.0.1:${String(address.port)}/mcp`;
  });

  afterAll(async () => {
    await new Promise<void>((resolve, reject) => graph.close((error) => { if (error) reject(error); else resolve(); }));
  });

  it("asks the trierarch plugin's ship for it, naming its fleet and that ship", async () => {
    await expect.poll(() => sentToPlugin(REQUEST_TYPE), { timeout: ANSWERED_WITHIN_MS }).toContainEqual({ fleetId: fleet.argo.fleetId, pluginShipId: plugin });
  });

  it('applies a configuration of its fleet sealed to its key, confirms it and offers its servers', async () => {
    const publicKey = await reportedKey();

    await fleet.sendToTrierarchAs(plugin, aConfiguration({ version: 1, publicKey }));

    await expect.poll(() => sentToPlugin(APPLIED_TYPE), { timeout: ANSWERED_WITHIN_MS }).toContainEqual({ fleetId: fleet.argo.fleetId, pluginShipId: plugin, version: 1, publicKey });
    await expect.poll(offeredByClaudeCode, { timeout: ANSWERED_WITHIN_MS }).toEqual(['company-graph']);
  });

  it('reports offered MCP servers that require sign-in and clears them once they accept requests', async () => {
    const publicKey = await reportedKey();
    const offer = async () => reportSchema.parse((await fleet.reportOfTrierarch())?.details).harnesses.find(({ harness }) => harness === 'claude-code');

    try {
      await fleet.sendToTrierarchAs(plugin, aConfiguration({ version: 1, publicKey }));
      await expect.poll(offeredByClaudeCode, { timeout: ANSWERED_WITHIN_MS }).toEqual(['company-graph']);
      expect(await offer()).toMatchObject({ mcpServers: ['company-graph'], mcpServersNotSignedIn: ['company-graph'] });

      graphStatus = 200;
      await expect.poll(offer, { timeout: ANSWERED_WITHIN_MS }).toMatchObject({ mcpServers: ['company-graph'], mcpServersNotSignedIn: [] });
    } finally {
      graphStatus = 401;
    }
  });

  it('offers no server once an empty configuration of a later version is applied', async () => {
    const publicKey = await reportedKey();
    await fleet.sendToTrierarchAs(plugin, aConfiguration({ version: 1, publicKey }));
    await expect.poll(offeredByClaudeCode, { timeout: ANSWERED_WITHIN_MS }).toEqual(['company-graph']);

    await fleet.sendToTrierarchAs(plugin, aConfiguration({ version: 2, publicKey, servers: [] }));

    await expect.poll(offeredByClaudeCode, { timeout: ANSWERED_WITHIN_MS }).toEqual([]);
  });

  it('takes nothing of a configuration of another fleet and confirms none', async () => {
    const publicKey = await reportedKey();

    const messageId = await fleet.sendToTrierarchAs(plugin, aConfiguration({ version: 1, publicKey, fleetId: 'flt_01m3tb1zgr5h2ffee12xnch8sw' }));

    await expect.poll(() => fleet.deliveryStateOf(messageId), { timeout: ANSWERED_WITHIN_MS }).toBe('acknowledged');
    expect(await sentToPlugin(APPLIED_TYPE)).toEqual([]);
    expect(await offeredByClaudeCode()).toEqual([]);
  });

  it('takes nothing of a configuration from another ship', async () => {
    const publicKey = await reportedKey();
    const stranger = await fleet.commission('stranger');

    const messageId = await fleet.sendToTrierarchAs(stranger, aConfiguration({ version: 1, publicKey }));

    await expect.poll(() => fleet.deliveryStateOf(messageId), { timeout: ANSWERED_WITHIN_MS }).toBe('acknowledged');
    expect(await sentToPlugin(APPLIED_TYPE)).toEqual([]);
  });

  it('confirms the version it persisted again after a restart', async () => {
    const publicKey = await reportedKey();
    await fleet.sendToTrierarchAs(plugin, aConfiguration({ version: 1, publicKey }));
    await expect.poll(async () => (await sentToPlugin(APPLIED_TYPE)).length, { timeout: ANSWERED_WITHIN_MS }).toBe(1);

    const restarted = await machine.trierarch(['restart']);
    expect(restarted.status, restarted.stdout + restarted.stderr).toBe(0);

    await expect.poll(async () => (await sentToPlugin(APPLIED_TYPE)).length, { timeout: ANSWERED_WITHIN_MS }).toBe(2);
    await expect.poll(offeredByClaudeCode, { timeout: ANSWERED_WITHIN_MS }).toEqual(['company-graph']);
  });
});

// Permission calls share the MCP proxy, but never use a fleet MCP server. Each is answered at once by the trierarch's approval check
// (aeolus-fleet docs/design/approval-path, sections 4.2 and 4.3); the owner is asked and answered in the run pass.
const ASKED = 'asked your owner; a yes lets you retry this exact action';

/** Calls the permission tool as Claude Code does, and answers the decision it gives. */
async function aPermissionCall(permission: { url: string; headers: Record<string, string> }, command: string): Promise<{ behavior: string; message?: string; updatedInput?: unknown }> {
  const response = await fetch(permission.url, { method: 'POST', headers: { ...permission.headers, 'Content-Type': 'application/json' }, body: JSON.stringify({ jsonrpc: '2.0', id: 7, method: 'tools/call', params: { name: 'ask', arguments: { tool_name: 'Bash', tool_use_id: 'permission-7', input: { command } } } }), signal: AbortSignal.timeout(10_000) });
  expect(response.headers.get('content-type')).toBe('application/json');
  const result = z.object({ result: z.object({ content: z.array(z.object({ text: z.string() })).length(1) }) }).parse(await response.json());
  return z.object({ behavior: z.string(), message: z.string().optional(), updatedInput: z.unknown().optional() }).parse(JSON.parse(result.result.content[0]?.text ?? '{}'));
}

/** The approval problems core stored with the ship's crew status, as its schema reads them; none while it holds none. */
async function problemsOf(scout: ShipId): Promise<readonly ApprovalProblem[]> {
  const stored = await fleet.database.crewRequest.findUnique({ where: { shipId: scout }, select: { approvals: true } });
  return approvalsStatusSchema.safeParse(stored?.approvals).data?.problems ?? [];
}

const questionsTo = (scout: ShipId, owner: ShipId) => fleet.database.message.findMany({ where: { senderShipId: scout, selectorShipId: owner, contentType: 'application/vnd.aeolus.question+json' } });

describe('the approval check behind the permission tool', () => {
  it('refuses at once as asked, asks the person owner with the approval field, refuses a retry as still waiting, and withdraws it on release', async () => {
    const { owner, scout, permission } = await aPermissionSession();

    expect(await aPermissionCall(permission, 'npm install')).toEqual({ behavior: 'deny', message: ASKED });

    await expect.poll(async () => (await questionsTo(scout, owner)).length, { timeout: ANSWERED_WITHIN_MS }).toBe(1);
    const question = (await questionsTo(scout, owner))[0];
    expect(question?.model).toBe('claude-opus-5');
    const payload = questionSchema.parse(JSON.parse(question?.payload ?? '{}'));
    expect(payload.title).toBe('Approve: Run `npm install` (ship scout)');
    expect(payload.options.map(({ label }) => label)).toEqual(['Allow once', 'Allow for this session', 'Deny']);
    expect(payload.pick?.option).toBe(3);
    expect(payload.approval).toMatchObject({ requestId: payload.id, ship: { id: scout, name: 'scout' }, action: { harness: 'claude-code', tool: 'Bash', input: { command: 'npm install' }, cutBytes: 0 }, trigger: { kind: 'harness-permission' }, chain: ['scout'] });
    expect(await aPermissionCall(permission, 'npm install')).toEqual({ behavior: 'deny', message: 'still waiting for your owner on this exact action' });
    expect(await questionsTo(scout, owner)).toHaveLength(1);

    await fleet.removeCrewRequest(scout);

    await expect.poll(() => fleet.database.message.count({ where: { senderShipId: scout, selectorShipId: owner, contentType: 'application/vnd.aeolus.question-withdrawal+json', payload: JSON.stringify({ questionId: payload.id }) } }), { timeout: ANSWERED_WITHIN_MS }).toBe(1);
  });

  it("takes the owner's yes before hand-over, tells the idle session in one line and allows the exact retry once, while another ship's answer is handed as an ordinary message", async () => {
    const { owner, scout, permission } = await aPermissionSession();
    const stranger = await fleet.commission('stranger');
    const session = sessionOf(machine, 'scout');

    expect(await aPermissionCall(permission, 'npm ci')).toEqual({ behavior: 'deny', message: ASKED });
    await expect.poll(async () => (await questionsTo(scout, owner)).length, { timeout: ANSWERED_WITHIN_MS }).toBe(1);
    const question = (await questionsTo(scout, owner))[0];
    if (question === undefined) throw new Error('question is missing');
    const payload = questionSchema.parse(JSON.parse(question.payload ?? '{}'));
    const answer = async (sender: ShipId, kind: ShipCaller['kind']) => {
      const caller: ShipCaller = { shipId: sender, fleetId: fleet.argo.fleetId, kind, scopes: fleet.argo.scopes };
      return unwrap(await fleet.useCases.sendMessage(caller, { selector: { kind: 'ship', shipId: scout }, contentType: 'application/vnd.aeolus.answer+json', payload: JSON.stringify({ questionId: payload.id, option: 1, note: sender === stranger ? 'stranger answer' : 'owner answer' }), inReplyTo: idSchema('message').parse(question.id), ...(kind === 'agent' ? { model: 'test-agent' } : {}), idempotencyKey: newKey() })).messageId;
    };
    const rejected = await answer(stranger, 'agent');
    await expect.poll(() => session.turns().some(({ context }) => context.includes('stranger answer')), { timeout: ANSWERED_WITHIN_MS }).toBe(true);
    expect(await fleet.deliveryStateOf(rejected)).not.toBe('pending');
    await expect.poll(async () => (await problemsOf(scout)).map(({ at, firstAt, ...problem }) => ({ ...problem, isFirst: at === firstAt })), { timeout: ANSWERED_WITHIN_MS }).toEqual([{ kind: 'answer-not-counted', isFirst: true, count: 1, action: 'Run `npm ci`', trigger: { kind: 'harness-permission' }, cause: 'owner', messageId: rejected }]);
    const accepted = await answer(owner, 'person');

    await expect.poll(() => fleet.deliveryStateOf(accepted), { timeout: ANSWERED_WITHIN_MS }).toBe('handled');
    await expect.poll(() => session.turns().some(({ prompt }) => prompt.includes('Your owner allowed once: Run `npm ci`. Retry this exact action.')), { timeout: ANSWERED_WITHIN_MS }).toBe(true);
    expect(session.turns().some(({ context }) => context.includes('owner answer'))).toBe(false);
    expect(await aPermissionCall(permission, 'npm ci')).toEqual({ behavior: 'allow', updatedInput: { command: 'npm ci' } });
    expect(await aPermissionCall(permission, 'npm ci')).toEqual({ behavior: 'deny', message: ASKED });
  });

  it('asks nobody for a ship with no person at the root of its owner chain, from its first call on, and tells its session so', async () => {
    const { scout, permission } = await aPermissionSession({ isOwnedByAPerson: false });

    expect(await aPermissionCall(permission, 'npm publish')).toEqual({ behavior: 'deny', message: "no person at the root of this ship's owner chain: nobody is asked" });
    expect(await aPermissionCall(permission, 'npm publish')).toEqual({ behavior: 'deny', message: "no person at the root of this ship's owner chain: nobody is asked" });
    expect(await fleet.database.message.count({ where: { senderShipId: scout, contentType: 'application/vnd.aeolus.question+json' } })).toBe(0);
  });
});

async function aPermissionSession({ isOwnedByAPerson = true }: { isOwnedByAPerson?: boolean } = {}): Promise<{ owner: ShipId; scout: ShipId; permission: { url: string; headers: Record<string, string> } }> {
  const owner = await fleet.commission('person');
  await fleet.database.ship.update({ where: { id: owner }, data: { kind: 'person' } });
  const scout = isOwnedByAPerson ? await fleet.commission('scout', { owner }) : await fleet.commission('scout');
  const config = join(machine.trierarchHome, 'config.json');
  const configuration = z.looseObject({ harnesses: z.record(z.string(), z.unknown()) }).parse(JSON.parse(readFileSync(config, 'utf8')));
  writeFileSync(config, JSON.stringify({ ...configuration, harnesses: { ...configuration.harnesses, 'claude-code': { flags: [], options: {} } } }));
  expect((await machine.trierarch(['restart'])).status).toBe(0);
  await fleet.crewInRepositories(scout, { main: REPOSITORY, harness: 'claude-code', options: { model: 'claude-opus-5' } });
  await expect.poll(async () => (await listedEntryOf(machine, scout))?.state, { timeout: ANSWERED_WITHIN_MS }).toBe('running');
  const servers = z.object({ mcpServers: z.record(z.string(), z.object({ url: z.string(), headers: z.record(z.string(), z.string()) })) }).parse(JSON.parse(readFileSync(join(machine.trierarchHome, 'sessions', scout, 'mcp-config.json'), 'utf8')));
  const permission = servers.mcpServers['aeolus-permissions'];
  if (permission === undefined) throw new Error('permission server is missing');
  return { owner, scout, permission };
}
