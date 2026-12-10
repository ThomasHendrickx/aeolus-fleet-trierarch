import { spawn } from 'node:child_process';
import { createHash } from 'node:crypto';
import { existsSync, mkdirSync, mkdtempSync, readdirSync, readFileSync, rmSync, writeFileSync } from 'node:fs';
import { createServer, type IncomingMessage, type Server } from 'node:http';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { fileURLToPath } from 'node:url';

import { afterEach, beforeEach, describe, expect, it } from 'vitest';

import { scriptEnvironment } from './script-environment.js';

// aeolus-fleet.sh puts a file from the session's folder in its fleet and
// fetches a file a message names into it (the media design, slice S6), the
// crew token out of sight as for every call.

const SCRIPTS = fileURLToPath(new URL('../scripts/', import.meta.url));
const CREW_TOKEN = 'aeolus_ct_v1_kept_out_of_sight';
const SHIP_ID = 'shp_01m3tbfspe96yf1rnr4ank9h1a';
const MEDIA_ID = 'med_01m3tbfspe96yf1rnr4ank9h1e';
const MESSAGE_ID = 'msg_01m3tbfspe96yf1rnr4ank9h1d';
/** Bytes no text call carries whole: a zero byte, a byte that is not UTF-8, a line break and a carriage return. */
const IMAGE = Buffer.from([0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a, 0x00, 0xff, 0xfe, 0x0a, 0x00]);

/** One call the media stub received, with the headers a put states and its body as bytes. */
interface MediaCall {
  method: string;
  path: string;
  authorization: string | undefined;
  contentType: string | undefined;
  contentLength: string | undefined;
  idempotencyKey: string | undefined;
  mediaName: string | undefined;
  body: Buffer;
}

/** What the stub answers: JSON, or a file's bytes with its content type. */
type MediaAnswer = { status: number; json: unknown } | { status: 200; file: Buffer; contentType: string; isBrokenOff?: boolean };

interface MediaStub {
  url: string;
  calls: MediaCall[];
  close(): Promise<void>;
}

function bytesOf(request: IncomingMessage): Promise<Buffer> {
  return new Promise((resolve) => {
    const chunks: Buffer[] = [];
    request.on('data', (chunk: Buffer) => chunks.push(chunk));
    request.on('end', () => {
      resolve(Buffer.concat(chunks));
    });
  });
}

const header = (request: IncomingMessage, name: string): string | undefined => {
  const value = request.headers[name];
  return Array.isArray(value) ? value.join(', ') : value;
};

/** A stand-in for the fleet's REST door that answers each call with the next answer, the last one again once they run out. */
async function startMediaStub(answers: readonly MediaAnswer[], socket?: string): Promise<MediaStub> {
  const calls: MediaCall[] = [];
  const server: Server = createServer((request, response) => {
    void bytesOf(request).then((body) => {
      calls.push({
        method: request.method ?? '',
        path: request.url ?? '',
        authorization: header(request, 'authorization'),
        contentType: header(request, 'content-type'),
        contentLength: header(request, 'content-length'),
        idempotencyKey: header(request, 'idempotency-key'),
        mediaName: header(request, 'aeolus-media-name'),
        body,
      });
      const answer = answers[Math.min(calls.length - 1, answers.length - 1)] ?? { status: 500, json: {} };
      if ('file' in answer) {
        response.writeHead(200, { 'content-type': answer.contentType, 'content-length': String(answer.file.length), 'content-disposition': 'attachment' });
        if (answer.isBrokenOff === true) {
          // The connection breaks mid-fetch: half the stated bytes, then no more.
          response.write(answer.file.subarray(0, answer.file.length / 2), () => response.destroy());
          return;
        }
        response.end(answer.file);
        return;
      }
      response.writeHead(answer.status, { 'content-type': 'application/json' });
      response.end(JSON.stringify(answer.json));
    });
  });
  const url = await new Promise<string>((resolve) => {
    if (socket !== undefined) {
      server.listen(socket, () => {
        resolve(`unix:${socket}`);
      });
      return;
    }
    server.listen(0, '127.0.0.1', () => {
      const address = server.address();
      resolve(typeof address === 'object' && address !== null ? `http://127.0.0.1:${String(address.port)}` : '');
    });
  });
  return {
    url,
    calls,
    close: () =>
      new Promise((resolve) => {
        server.closeAllConnections();
        server.close(() => {
          resolve();
        });
      }),
  };
}

