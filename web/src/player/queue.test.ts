import { expect, test } from 'vitest';
import type { Item, MediaKind } from '../api';
import type { Entry } from '../data';
import { neighbours } from './queue';

const item = (id: number, kind: MediaKind = 'audio'): Item => ({ id, kind, library_id: 1, title: `Item ${id}` });
const entry = (i: Item): Entry => ({ type: 'item', item: i });
const folder: Entry = { type: 'container', container: { id: 9, library_id: 1, kind: 'folder', title: 'Folder' } };

/** Serves a list in the usual pages of 100. */
const list = (entries: Entry[]) => async (_: string, page: number) => ({
  entries: entries.slice(page * 100, (page + 1) * 100),
  total: entries.length,
});
const ids = async (entries: Entry[], of: Item, index: number) => {
  const { previous, next } = await neighbours(of, { path: '/x', index }, list(entries));
  return [previous && [previous.item.id, previous.queue.index], next && [next.item.id, next.queue.index]];
};

test('skips other kinds and stops at folders and the end', async () => {
  const entries = [folder, entry(item(1)), entry(item(2, 'photo')), entry(item(3))];
  expect(await ids(entries, item(1), 1)).toEqual([undefined, [3, 3]]);
  expect(await ids(entries, item(3), 3)).toEqual([[1, 1], undefined]);
});

test('crosses pages', async () => {
  const entries = Array.from({ length: 250 }, (_, i) => entry(item(i)));
  expect(await ids(entries, item(99), 99)).toEqual([[98, 98], [100, 100]]);
  expect(await ids(entries, item(200), 200)).toEqual([[199, 199], [201, 201]]);
  expect(await ids(entries, item(249), 249)).toEqual([[248, 248], undefined]);
});

test('finds an item that has moved', async () => {
  const entries = [5, 6, 7, 8].map((id) => entry(item(id)));
  expect(await ids(entries, item(7), 0)).toEqual([[6, 1], [8, 3]]);
});
