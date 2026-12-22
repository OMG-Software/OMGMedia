// What the page knows about the server, kept in one cache.

import { MutationCache, QueryCache, QueryClient, queryOptions } from '@tanstack/react-query';
import {
  APIError,
  call,
  loggedOut,
  type Container,
  type ContainerDetails,
  type Item,
  type ItemDetails,
  type Library,
  type List,
  type Progress,
  type Scan,
  type User,
} from './api';

function noticeLogout(error: unknown) {
  if (loggedOut(error)) forgetUser(null);
}

export const client: QueryClient = new QueryClient({
  queryCache: new QueryCache({ onError: noticeLogout }),
  mutationCache: new MutationCache({ onError: noticeLogout }),
  defaultOptions: {
    queries: {
      // Live updates say when something has changed.
      staleTime: 60_000,
      retry: (failures, error) => failures < 2 && !(error instanceof APIError && error.status > 0 && error.status < 500),
    },
  },
});

/** Changes who is logged in, dropping everything the last user saw. */
export function forgetUser(next: User | null) {
  client.removeQueries({ predicate: (query) => query.queryKey[0] !== 'me' });
  client.setQueryData(meQuery.queryKey, next);
}

export const meQuery = queryOptions({
  queryKey: ['me'],
  queryFn: async (): Promise<User | null> => {
    try {
      return await call<User>('GET', '/me');
    } catch (error) {
      if (loggedOut(error)) return null;
      throw error;
    }
  },
  staleTime: Infinity,
});

export const librariesQuery = queryOptions({
  queryKey: ['libraries'],
  queryFn: async ({ signal }) => (await call<{ libraries: Library[] }>('GET', '/libraries', undefined, { signal })).libraries,
});

/** The state of each library, by ID. Live updates fill it in. */
export const scansQuery = queryOptions({
  queryKey: ['scans'],
  queryFn: (): Record<number, Scan> => client.getQueryData<Record<number, Scan>>(['scans']) ?? {},
  staleTime: Infinity,
  gcTime: Infinity,
});

export const containerQuery = (id: number) =>
  queryOptions({
    queryKey: ['container', id],
    queryFn: ({ signal }) => call<ContainerDetails>('GET', `/containers/${id}`, undefined, { signal }),
  });

export const itemQuery = (id: number) =>
  queryOptions({
    queryKey: ['item', id],
    queryFn: ({ signal }) => call<ItemDetails>('GET', `/items/${id}`, undefined, { signal }),
  });

// Lists can hold tens of thousands of entries, so they are fetched a page at
// a time and referred to by the API path they come from.

export const pageSize = 100;

export type Entry = { type: 'container'; container: Container } | { type: 'item'; item: Item };

export interface ListPage {
  entries: Entry[];
  total: number; // in the whole list
}

export const pageQuery = (path: string, page: number) =>
  queryOptions({
    queryKey: ['list', path, page],
    queryFn: async ({ signal }): Promise<ListPage> => {
      const join = path.includes('?') ? '&' : '?';
      const list = await call<List>('GET', `${path}${join}offset=${page * pageSize}&limit=${pageSize}`, undefined, { signal });
      return {
        entries: [
          ...list.containers.map((container): Entry => ({ type: 'container', container })),
          ...list.items.map((item): Entry => ({ type: 'item', item })),
        ],
        total: list.total,
      };
    },
  });

/** Updates an item's progress wherever it's shown. */
export function setProgress(itemID: number, progress: Progress) {
  client.setQueriesData<ListPage>({ queryKey: ['list'] }, (page) => {
    if (!page?.entries.some((e) => e.type === 'item' && e.item.id === itemID)) return page;
    return {
      ...page,
      entries: page.entries.map((e) => (e.type === 'item' && e.item.id === itemID ? { ...e, item: { ...e.item, progress } } : e)),
    };
  });
  client.setQueryData<ItemDetails>(itemQuery(itemID).queryKey, (item) => item && { ...item, progress });
}

/** Refetches anything that a scan or a change to a library could affect. */
export function refreshMedia() {
  for (const key of ['libraries', 'list', 'container', 'item', 'neighbours']) {
    void client.invalidateQueries({ queryKey: [key] });
  }
}
