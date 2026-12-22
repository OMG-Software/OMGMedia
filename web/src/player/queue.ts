// A queue is a place in a list: what plays next is whatever follows. Nothing
// is copied, so a queue can be a library of any size.

import type { Item } from '../api';
import { client, pageQuery, pageSize, type Entry } from '../data';

export interface Queue {
  path: string; // of the list, in the API
  index: number;
}

export interface Place {
  item: Item;
  queue: Queue;
}

export interface Neighbours {
  previous?: Place | undefined;
  next?: Place | undefined;
}

type Fetch = (path: string, page: number) => Promise<{ entries: Entry[]; total: number }>;

const fetchPage: Fetch = (path, page) => client.fetchQuery(pageQuery(path, page));

/**
 * Reports whether someone meant to play all of a list: a playlist, or anything
 * that's shuffled. The server has the same rule for devices.
 */
export const chosen = ({ path }: Queue) => path.startsWith('/playlists/') || path.includes('shuffle=');

/** The path of the same things in a random order, which stays as it is. */
export function shuffled(path: string): string {
  const [seed = 0] = crypto.getRandomValues(new Uint32Array(1));
  return `${path}?shuffle=${seed}`;
}

/** Finds the first thing in a list that can be played. */
export async function firstOf(path: string, fetch: Fetch = fetchPage): Promise<Place | undefined> {
  const { entries } = await fetch(path, 0);
  const index = entries.findIndex((e) => e.type === 'item' && e.item.kind !== 'photo');
  const entry = entries[index];
  return entry?.type === 'item' ? { item: entry.item, queue: { path, index } } : undefined;
}

/** Finds what comes before and after an item: the nearest of the same kind. */
export async function neighbours(item: Item, queue: Queue, fetch: Fetch = fetchPage): Promise<Neighbours> {
  const { path, index: was } = queue;
  const at = async (index: number): Promise<Entry | undefined> => {
    if (index < 0) return undefined;
    return (await fetch(path, Math.floor(index / pageSize))).entries[index % pageSize];
  };
  const isItem = (e: Entry | undefined) => e?.type === 'item' && e.item.id === item.id;

  // The list may have changed since. If so, look for the nearest place. If
  // there's none, what followed it has taken its place.
  let before = was - 1;
  let after = was;
  if (isItem(await at(was))) {
    after = was + 1;
  } else {
    const page = Math.floor(was / pageSize);
    const near = [page, page - 1, page + 1].filter((p) => p >= 0);
    const found = await Promise.all(near.map(async (p) => (await fetch(path, p)).entries.flatMap((e, i) => (isItem(e) ? [p * pageSize + i] : []))));
    const [nearest] = found.flat().sort((a, b) => Math.abs(a - was) - Math.abs(b - was));
    if (nearest !== undefined) [before, after] = [nearest - 1, nearest + 1];
  }

  const search = async (from: number, step: 1 | -1): Promise<Place | undefined> => {
    for (let i = from; ; i += step) {
      const entry = await at(i);
      if (entry?.type !== 'item') return undefined; // the end, or the containers before the items
      if (entry.item.kind === item.kind) return { item: entry.item, queue: { path, index: i } };
    }
  };
  const [previous, next] = await Promise.all([search(before, -1), search(after, 1)]);
  return { previous, next };
}
