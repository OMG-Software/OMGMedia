// A list of any length. Only what's on the screen, and a little either side,
// is drawn or fetched.

import { useQueries, useQuery } from '@tanstack/react-query';
import { defaultRangeExtractor, useWindowVirtualizer } from '@tanstack/react-virtual';
import { GripVertical, ListChecks, X } from 'lucide-react';
import { useEffect, useLayoutEffect, useRef, useState, type KeyboardEvent, type PointerEvent, type ReactNode } from 'react';
import { pageQuery, pageSize, scansQuery, useGuest, type Entry } from '../data';
import { SelectionBar, type Chosen } from '../manage/Selection';
import { EntryCard, EntryRow, type Selecting } from './Entry';
import { NotFound, Problem } from './Message';

const gap = 16;
const rowHeight = 60;
const captionHeight = 54;

export type Layout =
  | 'wide' // cards with film-shaped pictures
  | 'square' // cards with square pictures
  | 'tall' // cards with poster-shaped pictures
  | 'rows'; // one line each, such as songs

const shapes = { wide: 9 / 16, square: 1, tall: 3 / 2 }; // height for a width of 1

/** Changes the list itself. Only rows can be. */
export interface Changes {
  /** Moves an entry to just before another, or to the end. */
  move: (entry: Entry, before: Entry | undefined) => Promise<unknown>;
  remove: (entry: Entry) => void;
}

interface Props {
  path: string; // of the list, in the API
  layout: Layout;
  numbered?: boolean; // show track numbers in place of pictures
  empty: ReactNode;
  libraryID?: number; // to refresh while it's being scanned
  changes?: Changes | undefined;
}

export function EntryList({ path, layout, numbered = false, empty, libraryID, changes }: Props) {
  const guest = useGuest();
  const scans = useQuery(scansQuery).data;
  const scanning = libraryID !== undefined && scans?.[libraryID]?.scanning;
  const first = useQuery({ ...pageQuery(path, 0), refetchInterval: scanning ? 5000 : false });
  const [selection, setSelection] = useState<{ path: string; chosen: Chosen }>();

  if (first.error && !first.data) {
    if ('status' in first.error && first.error.status === 404) return <NotFound />;
    return <Problem error={first.error} retry={() => void first.refetch()} />;
  }
  if (!first.data) return <p className="loading">Loading…</p>;
  const { total, entries } = first.data;
  if (total === 0) return empty;
  // A selection belongs to one list. Containers come first, so a long list of
  // those may have items that aren't here yet.
  const chosen = selection?.path === path ? selection.chosen : undefined;
  const setChosen = (next: Chosen) => setSelection({ path, chosen: next });
  const last = entries.at(-1);
  const selecting: Selecting | undefined = chosen && {
    has: (item) => chosen.has(item.id),
    toggle: (item) => {
      const next = new Map(chosen);
      if (!next.delete(item.id)) next.set(item.id, item);
      setChosen(next);
    },
  };
  return (
    <>
      {chosen ? (
        <SelectionBar path={path} total={total} chosen={chosen} setChosen={setChosen} onClose={() => setSelection(undefined)} />
      ) : (
        !guest &&
        last?.type === 'item' && (
          <div className="list-tools">
            <button type="button" onClick={() => setChosen(new Map())}>
              <ListChecks aria-hidden /> Select
            </button>
          </div>
        )
      )}
      <Entries key={path} path={path} total={total} layout={layout} numbered={numbered} selecting={selecting} changes={chosen ? undefined : changes} />
    </>
  );
}

interface EntriesProps {
  path: string;
  total: number;
  layout: Layout;
  numbered: boolean;
  selecting: Selecting | undefined;
  changes: Changes | undefined;
}

