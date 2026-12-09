import { spawn } from 'node:child_process';
import { mkdtempSync, readFileSync, rmSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { Readable } from 'node:stream';
import { fileURLToPath } from 'node:url';

import { beforeEach, describe, expect, it, onTestFinished } from 'vitest';

import { createApp, createMigratedDatabase, createPrismaClient, createUseCases, FLEET_URL, newKey, OPERATOR, operatorCaller, secretOf, unwrap } from '@aeolus-fleet/core/testing';

import { scriptEnvironment } from './script-environment.js';

// One agent ship hands another an image through the plugin's calls on a real
// fleet (the media design, slice S6): scout puts a file from its folder and
// sends a message naming it; builder receives the message and fetches the file
// into its own folder, byte for byte.

const SCRIPTS = fileURLToPath(new URL('../scripts/', import.meta.url));
/** An image's bytes, with a zero byte, bytes that are not UTF-8 and line breaks, over the 256 KB a message carries. */
const IMAGE = Buffer.concat([Buffer.from([0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a, 0x00, 0xff]), Buffer.alloc(400 * 1024, 0xab)]);

type MediaStore = NonNullable<Parameters<typeof createApp>[0]['mediaStore']>;

/** The fleet's media store, in memory: the bytes of each object by its fleet, media file and number. */
function aMediaStoreInMemory(): MediaStore {
  const objects = new Map<string, Buffer>();
  const keyOf = (object: { fleetId: string; mediaId: string; number: number }) => `${object.fleetId}/${object.mediaId}/${String(object.number)}`;
  return {
    async write(object, content) {
      const chunks: Uint8Array[] = [];
      for await (const chunk of content.bytes) chunks.push(chunk);
      const bytes = Buffer.concat(chunks);
      if (bytes.length !== content.length) return { isOk: false, error: { kind: 'mediaLengthNotAsStated' } };
      objects.set(keyOf(object), bytes);
      return { isOk: true, value: undefined };
    },
    read(object) {
      const bytes = objects.get(keyOf(object));
      if (bytes === undefined) return Promise.resolve({ isOk: false, error: { kind: 'mediaObjectMissing' } });
      return Promise.resolve({ isOk: true, value: { bytes: Readable.from([new Uint8Array(bytes)]), length: bytes.length } });
    },
    delete(deleted) {
      for (const object of deleted) objects.delete(keyOf(object));
      return Promise.resolve({ isOk: true, value: undefined });
    },
    list() {
      return Promise.resolve({ isOk: true, value: [] });
    },
  };
}

interface Run {
  status: number | null;
  stdout: string;
}

/** The id a fleet's answer names under the key, such as a put's mediaId or a send's messageId. */
function idIn(answer: string, key: string): string {
  return new RegExp(`"${key}":"(\\w+)"`).exec(answer)?.[1] ?? '';
}

/** A session's folder, plugin data and home, each its own. */
interface Session {
  folder: string;
  data: string;
  home: string;
}

function aSession(): Session {
  const session = { folder: mkdtempSync(join(tmpdir(), 'aeolus-folder-')), data: mkdtempSync(join(tmpdir(), 'aeolus-data-')), home: mkdtempSync(join(tmpdir(), 'aeolus-home-')) };
  onTestFinished(() => {
    for (const path of Object.values(session)) rmSync(path, { recursive: true, force: true });
  });
  return session;
}

/** Runs aeolus-fleet.sh from the session's folder, as its command does. */
function fleetCall(session: Session, call: { args: string[]; stdin?: string }): Promise<Run> {
  const { args, stdin = '' } = call;
  const child = spawn('bash', [join(SCRIPTS, 'aeolus-fleet.sh'), ...args], {
    cwd: session.folder,
    env: scriptEnvironment({ HOME: session.home, AEOLUS_HARNESS: 'claude-code', AEOLUS_FOLDER: session.folder, AEOLUS_DATA: session.data }),
  });
  child.stdin.end(stdin);
  let stdout = '';
  child.stdout.on('data', (chunk: Buffer) => {
    stdout += chunk.toString('utf8');
  });
  return new Promise((resolve) => {
    child.on('close', (status) => {
      resolve({ status, stdout });
    });
  });
}

let fleetUrl: string;
let scoutSecret: string;
let builderSecret: string;
let scoutId: string;
let builderId: string;

beforeEach(async () => {
  const databaseUrl = await createMigratedDatabase();
  const database = createPrismaClient(databaseUrl);
  onTestFinished(() => database.$disconnect());
  const useCases = createUseCases({ prisma: database });
  const argo = operatorCaller(unwrap(await useCases.initialiseFleet({ name: 'home fleet', ...OPERATOR })));
  const scout = unwrap(await useCases.commissionShip(argo, { idempotencyKey: newKey(), name: 'scout', type: 'reviewer' }));
  const builder = unwrap(await useCases.commissionShip(argo, { idempotencyKey: newKey(), name: 'builder', type: 'implementer' }));
  scoutId = scout.shipId;
  builderId = builder.shipId;
  scoutSecret = secretOf(scout.secret);
  builderSecret = secretOf(builder.secret);
  const fleet = createApp({ databaseUrl, publicUrl: FLEET_URL, logger: false, mediaStore: aMediaStoreInMemory() });
  onTestFinished(async () => {
    await fleet.close();
  });
  fleetUrl = await fleet.listen({ host: '127.0.0.1', port: 0 });
});

describe('the plugin on a real fleet: one agent ship hands another an image (media slice S6)', () => {
  it('puts a file from the sender\'s folder, names it on a send, and the receiver fetches it into its folder byte for byte', async () => {
    const sender = aSession();
    const receiver = aSession();
    expect((await fleetCall(sender, { args: ['register', fleetUrl, scoutId, scoutSecret, 'DEVICE'] })).status).toBe(0);
    expect((await fleetCall(receiver, { args: ['register', fleetUrl, builderId, builderSecret, 'DEVICE'] })).status).toBe(0);
    writeFileSync(join(sender.folder, 'failing-screen.png'), IMAGE);

    const put = await fleetCall(sender, { args: ['putMedia', 'failing-screen.png', 'image/png', 'failing screen.png'] });
    expect(put.status, put.stdout).toBe(0);
    const mediaId = idIn(put.stdout, 'mediaId');
    const sent = await fleetCall(sender, { args: ['send', '-'], stdin: JSON.stringify({ selector: { kind: 'ship', name: 'builder' }, payload: 'The screen that fails', media: [mediaId], idempotencyKey: newKey(), model: 'claude-opus-5-5' }) });
    expect(sent.status, sent.stdout).toBe(0);
    const received = await fleetCall(receiver, { args: ['receive'] });
    expect(received.status, received.stdout).toBe(0);
    expect(JSON.parse(received.stdout)).toMatchObject({ deliveries: [{ media: [{ id: mediaId, name: 'failing screen.png', contentType: 'image/png', bytes: IMAGE.length }] }] });

    const fetched = await fleetCall(receiver, { args: ['media', idIn(received.stdout, 'messageId'), mediaId, 'screen.png'] });

    expect(fetched.status, fetched.stdout).toBe(0);
    expect(JSON.parse(fetched.stdout)).toEqual({ path: 'screen.png', contentType: 'image/png', bytes: IMAGE.length });
    expect(readFileSync(join(receiver.folder, 'screen.png')).equals(IMAGE)).toBe(true);
  });

  it('puts the same file again with the key it is given and gets the same media file', async () => {
    const sender = aSession();
    expect((await fleetCall(sender, { args: ['register', fleetUrl, scoutId, scoutSecret, 'DEVICE'] })).status).toBe(0);
    writeFileSync(join(sender.folder, 'failing-screen.png'), IMAGE);

    const first = await fleetCall(sender, { args: ['putMedia', 'failing-screen.png', 'image/png', '', 'failing-screen-1'] });
    const again = await fleetCall(sender, { args: ['putMedia', 'failing-screen.png', 'image/png', '', 'failing-screen-1'] });

    expect(again.status, again.stdout).toBe(0);
    expect(again.stdout).toBe(first.stdout);
  });

  it('is refused the fetch of a file its message does not name, and keeps no file', async () => {
    const sender = aSession();
    const receiver = aSession();
    expect((await fleetCall(sender, { args: ['register', fleetUrl, scoutId, scoutSecret, 'DEVICE'] })).status).toBe(0);
    expect((await fleetCall(receiver, { args: ['register', fleetUrl, builderId, builderSecret, 'DEVICE'] })).status).toBe(0);
    writeFileSync(join(sender.folder, 'failing-screen.png'), IMAGE);
    const mediaId = idIn((await fleetCall(sender, { args: ['putMedia', 'failing-screen.png', 'image/png'] })).stdout, 'mediaId');
    const sent = idIn((await fleetCall(sender, { args: ['send', '-'], stdin: JSON.stringify({ selector: { kind: 'ship', name: 'builder' }, payload: 'No file named', idempotencyKey: newKey(), model: 'claude-opus-5-5' }) })).stdout, 'messageId');

    const fetched = await fleetCall(receiver, { args: ['media', sent, mediaId, 'screen.png'] });

    expect(fetched.status).toBe(1);
    expect(fetched.stdout).toMatch(/^aeolus: the fleet refused media: MEDIA_NOT_FOUND: /);
    expect(() => readFileSync(join(receiver.folder, 'screen.png'))).toThrow();
  });
});
