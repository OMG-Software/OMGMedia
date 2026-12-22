import { Check, ChevronRight, Square, SquareCheck, Star, Volume2 } from 'lucide-react';
import type { ReactNode } from 'react';
import { Link } from 'react-router';
import type { Item, Progress } from '../api';
import type { Entry } from '../data';
import { clock, containerSubtitle, subtitle } from '../format';
import type { Queue } from '../player/queue';
import { useOpen, usePlayingID } from '../player/usePlayer';
import { Picture } from './Picture';

/** Lets people select items instead of opening them. */
export interface Selecting {
  has: (item: Item) => boolean;
  toggle: (item: Item) => void;
}

interface Props {
  entry: Entry;
  place: Queue;
  selecting?: Selecting | undefined;
}

/** Opens an entry: its page, or, for songs and photos, the thing itself. */
function Opener({ entry, place, selecting, children }: Props & { children: ReactNode }) {
  const open = useOpen();
  if (selecting && entry.type === 'item') {
    const { item } = entry;
    const chosen = selecting.has(item);
    return (
      <button type="button" role="checkbox" aria-checked={chosen} aria-label={item.title} onClick={() => selecting.toggle(item)}>
        <span className="tick">{chosen ? <SquareCheck aria-hidden /> : <Square aria-hidden />}</span>
        {children}
      </button>
    );
  }
  if (entry.type === 'container') return <Link to={`/container/${entry.container.id}`}>{children}</Link>;
  const { item } = entry;
  if (item.kind === 'video') {
    return (
      <Link to={`/item/${item.id}`} state={{ queue: place }}>
        {children}
      </Link>
    );
  }
  return (
    <button type="button" onClick={() => open(item, place)}>
      {children}
    </button>
  );
}

export function EntryCard({ entry, place, selecting }: Props) {
  const thing = entry.type === 'item' ? entry.item : entry.container;
  const under = entry.type === 'item' ? subtitle(entry.item) : containerSubtitle(entry.container);
  return (
    <Opener entry={entry} place={place} selecting={selecting}>
      <span className="card-picture">
        <Picture of={thing} />
        {entry.type === 'item' && <Watched item={entry.item} />}
      </span>
      <span className="card-title">{thing.title}</span>
      {under && <span className="card-subtitle">{under}</span>}
    </Opener>
  );
}

export function EntryRow({ entry, place, numbered, selecting }: Props & { numbered: boolean }) {
  const playing = usePlayingID();
  if (entry.type === 'container') {
    return (
      <Opener entry={entry} place={place}>
        <Picture of={entry.container} size="thumbnail" />
        <span className="row-text">
          <span className="card-title">{entry.container.title}</span>
        </span>
        <ChevronRight aria-hidden />
      </Opener>
    );
  }
  const { item } = entry;
  const current = playing === item.id;
  return (
    <Opener entry={entry} place={place} selecting={selecting}>
      {current ? (
        <span className="row-number">
          <Volume2 aria-label="Playing" />
        </span>
      ) : numbered ? (
        <span className="row-number">{item.track || ''}</span>
      ) : (
        <Picture of={item} size="thumbnail" />
      )}
      <span className={current ? 'row-text current' : 'row-text'}>
        <span className="card-title">{item.title}</span>
        <span className="card-subtitle">{numbered ? item.artist : subtitle(item)}</span>
      </span>
      {item.starred && <Star className="starred" aria-label="Starred" />}
      {item.duration ? <span className="row-length">{clock(item.duration)}</span> : null}
    </Opener>
  );
}

function Watched({ item }: { item: Item }) {
  const { progress, duration } = item;
  return (
    <>
      {progress?.completed && !progress.position && (
        <span className="badge watched">
          <Check aria-label="Watched" />
        </span>
      )}
      <ProgressBar progress={progress} duration={duration} />
    </>
  );
}

export function ProgressBar({ progress, duration }: { progress: Progress | undefined; duration: number | undefined }) {
  if (!progress?.position || !duration) return null;
  const percent = Math.min(100, Math.round((progress.position / duration) * 100));
  return (
    <span className="progress" role="img" aria-label={`${percent}% watched`}>
      <span style={{ width: `${percent}%` }} />
    </span>
  );
}