function Entries({ path, total, layout, numbered, selecting, changes }: EntriesProps) {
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
  const height = rows ? rowHeight : Math.round(cell * shapes[layout]) + captionHeight + gap;

  const [drag, setDrag] = useState<{ from: number; to: number }>();
  const dragged = drag?.from;
  const virtual = useWindowVirtualizer({
    count: width ? Math.ceil(total / columns) : 0,
    estimateSize: () => height,
    overscan: rows ? 10 : 3,
    scrollMargin: top,
    // What's being dragged has to stay, or the browser forgets about it.
    rangeExtractor: (range) => {
      const shown = defaultRangeExtractor(range);
      return dragged === undefined || shown.includes(dragged) ? shown : [...shown, dragged].sort((a, b) => a - b);
    },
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
  const wanted = useRef<{ index: number; what: string }>(undefined);
  const focusWanted = () => {
    if (!wanted.current) return;
    const { index, what } = wanted.current;
    const target = list.current?.querySelector<HTMLElement>(`[data-index="${index}"] ${what}`);
    if (!target) return;
    wanted.current = undefined;
    // Leave the focus alone if it has moved somewhere else since.
    const { activeElement } = document;
    if (activeElement === document.body || list.current?.contains(activeElement)) target.focus({ preventScroll: true });
  };
  useEffect(focusWanted);
  const focus = (index: number, what = ':is(a, button)') => {
    wanted.current = { index, what };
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

  // Moving an entry to another place, which can be done by dragging it or with
  // the arrow keys. One move has to be over before the next starts.
  const moving = useRef(false);
  const [moved, setMoved] = useState('');
  const move = async (from: number, to: number) => {
    const what = entry(from);
    // It's put before whatever is there, so going down that's one further.
    const before = entry(to > from ? to + 1 : to);
    if (!changes || !what || moving.current || to === from || to < 0 || to >= total || (!before && to < total - 1)) return;
    moving.current = true;
    try {
      await changes.move(what, before);
      if (what.type === 'item') setMoved(`${what.item.title} is now ${to + 1} of ${total}`);
      focus(to, '.grip');
    } catch {
      setMoved("It couldn't be moved");
    }
    moving.current = false;
  };
  // Dragging outlives what was drawn when it started: pages arrive as it goes.
  const latestMove = useRef(move);
  useEffect(() => {
    latestMove.current = move;
  });
  const startDrag = (from: number, event: PointerEvent) => {
    if (event.button !== 0) return;
    let y = event.clientY;
    let to = from;
    const look = () => {
      const box = list.current?.getBoundingClientRect();
      if (!box) return;
      to = Math.min(total - 1, Math.max(0, Math.floor((y - box.top) / rowHeight)));
      setDrag((old) => (old?.from === from && old.to === to ? old : { from, to }));
    };
    const onMove = (e: globalThis.PointerEvent) => {
      y = e.clientY;
      look();
    };
    // Near an edge of the window, the list goes on by itself.
    const scroll = setInterval(() => {
      const edge = 90;
      const bottom = window.innerHeight - edge;
      const by = y < edge ? y - edge : y > bottom ? y - bottom : 0;
      if (!by) return;
      window.scrollBy(0, by / 3);
      look();
    }, 30);
    const stop = () => {
      clearInterval(scroll);
      setDrag(undefined);
      window.removeEventListener('pointermove', onMove);
      window.removeEventListener('pointerup', onUp);
      window.removeEventListener('pointercancel', stop);
      window.removeEventListener('keydown', onEscape);
    };
    const onUp = () => {
      stop();
      void latestMove.current(from, to);
    };
    const onEscape = (e: globalThis.KeyboardEvent) => e.key === 'Escape' && stop();
    window.addEventListener('pointermove', onMove);
    window.addEventListener('pointerup', onUp);
    window.addEventListener('pointercancel', stop);
    window.addEventListener('keydown', onEscape);
  };
  const onGripKey = (index: number, event: KeyboardEvent) => {
    const to = { ArrowUp: index - 1, ArrowDown: index + 1 }[event.key];
    if (to === undefined) return;
    event.preventDefault();
    event.stopPropagation(); // or it would only go to the next one
    void move(index, to);
  };
  const dragClass = (index: number) => {
    if (!drag) return undefined;
    if (index === drag.from) return 'dragged';
    if (index !== drag.to) return undefined;
    return drag.to > drag.from ? 'drop-after' : 'drop-before';
  };

  return (
    // The keys are a shortcut: every entry can also be reached with Tab.
    <>
      <ul ref={list} className={`entries ${layout}`} style={{ height: virtual.getTotalSize() }} onKeyDown={onKeyDown}>
        {shown.flatMap((row) =>
          Array.from({ length: columns }, (_, column) => {
            const index = row.index * columns + column;
            if (index >= total) return null;
            const e = entry(index);
            const place = { path, index };
            const title = e?.type === 'item' ? e.item.title : '';
            return (
              <li
                key={index}
                data-index={index}
                className={dragClass(index)}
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
                  <EntryRow entry={e} place={place} numbered={numbered} selecting={selecting} />
                ) : (
                  <EntryCard entry={e} place={place} selecting={selecting} />
                )}
                {e && rows && changes && (
                  <>
                    <button
                      type="button"
                      className="icon grip"
                      aria-label={`Move ${title}`}
                      title="Drag this, or use the up and down arrow keys"
                      onPointerDown={(event) => startDrag(index, event)}
                      onKeyDown={(event) => onGripKey(index, event)}
                    >
                      <GripVertical aria-hidden />
                    </button>
                    <button type="button" className="icon" aria-label={`Take out ${title}`} onClick={() => changes.remove(e)}>
                      <X aria-hidden />
                    </button>
                  </>
                )}
              </li>
            );
          }),
        )}
      </ul>
      {changes && (
        <p className="unseen" role="status">
          {moved}
        </p>
      )}
    </>
  );
}
