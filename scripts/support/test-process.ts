import { appendFileSync, readdirSync, readFileSync, readlinkSync } from 'node:fs';
import { setTimeout as wait } from 'node:timers/promises';

/** Stops only the process and descendants started by this test, by their individual PIDs. */
export function stopProcess(pid: number, parent: number): void {
  try {
    const stat = readFileSync(`/proc/${String(pid)}/stat`, 'utf8');
    const fields = stat.slice(stat.lastIndexOf(')') + 2).split(' ');
    if (Number(fields[1]) !== parent) return;
    const started = fields[19];
    process.kill(pid, 'SIGSTOP');
    const children = (() => {
      try { return readFileSync(`/proc/${String(pid)}/task/${String(pid)}/children`, 'utf8').trim(); } catch { return ''; }
    })();
    for (const child of children.split(' ').filter(Boolean).map(Number)) stopProcess(child, pid);
    const current = readFileSync(`/proc/${String(pid)}/stat`, 'utf8');
    if (current.slice(current.lastIndexOf(')') + 2).split(' ')[19] === started) process.kill(pid, 'SIGKILL');
  } catch {
    // The process ended while it was being stopped.
  }
}

/** Records the descendants of a live process before it can exit and reparent them. */
export function descendantsOf(pid: number): { pid: number; start: string }[] {
  try {
    const children = readFileSync(`/proc/${String(pid)}/task/${String(pid)}/children`, 'utf8').trim();
    return children.split(' ').filter(Boolean).map(Number).flatMap((child) => {
      try {
        const stat = readFileSync(`/proc/${String(child)}/stat`, 'utf8');
        const fields = stat.slice(stat.lastIndexOf(')') + 2).split(' ');
        const start = fields[19];
        return Number(fields[1]) === pid && start !== undefined ? [{ pid: child, start }, ...descendantsOf(child)] : [];
      } catch { return []; }
    });
  } catch { return []; }
}

/** Stops only descendants whose recorded PID still names the same process. */
export function stopDescendants(recorded: readonly { pid: number; start: string }[]): void {
  for (const { pid, start } of recorded.toReversed()) {
    try {
      const stat = readFileSync(`/proc/${String(pid)}/stat`, 'utf8');
      if (stat.slice(stat.lastIndexOf(')') + 2).split(' ')[19] === start) process.kill(pid, 'SIGKILL');
    } catch { /* The descendant already ended. */ }
  }
}

/** Names the file a test run records each process it starts in, one `<pid> <start time>` line each, for the leftovers check to read. */
export const PROCESS_RECORD_VARIABLE = 'AEOLUS_TEST_PROCESS_RECORD';

/** A process as /proc names it: its PID and its start time, so a reused PID is never taken for it. */
export interface RecordedProcess { readonly pid: number; readonly start: string }

/** The start time of the live process, none when it ended or is a zombie. */
export function startOf(pid: number): string | undefined {
  try {
    const stat = readFileSync(`/proc/${String(pid)}/stat`, 'utf8');
    const fields = stat.slice(stat.lastIndexOf(')') + 2).split(' ');
    return fields[0] === 'Z' ? undefined : fields[19];
  } catch { return undefined; }
}

/** Records the live process in the run's record, when the run names one, and says it as recorded. */
export function recordTestProcess(pid: number | undefined): RecordedProcess | undefined {
  if (pid === undefined || !Number.isInteger(pid) || pid <= 1) return undefined;
  const start = startOf(pid);
  if (start === undefined) return undefined;
  const record = process.env[PROCESS_RECORD_VARIABLE];
  if (record !== undefined && record !== '') appendFileSync(record, `${String(pid)} ${start}\n`);
  return { pid, start };
}

/** Kills the recorded process only while its PID still names it. */
export function killRecorded(recorded: RecordedProcess | undefined): void {
  if (recorded === undefined || startOf(recorded.pid) !== recorded.start) return;
  try { process.kill(recorded.pid, 'SIGKILL'); } catch { /* It ended meanwhile. */ }
}

