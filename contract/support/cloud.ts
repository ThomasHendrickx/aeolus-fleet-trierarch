/**
 * A cloud trierarch on the stand-in machine, and Claude Code cloud as its
 * stand-in keeps it (fake-claude-code-cloud.ts): the setup line with
 * `--cloud`, a trusted repository on GitHub, a crew request for the harness,
 * and what a test reads of the sessions the cloud holds.
 */
import { execFileSync } from 'node:child_process';
import { existsSync, readFileSync } from 'node:fs';
import { join } from 'node:path';

import type { ShipId } from '@aeolus-fleet/common';
import { newKey, secretOf, unwrap, type ShipCaller } from '@aeolus-fleet/core/testing';
import { expect } from 'vitest';
import { z } from 'zod';

import type { Fleet } from './fleet.js';
import { CLAUDE_CLOUD_FOLDER, type Machine } from './machine.js';

/** The harness a crew request names for a cloud session. */
export const CLOUD_HARNESS = 'claude-code-cloud';
/** The trusted repository's name, as a crew request names it. */
export const WEBSITE = 'website';
/** A branch the trusted repository has beside its default one. */
export const OTHER_BRANCH = 'feature/login';

const LIST_TYPE = 'application/vnd.aeolus.trierarch.trusted-repositories+json';

/** A pass runs every second at the suite's timings; a crew takes a clone, a start and a register. */
export const CLOUD_WITHIN_MS = 30_000;

/** A trierarch ship as its setup line names it: its id and the secret that registers it. */
export interface TrierarchShip {
  readonly shipId: ShipId;
  readonly secret: string;
}

/** Commissions a trierarch ship of the name beside the fleet's own: a machine of its own, as the trierarch plugin makes one for a cloud trierarch. */
export async function aTrierarchShip(fleet: Fleet, name: string): Promise<TrierarchShip> {
  const commissioned = unwrap(await fleet.useCases.commissionShip(fleet.argo, { idempotencyKey: newKey(), name, type: 'trierarch', kind: 'trierarch', scopes: ['crew:run'] }));
  return { shipId: commissioned.shipId, secret: secretOf(commissioned.secret) };
}

/** What a trierarch ship last reported: its note and details; none before it reported or once its lease ended. */
export async function reportOf(fleet: Fleet, trierarchShipId: ShipId): Promise<{ readonly note: string; readonly details: unknown } | undefined> {
  const lease = await fleet.database.lease.findFirst({ where: { shipId: trierarchShipId, endedAt: null }, select: { reportState: true, reportNote: true, reportDetails: true } });
  return lease?.reportState == null ? undefined : { note: lease.reportNote ?? '', details: lease.reportDetails };
}

const offeredSchema = z.object({ workspaces: z.object({ repositories: z.array(z.string()) }) });

/** The trusted repository on GitHub, reached over git's ssh stand-in: its URL. */
export function gitHubRepositoryOf(machine: Machine): string {
  return `ssh://git@github.com${join(machine.machine, 'github', `${WEBSITE}.git`)}`;
}

/**
 * Sets the machine up with the setup line of a cloud trierarch, for the fleet's trierarch ship unless another is given, then
 * sends it the trusted list from the trierarch plugin's ship and waits until it offers the repository. The repository on
 * GitHub has its default branch and one more. With `maxShips`, it holds at most so many ships.
 */
export async function aCloudTrierarch(at: { fleet: Fleet; machine: Machine; as?: TrierarchShip; maxShips?: number }): Promise<void> {
  const { fleet, machine } = at;
  const trierarch = at.as ?? fleet.trierarchShip;
  const setupLine = ['init', '--cloud', '--fleet-url', fleet.url, '--ship-id', trierarch.shipId, '--secret-stdin', '--plugin-ship-id', fleet.pluginShip, ...(at.maxShips === undefined ? [] : ['--max-ships', String(at.maxShips)]), '--yes'];
  const ran = await machine.trierarch(setupLine, { input: trierarch.secret });
  if (ran.status !== 0) {
    throw new Error(`aeolus-trierarch init --cloud failed: ${ran.stdout}${ran.stderr}`);
  }
  const folder = join(machine.machine, 'github', `${WEBSITE}.git`);
  execFileSync('git', ['clone', '-q', '--bare', machine.repository, folder]);
  execFileSync('git', ['-C', folder, 'branch', OTHER_BRANCH, 'main']);
  const list = JSON.stringify({ repositories: [{ name: WEBSITE, url: gitHubRepositoryOf(machine) }] });
  const caller: ShipCaller = { shipId: fleet.pluginShip, fleetId: fleet.argo.fleetId, kind: 'agent', scopes: fleet.argo.scopes };
  unwrap(await fleet.useCases.sendMessage(caller, { selector: { kind: 'ship', shipId: trierarch.shipId }, payload: list, contentType: LIST_TYPE, model: 'claude-sonnet-5-5', idempotencyKey: newKey() }));
  await expect
    .poll(
      async () => {
        const details = offeredSchema.safeParse((await reportOf(fleet, trierarch.shipId))?.details);
        return details.success ? details.data.workspaces.repositories : [];
      },
      { timeout: CLOUD_WITHIN_MS },
    )
    .toContain(WEBSITE);
}