let data: string;
let folder: string;
let home: string;
let fleet: MediaStub | undefined;

beforeEach(() => {
  data = mkdtempSync(join(tmpdir(), 'aeolus-data-'));
  home = mkdtempSync(join(tmpdir(), 'aeolus-home-'));
  folder = mkdtempSync(join(tmpdir(), 'aeolus-folder-'));
});

afterEach(async () => {
  await fleet?.close();
  fleet = undefined;
  rmSync(data, { recursive: true, force: true });
  rmSync(home, { recursive: true, force: true });
  rmSync(folder, { recursive: true, force: true });
});

interface Run {
  status: number | null;
  stdout: string;
  stderr: string;
}

/** Runs a script from the session's folder, as a session's command does. */
function run(script: string, options: { args?: string[]; env?: Record<string, string>; stdin?: string } = {}): Promise<Run> {
  const child = spawn('bash', [join(SCRIPTS, script), ...(options.args ?? [])], {
    cwd: folder,
    env: scriptEnvironment({ HOME: home, AEOLUS_FOLDER: folder, AEOLUS_DATA: data, AEOLUS_BUSY_WAITS: '0 0 0 0', ...options.env }),
  });
  child.stdin.end(options.stdin ?? '');
  let stdout = '';
  let stderr = '';
  child.stdout.on('data', (chunk: Buffer) => {
    stdout += chunk.toString('utf8');
  });
  child.stderr.on('data', (chunk: Buffer) => {
    stderr += chunk.toString('utf8');
  });
  return new Promise((resolve) => {
    child.on('close', (status) => {
      resolve({ status, stdout, stderr });
    });
  });
}

async function crewedAt(answers: readonly MediaAnswer[]): Promise<MediaStub> {
  const started = await startMediaStub(answers);
  expect((await run('aeolus-identity.sh', { args: ['write', started.url, SHIP_ID, 'scout'], stdin: CREW_TOKEN })).status).toBe(0);
  return started;
}

function expectNoToken(result: Run): void {
  expect(result.stdout).not.toContain(CREW_TOKEN);
  expect(result.stderr).not.toContain(CREW_TOKEN);
}

/**
 * The env to run a script with, so that printf gives the code of a single
 * byte of 0x80 or over as a negative number, as the bash 3.2 macOS ships does
 * (a signed char): `printf '%d' "'é"` there prints -61, not 195.
 */
function aBashReadingHighBytesSigned(): Record<string, string> {
  const shim = join(data, 'signed-char.sh');
  writeFileSync(
    shim,
    [
      'printf() {',
      '  local args=() arg code',
      '  for arg in "$@"; do',
      `    if [[ $arg == \\'? ]]; then`,
      `      code=$(builtin printf '%d' "$arg")`,
      '      if ((code > 127)); then arg=$((code - 256)); fi',
      '    fi',
      '    args+=("$arg")',
      '  done',
      '  builtin printf "${args[@]}"',
      '}',
      '',
    ].join('\n'),
  );
  return { BASH_ENV: shim };
}

/** A file in the session's folder. */
function aFileInTheFolder(name: string, bytes: Buffer = IMAGE): string {
  writeFileSync(join(folder, name), bytes);
  return name;
}

const stored = { status: 200, json: { mediaId: MEDIA_ID } };
const busy = { status: 503, json: { code: 'SERVICE_UNAVAILABLE', message: 'The fleet is busy; nothing was stored.' } };
const notFound = { status: 404, json: { code: 'MEDIA_NOT_FOUND', message: 'No such media file for this message' } };
const theFile = { status: 200 as const, file: IMAGE, contentType: 'image/png' };

