import type { ShipId } from '@aeolus-fleet/common';
import { unwrap } from '@aeolus-fleet/core/testing';
import { afterEach, beforeEach, describe, expect, it } from 'vitest';

import { aCloudTrierarch, aTrierarchShip, CLOUD_HARNESS, CLOUD_WITHIN_MS, gitHubRepositoryOf, reportOf, requestCrewInTheCloud, WEBSITE, type TrierarchShip } from './support/cloud.js';
import { aCrewingMachine, REPOSITORY } from './support/crewing.js';
import { aFleet, type Fleet } from './support/fleet.js';
import { aMachine, type Machine } from './support/machine.js';
import { aTrierarchPlugin, heldRequestOf, type TrierarchPlugin } from './support/trierarch-plugin.js';

// Where a crew request for Claude Code cloud goes: the trierarch plugin's own placement, on what a real cloud trierarch
// reports (docs/trierarch.md, "Claude Code cloud"). The plugin makes a pass only when a test asks for one.

let fleet: Fleet;
let machine: Machine;
let plugin: TrierarchPlugin;
let cloudTrierarch: TrierarchShip;

beforeEach(async () => {
  fleet = await aFleet();
  machine = await aMachine();
  plugin = await aTrierarchPlugin({ fleet, trustedRepositories: [{ name: WEBSITE, url: gitHubRepositoryOf(machine) }] });
  cloudTrierarch = await aTrierarchShip(fleet, 'cloud');
});

afterEach(async ({ task }) => {
  if (task.result?.state === 'fail') {
    console.log(`The service's log:\n${machine.serviceLog()}`);
  }
  await machine.remove();
  await plugin.close();
  await fleet.close();
});

/** Requests a crew for the ship on the computer's own repository, and assigns it to no trierarch. */
async function requestCrewOnAComputer(shipId: ShipId): Promise<void> {
  const workspace = { kind: 'repositories' as const, main: { repository: REPOSITORY }, subRepositories: [] };
  unwrap(await fleet.useCases.requestCrew(fleet.argo, { shipId, settings: { harness: 'claude-code', workspace, options: {} } }));
}

