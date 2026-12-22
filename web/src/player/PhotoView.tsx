import { useQuery } from '@tanstack/react-query';
import { ChevronLeft, ChevronRight, X } from 'lucide-react';
import { useCallback, useEffect, useRef } from 'react';
import { useLocation, useNavigate } from 'react-router';
import { call, type Decision, type Item } from '../api';
import { subtitle } from '../format';
import { capabilities } from './capabilities';
import { neighbours, type Neighbours, type Place, type Queue } from './queue';
import { pageState, useOpen } from './usePlayer';

const swipe = 50; // pixels

/** Shows one photo over the page, with the others in its list either side. */
export function PhotoView() {
  const { cover } = pageState(useLocation());
  if (!cover || cover === 'video') return null;
  return <Photo item={cover.photo} queue={cover.queue} />;
}

const photoQuery = (item: Item) => ({
  queryKey: ['photo', item.id],
  // A format the browser can't show is replaced by the server's picture of it.
  queryFn: async () => {
    const decision = await call<Decision>('POST', `/items/${item.id}/playback`, { capabilities: await capabilities() });
    return decision.url ?? `/api/v1/items/${item.id}/artwork?size=medium`;
  },
});

function Photo({ item, queue }: { item: Item; queue: Queue | undefined }) {
  const navigate = useNavigate();
  const open = useOpen();
  const box = useRef<HTMLDivElement>(null);
  const from = useRef(0);
  const source = useQuery(photoQuery(item));
  const around = useQuery({
    queryKey: ['neighbours', item.id, queue],
    queryFn: (): Promise<Neighbours> | Neighbours => (queue ? neighbours(item, queue) : {}),
  }).data;
  // Have the next one ready.
  const upcoming = useQuery({
    ...photoQuery(around?.next?.item ?? item),
    enabled: around?.next !== undefined,
  }).data;

  const go = useCallback((place: Place | undefined) => place && open(place.item, place.queue), [open]);
  useEffect(() => {
    const before = document.activeElement;
    box.current?.focus();
    return () => {
      if (before instanceof HTMLElement) before.focus({ preventScroll: true });
    };
  }, []);
  useEffect(() => {
    const onKey = (event: KeyboardEvent) => {
      if (event.key === 'ArrowLeft') go(around?.previous);
      else if (event.key === 'ArrowRight') go(around?.next);
      else if (event.key === 'Escape') void navigate(-1);
    };
    window.addEventListener('keydown', onKey);
    return () => window.removeEventListener('keydown', onKey);
  }, [around, go, navigate]);

  return (
    <div
      ref={box}
      className="photo"
      role="dialog"
      aria-modal
      aria-label={item.title}
      tabIndex={-1}
      onTouchStart={(e) => {
        from.current = e.touches[0]?.clientX ?? 0;
      }}
      onTouchEnd={(e) => {
        const moved = (e.changedTouches[0]?.clientX ?? 0) - from.current;
        if (Math.abs(moved) > swipe) go(moved > 0 ? around?.previous : around?.next);
      }}
    >
      {source.data && <img src={source.data} alt={item.title} />}
      {source.error && <p role="alert">{source.error.message}</p>}
      {upcoming && <img src={upcoming} alt="" hidden />}
      <div className="film-top">
        <button type="button" className="icon" onClick={() => void navigate(-1)} aria-label="Close">
          <X aria-hidden />
        </button>
        <div>
          <h2>{item.title}</h2>
          <p>{subtitle(item)}</p>
        </div>
      </div>
      {around?.previous && (
        <button type="button" className="icon side left" onClick={() => go(around.previous)} aria-label="Previous">
          <ChevronLeft aria-hidden />
        </button>
      )}
      {around?.next && (
        <button type="button" className="icon side right" onClick={() => go(around.next)} aria-label="Next">
          <ChevronRight aria-hidden />
        </button>
      )}
    </div>
  );
}