/** A crew request for a cloud session on the trusted repository: its ship, and what it names besides the repository. */
export interface CloudCrew {
  readonly shipId: ShipId;
  readonly harness?: string;
  readonly ref?: string;
  readonly firstPrompt?: string;
  readonly subRepositories?: readonly string[];
  readonly mcpServers?: readonly string[];
  readonly ruleSet?: string;
  readonly model?: string;
  /** The cloud trierarch the request is assigned to; the fleet's trierarch ship without. */
  readonly trierarchShipId?: ShipId;
}

/** The settings of a crew request for a cloud session on the trusted repository. */
function settingsOf(crew: CloudCrew) {
  return {
    harness: crew.harness ?? CLOUD_HARNESS,
    workspace: {
      kind: 'repositories' as const,
      main: { repository: WEBSITE, ...(crew.ref !== undefined && { ref: crew.ref }) },
      subRepositories: (crew.subRepositories ?? []).map((repository) => ({ repository })),
    },
    options: { ...(crew.model !== undefined && { model: crew.model }) },
    ...(crew.firstPrompt !== undefined && { firstPrompt: crew.firstPrompt }),
    ...(crew.mcpServers !== undefined && { mcpServers: [...crew.mcpServers] }),
    ...(crew.ruleSet !== undefined && { ruleSet: crew.ruleSet }),
  };
}

/** Requests a crew for the ship on the trusted repository and assigns it to no trierarch, which is placement's to do: the settings version. */
export async function requestCrewInTheCloud(fleet: Fleet, crew: Omit<CloudCrew, 'trierarchShipId'>): Promise<number> {
  return unwrap(await fleet.useCases.requestCrew(fleet.argo, { shipId: crew.shipId, settings: settingsOf(crew) })).settingsVersion;
}

/** Requests a crew for the ship on the trusted repository and assigns it to the cloud trierarch: the fleet's trierarch ship unless the crew names another. */
export async function crewInTheCloud(fleet: Fleet, crew: CloudCrew): Promise<void> {
  const settingsVersion = await requestCrewInTheCloud(fleet, crew);
  unwrap(await fleet.useCases.assignCrew(fleet.argo, { shipId: crew.shipId, trierarchShipId: crew.trierarchShipId ?? fleet.trierarchShip.shipId, settingsVersion }));
}

/** Writes the ship's crew request again: a new settings version, its assignment kept. */
export async function writeTheCloudRequestAgain(fleet: Fleet, crew: CloudCrew): Promise<void> {
  await requestCrewInTheCloud(fleet, crew);
}

const sessionSchema = z.object({ id: z.string(), repository: z.string(), branch: z.string(), environment: z.string().optional(), model: z.string().optional() });
const turnSchema = z.object({ message: z.string(), context: z.string(), keptOpenWith: z.array(z.string()) });

/** A session Claude Code cloud started: its id, the repository and branch it started on, and the environment and model its start named. */
export type CloudSession = z.infer<typeof sessionSchema>;
/** A message that entered a cloud session: what the plugin's hooks added to its turn, and each message a hook kept the turn open with. */
export type CloudTurn = z.infer<typeof turnSchema>;

function linesOf<T>(file: string, schema: z.ZodType<T>): T[] {
  return existsSync(file)
    ? readFileSync(file, 'utf8')
        .split('\n')
        .filter((line) => line !== '')
        .map((line) => schema.parse(JSON.parse(line)))
    : [];
}

/** Claude Code cloud as its stand-in keeps it for the machine: the sessions it started, oldest first, and what entered each. */
export function claudeCloudOf(machine: Machine) {
  const cloud = join(machine.machine, CLAUDE_CLOUD_FOLDER);
  return {
    /** The folder the cloud's own files are in: no part of the computer the trierarch runs on. */
    folder: cloud,
    sessions: (): CloudSession[] => linesOf(join(cloud, 'sessions.jsonl'), sessionSchema),
    turnsOf: (sessionId: string): CloudTurn[] => linesOf(join(cloud, sessionId, 'turns.jsonl'), turnSchema),
    /** The page on claude.ai of a session, as the claude program names it. */
    pageOf: (sessionId: string): string => `https://claude.ai/code/${sessionId.replace(/^cse_/, 'session_')}`,
  };
}

const shipSchema = z.looseObject({
  status: z.string(),
  location: z.looseObject({ kind: z.string() }).nullish(),
  crewRequest: z.looseObject({ status: z.string().nullish(), crewedBy: z.looseObject({ id: z.string() }).nullish() }).nullish(),
});

/** The ship as the fleet answers argo: whether it is crewed and where, and its crew request's status and crew. */
export async function shipOf(fleet: Fleet, shipId: ShipId): Promise<z.infer<typeof shipSchema>> {
  return shipSchema.parse(unwrap(await fleet.useCases.getShip(fleet.argo, { shipId })));
}

/** Requests a crew for the ship in the cloud and waits until the cloud trierarch wrote that it runs: the session it runs in. */
export async function aRunningCloudShip(at: { fleet: Fleet; machine: Machine }, crew: CloudCrew): Promise<CloudSession> {
  await crewInTheCloud(at.fleet, crew);
  await expect.poll(async () => (await shipOf(at.fleet, crew.shipId)).crewRequest?.status, { timeout: CLOUD_WITHIN_MS }).toBe('running');
  const session = claudeCloudOf(at.machine).sessions().at(-1);
  if (session === undefined) {
    throw new Error('the ship runs and Claude Code cloud started no session');
  }
  return session;
}
