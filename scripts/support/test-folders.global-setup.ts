import { spawn } from 'node:child_process';
import { fileURLToPath } from 'node:url';

import { startTestFolders, type WatchedRun } from './test-folders.js';
import { procfs, startOf, type RecordedProcess } from './test-process.js';

const WATCH = fileURLToPath(new URL('test-run-watch.ts', import.meta.url));

/**
 * Starts the run's watch in a session of its own, so the end of the run's process, or of its process group, does not
 * end it. None where no /proc tells the run's process apart: the watch would take it as ended at once.
 */
function startWatch(run: WatchedRun): RecordedProcess | undefined {
  if (run.owner.start === '') return undefined;
  const watch = spawn(process.execPath, [WATCH, JSON.stringify(run)], { detached: true, stdio: 'ignore' });
  watch.unref();
  const start = watch.pid === undefined ? undefined : startOf(watch.pid);
  return watch.pid === undefined || start === undefined ? undefined : { pid: watch.pid, start };
}

/**
 * Around the whole run: gives it its temporary folders (the short one in /tmp, as the home is long on macOS), and
 * removes them when it ends (#454), failing the run when a process it started still runs (#734). Every project lists it.
 */
export function setup(): Promise<() => Promise<void>> {
  const owner = { pid: process.pid, start: startOf(process.pid) ?? '' };
  return startTestFolders({ repositoryRoot: fileURLToPath(new URL('../../', import.meta.url)), shortRoot: '/tmp', userId: process.getuid?.() ?? 0, now: new Date(), env: process.env, processes: procfs, owner, watch: startWatch });
}
