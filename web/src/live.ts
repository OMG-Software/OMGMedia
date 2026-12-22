// News from the server, as it happens.

import { useEffect } from 'react';
import type { Cast, CastEnd, Progress, Renderers, Scan } from './api';
import { explainEnd, renderersQuery, setCasts } from './cast/cast';
import { setNotice } from './cast/notice';
import { client, meQuery, refreshMedia, scansQuery, setProgress } from './data';

const retryAfter = 5000;

/** Keeps the cache up to date for as long as the component is shown. */
export function useLiveUpdates() {
  useEffect(() => {
    let source: EventSource;
    let timer: ReturnType<typeof setTimeout> | undefined;
    let missedSome = false;

    const connect = () => {
      source = new EventSource('/api/v1/events');
      const on = <T>(type: string, handle: (data: T) => void) => {
        source.addEventListener(type, (event: MessageEvent<string>) => handle(JSON.parse(event.data) as T));
      };
      on<{ scans: Scan[]; renderers: Renderers; casts: Cast[] }>('state', ({ scans, renderers, casts }) => {
        client.setQueryData(scansQuery.queryKey, Object.fromEntries(scans.map((s) => [s.library_id, s])));
        client.setQueryData(renderersQuery.queryKey, renderers);
        setCasts(casts);
        if (missedSome) refreshMedia();
        missedSome = false;
      });
      on<Scan>('scan', (scan) => {
        client.setQueryData(scansQuery.queryKey, (all) => ({ ...all, [scan.library_id]: scan }));
        if (!scan.scanning) refreshMedia();
      });
      on<Progress & { item_id: number }>('progress', ({ item_id, position, completed }) => {
        setProgress(item_id, { position, completed });
      });
      on<Renderers>('renderers', (renderers) => client.setQueryData(renderersQuery.queryKey, renderers));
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
      source.close();
    };
  }, []);
}
