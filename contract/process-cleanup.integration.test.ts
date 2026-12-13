import { type ChildProcess, spawn } from 'node:child_process';
import { existsSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { setTimeout as wait } from 'node:timers/promises';
import { fileURLToPath } from 'node:url';

import { expect, inject, it } from 'vitest';
import { z } from 'zod';

import { PROCESS_RECORD_VARIABLE } from '../scripts/support/test-process.js';

const ROOT = fileURLToPath(new URL('..', import.meta.url));
const VITEST = join(ROOT, 'node_modules', 'vitest', 'vitest.mjs');
const CONFIG = join(ROOT, 'contract', 'fixtures', 'process-cleanup', 'vitest.config.ts');

const processSchema = z.object({ pid: z.number().int().gt(1), start: z.string().min(1) });
type RecordedProcess = z.infer<typeof processSchema>;

function isRunning(recorded: RecordedProcess): boolean {
  try {
    const stat = readFileSync(`/proc/${String(recorded.pid)}/stat`, 'utf8');
    const fields = stat.slice(stat.lastIndexOf(')') + 2).split(' ');
    return fields[0] !== 'Z' && fields[19] === recorded.start;
  } catch { return false; }
}

/** The processes a run recorded for the leftovers check, by their PIDs. */
function recordedIn(record: string): Set<number> {
  return new Set(existsSync(record) ? readFileSync(record, 'utf8').split('\n').filter(Boolean).map((line) => Number(line.split(' ')[0])) : []);
}

it.each(['success', 'failure', 'timeout'])('leaves no fleet, service or proxy process after a test %s', async (ending) => {
  const folder = mkdtempSync(join(tmpdir(), 'process-cleanup-'));
  const pidsFile = join(folder, 'pids');
  const record = join(folder, 'process-record');
  const child = spawn(process.execPath, [VITEST, 'run', '--config', CONFIG], {
    cwd: ROOT,
    env: { ...process.env, PROCESS_CLEANUP_POSTGRES_URL: inject('postgresUrl'), PROCESS_CLEANUP_PIDS: pidsFile, PROCESS_CLEANUP_ENDING: ending, [PROCESS_RECORD_VARIABLE]: record, NO_COLOR: '1' },
    stdio: ['ignore', 'pipe', 'pipe'],
  });
  let output = '';
  child.stdout.on('data', (chunk: Buffer) => { output += chunk.toString(); });
  child.stderr.on('data', (chunk: Buffer) => { output += chunk.toString(); });
  const exited = await new Promise<number | null>((resolve, reject) => {
    child.on('error', reject);
    child.on('close', resolve);
  });
  const { started, descendants } = existsSync(pidsFile) ? z.object({ started: z.array(processSchema), descendants: z.array(processSchema) }).parse(JSON.parse(readFileSync(pidsFile, 'utf8'))) : { started: [], descendants: [] };
  const pids = [...started, ...descendants];
  try {
    expect(exited, output).toBe(ending === 'success' ? 0 : 1);
    expect(started.length, output).toBeGreaterThanOrEqual(4);
    expect(pids.filter(isRunning), output).toEqual([]);
    expect(started.filter(({ pid }) => !recordedIn(record).has(pid)), output).toEqual([]);
  } finally {
    for (const recorded of pids) if (isRunning(recorded)) process.kill(recorded.pid, 'SIGKILL');
    rmSync(folder, { recursive: true, force: true });
  }
}, 180_000);


it.each(['failure', 'timeout'])('leaves no plugin command or fleet worker after a test %s', async (ending) => {
  const folder = mkdtempSync(join(tmpdir(), 'plugin-process-cleanup-'));
  const pidsFile = join(folder, 'pids');
  const config = join(ROOT, 'contract', 'fixtures', 'process-cleanup', 'plugin-vitest.config.ts');
  const child = spawn(process.execPath, [VITEST, 'run', '--config', config, '-t', 'plugin process cleanup fixture'], {
    cwd: ROOT,
    env: { ...process.env, PROCESS_CLEANUP_POSTGRES_URL: inject('postgresUrl'), PROCESS_CLEANUP_PIDS: pidsFile, PROCESS_CLEANUP_ENDING: ending, PROCESS_CLEANUP_PLUGIN: '1', PROCESS_CLEANUP_CHILD: join(folder, 'child'), NO_COLOR: '1' },
    stdio: ['ignore', 'pipe', 'pipe'],
  });
  let output = '';
  child.stdout.on('data', (chunk: Buffer) => { output += chunk.toString(); });
  child.stderr.on('data', (chunk: Buffer) => { output += chunk.toString(); });
  const exited = await new Promise<number | null>((resolve, reject) => {
    child.on('error', reject);
    child.on('close', resolve);
  });
  const pids = existsSync(pidsFile) ? z.tuple([processSchema, processSchema, processSchema]).parse(JSON.parse(readFileSync(pidsFile, 'utf8'))) : [];
  try {
    expect(exited, output).toBe(1);
    expect(pids, output).toHaveLength(3);
    expect(pids.filter(isRunning), output).toEqual([]);
  } finally {
    for (const recorded of pids) if (isRunning(recorded)) process.kill(recorded.pid, 'SIGKILL');
    rmSync(folder, { recursive: true, force: true });
  }
}, 180_000);


it('closes the plugin fleet when setup fails before the door starts', async () => {
  const folder = mkdtempSync(join(tmpdir(), 'plugin-setup-cleanup-'));
  const stateFile = join(folder, 'state');
  const config = join(ROOT, 'contract', 'fixtures', 'process-cleanup', 'plugin-vitest.config.ts');
  const child = spawn(process.execPath, [VITEST, 'run', '--config', config, '-t', 'plugin process cleanup fixture'], {
    cwd: ROOT,
    env: { ...process.env, PROCESS_CLEANUP_POSTGRES_URL: inject('postgresUrl'), PROCESS_CLEANUP_PIDS: stateFile, PROCESS_CLEANUP_PLUGIN: '1', PROCESS_CLEANUP_SETUP: '1', NO_COLOR: '1' },
    stdio: ['ignore', 'pipe', 'pipe'],
  });
  let output = '';
  child.stdout.on('data', (chunk: Buffer) => { output += chunk.toString(); });
  child.stderr.on('data', (chunk: Buffer) => { output += chunk.toString(); });
  const exited = await new Promise<number | null>((resolve, reject) => {
    child.on('error', reject);
    child.on('close', resolve);
  });
  try {
    expect(exited, output).toBe(1);
    expect(existsSync(stateFile), output).toBe(true);
    expect(readFileSync(stateFile, 'utf8'), output).toBe('false');
  } finally {
    rmSync(folder, { recursive: true, force: true });
  }
}, 180_000);


it.each(['ignore', 'exit', 'interrupt', 'external'])('stops a machine command and its child in %s mode', async (ending) => {
  const folder = mkdtempSync(join(tmpdir(), 'command-cleanup-'));
  const pidsFile = join(folder, 'pids');
  const config = join(ROOT, 'contract', 'fixtures', 'process-cleanup', 'command-vitest.config.ts');
  const program = join(ROOT, 'contract', 'fixtures', 'process-cleanup', 'ignores-interrupt.sh');
  const child = spawn(process.execPath, [VITEST, 'run', '--config', config], {
    cwd: ROOT,
    env: { ...process.env, AEOLUS_TRIERARCH_UNDER_TEST: program, PROCESS_CLEANUP_PIDS: pidsFile, PROCESS_CLEANUP_ENDING: ending, NO_COLOR: '1' },
    stdio: ['ignore', 'pipe', 'pipe'],
  });
  let output = '';
  child.stdout.on('data', (chunk: Buffer) => { output += chunk.toString(); });
  child.stderr.on('data', (chunk: Buffer) => { output += chunk.toString(); });
  const exited = await new Promise<number | null>((resolve, reject) => {
    child.on('error', reject);
    child.on('close', resolve);
  });
  const pids = existsSync(pidsFile) ? z.tuple([processSchema, processSchema, processSchema]).parse(JSON.parse(readFileSync(pidsFile, 'utf8'))) : [];
  try {
    expect(exited, output).toBe(1);
    expect(pids, output).toHaveLength(3);
    expect(pids.filter(isRunning), output).toEqual([]);
  } finally {
    for (const recorded of pids) if (isRunning(recorded)) process.kill(recorded.pid, 'SIGKILL');
    rmSync(folder, { recursive: true, force: true });
  }
}, 60_000);


it.each(['success', 'failure', 'timeout'])('fails a test that leaves a process its machine started running after a test %s, and stops that process (#734)', async (ending) => {
  const folder = mkdtempSync(join(tmpdir(), 'stray-cleanup-'));
  const pidsFile = join(folder, 'pids');
  const config = join(ROOT, 'contract', 'fixtures', 'process-cleanup', 'stray-vitest.config.ts');
  const program = join(ROOT, 'contract', 'fixtures', 'process-cleanup', 'ignores-interrupt.sh');
  const child = spawn(process.execPath, [VITEST, 'run', '--config', config], {
    cwd: ROOT,
    env: { ...process.env, AEOLUS_TRIERARCH_UNDER_TEST: program, PROCESS_CLEANUP_PIDS: pidsFile, PROCESS_CLEANUP_ENDING: ending, NO_COLOR: '1' },
    stdio: ['ignore', 'pipe', 'pipe'],
  });
  let output = '';
  child.stdout.on('data', (chunk: Buffer) => { output += chunk.toString(); });
  child.stderr.on('data', (chunk: Buffer) => { output += chunk.toString(); });
  const exited = await new Promise<number | null>((resolve, reject) => {
    child.on('error', reject);
    child.on('close', resolve);
  });
  const stray = existsSync(pidsFile) ? processSchema.parse(JSON.parse(readFileSync(pidsFile, 'utf8'))) : undefined;
  try {
    expect(exited, output).toBe(1);
    expect(stray, output).toBeDefined();
    expect(output).toMatch(new RegExp(`left 1 process running under its machine.*process ${String(stray?.pid)} \\(sleep 600\\)`, 'su'));
    expect([stray].filter((recorded) => recorded !== undefined && isRunning(recorded)), output).toEqual([]);
  } finally {
    if (stray !== undefined && isRunning(stray)) process.kill(stray.pid, 'SIGKILL');
    rmSync(folder, { recursive: true, force: true });
  }
}, 60_000);


/** Runs a fixture's own Vitest run to its end, with the environment given, and says its exit code and output. */
async function aFixtureRun(config: string, env: Readonly<Record<string, string>>): Promise<{ exited: number | null; output: string }> {
  const child = spawn(process.execPath, [VITEST, 'run', '--config', join(ROOT, 'contract', 'fixtures', 'process-cleanup', config)], {
    cwd: ROOT,
    env: { ...process.env, ...env, NO_COLOR: '1' },
    stdio: ['ignore', 'pipe', 'pipe'],
  });
  let output = '';
  child.stdout.on('data', (chunk: Buffer) => { output += chunk.toString(); });
  child.stderr.on('data', (chunk: Buffer) => { output += chunk.toString(); });
  const exited = await new Promise<number | null>((resolve, reject) => {
    child.on('error', reject);
    child.on('close', resolve);
  });
  return { exited, output };
}

it('leaves running a process of the same user it never started that names the machine in its command line (#734)', async () => {
  const folder = mkdtempSync(join(tmpdir(), 'outsider-cleanup-'));
  const pidsFile = join(folder, 'pids');
  let outsider: ChildProcess | undefined;
  const watching = (async () => {
    for (let look = 0; look < 1_200 && !existsSync(pidsFile); look++) await wait(50);
    const { home } = z.object({ home: z.string() }).parse(JSON.parse(readFileSync(pidsFile, 'utf8')));
    // Started by this test, outside the fixture's run, as a person's `tail -f` of a file in the machine would be.
    outsider = spawn(process.execPath, ['-e', 'setInterval(() => {}, 1000)', join(home, 'log')], { stdio: 'ignore' });
    await new Promise((resolve) => outsider?.once('spawn', resolve));
    writeFileSync(`${pidsFile}.outsider`, '');
  })();
  try {
    const { exited, output } = await aFixtureRun('outsider-vitest.config.ts', { AEOLUS_TRIERARCH_UNDER_TEST: join(ROOT, 'contract', 'fixtures', 'process-cleanup', 'ignores-interrupt.sh'), PROCESS_CLEANUP_PIDS: pidsFile });
    await watching;
    expect(exited, output).toBe(0);
    expect(outsider?.exitCode, output).toBeNull();
    expect(outsider?.signalCode, output).toBeNull();
  } finally {
    outsider?.kill('SIGKILL');
    rmSync(folder, { recursive: true, force: true });
  }
}, 120_000);

it('starts no command a timed-out test launches once its teardown began, and leaves none running (#734)', async () => {
  const folder = mkdtempSync(join(tmpdir(), 'late-cleanup-'));
  const pidsFile = join(folder, 'pids');
  let started: RecordedProcess[] = [];
  try {
    const { exited, output } = await aFixtureRun('late-vitest.config.ts', { AEOLUS_TRIERARCH_UNDER_TEST: join(ROOT, 'contract', 'fixtures', 'process-cleanup', 'slow-uninstall.sh'), PROCESS_CLEANUP_PIDS: pidsFile });
    const outcome = existsSync(pidsFile) ? z.union([z.object({ refused: z.string() }), z.object({ started: z.array(processSchema) })]).parse(JSON.parse(readFileSync(pidsFile, 'utf8'))) : undefined;
    started = outcome !== undefined && 'started' in outcome ? outcome.started : [];
    expect(exited, output).toBe(1);
    const refusal = outcome !== undefined && 'refused' in outcome ? outcome.refused : `launched: ${JSON.stringify(outcome)}`;
    expect(refusal, output).toContain('teardown');
    expect(started.filter(isRunning), output).toEqual([]);
  } finally {
    for (const recorded of started) if (isRunning(recorded)) process.kill(recorded.pid, 'SIGKILL');
    rmSync(folder, { recursive: true, force: true });
  }
}, 120_000);

it('stops what a killed run started, without another run starting (#734)', async () => {
  const folder = mkdtempSync(join(tmpdir(), 'killed-cleanup-'));
  const pidsFile = join(folder, 'pids');
  // The fixture's run is a run of its own: none of this run's folders, record or marker.
  const env = Object.fromEntries(Object.entries(process.env).filter((entry): entry is [string, string] => entry[1] !== undefined && !['TRIERARCH_TEST_RUN', 'TRIERARCH_TEST_SHORT_FOLDER', PROCESS_RECORD_VARIABLE].includes(entry[0])));
  const child = spawn(process.execPath, [VITEST, 'run', '--config', join(ROOT, 'contract', 'fixtures', 'process-cleanup', 'killed-vitest.config.ts')], {
    cwd: ROOT,
    env: { ...env, PROCESS_CLEANUP_PIDS: pidsFile, NO_COLOR: '1' },
    stdio: 'ignore',
  });
  const exited = new Promise((resolve) => child.once('close', resolve));
  let started: RecordedProcess | undefined;
  try {
    await expect.poll(() => existsSync(pidsFile), { timeout: 60_000 }).toBe(true);
    started = processSchema.parse(JSON.parse(readFileSync(pidsFile, 'utf8')));
    expect(isRunning(started)).toBe(true);
    child.kill('SIGKILL');
    await exited;
    const recorded = started;
    await expect.poll(() => isRunning(recorded), { timeout: 20_000 }).toBe(false);
  } finally {
    if (child.exitCode === null && child.signalCode === null) child.kill('SIGKILL');
    if (started !== undefined && isRunning(started)) process.kill(started.pid, 'SIGKILL');
    rmSync(folder, { recursive: true, force: true });
  }
}, 120_000);
