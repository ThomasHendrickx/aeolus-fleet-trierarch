import { spawn } from 'node:child_process';
import { appendFileSync, readFileSync, writeFileSync } from 'node:fs';
import { join } from 'node:path';
import { setTimeout as wait } from 'node:timers/promises';

import { it } from 'vitest';

import { aMachine } from '../../support/machine.js';

it('ends with a process its machine started left running', async () => {
  const machine = await aMachine();
  // Detached in a session of its own, as the trierarch's service and its proxy are: its parent's end does not end it.
  const stray = spawn('sleep', ['600'], { cwd: machine.home, env: { HOME: machine.home, PATH: process.env.PATH ?? '' }, detached: true, stdio: 'ignore' });
  stray.unref();
  const stat = readFileSync(`/proc/${String(stray.pid)}/stat`, 'utf8');
  const start = stat.slice(stat.lastIndexOf(')') + 2).split(' ')[19] ?? '';
  // Recorded as the machine's launchers record what they start: by its PID and start time.
  appendFileSync(join(machine.machine, 'started-pids'), `${String(stray.pid)} ${start}\n`);
  writeFileSync(process.env.PROCESS_CLEANUP_PIDS ?? '', JSON.stringify({ pid: stray.pid, start }));
  if (process.env.PROCESS_CLEANUP_ENDING === 'timeout') {
    await wait(60_000);
  } else if (process.env.PROCESS_CLEANUP_ENDING === 'failure') {
    throw new Error('the fixture test failed');
  }
});
