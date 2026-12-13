import { spawn } from 'node:child_process';
import { once } from 'node:events';
import { appendFileSync, existsSync, mkdirSync, readdirSync, readFileSync, readlinkSync, writeFileSync } from 'node:fs';
import { join } from 'node:path';
import { setTimeout as wait } from 'node:timers/promises';

import { afterEach, beforeEach, describe, expect, it } from 'vitest';
import { z } from 'zod';

import { aMachine, runProgram, type Machine, type RunningCommand } from './support/machine.js';

// `aeolus-trierarch logs`: the last lines of the trierarch's log, which on Linux is the journal of its systemd user unit (docs/trierarch.md, "Logs"), and with --follow each line written after (#177).

const FOLLOWED_WITHIN_MS = 15_000;
/** A follower starts reading after it printed the last lines: lines written in that moment are not followed. */
const FOLLOWER_STARTS_MS = 2_000;
const JOURNAL = 'journalctl --user --unit aeolus-trierarch.service';
const SHIP = 'shp_01m6n75scq9v1tqcttft530g8t';

let machine: Machine;
let isRemoved: boolean;

beforeEach(async () => {
  isRemoved = false;
  machine = await aMachine();
});

afterEach(async () => {
  if (!isRemoved) await machine.remove();
});

const journal = () => join(machine.machine, 'systemd', 'trierarch.log');
const written = (lines: readonly string[]): void => {
  mkdirSync(join(machine.machine, 'systemd'), { recursive: true });
  writeFileSync(journal(), lines.map((line) => `${line}\n`).join(''));
};
const action = { time: '2026-10-06T15:00:00.000Z', shipId: SHIP, shipName: 'scout', action: 'crew', outcome: 'crewed, claude-code started in /worktrees/aeolus-fleet/scout' };
const failure = { time: '2026-10-06T15:00:05.000Z', shipId: SHIP, action: 'crew', outcome: 'failed: the fleet cannot be reached', next: 'the next pass tries again' };
const message = { time: '2026-10-06T15:00:10.000Z', level: 'warn', message: 'The loop failed and goes on: the fleet cannot be reached' };
const records = [action, failure, message].map((record) => JSON.stringify(record));

async function until(read: () => string, wanted: string): Promise<void> {
  const deadline = Date.now() + FOLLOWED_WITHIN_MS;
  while (!read().includes(wanted) && Date.now() < deadline) {
    await wait(100);
  }
  expect(read()).toContain(wanted);
}

/** The followers started in this machine's private home. */
function followers(): number[] {
  return readdirSync('/proc').flatMap((entry) => {
    if (!/^\d+$/.test(entry)) return [];
    try {
      const folder = `/proc/${entry}`;
      const words = readFileSync(join(folder, 'cmdline'), 'utf8').split('\0');
      return readlinkSync(join(folder, 'cwd')) === machine.home && words.includes('--follow') && words.includes('logs') ? [Number(entry)] : [];
    } catch {
      return [];
    }
  });
}

/** Runs an assertion while a log follower is active. */
async function withFollower(following: RunningCommand, check: () => Promise<void>): Promise<number> {
  let status: number;
  try {
    await check();
  } finally {
    status = await following.interrupt();
  }
  return status;
}