describe('aeolus-fleet putMedia', () => {
  it("puts a file from the folder as the body, with its content type, exact length, a key and the crew token, and prints the media id", async () => {
    fleet = await crewedAt([stored]);
    const file = aFileInTheFolder('login.png');

    const result = await run('aeolus-fleet.sh', { args: ['putMedia', file, 'image/png'] });

    expect(result.status).toBe(0);
    expect(JSON.parse(result.stdout)).toEqual({ mediaId: MEDIA_ID });
    expect(fleet.calls).toHaveLength(1);
    expect(fleet.calls[0]).toMatchObject({ method: 'POST', path: '/api/v1/ship/putMedia', authorization: `Bearer ${CREW_TOKEN}`, contentType: 'image/png', contentLength: '13', mediaName: undefined });
    expect(fleet.calls[0]?.idempotencyKey).toMatch(/^\S{8,}$/);
    expect(fleet.calls[0]?.body.equals(IMAGE)).toBe(true);
    expectNoToken(result);
  });

  it('states the name it is given, percent-encoded as UTF-8', async () => {
    fleet = await crewedAt([stored]);

    await run('aeolus-fleet.sh', { args: ['putMedia', aFileInTheFolder('login.png'), 'image/png', 'login page: café 100%.png'] });

    expect(fleet.calls[0]?.mediaName).toBe('login%20page%3A%20caf%C3%A9%20100%25.png');
  });

  it('states a non-ASCII name the same under a bash that reads a high byte as a negative number, as macOS bash 3.2 does (#721)', async () => {
    fleet = await crewedAt([stored]);

    await run('aeolus-fleet.sh', {
      args: ['putMedia', aFileInTheFolder('login.png'), 'image/png', 'login page: café 100%.png'],
      env: aBashReadingHighBytesSigned(),
    });

    expect(fleet.calls[0]?.mediaName).toBe('login%20page%3A%20caf%C3%A9%20100%25.png');
  });

  it('puts without a key with a new random one each time, never one made from the file, so a copy of the fleet confirms no guessed sealed file (R5)', async () => {
    fleet = await crewedAt([stored]);
    const file = aFileInTheFolder('login.png');
    const fileDigest = createHash('sha256').update(IMAGE).digest('hex');

    await run('aeolus-fleet.sh', { args: ['putMedia', file, 'image/png', 'login.png'] });
    await run('aeolus-fleet.sh', { args: ['putMedia', file, 'image/png', 'login.png'] });

    const [first = '', again = ''] = fleet.calls.map((call) => call.idempotencyKey ?? '');
    expect(first).toMatch(/^media-[0-9a-f]{32}$/);
    expect(again).toMatch(/^media-[0-9a-f]{32}$/);
    expect(again).not.toBe(first);
    expect(fileDigest).not.toContain(first.slice('media-'.length, 'media-'.length + 16));
  });

  it('puts the same file again with the key it is given, so a put made again on purpose stores it once', async () => {
    fleet = await crewedAt([stored]);
    const file = aFileInTheFolder('login.png');

    await run('aeolus-fleet.sh', { args: ['putMedia', file, 'image/png', 'login.png', 'screenshot-1'] });
    await run('aeolus-fleet.sh', { args: ['putMedia', file, 'image/png', 'login.png', 'screenshot-1'] });

    expect(fleet.calls.map((call) => call.idempotencyKey)).toEqual(['screenshot-1', 'screenshot-1']);
  });

  it('puts with the key it is given', async () => {
    fleet = await crewedAt([stored]);

    await run('aeolus-fleet.sh', { args: ['putMedia', aFileInTheFolder('login.png'), 'image/png', '', 'screenshot-1'] });

    expect(fleet.calls[0]).toMatchObject({ idempotencyKey: 'screenshot-1', mediaName: undefined });
  });

  it('puts an empty file with length 0', async () => {
    fleet = await crewedAt([stored]);

    const result = await run('aeolus-fleet.sh', { args: ['putMedia', aFileInTheFolder('empty.txt', Buffer.alloc(0)), 'text/plain'] });

    expect(result.status).toBe(0);
    expect(fleet.calls[0]).toMatchObject({ contentLength: '0' });
  });

  it('puts again with the same key and bytes while the fleet is busy', async () => {
    fleet = await crewedAt([busy, stored]);

    const result = await run('aeolus-fleet.sh', { args: ['putMedia', aFileInTheFolder('login.png'), 'image/png'] });

    expect(result.status).toBe(0);
    expect(fleet.calls).toHaveLength(2);
    expect(fleet.calls[1]?.idempotencyKey).toBe(fleet.calls[0]?.idempotencyKey);
    expect(fleet.calls[1]?.body.equals(IMAGE)).toBe(true);
  });

  it("says the fleet's refusal with its code and exits 1", async () => {
    fleet = await crewedAt([{ status: 413, json: { code: 'MEDIA_TOO_LARGE', message: 'A media file is at most 26214400 bytes' } }]);

    const result = await run('aeolus-fleet.sh', { args: ['putMedia', aFileInTheFolder('login.png'), 'image/png'] });

    expect(result.status).toBe(1);
    expect(result.stdout).toBe('aeolus: the fleet refused putMedia: MEDIA_TOO_LARGE: A media file is at most 26214400 bytes\n');
  });

  it('refuses a file it cannot read, calling nothing', async () => {
    fleet = await crewedAt([stored]);

    const result = await run('aeolus-fleet.sh', { args: ['putMedia', 'missing.png', 'image/png'] });

    expect(result.status).toBe(2);
    expect(result.stderr).toContain('missing.png');
    expect(fleet.calls).toEqual([]);
  });

  it('refuses without a content type, calling nothing', async () => {
    fleet = await crewedAt([stored]);

    const result = await run('aeolus-fleet.sh', { args: ['putMedia', aFileInTheFolder('login.png')] });

    expect(result.status).toBe(2);
    expect(fleet.calls).toEqual([]);
  });
});