describe('placement of a crew request for Claude Code cloud', () => {
  it('assigns it to the cloud trierarch when every trierarch on a computer is full', async () => {
    await aCrewingMachine({ fleet, machine, maxShips: 1 });
    await expect
      .poll(async () => (await reportOf(fleet, fleet.trierarchShip.shipId))?.details, { timeout: CLOUD_WITHIN_MS })
      .toMatchObject({ harnesses: [{ harness: 'claude-code' }], workspaces: { repositories: [REPOSITORY] }, caps: { ships: 1 } });
    await aCloudTrierarch({ fleet, machine, as: cloudTrierarch });
    const local = await fleet.commission('local-1');
    const waiting = await fleet.commission('local-2');
    const scout = await fleet.commission('scout-1');
    await requestCrewOnAComputer(local);
    await requestCrewOnAComputer(waiting);
    await plugin.place();
    // The computer is full: it holds the one ship it may, and the next request for it waits.
    expect(await heldRequestOf(fleet, local)).toEqual({ assignedTo: fleet.trierarchShip.shipId, reason: null });
    expect(await heldRequestOf(fleet, waiting)).toEqual({ assignedTo: null, reason: 'no trierarch with room: all 1 that fit are full' });

    await requestCrewInTheCloud(fleet, { shipId: scout });
    await plugin.place();

    expect(await heldRequestOf(fleet, scout)).toEqual({ assignedTo: cloudTrierarch.shipId, reason: null });
  });

  it('leaves it waiting, with the reason that no trierarch has room, when the cloud trierarch holds as many ships as its caps.ships', async () => {
    await aCloudTrierarch({ fleet, machine, as: cloudTrierarch, maxShips: 2 });
    for (const name of ['scout-1', 'scout-2']) {
      const held = await fleet.commission(name);
      await requestCrewInTheCloud(fleet, { shipId: held });
      await plugin.place();
      expect(await heldRequestOf(fleet, held)).toEqual({ assignedTo: cloudTrierarch.shipId, reason: null });
    }
    const oneMore = await fleet.commission('scout-3');

    await requestCrewInTheCloud(fleet, { shipId: oneMore });
    await plugin.place();

    expect(await heldRequestOf(fleet, oneMore)).toEqual({ assignedTo: null, reason: 'no trierarch with room: all 1 that fit are full' });
  });

  it('never assigns one that names an MCP server to the cloud trierarch, and says that none offers the server', async () => {
    await aCloudTrierarch({ fleet, machine, as: cloudTrierarch });
    await plugin.addMcpServer('library');
    const scout = await fleet.commission('scout-1');
    const plain = await fleet.commission('scout-2');

    await requestCrewInTheCloud(fleet, { shipId: scout, mcpServers: ['library'] });
    await requestCrewInTheCloud(fleet, { shipId: plain });
    await plugin.place();

    expect(await heldRequestOf(fleet, scout)).toEqual({ assignedTo: null, reason: `no trierarch offering ${CLOUD_HARNESS} offers MCP server library` });
    // The server alone keeps it away: the same request without one is assigned in the same pass.
    expect(await heldRequestOf(fleet, plain)).toEqual({ assignedTo: cloudTrierarch.shipId, reason: null });
  });

  it('never assigns one that names a rule set to the cloud trierarch, and says that no harness is guarded', async () => {
    await aCloudTrierarch({ fleet, machine, as: cloudTrierarch });
    await plugin.addRuleSet('docs-only');
    const scout = await fleet.commission('scout-1');
    const plain = await fleet.commission('scout-2');

    await requestCrewInTheCloud(fleet, { shipId: scout, ruleSet: 'docs-only' });
    await requestCrewInTheCloud(fleet, { shipId: plain });
    await plugin.place();

    expect(await heldRequestOf(fleet, scout)).toEqual({ assignedTo: null, reason: `no guarded harness: ${CLOUD_HARNESS}` });
    // The rule set alone keeps it away: the same request without one is assigned in the same pass.
    expect(await heldRequestOf(fleet, plain)).toEqual({ assignedTo: cloudTrierarch.shipId, reason: null });
  });

  it('assigns one that names an enabled model the cloud trierarch reports, and none that names no model or another', async () => {
    await aCloudTrierarch({ fleet, machine, as: cloudTrierarch });
    await expect
      .poll(async () => (await reportOf(fleet, cloudTrierarch.shipId))?.details, { timeout: CLOUD_WITHIN_MS })
      .toMatchObject({ harnesses: [{ harness: CLOUD_HARNESS, options: { properties: { model: { enum: ['claude-sonnet-5', 'claude-opus-5'] } } } }] });
    await plugin.enableModel('claude-opus-5');
    const named = await fleet.commission('scout-1');
    const unnamed = await fleet.commission('scout-2');
    const other = await fleet.commission('scout-3');

    await requestCrewInTheCloud(fleet, { shipId: named, model: 'claude-opus-5' });
    await requestCrewInTheCloud(fleet, { shipId: unnamed });
    await requestCrewInTheCloud(fleet, { shipId: other, model: 'claude-haiku-5' });
    await plugin.place();

    expect(await heldRequestOf(fleet, named)).toEqual({ assignedTo: cloudTrierarch.shipId, reason: null });
    // As on a computer: Claude Code's models are reported without a default, so with enabled models a request names one.
    expect(await heldRequestOf(fleet, unnamed)).toEqual({ assignedTo: null, reason: `model not available: no enabled default model for ${CLOUD_HARNESS}` });
    expect(await heldRequestOf(fleet, other)).toEqual({ assignedTo: null, reason: 'model not available: claude-haiku-5' });
  });
});
