import { existsSync, mkdirSync, mkdtempSync, rmSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';

import { afterEach, beforeEach, describe, expect, it } from 'vitest';

import type { ProcessTable, RecordedProcess } from './test-process.js';
import { watchRun } from './test-run-watch.js';

/** The process that runs the watched run, as the fake process table holds it. */
const RUN: RecordedProcess = { pid: 100, start: '9000' };

let outside: string;
let folders: string[];
let runRecord: string;
let processes: ProcessTable & { running: () => number[]; add: (process: { pid: number; parent?: number }) => RecordedProcess };

/** This machine's processes, in memory: a process is running until it is killed. */
function aProcessTable(): typeof processes {
  const table = new Map<number, { pid: number; start: string; parent: number }>([[RUN.pid, { ...RUN, parent: 1 }]]);
  return {
    startOf: (pid) => table.get(pid)?.start,
    childrenOf: (pid) => [...table.values()].filter(({ parent }) => parent === pid).map((child) => child.pid),
    commandOf: (pid) => `program ${String(pid)}`,
    kill: (pid) => { table.delete(pid); },
    namespace: () => 'pid:[4026531836]',
    running: () => [...table.keys()],
    add: ({ pid, parent = 1 }) => {
      table.set(pid, { pid, start: `${String(pid)}0`, parent });
      return { pid, start: `${String(pid)}0` };
    },
  };
}

beforeEach(() => {
  outside = mkdtempSync(join(tmpdir(), 'aeolus-test-run-watch-'));
  folders = [join(outside, 'long'), join(outside, 'short')];
  for (const folder of folders) mkdirSync(folder);
  runRecord = join(folders[0] ?? '', 'started-pids');
  processes = aProcessTable();
});

afterEach(() => {
  rmSync(outside, { recursive: true, force: true });
});

/** Watches the run, its process killed (as a killed runner is) once the watch looked `looks` times. */
function watchUntilKilled(looks: number, meanwhile: (look: number) => void = () => undefined): Promise<void> {
  let look = 0;
  return watchRun({
    run: { owner: RUN, record: runRecord, folders },
    processes,
    pause: () => {
      look += 1;
      meanwhile(look);
      if (look === looks) processes.kill(RUN.pid);
      return Promise.resolve();
    },
  });
}

describe('the watch that stops what a killed test run left running (#734)', () => {
  it('stops each process the run recorded, and its descendants, once the run\'s process was killed', async () => {
    const proxy = processes.add({ pid: 60 });
    processes.add({ pid: 61, parent: 60 });
    writeFileSync(runRecord, `${String(proxy.pid)} ${proxy.start}\n`);

    await watchUntilKilled(3);

    expect(processes.running()).toEqual([]);
  });

  it('stops nothing while the run\'s process runs', async () => {
    const proxy = processes.add({ pid: 60 });
    writeFileSync(runRecord, `${String(proxy.pid)} ${proxy.start}\n`);
    const runningMeanwhile: number[][] = [];

    await watchUntilKilled(3, () => { runningMeanwhile.push(processes.running()); });

    expect(runningMeanwhile).toEqual([[RUN.pid, 60], [RUN.pid, 60], [RUN.pid, 60]]);
  });

  it('stops the processes it saw descend from the run\'s process while the run ran, such as its workers', async () => {
    await watchUntilKilled(2, (look) => { if (look === 1) processes.add({ pid: 70, parent: RUN.pid }); });

    expect(processes.running()).toEqual([]);
  });

  it('leaves alone a process of the same user the run never recorded', async () => {
    processes.add({ pid: 80 });

    await watchUntilKilled(1);

    expect(processes.running()).toEqual([80]);
  });

  it('removes the run\'s folders once it stopped what the run left', async () => {
    await watchUntilKilled(1);

    expect(folders.map((folder) => existsSync(folder))).toEqual([false, false]);
  });
});
