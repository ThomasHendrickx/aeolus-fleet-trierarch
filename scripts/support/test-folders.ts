import { randomBytes } from 'node:crypto';
import { mkdirSync, mkdtempSync, readdirSync, readFileSync, realpathSync, rmSync, statSync, writeFileSync } from 'node:fs';
import { dirname, join } from 'node:path';

import { z } from 'zod';

import { PROCESS_RECORD_VARIABLE, readRecord, stopRecordedProcesses, type ProcessTable, type RecordedProcess } from './test-process.js';

/** A run folder untouched for this long belongs to a run that was killed. */
const STALE_AFTER_MS = 24 * 3_600_000;

const RUN_MARKER = 'TRIERARCH_TEST_RUN';
/** Names, in each run folder, the process that runs the run and its record: once that process ended, what the record names was left by a killed run. */
const OWNER_FILE = 'owner.json';
const ownerSchema = z.object({ pid: z.number().int(), start: z.string(), namespace: z.string().optional(), record: z.string().optional() });
/** The run's record of the processes it starts, in its own folder, when the environment names none. */
const RECORD_FILE = 'started-pids';
/** Names the short run folder, for what needs a short path (a Unix socket's is at most 104 bytes on macOS). */
export const SHORT_FOLDER_VARIABLE = 'TRIERARCH_TEST_SHORT_FOLDER';

/** A new folder made atomically within the short run folder to keep ship socket paths within the system limit. */
export function aShortFolder(env: Readonly<Record<string, string | undefined>>): string {
  return realpathSync(mkdtempSync(`${env[SHORT_FOLDER_VARIABLE] ?? '.'}/`));
}

export interface TestFolders {
  readonly repositoryRoot: string;
  /** A short folder to make the short run folder in: /tmp, as the home is long on macOS and a socket's path is at most 104 bytes there. */
  readonly shortRoot: string;
  /** The user's id: names the short parent, so users of one machine do not share it. */
  readonly userId: number;
  readonly now: Date;
  /** The environment to set TMPDIR in: process.env for a run. */
  readonly env: Record<string, string | undefined>;
  /** This machine's processes, to stop what a run started and left running. */
  readonly processes: ProcessTable;
  /** The process that runs this run, named in its folders as their owner. */
  readonly owner: RecordedProcess;
  /** Starts a process, outside the run, that stops what the run recorded once the run's own process was killed; says it, to stop it at the run's end. */
  readonly watch: (run: WatchedRun) => RecordedProcess | undefined;
}

/** What the watch of a run is given: the process that runs it, its record and its folders. */
export interface WatchedRun {
  readonly owner: RecordedProcess;
  readonly record: string;
  readonly folders: readonly string[];
}

/**
 * Makes the folders one test run makes its temporary folders in, and points
 * TMPDIR at the first, so every `os.tmpdir()` of the run lands there and
 * nothing is left in the operating system's temporary folder: a run folder
 * of the repository's ignored cache, and a short one under the short root (`.tt<uid>`, private to the user, as short as a ship's socket path needs), named by
 * TRIERARCH_TEST_SHORT_FOLDER. The run records each process it starts, by PID
 * and start time, in the record AEOLUS_TEST_PROCESS_RECORD names, its own
 * folder's when the environment names none. First it stops what a killed run
 * recorded and removes its folders (#734), and removes the run folders older
 * than 24 hours, so a killed run leaves nothing for long. Then it starts the
 * watch that does the same once this run's process is killed. Returns what
 * ends the run: it stops every recorded process still running and its
 * descendants, stops the watch, removes both folders, and fails naming each
 * process it stopped, as a test left it running. Called again within the run
 * (each project's global setup calls it), it reuses the run's folders and its
 * end does nothing.
 */
