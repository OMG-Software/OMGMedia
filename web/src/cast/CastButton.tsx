import { useMutation, useQuery } from '@tanstack/react-query';
import { Cast as CastIcon, Speaker, Tv } from 'lucide-react';
import { useState } from 'react';
import type { Item } from '../api';
import { Dialog } from '../parts/Dialog';
import { castsQuery, renderersQuery, steady, type ListedRenderer } from './cast';

interface Props {
  /** Starts playing on the device with this ID. */
  start: (rendererID: string) => Promise<unknown>;
  /** Shows words beside the icon. */
  text?: string;
  /** What's to be played, if it's one thing. */
  kind?: Item['kind'];
}

/** Offers the devices that something can be played on. */
export function CastButton({ start, text, kind }: Props) {
  const available = useQuery(renderersQuery).data?.available ?? false;
  const [open, setOpen] = useState(false);
  if (!available) return null;
  return (
    <>
      <button type="button" className={text ? undefined : 'icon'} onClick={() => setOpen(true)} aria-label={text ? undefined : 'Play on a device'}>
        <CastIcon aria-hidden /> {text}
      </button>
      {open && <Devices start={start} kind={kind} close={() => setOpen(false)} />}
    </>
  );
}

const protocols = { dlna: undefined, cast: 'Chromecast', fcast: 'FCast' };

/** The model, and what else it is if that isn't clear. Many TVs are a Chromecast too, and are listed twice. */
function describe({ model, kind }: ListedRenderer) {
  const protocol = protocols[kind];
  return [model, protocol && !model?.includes(protocol) && protocol].filter(Boolean).join(' · ');
}

function Devices({ start, kind, close }: Omit<Props, 'text'> & { close: () => void }) {
  const now = useQuery(renderersQuery).data?.renderers ?? [];
  const [shown, setShown] = useState<ListedRenderer[]>(now);
  const renderers = steady(shown, now);
  if (renderers !== shown) setShown(renderers);
  const casts = useQuery(castsQuery).data ?? [];
  const play = useMutation({ mutationFn: start, onSuccess: close });
  return (
    <Dialog title="Play on a device" onClose={close}>
      <div className="devices" aria-live="polite">
        {renderers.length === 0 && (
          <p>
            Looking for TVs and speakers. They need to be switched on, and on the same network as the server.
          </p>
        )}
        <ul>
          {renderers.map((renderer) => {
            const busy = casts.find((c) => c.renderer.id === renderer.id);
            const unfit = renderer.gone ? 'It has gone' : kind === 'video' && renderer.sound_only ? 'Only plays sound' : '';
            const Icon = renderer.sound_only ? Speaker : Tv;
            const starting = play.isPending && play.variables === renderer.id;
            return (
              <li key={renderer.id}>
                <button type="button" disabled={play.isPending || unfit !== ''} onClick={() => play.mutate(renderer.id)}>
                  <Icon aria-hidden />
                  <span className="row-text">
                    <span className="card-title">{renderer.name}</span>
                    <span className="card-subtitle">{unfit || (starting ? 'Starting…' : busy ? `Playing “${busy.item.title}”` : describe(renderer))}</span>
                  </span>
                </button>
              </li>
            );
          })}
        </ul>
      </div>
      {play.error && <p role="alert">{play.error.message}</p>}
      <div className="actions end">
        <button type="button" onClick={close}>
          Cancel
        </button>
      </div>
    </Dialog>
  );
}
