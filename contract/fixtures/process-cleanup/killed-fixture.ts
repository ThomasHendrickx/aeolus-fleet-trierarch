import { spawn } from 'node:child_process';
import { writeFileSync } from 'node:fs';
import { setTimeout as wait } from 'node:timers/promises';

import { it } from 'vitest';

import { recordTestProcess } from '../../../scripts/support/test-process.js';

it('starts a process of the run and waits until the run is killed', async () => {
  // Detached in a session of its own, as the trierarch's service and its proxy are: its parent's end does not end it.
  const started = spawn('sleep', ['600'], { detached: true, stdio: 'ignore' });
  started.unref();
  const recorded = recordTestProcess(started.pid);
  writeFileSync(process.env.PROCESS_CLEANUP_PIDS ?? '', JSON.stringify(recorded));
  await wait(120_000);
});