export async function startTestFolders(at: TestFolders): Promise<() => Promise<void>> {
  const { env } = at;
  if (env[RUN_MARKER] !== undefined) {
    return () => Promise.resolve();
  }
  const bases = [join(at.repositoryRoot, 'node_modules', '.cache', 'trierarch-tests'), join(at.shortRoot, `.tt${String(at.userId)}`)];
  for (const base of bases) {
    await removeKilledRuns(base, { processes: at.processes, self: at.owner });
    removeStale(base, at.now);
  }
  // Four characters: a ship's socket path, in the short folder, is at most 104 bytes on macOS.
  const run = randomBytes(2).toString('hex');
  const [long = '', short = ''] = bases.map((base) => join(base, run));
  mkdirSync(long, { recursive: true });
  // The short parent is private to the user (0700), so another user of the machine makes its own beside it.
  mkdirSync(dirname(short), { recursive: true, mode: 0o700 });
  mkdirSync(short);
  const givenRecord = env[PROCESS_RECORD_VARIABLE];
  const record = givenRecord === undefined || givenRecord === '' ? join(long, RECORD_FILE) : givenRecord;
  const owner = JSON.stringify({ ...at.owner, namespace: at.processes.namespace(), record });
  for (const folder of [long, short]) {
    writeFileSync(join(folder, OWNER_FILE), owner);
  }
  const before = env.TMPDIR;
  env.TMPDIR = long;
  env[SHORT_FOLDER_VARIABLE] = short;
  env[RUN_MARKER] = run;
  env[PROCESS_RECORD_VARIABLE] = record;
  const watch = at.watch({ owner: at.owner, record, folders: [long, short] });
  return async () => {
    // The run's own process is in its record when a fleet ran in it: it is not left by the run.
    const left = await stopRecordedProcesses(readRecord(record).filter(({ pid }) => pid !== at.owner.pid), at.processes);
    if (watch !== undefined && at.processes.startOf(watch.pid) === watch.start) at.processes.kill(watch.pid);
    for (const folder of [long, short]) {
      rmSync(folder, { recursive: true, force: true });
    }
    if (before === undefined) {
      delete env.TMPDIR;
    } else {
      env.TMPDIR = before;
    }
    if (givenRecord === undefined) Reflect.deleteProperty(env, PROCESS_RECORD_VARIABLE);
    Reflect.deleteProperty(env, SHORT_FOLDER_VARIABLE);
    Reflect.deleteProperty(env, RUN_MARKER);
    if (left.length > 0) {
      throw new Error(`The test run left ${String(left.length)} ${left.length === 1 ? 'process' : 'processes'} it started running, now stopped:\n${left.map((item) => `- ${item}`).join('\n')}`);
    }
  };
}

/** The process a run folder names as its owner, and its record, when it names one this run can judge: one of its own PID namespace. */
function ownerOf(folder: string, processes: ProcessTable): (RecordedProcess & { record?: string }) | undefined {
  try {
    const owner = ownerSchema.parse(JSON.parse(readFileSync(join(folder, OWNER_FILE), 'utf8')));
    return owner.namespace === processes.namespace() ? owner : undefined;
  } catch {
    return undefined;
  }
}

/** Stops what each run folder's record names once the run's owner ended, and removes the folder: a killed run's teardown never ran. */
async function removeKilledRuns(base: string, at: { processes: ProcessTable; self: RecordedProcess }): Promise<void> {
  const { processes, self } = at;
  let names: string[];
  try {
    names = readdirSync(base);
  } catch {
    return;
  }
  for (const name of names) {
    const folder = join(base, name);
    const owner = ownerOf(folder, processes);
    if (owner === undefined || processes.startOf(owner.pid) === owner.start) continue;
    const recorded = owner.record === undefined ? [] : readRecord(owner.record);
    await stopRecordedProcesses(recorded.filter(({ pid }) => pid !== self.pid), processes);
    rmSync(folder, { recursive: true, force: true });
  }
}

function removeStale(base: string, now: Date): void {
  let names: string[];
  try {
    names = readdirSync(base);
  } catch {
    return;
  }
  for (const name of names) {
    const folder = join(base, name);
    try {
      if (now.getTime() - statSync(folder).mtimeMs > STALE_AFTER_MS) {
        rmSync(folder, { recursive: true, force: true });
      }
    } catch {
      // Another run removed it, or it cannot be: no matter to this run.
    }
  }
}
