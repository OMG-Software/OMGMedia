import { expect, test } from 'vitest';
import { inBatches } from './bulk';

const ids = Array.from({ length: 45 }, (_, i) => i);

test('goes on after failures, and lists them', async () => {
  const progress: number[] = [];
  const end = await inBatches(
    ids,
    async (some) => ({ done: some.length - 1, failed: [{ id: some[0] ?? -1, title: 'x', message: 'no' }] }),
    (s) => progress.push(s.done + s.failed.length),
  );
  expect(progress).toEqual([0, 20, 40, 45, 45]);
  expect(end.failed.map((f) => f.id)).toEqual([0, 20, 40]);
  expect(end).toMatchObject({ running: false, done: 42, total: 45 });
});

test('stops when asked, and when nothing works', async () => {
  let calls = 0;
  const run = async (some: number[]) => (calls++, { done: some.length, failed: [] });
  expect(await inBatches(ids, run, () => undefined, () => calls === 1)).toMatchObject({ done: 20, running: false });
  const offline = async () => Promise.reject(new Error('Offline.'));
  expect(await inBatches(ids, offline, () => undefined)).toMatchObject({ done: 0, problem: 'Offline.' });
});