/** A process as a run finds it: the paths it runs from or in (its program, its folder, its HOME and each word of its command line). */
export interface ListedProcess extends RecordedProcess {
  readonly paths: readonly string[];
  readonly command: string;
}

/** What a test run reads of this machine's processes and how it stops one: /proc on Linux, nothing elsewhere. */
export interface ProcessTable {
  /** Every live process this user may read, but this process itself. */
  list: () => readonly ListedProcess[];
  /** The start time of the live process, none when it ended or is a zombie. */
  startOf: (pid: number) => string | undefined;
  kill: (pid: number) => void;
  /** This process's PID namespace: a PID names the same process only within one. */
  namespace: () => string | undefined;
}

function linkOf(path: string): string[] {
  try { return [readlinkSync(path)]; } catch { return []; }
}

function homeOf(pid: number): string[] {
  try {
    const home = readFileSync(`/proc/${String(pid)}/environ`, 'utf8').split('\0').find((entry) => entry.startsWith('HOME='));
    return home === undefined ? [] : [home.slice('HOME='.length)];
  } catch { return []; }
}

function wordsOf(pid: number): string[] {
  try { return readFileSync(`/proc/${String(pid)}/cmdline`, 'utf8').split('\0').filter(Boolean); } catch { return []; }
}

/** This machine's processes, as /proc names them. */
export const procfs: ProcessTable = {
  list: () => {
    let names: string[];
    try { names = readdirSync('/proc'); } catch { return []; }
    return names.filter((name) => /^\d+$/u.test(name)).map(Number).filter((pid) => pid !== process.pid).flatMap((pid) => {
      const start = startOf(pid);
      if (start === undefined) return [];
      const words = wordsOf(pid);
      return [{ pid, start, paths: [...linkOf(`/proc/${String(pid)}/exe`), ...linkOf(`/proc/${String(pid)}/cwd`), ...homeOf(pid), ...words], command: words.join(' ') }];
    });
  },
  startOf,
  kill: (pid) => { try { process.kill(pid, 'SIGKILL'); } catch { /* It ended meanwhile. */ } },
  namespace: () => linkOf('/proc/self/ns/pid')[0],
};

/** How long a stopped process may take to end before the run gives up waiting for it. */
const STOP_WAIT_MS = 10_000;
const STOP_POLL_MS = 50;

function isUnder(path: string, folder: string): boolean {
  return path === folder || path.startsWith(`${folder}/`);
}

/**
 * Stops every process that runs from or in the folder (its program, its working folder, its HOME or a word of its
 * command line lies there), each by its PID and start time, waits for each to end, and says each it stopped
 * (`process <pid> (<command line>)`).
 */
export async function stopProcessesUnder(folders: readonly string[], processes: ProcessTable): Promise<string[]> {
  const found = processes.list().filter(({ paths }) => paths.some((path) => folders.some((folder) => isUnder(path, folder))));
  for (const { pid, start } of found) {
    if (processes.startOf(pid) === start) processes.kill(pid);
  }
  await untilEnded(found, processes);
  return found.map(({ pid, command }) => `process ${String(pid)} (${command})`);
}

/** Waits, at most STOP_WAIT_MS, until none of the recorded processes runs. */
export async function untilEnded(recorded: readonly RecordedProcess[], processes: Pick<ProcessTable, 'startOf'> = { startOf }): Promise<void> {
  const isRunning = ({ pid, start }: RecordedProcess): boolean => processes.startOf(pid) === start;
  for (let waited = 0; waited < STOP_WAIT_MS && recorded.some(isRunning); waited += STOP_POLL_MS) await wait(STOP_POLL_MS);
}

/** Stops the process and its descendants, as stopProcess does, and waits until each ended. */
export async function stopTree(pid: number, parent: number): Promise<void> {
  const start = startOf(pid);
  const tree = [...(start === undefined ? [] : [{ pid, start }]), ...descendantsOf(pid)];
  stopProcess(pid, parent);
  await untilEnded(tree);
}
