// News from the server, as it happens.

import { useEffect } from 'react';
import type { Cast, CastEnd, Progress, Renderers, Scan } from './api';
import { explainEnd, renderersQuery, setCasts } from './cast/cast';
import { setNotice } from './cast/notice';
import { appsQuery, client, meQuery, refreshCopies, refreshMedia, refreshOnline, refreshPlaylists, refreshStars, scansQuery, setProgress } from './data';
import { picturesChanged } from './parts/pictures';
import { player } from './player/player';

const retryAfter = 5000;
const gather = 300; // ms: many things can change at once

/** Keeps the cache up to date for as long as the component is shown. */
export function useLiveUpdates() {
  useEffect(() => {
    let source: EventSource;
    let timer: ReturnType<typeof setTimeout> | undefined;
    let missedSome = false;
    let changes: ReturnType<typeof setTimeout> | undefined;
    let copies: ReturnType<typeof setTimeout> | undefined;
    let pictures = false; // whether they changed too

    const refresh = () => {
      changes = undefined;
      refreshMedia();
      if (pictures) picturesChanged();
      pictures = false;
      player.lookAround();
    };

    const connect = () => {
      source = new EventSource('/api/v1/events');
      const on = <T>(type: string, handle: (data: T) => void) => {
        source.addEventListener(type, (event: MessageEvent<string>) => handle(JSON.parse(event.data) as T));
      };
      on<{ scans: Scan[]; renderers: Renderers; casts: Cast[] }>('state', ({ scans, renderers, casts }) => {
        client.setQueryData(scansQuery.queryKey, Object.fromEntries(scans.map((s) => [s.library_id, s])));
        client.setQueryData(renderersQuery.queryKey, renderers);
        setCasts(casts);
        if (missedSome) {
          refreshMedia();
          refreshCopies();
          void refreshOnline();
          picturesChanged();
          void client.invalidateQueries({ queryKey: appsQuery.queryKey });
        }
        missedSome = false;
      });
      on<Scan>('scan', (scan) => {
        client.setQueryData(scansQuery.queryKey, (all) => ({ ...all, [scan.library_id]: scan }));
        if (!scan.scanning) refresh();
      });
      on<{ pictures: boolean }>('items', (what) => {
        pictures ||= what.pictures;
        changes ??= setTimeout(refresh, gather);
      });
      on('online', () => void refreshOnline());
      on('prepared', () => {
        copies ??= setTimeout(() => {
          copies = undefined;
          refreshCopies();
        }, gather);
      });
      on('playlist', () => {
        void refreshPlaylists();
        player.lookAround();
      });
      on<Progress & { item_id: number }>('progress', ({ item_id, ...progress }) => {
        setProgress(item_id, progress);
      });
      on('stars', refreshStars);
      on('apps', () => {
        void client.invalidateQueries({ queryKey: appsQuery.queryKey });
      });
      on<Renderers>('renderers', (renderers) => {
        client.setQueryData(renderersQuery.queryKey, renderers);
        void client.invalidateQueries({ queryKey: ['devices'] }); // which only admins look at
      });
      on<Cast[]>('casts', setCasts);
      on<CastEnd>('cast_ended', (end) => {
        const why = explainEnd(end);
        if (why) setNotice(why);
      });
      source.onerror = () => {
        missedSome = true;
        // The browser reconnects by itself, unless the server refused.
        if (source.readyState === EventSource.CLOSED) {
          void client.invalidateQueries({ queryKey: meQuery.queryKey }); // perhaps we've been logged out
          timer = setTimeout(connect, retryAfter);
        }
      };
    };
    connect();
    return () => {
      clearTimeout(timer);
      clearTimeout(changes);
      clearTimeout(copies);
      source.close();
    };
  }, []);
}
