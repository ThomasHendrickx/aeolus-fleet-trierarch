/**
 * The trierarch plugin beside the fleet, in this process: the published
 * package, as `@aeolus-fleet/trierarch-plugin/testing` starts it for tests, on
 * a database of its own in the run's Postgres container. It reaches the fleet
 * at its URL, and its placement decides which trierarch gets a crew request.
 * argo connects it and configures it over its own API, as the console does.
 *
 * GitHub, where the plugin reads its rule sets, is outside: its API is
 * answered here, for the one repository a test's rule set is in, and every
 * other call of the plugin goes where it is sent.
 */
import type { ShipId } from '@aeolus-fleet/common';
import { newKey, secretOf, unwrap } from '@aeolus-fleet/core/testing';
import { createPluginDatabase, createTrierarchPluginApp } from '@aeolus-fleet/trierarch-plugin/testing';
import { vi } from 'vitest';
import { z } from 'zod';

import type { Fleet } from './fleet.js';

/** What the plugin's ship does in a fleet: read it, commission a computer's ship, assign crews, label the trierarchs and declare its scopes. */
const PLUGIN_SCOPES = ['fleet:read', 'fleet:commission', 'crew:assign', 'crew:run', 'labels:define', 'labels:assign', 'scopes:declare'];
/** The repository on GitHub the fleet's rule sets are read from. */
const RULES_REPOSITORY = 'example/rules';
const RULES_FOLDER = 'rules';
const GITHUB_RULES_URL = `https://api.github.com/repos/${RULES_REPOSITORY}/`;

/** Where the fleet holds a crew request: the trierarch it is assigned to, or none and why it waits. */
export interface HeldRequest {
  readonly assignedTo: string | null;
  readonly reason: string | null;
}

export interface TrierarchPlugin {
  /** One pass of the plugin over the fleet: it assigns each request a trierarch fits and writes the reason on every other. */
  place(): Promise<void>;
  /** Puts an MCP server of the name on the fleet's list, as a manager does in the console. */
  addMcpServer(name: string): Promise<void>;
  /** Puts a rule set of the name in the fleet's catalogue, not in its floor: it applies only to a request that names it. */
  addRuleSet(name: string): Promise<void>;
  /** Enables the model for the fleet, as a manager does in the console: from the first one on, only enabled models are placed. */
  enableModel(model: string): Promise<void>;
  close(): Promise<void>;
}

/** GitHub's answer for the repository that holds the one rule set: its last commit, its folder, the file in it, and that file. */
function gitHubAnswer(url: string, ruleSet: string): Response {
  switch (url.slice(GITHUB_RULES_URL.length)) {
    case 'commits?per_page=1':
      return Response.json([{ sha: 'commit-1' }]);
    case 'git/trees/commit-1':
      return Response.json({ truncated: false, tree: [{ type: 'tree', path: RULES_FOLDER, sha: 'folder-1' }] });
    case 'git/trees/folder-1':
      return Response.json({ truncated: false, tree: [{ type: 'blob', path: `${ruleSet}.yaml`, sha: 'file-1' }] });
    case 'git/blobs/file-1':
      return Response.json({ encoding: 'base64', content: Buffer.from(`name: ${ruleSet}\n`).toString('base64') });
    default:
      return new Response('', { status: 404 });
  }
}

/** Starts the plugin with GitHub's API answered here for the rule sets repository: it keeps the fetch it is started with for GitHub. */
function withRulesOnGitHub<T>(ruleSet: () => string, start: () => T): T {
  const reach = globalThis.fetch;
  const answered: typeof fetch = (input, init) => {
    const url = input instanceof Request ? input.url : input.toString();
    return url.startsWith(GITHUB_RULES_URL) ? Promise.resolve(gitHubAnswer(url, ruleSet())) : reach(input, init);
  };
  vi.stubGlobal('fetch', answered);
  try {
    return start();
  } finally {
    vi.unstubAllGlobals();
  }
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
  let ruleSet = '';
  const app = withRulesOnGitHub(
    () => ruleSet,
    () => createTrierarchPluginApp({ databaseUrl, fleetUrl: fleet.url, logger: false, trustedRepositories: { repositories: trustedRepositories } }),
  );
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
    addMcpServer: (name) => change('mcp.replace', { expectedVersion: 0, servers: [{ name, url: `https://${name}.example.test/mcp`, tools: ['search'] }], secrets: [], secretValues: {} }),
    addRuleSet: async (name) => {
      ruleSet = name;
      await change('guard.replace', { expectedVersion: 0, repositories: [{ repository: RULES_REPOSITORY, folder: RULES_FOLDER, access: 'public' }], floor: [], oversightGraceSeconds: 300, secrets: [], secretValues: {} });
    },
    enableModel: (model) => change('models.enable', { model }),
    close: () => app.close(),
  };
}

/** The ship's crew request as the fleet holds it. */
export async function heldRequestOf(fleet: Fleet, shipId: ShipId): Promise<HeldRequest> {
  return fleet.database.crewRequest.findUniqueOrThrow({ where: { shipId }, select: { assignedTo: true, reason: true } });
}
