import { existsSync, readFileSync, writeFileSync } from 'node:fs';
import { join } from 'node:path';
import { setTimeout as wait } from 'node:timers/promises';

import { beforeEach, it } from 'vitest';

import { aMachine, type Machine } from '../../support/machine.js';

let machine: Machine;

// The machine is made in its own hook, so the test's short timeout is spent waiting, not making it.
beforeEach(async () => {
  machine = await aMachine();
});

it('times out, then launches a command while its teardown runs', async () => {
  // The test times out at 2 seconds; teardown then runs the machine's uninstall, which takes 4.
  await wait(3_000);
  const pidFile = join(machine.home, 'late.pid');
  let outcome: { refused: string } | { started: { pid: number; start: string }[] };
  try {
    machine.start(['follow']);
    for (let look = 0; look < 40 && !existsSync(pidFile); look++) await wait(50);
    const started = existsSync(pidFile) ? [Number(readFileSync(pidFile, 'utf8'))] : [];
    outcome = {
      started: started.map((pid) => {
        const stat = readFileSync(`/proc/${String(pid)}/stat`, 'utf8');
        return { pid, start: stat.slice(stat.lastIndexOf(')') + 2).split(' ')[19] ?? '' };
      }),
    };
  } catch (error) {
    outcome = { refused: error instanceof Error ? error.message : String(error) };
  }
  writeFileSync(process.env.PROCESS_CLEANUP_PIDS ?? '', JSON.stringify(outcome));
});
