// A list of any length. Only what's on the screen, and a little either side,
// is drawn or fetched.

import { useQueries, useQuery } from '@tanstack/react-query';
import { useWindowVirtualizer } from '@tanstack/react-virtual';
import { useEffect, useLayoutEffect, useRef, useState, type KeyboardEvent, type ReactNode } from 'react';
import { pageQuery, pageSize, scansQuery, type Entry } from '../data';
import { EntryCard, EntryRow } from './Entry';
import { NotFound, Problem } from './Message';

const gap = 16;
const rowHeight = 60;
const captionHeight = 54;

export type Layout =
  | 'wide' // cards with film-shaped pictures
  | 'square' // cards with square pictures
  | 'rows'; // one line each, such as songs

interface Props {
  path: string; // of the list, in the API
  layout: Layout;
  numbered?: boolean; // show track numbers in place of pictures
  empty: ReactNode;
  libraryID?: number; // to refresh while it's being scanned
}

export function EntryList({ path, layout, numbered = false, empty, libraryID }: Props) {
  const scans = useQuery(scansQuery).data;
  const scanning = libraryID !== undefined && scans?.[libraryID]?.scanning;
  const first = useQuery({ ...pageQuery(path, 0), refetchInterval: scanning ? 5000 : false });

  if (first.error && !first.data) {
    if ('status' in first.error && first.error.status === 404) return <NotFound />;
    return <Problem error={first.error} retry={() => void first.refetch()} />;
  }
  if (!first.data) return <p className="loading">Loading…</p>;
  if (first.data.total === 0) return empty;
  return <Entries key={path} path={path} total={first.data.total} layout={layout} numbered={numbered} />;
}

function Entries({ path, total, layout, numbered }: { path: string; total: number; layout: Layout; numbered: boolean }) {
  const list = useRef<HTMLUListElement>(null);
  const [{ width, top }, setBox] = useState({ width: 0, top: 0 });
  useLayoutEffect(() => {
    const element = list.current;
    if (!element) return;
    const measure = () => {
      const box = element.getBoundingClientRect();
      const next = { width: box.width, top: Math.round(box.top + window.scrollY) };
      setBox((old) => (old.width === next.width && old.top === next.top ? old : next));
    };
    measure();
    const observer = new ResizeObserver(measure);
    observer.observe(element);
    observer.observe(document.body);
    return () => observer.disconnect();
  }, []);

  const rows = layout === 'rows';
  const smallest = width < 500 ? 140 : layout === 'wide' ? 240 : 170;
  const columns = rows ? 1 : Math.max(1, Math.floor((width + gap) / (smallest + gap)));
  const cell = (width - gap * (columns - 1)) / columns;
  const height = rows ? rowHeight : Math.round(layout === 'wide' ? (cell * 9) / 16 : cell) + captionHeight + gap;

  const virtual = useWindowVirtualizer({
    count: width ? Math.ceil(total / columns) : 0,
    estimateSize: () => height,
    overscan: rows ? 10 : 3,
    scrollMargin: top,
  });
  useLayoutEffect(() => virtual.measure(), [virtual, height]);

  const shown = virtual.getVirtualItems();
  const indices = shown.flatMap((row) =>
    Array.from({ length: columns }, (_, i) => row.index * columns + i).filter((i) => i < total),
  );
  const pages = [...new Set(indices.map((i) => Math.floor(i / pageSize)))];
  const results = useQueries({ queries: pages.map((page) => pageQuery(path, page)) });
  const entry = (index: number): Entry | undefined =>
    results[pages.indexOf(Math.floor(index / pageSize))]?.data?.entries[index % pageSize];

  // An entry to focus once it's drawn, which may have to wait for its page.
  const wanted = useRef<number>(undefined);
  const focusWanted = () => {
    const target = list.current?.querySelector<HTMLElement>(`[data-index="${wanted.current}"] :is(a, button)`);
    if (!target) return;
    wanted.current = undefined;
    // Leave the focus alone if it has moved somewhere else since.
    const { activeElement } = document;
    if (activeElement === document.body || list.current?.contains(activeElement)) target.focus({ preventScroll: true });
  };
  useEffect(() => {
    if (wanted.current !== undefined) focusWanted();
  });
  const focus = (index: number) => {
    wanted.current = index;
    virtual.scrollToIndex(Math.floor(index / columns));
    focusWanted();
  };
  const onKeyDown = (event: KeyboardEvent) => {
    if (event.altKey || event.ctrlKey || event.metaKey || event.shiftKey) return;
    const from = Number((event.target as HTMLElement).closest<HTMLElement>('[data-index]')?.dataset.index);
    if (Number.isNaN(from)) return;
    const moves: Record<string, number> = {
      ArrowUp: from - columns,
      ArrowDown: Math.min(from + columns, total - 1),
      ArrowLeft: rows ? -1 : from - 1,
      ArrowRight: rows ? -1 : from + 1,
      Home: 0,
      End: total - 1,
    };
    const to = moves[event.key];
    if (to === undefined || to === from) return;
    if (to >= 0 && to < total) {
      event.preventDefault();
      focus(to);
    }
  };

  return (
    // The keys are a shortcut: every entry can also be reached with Tab.
    <ul ref={list} className={`entries ${layout}`} style={{ height: virtual.getTotalSize() }} onKeyDown={onKeyDown}>
      {shown.flatMap((row) =>
        Array.from({ length: columns }, (_, column) => {
          const index = row.index * columns + column;
          if (index >= total) return null;
          const e = entry(index);
          const place = { path, index };
          return (
            <li
              key={index}
              data-index={index}
              aria-setsize={total}
              aria-posinset={index + 1}
              style={{
                transform: `translate(${column * (cell + gap)}px, ${row.start - top}px)`,
                width: cell,
                height: height - (rows ? 0 : gap),
              }}
            >
              {!e ? (
                <span className="placeholder" />
              ) : rows ? (
                <EntryRow entry={e} place={place} numbered={numbered} />
              ) : (
                <EntryCard entry={e} place={place} />
              )}
            </li>
          );
        }),
      )}
    </ul>
  );
}
