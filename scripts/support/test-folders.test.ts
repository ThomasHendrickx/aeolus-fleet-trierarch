import { appendFileSync, existsSync, mkdirSync, mkdtempSync, readFileSync, realpathSync, rmSync, statSync, utimesSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { dirname, join } from 'node:path';

import { afterEach, beforeEach, describe, expect, it } from 'vitest';

import { aShortFolder, SHORT_FOLDER_VARIABLE, startTestFolders, type WatchedRun } from './test-folders.js';
import { PROCESS_RECORD_VARIABLE, type ProcessTable, type RecordedProcess } from './test-process.js';

const HOUR = 3_600_000;
const NOW = new Date('2026-11-16T12:00:00Z');

let outside: string;
let repository: string;
let shortRoot: string;
let env: Record<string, string | undefined>;
let processes: ProcessTable & { running: () => number[]; add: (process: { pid: number; parent?: number; words?: readonly string[] }) => RecordedProcess };
let watched: WatchedRun[];

const NAMESPACE = 'pid:[4026531836]';
/** The process of this run, as the fake process table holds it. */
const THIS_RUN: RecordedProcess = { pid: 100, start: '9000' };
/** The process that watches this run, as the fake watch starts it. */
const WATCH: RecordedProcess = { pid: 90, start: '900' };

/** This machine's processes, in memory: a process is running until it is killed. */
function aProcessTable(): typeof processes {
  const table = new Map<number, { pid: number; start: string; parent: number; words: readonly string[] }>([[THIS_RUN.pid, { ...THIS_RUN, parent: 1, words: [] }]]);
  return {
    startOf: (pid) => table.get(pid)?.start,
    childrenOf: (pid) => [...table.values()].filter(({ parent }) => parent === pid).map((child) => child.pid),
    commandOf: (pid) => table.get(pid)?.words.join(' ') ?? '',
    kill: (pid) => { table.delete(pid); },
    namespace: () => NAMESPACE,
    running: () => [...table.keys()],
    add: ({ pid, parent = 1, words = [`program`, String(pid)] }) => {
      const added = { pid, start: `${String(pid)}0`, parent, words };
      table.set(pid, added);
      return { pid, start: added.start };
    },
  };
}

/** Adds each process to the record, one `<pid> <start time>` line each, as the run's launchers do. */
function record(file: string, ...recorded: readonly RecordedProcess[]): void {
  mkdirSync(dirname(file), { recursive: true });
  appendFileSync(file, recorded.map(({ pid, start }) => `${String(pid)} ${start}\n`).join(''));
}

/** An earlier run's folder, with the process that ran it named as its owner and its record of the processes it started. */
function anOwnedRun(folder: string, owner: RecordedProcess & { namespace?: string }): { folder: string; record: string } {
  mkdirSync(folder, { recursive: true });
  const runRecord = join(folder, 'started-pids');
  writeFileSync(join(folder, 'owner.json'), JSON.stringify({ namespace: NAMESPACE, record: runRecord, ...owner }));
  return { folder, record: runRecord };
}

beforeEach(() => {
  outside = mkdtempSync(join(tmpdir(), 'aeolus-test-folders-'));
  repository = join(outside, 'repository');
  shortRoot = join(outside, 'short');
  mkdirSync(repository);
  mkdirSync(shortRoot);
  env = { TMPDIR: '/original' };
  processes = aProcessTable();
  watched = [];
});

afterEach(() => {
  rmSync(outside, { recursive: true, force: true });
});

const start = (userId = 1000) => startTestFolders({
  repositoryRoot: repository, shortRoot, userId, now: NOW, env, processes, owner: THIS_RUN,
  watch: (run) => {
    watched.push(run);
    return processes.add({ pid: WATCH.pid });
  },
});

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

describe('the processes a test run started and left running (#734)', () => {
  it('stops each process a killed run recorded, and its descendants, before the run starts', async () => {
    const killed = anOwnedRun(join(shortRoot, '.tt1000', 'dead'), { pid: 50, start: '500' });
    const proxy = processes.add({ pid: 60 });
    processes.add({ pid: 61, parent: 60 });
    record(killed.record, proxy);

    await start();

    expect(processes.running()).toEqual([THIS_RUN.pid, WATCH.pid]);
  });

  it('leaves alone a process of the same user that names a killed run\'s folder in its command line, as the run never recorded it', async () => {
    const killed = anOwnedRun(join(shortRoot, '.tt1000', 'dead'), { pid: 50, start: '500' });
    processes.add({ pid: 60, words: ['tail', '-f', join(killed.folder, 'h', 'log')] });

    await start();

    expect(processes.running()).toEqual([THIS_RUN.pid, 60, WATCH.pid]);
  });

  it('removes the folders of a killed run before the run starts', async () => {
    const killed = anOwnedRun(join(repository, 'node_modules', '.cache', 'trierarch-tests', 'dead'), { pid: 50, start: '500' });

    await start();

    expect(existsSync(killed.folder)).toBe(false);
  });

  it('leaves alone the processes and folders of a run whose process still runs', async () => {
    processes.add({ pid: 50 });
    const going = anOwnedRun(join(shortRoot, '.tt1000', 'live'), { pid: 50, start: '500' });
    record(going.record, processes.add({ pid: 60 }));

    await start();

    expect(processes.running()).toEqual([THIS_RUN.pid, 50, 60, WATCH.pid]);
    expect(existsSync(going.folder)).toBe(true);
  });

  it('stops what a killed run recorded when its PID now names another process, and leaves that process alone', async () => {
    processes.add({ pid: 50 });
    const reused = anOwnedRun(join(shortRoot, '.tt1000', 'reused'), { pid: 50, start: '499' });
    record(reused.record, processes.add({ pid: 60 }));

    await start();

    expect(processes.running()).toEqual([THIS_RUN.pid, 50, WATCH.pid]);
  });

  it('leaves alone a recorded process whose PID now names another process', async () => {
    const killed = anOwnedRun(join(shortRoot, '.tt1000', 'dead'), { pid: 50, start: '500' });
    processes.add({ pid: 60 });
    record(killed.record, { pid: 60, start: '599' });

    await start();

    expect(processes.running()).toEqual([THIS_RUN.pid, 60, WATCH.pid]);
  });

  it('leaves alone a run made in another process namespace, whose process this run cannot see', async () => {
    const elsewhere = anOwnedRun(join(shortRoot, '.tt1000', 'other'), { pid: 50, start: '500', namespace: 'pid:[4026532000]' });
    record(elsewhere.record, processes.add({ pid: 60 }));

    await start();

    expect(processes.running()).toEqual([THIS_RUN.pid, 60, WATCH.pid]);
    expect(existsSync(elsewhere.folder)).toBe(true);
  });

  it('records the processes of a run in its own folder when the environment names no record, and names it to the run', async () => {
    await start();

    expect(env[PROCESS_RECORD_VARIABLE]).toBe(join(env.TMPDIR ?? '', 'started-pids'));
  });

  it('keeps the record the environment names', async () => {
    env[PROCESS_RECORD_VARIABLE] = join(outside, 'ci-record');
    const end = await start();

    await end();

    expect(env[PROCESS_RECORD_VARIABLE]).toBe(join(outside, 'ci-record'));
  });

  it('fails the end of a run that left a recorded process or its descendant running, naming each, once it stopped them', async () => {
    const end = await start();
    record(env[PROCESS_RECORD_VARIABLE] ?? '', processes.add({ pid: 70, words: ['aeolus-trierarch', 'proxy'] }));
    processes.add({ pid: 71, parent: 70, words: ['sleep', '600'] });

    await expect(end()).rejects.toThrow(/2 processes.*\n- process 70 \(aeolus-trierarch proxy\)\n- process 71 \(sleep 600\)/su);
    expect(processes.running()).toEqual([THIS_RUN.pid]);
  });

  it('ends quietly a run whose recorded processes all ended, leaving alone a process of the same user that names its folder', async () => {
    const end = await start();
    record(env[PROCESS_RECORD_VARIABLE] ?? '', { pid: 70, start: '700' });
    processes.add({ pid: 60, words: ['tail', '-f', join(env.TRIERARCH_TEST_SHORT_FOLDER ?? '', 'h', 'log')] });

    await expect(end()).resolves.toBeUndefined();
    expect(processes.running()).toEqual([THIS_RUN.pid, 60]);
  });

  it('starts a watch of the run, outside it, with its process, its record and its folders', async () => {
    await start();

    expect(watched).toEqual([{ owner: THIS_RUN, record: env[PROCESS_RECORD_VARIABLE], folders: [env.TMPDIR, env.TRIERARCH_TEST_SHORT_FOLDER] }]);
  });

  it('stops the watch when the run ends', async () => {
    const end = await start();

    await end();

    expect(processes.running()).toEqual([THIS_RUN.pid]);
  });
});
