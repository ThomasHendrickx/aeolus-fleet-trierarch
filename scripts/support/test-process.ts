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

/** What a test run reads of this machine's processes and how it stops one: /proc on Linux, nothing elsewhere. */
export interface ProcessTable {
  /** The start time of the live process, none when it ended or is a zombie. */
  startOf: (pid: number) => string | undefined;
  /** The live process's children, by their PIDs. */
  childrenOf: (pid: number) => readonly number[];
  commandOf: (pid: number) => string;
  kill: (pid: number) => void;
  /** This process's PID namespace: a PID names the same process only within one. */
  namespace: () => string | undefined;
}

function linkOf(path: string): string[] {
  try { return [readlinkSync(path)]; } catch { return []; }
}

/** This machine's processes, as /proc names them. */
export const procfs: ProcessTable = {
  startOf,
  // Every thread's children: a Go program starts its children from whichever of its threads runs.
  childrenOf: (pid) => {
    try {
      return readdirSync(`/proc/${String(pid)}/task`).flatMap((task) => {
        try { return readFileSync(`/proc/${String(pid)}/task/${task}/children`, 'utf8').trim().split(' ').filter(Boolean).map(Number); } catch { return []; }
      });
    } catch { return []; }
  },
  commandOf: (pid) => {
    try { return readFileSync(`/proc/${String(pid)}/cmdline`, 'utf8').split('\0').filter(Boolean).join(' '); } catch { return ''; }
  },
  kill: (pid) => { try { process.kill(pid, 'SIGKILL'); } catch { /* It ended meanwhile. */ } },
  namespace: () => linkOf('/proc/self/ns/pid')[0],
};

/** The processes a record names, one `<pid> <start time>` line each; none when it holds none or is missing. */
export function readRecord(path: string): RecordedProcess[] {
  let text: string;
  try { text = readFileSync(path, 'utf8'); } catch { return []; }
  return text.split('\n').flatMap((line) => {
    const [pid = '', start = ''] = line.trim().split(' ');
    return /^\d+$/u.test(pid) && start !== '' ? [{ pid: Number(pid), start }] : [];
  });
}

/**
 * The recorded processes that still run as themselves, with each live descendant: what the run started, as its own
 * records and the kernel's parent links say, never what a process's command line or folder names.
 */
export function liveTreesOf(recorded: readonly RecordedProcess[], processes: ProcessTable): RecordedProcess[] {
  const found = new Map<number, RecordedProcess>();
  const visit = (process: RecordedProcess): void => {
    if (found.has(process.pid) || processes.startOf(process.pid) !== process.start) return;
    found.set(process.pid, process);
    for (const child of processes.childrenOf(process.pid)) {
      const start = processes.startOf(child);
      if (start !== undefined) visit({ pid: child, start });
    }
  };
  for (const process of recorded) visit(process);
  return [...found.values()];
}

/** How long a stopped process may take to end before the run gives up waiting for it. */
const STOP_WAIT_MS = 10_000;
const STOP_POLL_MS = 50;

/**
 * Stops each recorded process that still runs as itself and each of its live descendants, by PID and start time,
 * waits for each to end, and says each it stopped (`process <pid> (<command line>)`).
 */
export async function stopRecordedProcesses(recorded: readonly RecordedProcess[], processes: ProcessTable): Promise<string[]> {
  const found = liveTreesOf(recorded, processes).map((process) => ({ ...process, command: processes.commandOf(process.pid) }));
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