describe('logs', () => {
  it('leaves an unrelated process named by a stale proxy pid file running', async () => {
    const child = spawn('sleep', ['60']);
    const ended = once(child, 'exit');
    const folder = join(machine.trierarchHome, 'proxy');
    mkdirSync(folder, { recursive: true });
    writeFileSync(join(folder, 'proxy.pid'), String(child.pid));
    try {
      isRemoved = true;
      await machine.remove();
      expect(child.exitCode).toBeNull();
      expect(child.signalCode).toBeNull();
    } finally {
      if (child.exitCode === null && child.signalCode === null) child.kill('SIGKILL');
      await ended;
    }
  });

  it('leaves an unrelated process named by a stale service pid file running', async () => {
    const child = spawn('sleep', ['60']);
    const ended = once(child, 'exit');
    const state = join(machine.machine, 'systemd');
    const units = join(machine.home, '.config', 'systemd', 'user');
    mkdirSync(state, { recursive: true });
    mkdirSync(units, { recursive: true });
    writeFileSync(join(state, 'pid'), String(child.pid));
    writeFileSync(join(units, 'aeolus-trierarch.service'), '[Service]\nExecStart=/bin/true\n');
    try {
      isRemoved = true;
      await machine.remove();
      expect(child.signalCode).toBeNull();
    } finally {
      if (child.exitCode === null && child.signalCode === null) child.kill('SIGKILL');
      await ended;
    }
  });

  it('leaves an unrelated process named by a stale hold pid file running', async () => {
    const child = spawn('sleep', ['60']);
    const ended = once(child, 'exit');
    const folder = join(machine.trierarchHome, 'sessions', 'test-ship');
    mkdirSync(folder, { recursive: true });
    writeFileSync(join(folder, 'hold.pid'), String(child.pid));
    try {
      isRemoved = true;
      await machine.remove();
      expect(child.signalCode).toBeNull();
    } finally {
      if (child.exitCode === null && child.signalCode === null) child.kill('SIGKILL');
      await ended;
    }
  });

  it('stops a proxy that never wrote its pid file', async () => {
    const marker = join(machine.machine, 'proxy-started');
    const folder = join(machine.trierarchHome, 'proxy');
    const env = { HOME: machine.home, PATH: `${join(machine.machine, 'bin')}:${join(machine.machine, 'tools')}` };
    const program = "require('node:fs').writeFileSync(process.argv[1], String(process.pid)); setInterval(() => {}, 1000)";
    let recorded: { pid: number; start: string | undefined } | undefined;
    try {
      const started = await runProgram(['sh', '-c', '"$@" < /dev/null > /dev/null 2>&1 &', 'sh', process.execPath, '-e', program, marker, 'proxy', '--folder', folder], { cwd: machine.home, env });
      expect(started.status, started.stderr).toBe(0);
      await expect.poll(() => existsSync(marker)).toBe(true);
      const pid = Number(readFileSync(marker, 'utf8'));
      const stat = readFileSync(`/proc/${String(pid)}/stat`, 'utf8');
      recorded = { pid, start: stat.slice(stat.lastIndexOf(')') + 2).split(' ')[19] };
      isRemoved = true;
      await machine.remove();
      const current = existsSync(`/proc/${String(pid)}/stat`) ? readFileSync(`/proc/${String(pid)}/stat`, 'utf8') : '';
      const fields = current.slice(current.lastIndexOf(')') + 2).split(' ');
      expect(current === '' || fields[0] === 'Z' || fields[19] !== recorded.start).toBe(true);
    } finally {
      if (recorded !== undefined) {
        try {
          const stat = readFileSync(`/proc/${String(recorded.pid)}/stat`, 'utf8');
          if (stat.slice(stat.lastIndexOf(')') + 2).split(' ')[19] === recorded.start) process.kill(recorded.pid, 'SIGKILL');
        } catch { /* The proxy already ended. */ }
      }
    }
  });

  it('stops every proxy it started even when none wrote a pid file', async () => {
    const folder = join(machine.trierarchHome, 'proxy');
    const env = { HOME: machine.home, PATH: `${join(machine.machine, 'bin')}:${join(machine.machine, 'tools')}` };
    const program = "require('node:fs').writeFileSync(process.argv[1], String(process.pid)); setInterval(() => {}, 1000)";
    const recorded: { pid: number; start: string | undefined }[] = [];
    try {
      for (const name of ['first', 'second']) {
        const marker = join(machine.machine, name);
        const started = await runProgram(['sh', '-c', '"$@" < /dev/null > /dev/null 2>&1 &', 'sh', process.execPath, '-e', program, marker, 'proxy', '--folder', folder], { cwd: machine.home, env });
        expect(started.status, started.stderr).toBe(0);
        await expect.poll(() => existsSync(marker)).toBe(true);
        const pid = Number(readFileSync(marker, 'utf8'));
        const stat = readFileSync(`/proc/${String(pid)}/stat`, 'utf8');
        recorded.push({ pid, start: stat.slice(stat.lastIndexOf(')') + 2).split(' ')[19] });
      }
      isRemoved = true;
      await machine.remove();
      for (const { pid, start } of recorded) {
        const stat = existsSync(`/proc/${String(pid)}/stat`) ? readFileSync(`/proc/${String(pid)}/stat`, 'utf8') : '';
        const fields = stat.slice(stat.lastIndexOf(')') + 2).split(' ');
        expect(stat === '' || fields[0] === 'Z' || fields[19] !== start).toBe(true);
      }
    } finally {
      for (const { pid, start } of recorded) {
        try {
          const stat = readFileSync(`/proc/${String(pid)}/stat`, 'utf8');
          if (stat.slice(stat.lastIndexOf(')') + 2).split(' ')[19] === start) process.kill(pid, 'SIGKILL');
        } catch { /* The proxy already ended. */ }
      }
    }
  });

  it('stops a hold that never wrote its pid file', async () => {
    const marker = join(machine.machine, 'hold-started');
    const sessions = join(machine.trierarchHome, 'sessions');
    const env = { HOME: machine.home, PATH: `${join(machine.machine, 'bin')}:${join(machine.machine, 'tools')}` };
    const program = "require('node:fs').writeFileSync(process.argv[1], String(process.pid)); setInterval(() => {}, 1000)";
    let recorded: { pid: number; start: string | undefined } | undefined;
    try {
      const started = await runProgram(['sh', '-c', '"$@" < /dev/null > /dev/null 2>&1 &', 'sh', process.execPath, '-e', program, marker, 'hold', 'test-ship', '--sessions', sessions], { cwd: machine.home, env });
      expect(started.status, started.stderr).toBe(0);
      await expect.poll(() => existsSync(marker)).toBe(true);
      const pid = Number(readFileSync(marker, 'utf8'));
      const stat = readFileSync(`/proc/${String(pid)}/stat`, 'utf8');
      recorded = { pid, start: stat.slice(stat.lastIndexOf(')') + 2).split(' ')[19] };
      isRemoved = true;
      await machine.remove();
      const current = existsSync(`/proc/${String(pid)}/stat`) ? readFileSync(`/proc/${String(pid)}/stat`, 'utf8') : '';
      const fields = current.slice(current.lastIndexOf(')') + 2).split(' ');
      expect(current === '' || fields[0] === 'Z' || fields[19] !== recorded.start).toBe(true);
    } finally {
      if (recorded !== undefined) {
        try {
          const stat = readFileSync(`/proc/${String(recorded.pid)}/stat`, 'utf8');
          if (stat.slice(stat.lastIndexOf(')') + 2).split(' ')[19] === recorded.start) process.kill(recorded.pid, 'SIGKILL');
        } catch { /* The hold already ended. */ }
      }
    }
  });

  it('stops a command and its child when the machine is removed', async () => {
    const pidFile = join(machine.machine, 'command.pid');
    const program = "const child = require('node:child_process').spawn(process.execPath, ['-e', 'setInterval(() => {}, 1000)'], { stdio: 'ignore' }); require('node:fs').writeFileSync(process.argv[1], JSON.stringify([process.pid, child.pid])); setInterval(() => {}, 1000)";
    const command = machine.trierarch([], { as: [process.execPath, '-e', program, pidFile] });
    await expect.poll(() => existsSync(pidFile)).toBe(true);
    const pids = z.array(z.number()).parse(JSON.parse(readFileSync(pidFile, 'utf8')));
    const recorded = pids.map((pid) => {
      const stat = readFileSync(`/proc/${String(pid)}/stat`, 'utf8');
      return { pid, start: stat.slice(stat.lastIndexOf(')') + 2).split(' ')[19] };
    });
    try {
      isRemoved = true;
      await machine.remove();
      for (const { pid, start } of recorded) {
        const stat = existsSync(`/proc/${String(pid)}/stat`) ? readFileSync(`/proc/${String(pid)}/stat`, 'utf8') : '';
        const fields = stat.slice(stat.lastIndexOf(')') + 2).split(' ');
        expect(stat === '' || fields[0] === 'Z' || fields[19] !== start).toBe(true);
      }
    } finally {
      for (const { pid, start } of recorded) {
        try {
          const stat = readFileSync(`/proc/${String(pid)}/stat`, 'utf8');
          if (stat.slice(stat.lastIndexOf(')') + 2).split(' ')[19] === start) process.kill(pid, 'SIGKILL');
        } catch { /* The command already ended. */ }
      }
      await command;
    }
  });

  it('stops every service process it started when a restart leaves the old one running', async () => {
    const state = join(machine.machine, 'systemd');
    const units = join(machine.home, '.config', 'systemd', 'user');
    mkdirSync(units, { recursive: true });
    const program = `process.on('SIGTERM', () => {}); setInterval(() => {}, 1000)`;
    writeFileSync(join(units, 'aeolus-trierarch.service'), `[Service]\nExecStart=${process.execPath} -e "${program}"\n`);
    const systemctl = join(machine.machine, 'bin', 'systemctl');
    const env = { HOME: machine.home, USER: 'test', PATH: `${join(machine.machine, 'bin')}:${join(machine.machine, 'tools')}` };
    let processes: { pid: number; start: string }[] = [];
    try {
      expect((await runProgram([systemctl, '--user', 'start'], { cwd: machine.home, env })).status).toBe(0);
      await wait(200);
      expect((await runProgram([systemctl, '--user', 'restart'], { cwd: machine.home, env })).status).toBe(0);
      processes = readFileSync(join(state, 'started'), 'utf8').trim().split('\n').map((line) => {
        const [pid = '', start = ''] = line.split(' ');
        return { pid: Number(pid), start };
      });
      expect(processes).toHaveLength(2);
      isRemoved = true;
      await machine.remove();
      for (const { pid, start } of processes) {
        const stat = existsSync(`/proc/${String(pid)}/stat`) ? readFileSync(`/proc/${String(pid)}/stat`, 'utf8') : '';
        const fields = stat.slice(stat.lastIndexOf(')') + 2).split(' ');
        expect(stat === '' || fields[0] === 'Z' || fields[19] !== start).toBe(true);
      }
    } finally {
      if (processes.length === 0 && existsSync(join(state, 'started'))) {
        processes = readFileSync(join(state, 'started'), 'utf8').trim().split('\n').map((line) => {
          const [pid = '', start = ''] = line.split(' ');
          return { pid: Number(pid), start };
        });
      }
      for (const { pid, start } of processes) {
        try {
          const stat = readFileSync(`/proc/${String(pid)}/stat`, 'utf8');
          if (stat.slice(stat.lastIndexOf(')') + 2).split(' ')[19] === start) process.kill(pid, 'SIGKILL');
        } catch { /* The service already ended. */ }
      }
    }
  });

  it('finishes teardown when the service manager does not answer', async () => {
    const units = join(machine.home, '.config', 'systemd', 'user');
    const pidFile = join(machine.machine, 'hung.pid');
    const marker = join(machine.machine, 'hung');
    mkdirSync(units, { recursive: true });
    writeFileSync(join(units, 'aeolus-trierarch.service'), '[Service]\nExecStart=/bin/true\n');
    writeFileSync(join(machine.machine, 'bin', 'systemctl'), `#!/bin/bash\nif [ ! -e '${marker}' ]; then touch '${marker}'; echo $$ > '${pidFile}'; exec sleep 120; fi\nexit 0\n`);
    const sessions = join(machine.trierarchHome, 'sessions');
    const holdFolder = join(sessions, 'test-ship');
    mkdirSync(holdFolder, { recursive: true });
    const hold = spawn(process.execPath, ['-e', 'setInterval(() => {}, 1000)', 'hold', '--sessions', sessions], { stdio: 'ignore' });
    const holdEnded = once(hold, 'exit');
    if (hold.pid === undefined) throw new Error('the test hold did not start');
    writeFileSync(join(holdFolder, 'hold.pid'), String(hold.pid));
    isRemoved = true;
    const removing = machine.remove();
    let recorded: { pid: number; start: string | undefined } | undefined;
    try {
      await expect.poll(() => existsSync(pidFile)).toBe(true);
      const pid = Number(readFileSync(pidFile, 'utf8'));
      const stat = readFileSync(`/proc/${String(pid)}/stat`, 'utf8');
      recorded = { pid, start: stat.slice(stat.lastIndexOf(')') + 2).split(' ')[19] };
      expect(await Promise.race([removing.then(() => true, () => true), wait(20_000).then(() => false)])).toBe(true);
      // The hung service manager outlives what teardown waits for: teardown stops it and names it as left (#734).
      await expect(removing).rejects.toThrow(`process ${String(pid)} (sleep 120)`);
      await expect.poll(() => hold.signalCode).toBe('SIGKILL');
    } finally {
      if (hold.exitCode === null && hold.signalCode === null) hold.kill('SIGKILL');
      await holdEnded;
      if (recorded !== undefined) {
        try {
          const stat = readFileSync(`/proc/${String(recorded.pid)}/stat`, 'utf8');
          if (stat.slice(stat.lastIndexOf(')') + 2).split(' ')[19] === recorded.start) process.kill(recorded.pid, 'SIGKILL');
        } catch { /* The service manager already ended. */ }
      }
      await removing.catch(() => undefined);
    }
  });

  it('stops a follower when its assertion fails', async () => {
    written(['ready']);
    const following = machine.start(['logs', '--follow']);
    try {
      await until(following.stdout, 'ready');
      const [pid = 0] = followers();
      expect(pid).toBeGreaterThan(0);
      await expect(withFollower(following, () => Promise.reject(new Error('assertion failed')))).rejects.toThrow('assertion failed');
      expect(followers()).toEqual([]);
    } finally {
      await following.interrupt();
    }
  });

  it('stops started children when the machine is removed', async () => {
    written(['ready']);
    const commands = [machine.start(['logs', '--follow']), machine.start(['logs', '--follow'])];
    try {
      await Promise.all(commands.map((command) => until(command.stdout, 'ready')));
      const pids = followers();
      expect(pids).toHaveLength(2);
      isRemoved = true;
      await machine.remove();
      for (const pid of pids) expect(() => process.kill(pid, 0)).toThrow();
    } finally {
      await Promise.all(commands.map((command) => command.interrupt()));
    }
  });

  it('renders the records of the log for the operator, and a line that is no record as it is', async () => {
    written([...records, 'an older line']);

    const ran = await machine.trierarch(['logs']);

    expect(ran.status, ran.stderr).toBe(0);
    expect(ran.stdout.split('\n')).toEqual([
      `2026-10-06T15:00:00.000Z ${SHIP} (scout) crew: crewed, claude-code started in /worktrees/aeolus-fleet/scout`,
      `2026-10-06T15:00:05.000Z ${SHIP} crew: failed: the fleet cannot be reached. Next: the next pass tries again`,
      '2026-10-06T15:00:10.000Z warn The loop failed and goes on: the fleet cannot be reached',
      'an older line',
      '',
    ]);
  });

  it('gives the journal and the records with --json, a line that is no record as { line }', async () => {
    written([...records, 'an older line']);

    const ran = await machine.trierarch(['logs', '--json']);

    expect(ran.status, ran.stderr).toBe(0);
    expect(JSON.parse(ran.stdout)).toEqual({ journal: JOURNAL, lines: [action, failure, message, { line: 'an older line' }] });
  });

  it('shows the last 50 lines, or the last --lines', async () => {
    written(Array.from({ length: 60 }, (_, index) => `line ${String(index + 1)}`));

    const byDefault = await machine.trierarch(['logs']);
    const few = await machine.trierarch(['logs', '--lines', '2']);
    const inline = await machine.trierarch(['logs', '--lines=1']);

    expect(byDefault.stdout.split('\n').filter((line) => line !== '')).toEqual(Array.from({ length: 50 }, (_, index) => `line ${String(index + 11)}`));
    expect(few.stdout).toBe('line 59\nline 60\n');
    expect(inline.stdout).toBe('line 60\n');
  });

  it('says so when the log holds no line yet', async () => {
    const ran = await machine.trierarch(['logs']);

    expect(ran.status).toBe(0);
    expect(ran.stdout).toBe(`No log lines yet in the journal (${JOURNAL}).\n`);
  });

  it('refuses a --lines that is no whole number, as text and as JSON', async () => {
    for (const lines of ['many', '2.5', '-1']) {
      const ran = await machine.trierarch(['logs', '--lines', lines]);
      const json = await machine.trierarch(['logs', '--lines', lines, '--json']);

      expect(ran.status).toBe(1);
      expect(ran.stdout).toBe('--lines takes a whole number\n');
      expect(json.status).toBe(1);
      expect(JSON.parse(json.stdout)).toEqual({ error: '--lines takes a whole number' });
    }
  });

  it('with --follow shows the last lines, then each line written after, until it is stopped', async () => {
    written([...records, 'an older line']);

    const following = machine.start(['logs', '--follow', '--lines', '2']);
    const status = await withFollower(following, async () => {
      await until(following.stdout, 'an older line\n');
      await wait(FOLLOWER_STARTS_MS);
      appendFileSync(journal(), `${JSON.stringify({ ...message, message: 'a later record' })}\nplain later line\n`);
      await until(following.stdout, 'plain later line\n');
    });

    expect(following.stdout().split('\n')).toEqual([
      '2026-10-06T15:00:10.000Z warn The loop failed and goes on: the fleet cannot be reached',
      'an older line',
      '2026-10-06T15:00:10.000Z warn a later record',
      'plain later line',
      '',
    ]);
    expect(status).toBe(0);
  });

  it('with --follow and --json writes each line as one JSON object', async () => {
    written([JSON.stringify(action)]);

    const following = machine.start(['logs', '--follow', '--json']);
    await withFollower(following, async () => {
      await until(following.stdout, '"crew"');
      await wait(FOLLOWER_STARTS_MS);
      appendFileSync(journal(), 'plain later line\n');
      await until(following.stdout, 'plain later line');
    });

    expect(following.stdout().split('\n')).toEqual([JSON.stringify(action), JSON.stringify({ line: 'plain later line' }), '']);
  });
});
