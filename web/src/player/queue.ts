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

/** Finds what comes before and after an item: the nearest of the same kind. */
export async function neighbours(item: Item, queue: Queue, fetch: Fetch = fetchPage): Promise<Neighbours> {
  const { path } = queue;
  const at = async (index: number): Promise<Entry | undefined> => {
    if (index < 0) return undefined;
    return (await fetch(path, Math.floor(index / pageSize))).entries[index % pageSize];
  };
  const isItem = (e: Entry | undefined) => e?.type === 'item' && e.item.id === item.id;

  // The list may have changed since. If so, look nearby.
  let { index } = queue;
  if (!isItem(await at(index))) {
    const page = Math.floor(index / pageSize);
    const found = (await fetch(path, page)).entries.findIndex(isItem);
    if (found >= 0) index = page * pageSize + found;
  }

  const search = async (step: 1 | -1): Promise<Place | undefined> => {
    for (let i = index + step; ; i += step) {
      const entry = await at(i);
      if (entry?.type !== 'item') return undefined; // the end, or the containers before the items
      if (entry.item.kind === item.kind) return { item: entry.item, queue: { path, index: i } };
    }
  };
  const [previous, next] = await Promise.all([search(-1), search(1)]);
  return { previous, next };
}
