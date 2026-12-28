/**
 * The trierarch plugin beside the fleet, in this process: the published
 * package, as `@aeolus-fleet/trierarch-plugin/testing` starts it for tests, on
 * a database of its own in the run's Postgres container. It reaches the fleet
 * at its URL, and its placement decides which trierarch gets a crew request.
 * argo connects it over its own API, as the console does.
 */
import type { ShipId } from '@aeolus-fleet/common';
import { newKey, secretOf, unwrap } from '@aeolus-fleet/core/testing';
import { createPluginDatabase, createTrierarchPluginApp } from '@aeolus-fleet/trierarch-plugin/testing';
import { z } from 'zod';

import type { Fleet } from './fleet.js';

/** What the plugin's ship does in a fleet: read it, commission a computer's ship, assign crews, label the trierarchs and declare its scopes. */
const PLUGIN_SCOPES = ['fleet:read', 'fleet:commission', 'crew:assign', 'crew:run', 'labels:define', 'labels:assign', 'scopes:declare'];

/** Where the fleet holds a crew request: the trierarch it is assigned to, or none and why it waits. */
export interface HeldRequest {
  readonly assignedTo: string | null;
  readonly reason: string | null;
}

export interface TrierarchPlugin {
  /** One pass of the plugin over the fleet: it assigns each request a trierarch fits and writes the reason on every other. */
  place(): Promise<void>;
  close(): Promise<void>;
}

/** argo's console session in the fleet: the cookie the console's server forwards to the plugin. */
async function signInAsArgo(fleet: Fleet): Promise<string> {
  const { ticket } = unwrap(await fleet.useCases.issueSignInLink({ fleetId: fleet.argo.fleetId }));
  const answer = await fetch(`${fleet.url}/trpc/console.redeemSignInTicket`, { method: 'POST', headers: { 'content-type': 'application/json' }, body: JSON.stringify({ ticket }) });
  const cookie = answer.headers.getSetCookie().find((each) => each.startsWith('aeolus_session='));
  return z.string().parse(cookie?.split(';')[0]);
}

/**
 * Starts the trierarch plugin, connected to the fleet as a ship of its own, which becomes the plugin's ship every setup line
 * after it names. It sends each trierarch the trusted repositories given.
 */
export async function aTrierarchPlugin(at: { fleet: Fleet; trustedRepositories: readonly { readonly name: string; readonly url: string }[] }): Promise<TrierarchPlugin> {
  const { fleet, trustedRepositories } = at;
  const ship = unwrap(await fleet.useCases.commissionShip(fleet.argo, { idempotencyKey: newKey(), name: 'trierarch-plugin', type: 'trierarch-plugin', kind: 'plugin', scopes: PLUGIN_SCOPES }));
  const databaseUrl = await createPluginDatabase();
  const app = createTrierarchPluginApp({ databaseUrl, fleetUrl: fleet.url, logger: false, trustedRepositories: { repositories: trustedRepositories } });
  const address = await app.server.listen({ host: '127.0.0.1', port: 0 });
  const cookie = await signInAsArgo(fleet);
  /** Makes one of the plugin's changes as argo from the console, which must succeed. */
  const change = async (procedure: string, body: unknown): Promise<void> => {
    const answer = await fetch(`${address}/trpc/${procedure}`, { method: 'POST', headers: { cookie, origin: fleet.url, 'content-type': 'application/json' }, body: JSON.stringify(body) });
    if (!answer.ok) {
      throw new Error(`the trierarch plugin refused ${procedure}: ${await answer.text()}`);
    }
  };
  await change('connection.connect', { shipId: ship.shipId, secret: secretOf(ship.secret) });
  fleet.usePluginShip(ship.shipId);
  return {
    place: async () => {
      // The plugin only logs a pass the fleet refused and leaves it out: without this a test would read a request nobody looked at.
      const passes = await app.assignOnce();
      if (passes.length !== 1) {
        throw new Error('the trierarch plugin made no pass over the fleet');
      }
    },
    close: () => app.close(),
  };
}

/** The ship's crew request as the fleet holds it. */
export async function heldRequestOf(fleet: Fleet, shipId: ShipId): Promise<HeldRequest> {
  return fleet.database.crewRequest.findUniqueOrThrow({ where: { shipId }, select: { assignedTo: true, reason: true } });
}
