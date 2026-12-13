/**
 * The watch of a test run (#734): a process of its own, outside the run, that waits until the run's process ended. A
 * run that ends stops it first; a run that was killed never ran its teardown, so the watch stops what the run recorded,
 * and what it saw descend from the run's process, and removes the run's folders. Run as
 * `node test-run-watch.ts <run as JSON>`.
 */
import { rmSync } from 'node:fs';
import { setTimeout as wait } from 'node:timers/promises';

import { z } from 'zod';

import type { WatchedRun } from './test-folders.ts';
import { liveTreesOf, procfs, readRecord, stopRecordedProcesses, type ProcessTable, type RecordedProcess } from './test-process.ts';

/** How often the watch looks whether the run's process still runs. */
const LOOK_EVERY_MS = 200;

const processSchema = z.object({ pid: z.number().int(), start: z.string() });
const runSchema = z.object({ owner: processSchema, record: z.string(), folders: z.array(z.string()) });

/** Waits until the run's process ended, then stops what the run left and removes its folders. */
export async function watchRun(at: { run: WatchedRun; processes: ProcessTable; pause: () => Promise<void> }): Promise<void> {
  const { owner } = at.run;
  const seen = new Map<number, RecordedProcess>();
  while (at.processes.startOf(owner.pid) === owner.start) {
    for (const process of liveTreesOf([owner], at.processes)) {
      if (process.pid !== owner.pid) seen.set(process.pid, process);
    }
    await at.pause();
  }
  await stopRecordedProcesses([...readRecord(at.run.record), ...seen.values()], at.processes);
  for (const folder of at.run.folders) {
    rmSync(folder, { recursive: true, force: true });
  }
}

if (import.meta.main) {
  await watchRun({ run: runSchema.parse(JSON.parse(process.argv[2] ?? '')), processes: procfs, pause: () => wait(LOOK_EVERY_MS) });
}