describe('aeolus-fleet media', () => {
  it('fetches the file a message names into the folder, byte for byte, with the crew token, and prints where it is', async () => {
    fleet = await crewedAt([theFile]);

    const result = await run('aeolus-fleet.sh', { args: ['media', MESSAGE_ID, MEDIA_ID, 'login.png'] });

    expect(result.status).toBe(0);
    expect(JSON.parse(result.stdout)).toEqual({ path: 'login.png', contentType: 'image/png', bytes: 13 });
    expect(readFileSync(join(folder, 'login.png')).equals(IMAGE)).toBe(true);
    expect(fleet.calls).toHaveLength(1);
    expect(fleet.calls[0]).toMatchObject({ method: 'POST', path: '/api/v1/ship/media', authorization: `Bearer ${CREW_TOKEN}`, contentType: 'application/json' });
    expect(JSON.parse(fleet.calls[0]?.body.toString('utf8') ?? '')).toEqual({ messageId: MESSAGE_ID, mediaId: MEDIA_ID });
    expectNoToken(result);
  });

  it('fetches into a folder within the folder', async () => {
    fleet = await crewedAt([theFile]);
    mkdirSync(join(folder, 'evidence'));

    const result = await run('aeolus-fleet.sh', { args: ['media', MESSAGE_ID, MEDIA_ID, 'evidence/login.png'] });

    expect(result.status).toBe(0);
    expect(readFileSync(join(folder, 'evidence', 'login.png')).equals(IMAGE)).toBe(true);
  });

  it("says the fleet's refusal with its code, exits 1 and leaves no file behind", async () => {
    fleet = await crewedAt([notFound]);

    const result = await run('aeolus-fleet.sh', { args: ['media', MESSAGE_ID, MEDIA_ID, 'login.png'] });

    expect(result.status).toBe(1);
    expect(result.stdout).toBe('aeolus: the fleet refused media: MEDIA_NOT_FOUND: No such media file for this message\n');
    expect(readdirSync(folder)).toEqual([]);
  });

  it('keeps no part of a file whose fetch broke off, exits 6 as for no answer, and a fetch made again then stores it whole (A23)', async () => {
    fleet = await crewedAt([{ ...theFile, isBrokenOff: true }, theFile]);

    const broken = await run('aeolus-fleet.sh', { args: ['media', MESSAGE_ID, MEDIA_ID, 'login.png'] });

    expect(broken.status).toBe(6);
    expect(readdirSync(folder)).toEqual([]);

    const again = await run('aeolus-fleet.sh', { args: ['media', MESSAGE_ID, MEDIA_ID, 'login.png'] });

    expect(again.status).toBe(0);
    expect(readFileSync(join(folder, 'login.png')).equals(IMAGE)).toBe(true);
    expect(readdirSync(folder)).toEqual(['login.png']);
  });

  it('fetches again while the fleet is busy', async () => {
    fleet = await crewedAt([busy, theFile]);

    const result = await run('aeolus-fleet.sh', { args: ['media', MESSAGE_ID, MEDIA_ID, 'login.png'] });

    expect(result.status).toBe(0);
    expect(fleet.calls).toHaveLength(2);
    expect(readFileSync(join(folder, 'login.png')).equals(IMAGE)).toBe(true);
  });

  it('refuses a path where a file is already, calling nothing and leaving it as it was', async () => {
    fleet = await crewedAt([theFile]);
    aFileInTheFolder('login.png', Buffer.from('mine'));

    const result = await run('aeolus-fleet.sh', { args: ['media', MESSAGE_ID, MEDIA_ID, 'login.png'] });

    expect(result.status).toBe(2);
    expect(readFileSync(join(folder, 'login.png'), 'utf8')).toBe('mine');
    expect(fleet.calls).toEqual([]);
  });

  it('refuses without a message id, a media id and a path, calling nothing', async () => {
    fleet = await crewedAt([theFile]);

    const result = await run('aeolus-fleet.sh', { args: ['media', MESSAGE_ID, MEDIA_ID] });

    expect(result.status).toBe(2);
    expect(fleet.calls).toEqual([]);
  });
});

