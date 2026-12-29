import { existsSync, readFileSync, writeFileSync } from 'node:fs';
import { join } from 'node:path';

import type { ShipId } from '@aeolus-fleet/common';
import { z } from 'zod';

import { killRecorded } from '../../scripts/support/test-process.js';
import type { Fleet } from './fleet.js';
import type { Machine } from './machine.js';

/** The repository's name in the configuration, as a crew request names it. */
export const REPOSITORY = 'aeolus-fleet';

/** The trierarch plugin's setup line for the fleet's trierarch ship, naming the trierarch plugin's ship the trusted repositories and guard rules come from: the fleet's, or `pluginShip`. */
export function setupLineOf(fleet: Fleet, options: { pluginShip?: string; harnesses?: readonly string[]; as?: readonly string[]; maxShips?: number } = {}): string[] {
  const harnessFlags = ['--harnesses', (options.harnesses ?? ['claude-code']).join(',')];
  return ['init', ...harnessFlags, '--fleet-url', fleet.url, '--ship-id', fleet.trierarchShip.shipId, '--secret-stdin', '--plugin-ship-id', options.pluginShip ?? fleet.pluginShip, ...(options.maxShips === undefined ? [] : ['--max-ships', String(options.maxShips)]), '--yes'];
}

/** Sets the machine up as the trierarch plugin's setup line does, then adds the repository: the service runs and can crew a request in it. With `as`, another trierarch than the one under test does; with `maxShips`, it holds at most so many ships. */
export async function aCrewingMachine(at: { fleet: Fleet; machine: Machine; as?: readonly string[]; pluginShip?: ShipId; harnesses?: readonly string[]; maxShips?: number }): Promise<void> {
  const { fleet, machine } = at;
  if (at.pluginShip !== undefined) {
    fleet.usePluginShip(at.pluginShip);
  }
  for (const words of [setupLineOf(fleet, at), ['add', 'repository', REPOSITORY, machine.repository]]) {
    const ran = await machine.trierarch(words, { ...(at.as === undefined ? {} : { as: at.as }), ...(words[0] === 'init' ? { input: fleet.trierarchShip.secret } : {}) });
    if (ran.status !== 0) {
      throw new Error(`aeolus-trierarch ${words[0] ?? ''} failed: ${ran.stdout}${ran.stderr}`);
    }
  }
  writeFileSync(join(machine.trierarchHome, 'model-token'), 'contract-model-token-not-real\n', { mode: 0o600 });
}

const startSchema = z.object({ args: z.array(z.string()), env: z.record(z.string(), z.string()), pid: z.number(), start: z.string().optional() });
const turnSchema = z.object({ prompt: z.string(), context: z.string() });

function linesOf<T>(file: string, schema: z.ZodType<T>): T[] {
  return existsSync(file)
    ? readFileSync(file, 'utf8')
        .split('\n')
        .filter((line) => line !== '')
        .map((line) => schema.parse(JSON.parse(line)))
    : [];
}

const savedSchema = z.object({ entries: z.record(z.string(), z.looseObject({ shipName: z.string().optional(), folder: z.string().optional() })) });

/** The folder the trierarch saved for the ship of that name, read afresh: none before it is crewed or after its entry goes. */
function savedFolderOf(machine: Machine, shipName: string): string | undefined {
  const file = join(machine.trierarchHome, 'state.json');
  if (!existsSync(file)) {
    return undefined;
  }
  return Object.values(savedSchema.parse(JSON.parse(readFileSync(file, 'utf8'))).entries).find((entry) => entry.shipName === shipName)?.folder;
}

/** Ends a session's start as a crash ends it: by its recorded PID, only while that PID still names the start. */
export function crash(start: { readonly pid: number; readonly start?: string | undefined } | undefined): void {
  if (start?.start === undefined) throw new Error('the session did not record its start');
  killRecorded({ pid: start.pid, start: start.start });
}

/**
 * A ship's session in its folder, as the harness's stand-in writes it down: each start, and for Claude Code each turn with what the
 * plugin's hooks added to it. The folder is the one the trierarch saved for the ship, read at each use, so a test reads it before
 * the ship is crewed too; a path that is not there until then. In a ship folder, its main repository is `main/` in it.
 */
export function sessionOf(machine: Machine, shipName: string) {
  const folderOf = (): string => savedFolderOf(machine, shipName) ?? join(machine.trierarchHome, 'ships', `no-folder-of-${shipName}`);
  return {
    get folder(): string {
      return folderOf();
    },
    get main(): string {
      return join(folderOf(), 'main');
    },
    starts: () => linesOf(join(folderOf(), 'fake-starts.jsonl'), startSchema),
    get claudeConfig(): string {
      return linesOf(join(folderOf(), 'fake-starts.jsonl'), startSchema)[0]?.env.CLAUDE_CONFIG_DIR ?? join(machine.home, '.claude');
    },
    get crews(): string {
      return linesOf(join(folderOf(), 'fake-starts.jsonl'), startSchema)[0]?.env.AEOLUS_CREWS ?? join(machine.home, '.aeolus', 'crews', 'claude-code');
    },
    turns: () => linesOf(join(folderOf(), 'fake-turns.jsonl'), turnSchema),
  };
}

const listedSchema = z.array(z.object({ shipId: z.string(), state: z.string(), restarts: z.number() }));

/** The ship's entry as `list --json` says it: its state and how often it restarted; none when the trierarch lists no such ship. */
export async function listedEntryOf(machine: Machine, shipId: string): Promise<{ state: string; restarts: number } | undefined> {
  const list = await machine.trierarch(['list', '--json']);
  return list.status === 0 ? listedSchema.parse(JSON.parse(list.stdout)).find((entry) => entry.shipId === shipId) : undefined;
}

/** Whether a process with the pid runs. */
export function isRunning(pid: number): boolean {
  try {
    process.kill(pid, 0);
    return true;
  } catch {
    return false;
  }
}
