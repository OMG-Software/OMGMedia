import { expect, test } from 'vitest';
import { APIError, type Upload } from '../api';
import { crc32 } from './crc32';
import { Uploader, type SendPart } from './uploader';

test('makes the usual checksum', () => {
  expect(crc32(new TextEncoder().encode('123456789')).toString(16)).toBe('cbf43926');
  expect(crc32(new Uint8Array())).toBe(0);
});

const part = 8 << 20;

/** A server that keeps uploads in memory, and can be made to fail. */
function pretend() {
  const uploads = new Map<string, Upload>();
  const log: string[] = [];
  const failures: (APIError | 'lost answer')[] = []; // one for each request that follows
  let count = 0;
  let waits = 0;
  const fail = () => {
    const next = failures.shift();
    if (next instanceof APIError) throw next;
    return next !== undefined;
  };
  const find = (id = '') => {
    const upload = uploads.get(id);
    if (!upload) throw new APIError(404, 'not_found', "There's nothing here.");
    return upload;
  };
  const files = new Set<string>();
  const uploader = new Uploader({
    call: async <T>(method: string, path: string, body?: unknown): Promise<T> => {
      log.push(`${method} ${path}`);
      const lost = fail();
      const [, , id, finish] = path.split('/');
      let answer: unknown;
      if (method === 'POST' && !finish) {
        const upload = { ...(body as Upload), id: `u${++count}`, received: 0, user: 'jo' };
        if (files.has(upload.name)) throw new APIError(409, 'exists', 'Taken.');
        uploads.set(upload.id, upload);
        answer = upload;
      } else if (finish) {
        find(id);
        const { name } = body as { name: string };
        if (files.has(name)) throw new APIError(409, 'exists', 'Taken.');
        files.add(name);
        uploads.delete(id ?? '');
      } else if (method === 'DELETE') uploads.delete(id ?? '');
      else answer = { ...find(id) };
      if (lost) throw new APIError(0, 'offline', 'Lost.');
      return answer as T;
    },
    send: (async (path, data, onProgress, signal) => {
      const [, id = '', offset] = /uploads\/(\w+)\?offset=(\d+)/.exec(path) ?? [];
      log.push(`PUT ${id} ${offset}`);
      onProgress(1);
      const lost = fail();
      if (signal.aborted) throw new APIError(0, 'offline', 'Stopped.');
      const upload = find(id);
      if (upload.received !== Number(offset)) throw new APIError(409, 'offset', 'Elsewhere.');
      upload.received += data.byteLength;
      if (lost) throw new APIError(0, 'offline', 'Lost.');
      return { ...upload };
    }) satisfies SendPart,
    wait: async () => {
      waits++;
    },
    unfinished: async () => [...uploads.values()].map((u) => ({ ...u })),
  });
  /** Waits until nothing is going on. */
  const settle = () =>
    expect.poll(() => uploader.all().every((j) => ['done', 'failed', 'paused'].includes(j.state))).toBe(true);
  return { uploader, uploads, files, log, failures, settle, waits: () => waits };
}

const file = (name: string, size: number) => new File([new Uint8Array(size)], name, { lastModified: 5 });
const states = (u: Uploader) => u.all().map((j) => j.state);

test('sends files in parts, one after the other', async () => {
  const s = pretend();
  await s.uploader.add([file('a.mkv', part + 10), file('b.mkv', 10)], 1, 'New');
  await s.settle();
  expect(states(s.uploader)).toEqual(['done', 'done']);
  expect(s.log).toEqual(['POST /uploads', 'PUT u1 0', `PUT u1 ${part}`, 'POST /uploads/u1/finish', 'POST /uploads', 'PUT u2 0', 'POST /uploads/u2/finish']);
});

test('goes on from where the server says after losing the connection', async () => {
  const s = pretend();
  const offline = new APIError(0, 'offline', 'No answer.');
  // It starts; the first part arrives but the answer doesn't; then nothing works for a while.
  s.failures.push(...([undefined, 'lost answer', offline, offline] as typeof s.failures));
  await s.uploader.add([file('a.mkv', part + 10)], 1, '');
  await s.settle();
  expect(states(s.uploader)).toEqual(['done']);
  expect(s.log.filter((l) => l.startsWith('PUT'))).toEqual(['PUT u1 0', `PUT u1 ${part}`]);
  expect(s.waits()).toBe(3);
});

test('knows that it worked if only the last answer was lost', async () => {
  const s = pretend();
  s.failures.push(...([undefined, undefined, 'lost answer'] as unknown as typeof s.failures));
  await s.uploader.add([file('a.mkv', 10)], 1, '');
  await s.settle();
  expect(states(s.uploader)).toEqual(['done']);
});

test('gives up on what will never work', async () => {
  const s = pretend();
  s.failures.push(new APIError(507, 'no_space', 'Full.'));
  await s.uploader.add([file('a.mkv', 10), file('b.mkv', 10)], 1, '');
  await s.settle();
  expect(states(s.uploader)).toEqual(['failed', 'done']);
  expect(s.uploader.all()[0]?.problem).toBe('Full.');
});

test('pauses, goes on, and gives up', async () => {
  const s = pretend();
  let once = true;
  s.uploader.subscribe(() => {
    const [job] = s.uploader.all();
    if (once && job?.state === 'sending' && job.sent > part) {
      once = false;
      s.uploader.pause(job.key);
    }
  });
  await s.uploader.add([file('a.mkv', 3 * part)], 1, '');
  await s.settle();
  expect(states(s.uploader)).toEqual(['paused']);
  expect(s.uploads.get('u1')?.received).toBe(part);
  s.uploader.resume(1);
  await s.settle();
  expect(states(s.uploader)).toEqual(['done']);

  s.uploader.subscribe(() => undefined);
  s.failures.push(new APIError(409, 'read_only', 'No.'));
  await s.uploader.add([file('b.mkv', 10)], 1, '');
  await s.settle();
  await s.uploader.discard(2);
  expect(s.uploader.all()).toHaveLength(1);
  expect(s.uploads.size).toBe(0);
});

test('goes on with an upload from before a reload, but only with the same file', async () => {
  const s = pretend();
  const upload = { library_id: 1, folder: 'New', name: 'a.mkv', size: 2 * part, modified: 5, user: 'jo', received: part };
  s.uploads.set('old', { ...upload, id: 'old' });
  await s.uploader.add([file('a.mkv', 2 * part)], 1, 'New');
  await s.settle();
  expect(s.log).toEqual(['GET /uploads/old', `PUT old ${part}`, 'POST /uploads/old/finish']);
  s.uploads.set('older', { ...upload, id: 'older', name: 'c.mkv' });
  await s.uploader.add([new File([new Uint8Array(2 * part)], 'c.mkv', { lastModified: 6 })], 1, 'New');
  await s.settle();
  expect(s.uploads.get('older')?.received).toBe(part);
});

test('offers another name if there is something in the way', async () => {
  const s = pretend();
  await s.uploader.add([file('a.mkv', 10)], 1, '');
  await s.settle();
  s.files.clear();
  await s.uploader.add([file('b.mkv', 10)], 1, '');
  // Someone else was quicker.
  s.files.add('b.mkv');
  await s.settle();
  const job = s.uploader.all()[1];
  expect([job?.state, job?.taken]).toEqual(['failed', true]);
  s.uploader.resume(2, 'c.mkv');
  await s.settle();
  expect([...s.files]).toEqual(['b.mkv', 'c.mkv']);
});