describe("media over the trierarch's socket (decision 0026)", () => {
  let sockets: string;
  let socket: string;

  beforeEach(() => {
    // Short, in the run's short folder: a Unix socket path is at most 104 bytes on macOS.
    sockets = mkdtempSync(join(process.env.TRIERARCH_TEST_SHORT_FOLDER ?? '', 's-'));
    socket = join(sockets, 'fleet.sock');
  });

  afterEach(() => {
    rmSync(sockets, { recursive: true, force: true });
  });

  async function crewedOverTheSocket(answers: readonly MediaAnswer[]): Promise<MediaStub> {
    const started = await startMediaStub(answers, socket);
    const written = await run('aeolus-identity.sh', { args: ['write', '--wake-by', 'trierarch', '--socket', socket, 'https://fleet.example.com', SHIP_ID, 'scout'], stdin: CREW_TOKEN });
    expect(written.status).toBe(0);
    return started;
  }

  it('puts a file over the socket with its headers and no bearer: the trierarch adds the crew token', async () => {
    fleet = await crewedOverTheSocket([stored]);

    const result = await run('aeolus-fleet.sh', { args: ['putMedia', aFileInTheFolder('login.png'), 'image/png', 'login.png', 'screenshot-1'] });

    expect(result.status).toBe(0);
    expect(fleet.calls[0]).toMatchObject({ path: '/api/v1/ship/putMedia', authorization: undefined, contentType: 'image/png', contentLength: '13', idempotencyKey: 'screenshot-1', mediaName: 'login.png' });
    expect(fleet.calls[0]?.body.equals(IMAGE)).toBe(true);
  });

  it('fetches a file over the socket with no bearer', async () => {
    fleet = await crewedOverTheSocket([theFile]);

    const result = await run('aeolus-fleet.sh', { args: ['media', MESSAGE_ID, MEDIA_ID, 'login.png'] });

    expect(result.status).toBe(0);
    expect(fleet.calls[0]).toMatchObject({ path: '/api/v1/ship/media', authorization: undefined });
    expect(existsSync(join(folder, 'login.png'))).toBe(true);
    expect(readFileSync(join(folder, 'login.png')).equals(IMAGE)).toBe(true);
  });
});
