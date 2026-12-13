import { existsSync, mkdirSync, mkdtempSync, readFileSync, realpathSync, rmSync, statSync, utimesSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { dirname, join } from 'node:path';

import { afterEach, beforeEach, describe, expect, it } from 'vitest';

import { aShortFolder, SHORT_FOLDER_VARIABLE, startTestFolders } from './test-folders.js';
import type { ProcessTable, RecordedProcess } from './test-process.js';

const HOUR = 3_600_000;
const NOW = new Date('2026-11-16T12:00:00Z');

let outside: string;
let repository: string;
let shortRoot: string;
let env: Record<string, string | undefined>;
let processes: ProcessTable & { running: () => number[]; add: (process: { pid: number; paths: readonly string[] }) => void };

const NAMESPACE = 'pid:[4026531836]';
/** The process of this run, as the fake process table holds it. */
const THIS_RUN: RecordedProcess = { pid: 100, start: '9000' };

/** This machine's processes, in memory: a process is running until it is killed. */
function aProcessTable(): typeof processes {
  const table = new Map<number, { pid: number; start: string; paths: readonly string[] }>([[THIS_RUN.pid, { ...THIS_RUN, paths: [] }]]);
  return {
    list: () => [...table.values()].map(({ pid, start, paths }) => ({ pid, start, paths, command: `program ${String(pid)}` })),
    startOf: (pid) => table.get(pid)?.start,
    kill: (pid) => { table.delete(pid); },
    namespace: () => NAMESPACE,
    running: () => [...table.keys()],
    add: ({ pid, paths }) => { table.set(pid, { pid, start: `${String(pid)}0`, paths }); },
  };
}

/** An earlier run's folder, with the process that ran it named as its owner. */
function anOwnedRun(folder: string, owner: RecordedProcess & { namespace?: string }): string {
  mkdirSync(folder, { recursive: true });
  writeFileSync(join(folder, 'owner.json'), JSON.stringify({ namespace: NAMESPACE, ...owner }));
  return folder;
}

beforeEach(() => {
  outside = mkdtempSync(join(tmpdir(), 'aeolus-test-folders-'));
  repository = join(outside, 'repository');
  shortRoot = join(outside, 'short');
  mkdirSync(repository);
  mkdirSync(shortRoot);
  env = { TMPDIR: '/original' };
  processes = aProcessTable();
});

afterEach(() => {
  rmSync(outside, { recursive: true, force: true });
});

const start = (userId = 1000) => startTestFolders({ repositoryRoot: repository, shortRoot, userId, now: NOW, env, processes, owner: THIS_RUN });

/** A run folder an earlier run left, last touched `hoursAgo` hours before NOW. */
function anEarlierRun(folder: string, hoursAgo: number): string {
  mkdirSync(folder, { recursive: true });
  writeFileSync(join(folder, 'left'), 'x');
  const touched = new Date(NOW.getTime() - hoursAgo * HOUR);
  utimesSync(folder, touched, touched);
  return folder;
}

it('allocates a new short folder and keeps the contents of earlier folders', () => {
  env[SHORT_FOLDER_VARIABLE] = shortRoot;
  const first = aShortFolder(env);
  const marker = join(first, 'left');
  writeFileSync(marker, 'keep');

  const second = aShortFolder(env);

  expect(dirname(first)).toBe(realpathSync(shortRoot));
  expect(dirname(second)).toBe(realpathSync(shortRoot));
  expect(second).not.toBe(first);
  expect(existsSync(second)).toBe(true);
  expect(readFileSync(marker, 'utf8')).toBe('keep');
});

describe('the folders a test run makes its temporary folders in (#454)', () => {
  it("points TMPDIR at a folder of the repository's cache, outside the operating system's temporary folder", async () => {
    await start();

    expect(env.TMPDIR?.startsWith(join(repository, 'node_modules', '.cache', 'trierarch-tests'))).toBe(true);
    expect(existsSync(env.TMPDIR ?? '')).toBe(true);
  });

  it('gives a short folder under the short root (not the home, which is long on macOS) for what needs a short path, such as a socket', async () => {
    await start();

    const short = env.TRIERARCH_TEST_SHORT_FOLDER ?? '';
    expect(short.startsWith(shortRoot)).toBe(true);
    expect(short.slice(join(shortRoot, '.tt1000').length + 1).length).toBeLessThanOrEqual(4);
    expect(existsSync(short)).toBe(true);
  });

  it('removes both run folders and puts TMPDIR back when the run ends', async () => {
    const end = await start();
    const folders = [env.TMPDIR ?? '', env.TRIERARCH_TEST_SHORT_FOLDER ?? ''];

    await end();

    expect(folders.map((folder) => existsSync(folder))).toEqual([false, false]);
    expect(env.TMPDIR).toBe('/original');
    expect(env.TRIERARCH_TEST_SHORT_FOLDER).toBeUndefined();
  });

  it('removes the run folders older than 24 hours at its start, a killed run left, and keeps the newer ones', async () => {
    const bases = [join(repository, 'node_modules', '.cache', 'trierarch-tests'), join(shortRoot, '.tt1000')];
    const old = bases.map((base) => anEarlierRun(join(base, 'killed'), 25));
    const recent = bases.map((base) => anEarlierRun(join(base, 'running'), 23));

    await start();

    expect(old.map((folder) => existsSync(folder))).toEqual([false, false]);
    expect(recent.map((folder) => existsSync(folder))).toEqual([true, true]);
  });

  it('shares one run between the projects of a run: a second start reuses the folders and does not remove them', async () => {
    const first = await start();
    const folder = env.TMPDIR;

    const second = await start();
    await second();

    expect(env.TMPDIR).toBe(folder);
    expect(existsSync(folder ?? '')).toBe(true);
    await first();
    expect(existsSync(folder ?? '')).toBe(false);
  });

  it("keeps each user's short parent private and named by the user, so a second user of the machine can make its run folder too", async () => {
    const first = await start(1000);
    const firstShort = env.TRIERARCH_TEST_SHORT_FOLDER ?? '';
    env = { TMPDIR: '/original' };

    const second = await start(1001);
    const secondShort = env.TRIERARCH_TEST_SHORT_FOLDER ?? '';

    expect(existsSync(secondShort)).toBe(true);
    expect(dirname(secondShort)).not.toBe(dirname(firstShort));
    expect([dirname(firstShort), dirname(secondShort)].map((parent) => statSync(parent).mode & 0o777)).toEqual([0o700, 0o700]);
    await first();
    await second();
  });
});

describe('the processes a test run leaves behind under its folders (#734)', () => {
  it('stops each process a killed run left under its folders before the run starts', async () => {
    const killed = anOwnedRun(join(shortRoot, '.tt1000', 'dead'), { pid: 50, start: '500' });
    processes.add({ pid: 60, paths: [join(killed, 'h', '.local', 'bin', 'aeolus-trierarch')] });
    processes.add({ pid: 61, paths: [join(killed, 'machine')] });

    await start();

    expect(processes.running()).toEqual([THIS_RUN.pid]);
  });

  it('removes the folders of a killed run before the run starts', async () => {
    const killed = anOwnedRun(join(repository, 'node_modules', '.cache', 'trierarch-tests', 'dead'), { pid: 50, start: '500' });

    await start();

    expect(existsSync(killed)).toBe(false);
  });

  it('leaves alone the processes and folders of a run whose process still runs', async () => {
    processes.add({ pid: 50, paths: [] });
    const going = anOwnedRun(join(shortRoot, '.tt1000', 'live'), { pid: 50, start: '500' });
    processes.add({ pid: 60, paths: [join(going, 'h')] });

    await start();

    expect(processes.running()).toEqual([THIS_RUN.pid, 50, 60]);
    expect(existsSync(going)).toBe(true);
  });

  it('stops what a killed run left when its PID now names another process, and leaves that process alone', async () => {
    processes.add({ pid: 50, paths: [] });
    const reused = anOwnedRun(join(shortRoot, '.tt1000', 'reused'), { pid: 50, start: '499' });
    processes.add({ pid: 60, paths: [join(reused, 'h')] });

    await start();

    expect(processes.running()).toEqual([THIS_RUN.pid, 50]);
  });

  it('leaves alone a run made in another process namespace, whose process this run cannot see', async () => {
    const elsewhere = anOwnedRun(join(shortRoot, '.tt1000', 'other'), { pid: 50, start: '500', namespace: 'pid:[4026532000]' });
    processes.add({ pid: 60, paths: [join(elsewhere, 'h')] });

    await start();

    expect(processes.running()).toEqual([THIS_RUN.pid, 60]);
    expect(existsSync(elsewhere)).toBe(true);
  });

  it('leaves alone the processes outside the run folders, even beside them', async () => {
    processes.add({ pid: 60, paths: [join(shortRoot, '.tt1000', 'deadbeef')] });
    anOwnedRun(join(shortRoot, '.tt1000', 'dead'), { pid: 50, start: '500' });

    await start();

    expect(processes.running()).toEqual([THIS_RUN.pid, 60]);
  });

  it('fails the end of a run that left a process running under its folders, naming it, once it stopped it', async () => {
    const end = await start();
    processes.add({ pid: 70, paths: [join(env.TRIERARCH_TEST_SHORT_FOLDER ?? '', 'h', '.local', 'bin', 'aeolus-trierarch')] });
    processes.add({ pid: 71, paths: [join(env.TMPDIR ?? '', 'plugin-home')] });

    await expect(end()).rejects.toThrow(/2 processes.*\n- process 70 \(program 70\)\n- process 71 \(program 71\)/su);
    expect(processes.running()).toEqual([THIS_RUN.pid]);
  });

  it('ends a run that left no process running quietly', async () => {
    const end = await start();
    processes.add({ pid: 60, paths: ['/elsewhere'] });

    await expect(end()).resolves.toBeUndefined();
    expect(processes.running()).toEqual([THIS_RUN.pid, 60]);
  });
});
