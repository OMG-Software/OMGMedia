// What the page knows about the server, kept in one cache.

import { MutationCache, QueryCache, QueryClient, queryOptions, useQuery } from '@tanstack/react-query';
import {
  APIError,
  call,
  loggedOut,
  type Apps,
  type Container,
  type ContainerDetails,
  type Copies,
  type Devices,
  type Item,
  type ItemDetails,
  type Edits,
  type Library,
  type List,
  type Online,
  type OnlineState,
  type Playlist,
  type Profiles,
  type Progress,
  type Scan,
  type Upload,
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

/** Whether whoever is here hasn't logged in, and only gets to see public libraries. */
export const isGuest = () => client.getQueryData(meQuery.queryKey)?.role === 'guest';
export const useGuest = () => useQuery(meQuery).data?.role === 'guest';

export const guestsQuery = queryOptions({
  queryKey: ['guests'],
  queryFn: ({ signal }) => call<{ enabled: boolean }>('GET', '/guests', undefined, { signal }),
  staleTime: 0,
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

export const editsQuery = (id: number) =>
  queryOptions({
    queryKey: ['edits', id],
    queryFn: ({ signal }) => call<Edits>('GET', `/items/${id}/edits`, undefined, { signal }),
    staleTime: 0,
  });

export const playlistsQuery = queryOptions({
  queryKey: ['playlists'],
  queryFn: async ({ signal }) => (await call<{ playlists: Playlist[] }>('GET', '/playlists', undefined, { signal })).playlists,
});

export const playlistQuery = (id: number) =>
  queryOptions({
    queryKey: ['playlists', id],
    queryFn: ({ signal }) => call<Playlist>('GET', `/playlists/${id}`, undefined, { signal }),
  });

export const appsQuery = queryOptions({
  queryKey: ['apps'],
  queryFn: ({ signal }) => call<Apps>('GET', '/me/apps', undefined, { signal }),
});

export const copiesQuery = queryOptions({
  queryKey: ['copies'],
  queryFn: ({ signal }) => call<Copies>('GET', '/prepared', undefined, { signal }),
  staleTime: 0,
});

export const onlineQuery = queryOptions({
  queryKey: ['online'],
  queryFn: ({ signal }) => call<Online>('GET', '/online', undefined, { signal }),
  staleTime: 0,
});

/** What came of looking for a picture. The path is that of an item or a container. */
export const onlineStateQuery = (path: string) =>
  queryOptions({
    queryKey: ['online', path],
    queryFn: ({ signal }) => call<OnlineState>('GET', `${path}/online`, undefined, { signal }),
    staleTime: 0,
  });

export const refreshOnline = () => client.invalidateQueries({ queryKey: onlineQuery.queryKey });

export const uploadsQuery = queryOptions({
  queryKey: ['uploads'],
  queryFn: async ({ signal }) => (await call<{ uploads: Upload[] }>('GET', '/uploads', undefined, { signal })).uploads,
  staleTime: 0,
});

export const devicesQuery = queryOptions({
  queryKey: ['devices'],
  queryFn: ({ signal }) => call<Devices>('GET', '/devices', undefined, { signal }),
  staleTime: 0,
});

export const profilesQuery = queryOptions({
  queryKey: ['profiles'],
  queryFn: ({ signal }) => call<Profiles>('GET', '/profiles', undefined, { signal }),
});

// Lists can hold tens of thousands of entries, so they are fetched a page at
// a time and referred to by the API path they come from.

export const pageSize = 100;

export type Entry = { type: 'container'; container: Container } | { type: 'item'; item: Item; place?: number | undefined };
// place is the ID of an item's place in a playlist, where it can be more than once.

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
          ...list.items.map((item, i): Entry => ({ type: 'item', item, place: list.entries?.[i] })),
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
  for (const key of ['libraries', 'list', 'container', 'item', 'neighbours', 'playlists', 'trash']) {
    void client.invalidateQueries({ queryKey: [key] });
  }
}

/** Refetches what's known about prepared copies. */
export function refreshCopies() {
  for (const key of ['copies', 'item']) void client.invalidateQueries({ queryKey: [key] });
}

/** Refetches whatever can show a star. */
export function refreshStars() {
  for (const key of ['list', 'container', 'item']) void client.invalidateQueries({ queryKey: [key] });
}

/** Refetches what's known about playlists. */
export async function refreshPlaylists() {
  await Promise.all([
    client.invalidateQueries({ queryKey: ['playlists'] }),
    client.invalidateQueries({ predicate: ({ queryKey: [kind, path] }) => kind === 'list' && String(path).startsWith('/playlists/') }),
  ]);
}
