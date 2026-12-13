import { existsSync, writeFileSync } from 'node:fs';
import { setTimeout as wait } from 'node:timers/promises';

import { it } from 'vitest';

import { aMachine } from '../../support/machine.js';

it('ends while a process it did not start names its machine', async () => {
  const machine = await aMachine();
  const outsider = `${process.env.PROCESS_CLEANUP_PIDS ?? ''}.outsider`;
  writeFileSync(process.env.PROCESS_CLEANUP_PIDS ?? '', JSON.stringify({ home: machine.home }));
  // The runner of this run starts the outsider, outside the run, and says so.
  for (let look = 0; look < 400 && !existsSync(outsider); look++) await wait(50);
});
