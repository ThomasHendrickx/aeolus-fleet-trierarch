import { fileURLToPath } from 'node:url';

import { startTestFolders } from './test-folders.js';
import { procfs, startOf } from './test-process.js';

/**
 * Around the whole run: gives it its temporary folders (the short one in /tmp, as the home is long on macOS), and
 * removes them when it ends (#454), failing the run when a process still runs under them (#734). Every project lists it.
 */
export function setup(): Promise<() => Promise<void>> {
  const owner = { pid: process.pid, start: startOf(process.pid) ?? '' };
  return startTestFolders({ repositoryRoot: fileURLToPath(new URL('../../', import.meta.url)), shortRoot: '/tmp', userId: process.getuid?.() ?? 0, now: new Date(), env: process.env, processes: procfs, owner });
}
