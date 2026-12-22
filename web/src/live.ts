// News from the server, as it happens.

import { useEffect } from 'react';
import type { Progress, Scan } from './api';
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
      on<{ scans: Scan[] }>('state', ({ scans }) => {
        client.setQueryData(scansQuery.queryKey, Object.fromEntries(scans.map((s) => [s.library_id, s])));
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
