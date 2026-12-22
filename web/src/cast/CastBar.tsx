import { useMutation, useQuery } from '@tanstack/react-query';
import {
  ChevronUp,
  MonitorDown,
  Pause,
  Play,
  RotateCcw,
  RotateCw,
  SkipBack,
  SkipForward,
  Square,
  Volume2,
  VolumeX,
} from 'lucide-react';
import { useEffect, useState } from 'react';
import { rememberSound, rememberSubtitles, type Quality } from '../api';
import { itemQuery, meQuery } from '../data';
import { clock, subtitle } from '../format';
import { Dialog } from '../parts/Dialog';
import { Picture } from '../parts/Picture';
import { Slider, useSlow } from '../parts/Slider';
import { useOpen } from '../player/usePlayer';
import { Explanation, QualityChoice } from '../player/Conversion';
import { DrawChoice, SoundSelect, SubtitleNote, SubtitleSelect } from '../player/SubtitleChoice';
import { castsQuery, command, positionAt, setDrawSubtitles, setQuality, type Command, type KnownCast } from './cast';

const skip = 10; // seconds

/** A remote control for each device that something is playing on. */
export function CastBars() {
  const casts = useQuery(castsQuery).data ?? [];
  return casts.map((cast) => <CastBar key={cast.id} cast={cast} />);
}

function useControl(cast: KnownCast) {
  return useMutation({ mutationFn: (what: Command) => command(cast.id, what) });
}
type Control = ReturnType<typeof useControl>;

function CastBar({ cast }: { cast: KnownCast }) {
  const [open, setOpen] = useState(false);
  const control = useControl(cast);
  const problem = control.error?.message ?? cast.problem;
  return (
    <section className="bar cast-bar" aria-label={`Playing on ${cast.renderer.name}`}>
      <button type="button" className="bar-title" onClick={() => setOpen(true)} aria-haspopup="dialog">
        <Picture of={cast.item} size="thumbnail" />
        <span className="row-text">
          <span className="card-title">{cast.item.title}</span>
          <span className="card-subtitle">{describe(cast)}</span>
        </span>
        <ChevronUp aria-label="Show the remote control" />
      </button>
      {problem && !open ? (
        <p className="bar-problem" role="alert">
          {problem}
        </p>
      ) : (
        <Position cast={cast} />
      )}
      <div className="buttons">
        <Transport cast={cast} control={control} />
        <Volume cast={cast} />
        <button type="button" className="icon" onClick={() => control.mutate({ command: 'stop' })} aria-label="Stop">
          <Square aria-hidden />
        </button>
      </div>
      {open && <Remote cast={cast} control={control} problem={problem} close={() => setOpen(false)} />}
    </section>
  );
}

function describe({ status, renderer }: KnownCast): string {
  switch (status) {
    case 'loading':
      return `Starting on ${renderer.name}…`;
    case 'paused':
      return `Paused on ${renderer.name}`;
    case 'stopped':
      return `Stopped on ${renderer.name}`;
    case 'playing':
      return `On ${renderer.name}`;
  }
}

function Remote({ cast, control, problem, close }: { cast: KnownCast; control: Control; problem?: string | undefined; close: () => void }) {
  const me = useQuery(meQuery).data;
  const open = useOpen();
  const bring = useMutation({
    mutationFn: () => command(cast.id, { command: 'stop' }),
    onSuccess: (last) => {
      close();
      open(last.item, last.queue, last.position);
    },
  });
  const quality = useMutation({ mutationFn: (q: Quality) => setQuality(cast.renderer.id, q) });
  const error = bring.error?.message ?? quality.error?.message ?? problem;
  return (
    <Dialog title={cast.item.title} onClose={close}>
      <div className="remote">
        <p className="card-subtitle">{subtitle(cast.item)}</p>
        <div className={cast.item.kind === 'audio' ? 'card-picture square' : 'card-picture'}>
          <Picture of={cast.item} size="medium" />
        </div>
        <p>
          {describe(cast)}
          {cast.user !== me?.name && `, started by ${cast.user}`}
        </p>
        {error && <p role="alert">{error}</p>}
        <Position cast={cast} />
        <div className="buttons">
          <Transport cast={cast} control={control} skips />
        </div>
        <Volume cast={cast} />
        {cast.item.kind === 'video' && (
          <QualityChoice
            value={quality.isPending ? quality.variables : cast.quality}
            onChange={(q) => quality.mutate(q)}
            hint={`Less suits a slow connection. It's remembered for ${cast.renderer.name}.`}
          />
        )}
        {cast.item.kind === 'video' && <CastSound cast={cast} />}
        {cast.item.kind === 'video' && <CastSubtitles cast={cast} />}
        <Explanation of={cast} />
        <div className="actions">
          <button type="button" className="primary" disabled={bring.isPending} onClick={() => bring.mutate()}>
            <MonitorDown aria-hidden /> Play here instead
          </button>
          <button type="button" onClick={() => control.mutate({ command: 'stop' })}>
            <Square aria-hidden /> Stop
          </button>
          <button type="button" onClick={close}>
            Close
          </button>
        </div>
      </div>
    </Dialog>
  );
}

/** Chooses the sound track on a device. */
function CastSound({ cast }: { cast: KnownCast }) {
  const tracks = useQuery(itemQuery(cast.item.id)).data?.sounds ?? [];
  const choose = useMutation({
    mutationFn: async (id: string) => {
      await command(cast.id, { command: 'sound', sound: id });
      await rememberSound(tracks.find((t) => t.id === id));
    },
  });
  return (
    <>
      <SoundSelect tracks={tracks} of={choose.isPending ? { id: choose.variables } : cast.sound} onChange={(id) => choose.mutate(id)} />
      {choose.error && <p role="alert">{choose.error.message}</p>}
    </>
  );
}

/** Chooses the subtitles on a device, and how it gets them. */
function CastSubtitles({ cast }: { cast: KnownCast }) {
  const tracks = useQuery(itemQuery(cast.item.id)).data?.subtitles ?? [];
  const choose = useMutation({
    mutationFn: async (id: string) => {
      await command(cast.id, { command: 'subtitle', subtitle: id });
      await rememberSubtitles(tracks.find((t) => t.id === id));
    },
  });
  const draw = useMutation({ mutationFn: (on: boolean) => setDrawSubtitles(cast.renderer.id, on) });
  if (!tracks.length) return null;
  const { subtitle: shown, renderer } = cast;
  const drawing = draw.isPending ? draw.variables : cast.draw_subtitles;
  const isText = tracks.some((t) => t.id === shown?.id && !t.pictures);
  const error = choose.error ?? draw.error;
  return (
    <>
      <SubtitleSelect tracks={tracks} value={choose.isPending ? choose.variables : (shown?.id ?? 'off')} onChange={(id) => choose.mutate(id)} />
      {(isText || cast.draw_subtitles) && (
        <DrawChoice
          checked={drawing}
          onChange={(on) => draw.mutate(on)}
          hint={
            shown?.unsure
              ? `${renderer.name} doesn't say whether it shows subtitles. If you don't see them, turn this on. The server then has to convert the film. It's remembered for this device.`
              : `The server has to convert the film for this. It's remembered for ${renderer.name}.`
          }
        />
      )}
      {!(isText && shown?.method === 'draw') && <SubtitleNote of={shown} />}
      {error && <p role="alert">{error.message}</p>}
    </>
  );
}

function Transport({ cast, control, skips = false }: { cast: KnownCast; control: Control; skips?: boolean }) {
  const paused = cast.status === 'paused' || cast.status === 'stopped';
  const move = (by: number) => control.mutate({ command: 'seek', position: Math.max(0, positionAt(cast, performance.now()) + by) });
  return (
    <>
      {(cast.previous || cast.next) && (
        <button type="button" className="icon" disabled={!cast.previous} onClick={() => control.mutate({ command: 'previous' })} aria-label="Previous">
          <SkipBack aria-hidden />
        </button>
      )}
      {skips && (
        <button type="button" className="icon" onClick={() => move(-skip)} aria-label="Back 10 seconds">
          <RotateCcw aria-hidden />
        </button>
      )}
      <button
        type="button"
        className="icon main"
        disabled={cast.status === 'loading'}
        onClick={() => control.mutate({ command: paused ? 'play' : 'pause' })}
        aria-label={paused ? 'Play' : 'Pause'}
      >
        {paused ? <Play aria-hidden /> : <Pause aria-hidden />}
      </button>
      {skips && (
        <button type="button" className="icon" onClick={() => move(skip)} aria-label="Forward 10 seconds">
          <RotateCw aria-hidden />
        </button>
      )}
      {(cast.previous || cast.next) && (
        <button type="button" className="icon" disabled={!cast.next} onClick={() => control.mutate({ command: 'next' })} aria-label="Next">
          <SkipForward aria-hidden />
        </button>
      )}
    </>
  );
}

function Position({ cast }: { cast: KnownCast }) {
  const [now, setNow] = useState(cast.at);
  const moving = cast.status === 'playing';
  useEffect(() => {
    if (!moving) return;
    const timer = setInterval(() => setNow(performance.now()), 500);
    return () => clearInterval(timer);
  }, [moving]);
  const [time, change] = useSlow(positionAt(cast, now), (position) => command(cast.id, { command: 'seek', position }).catch(() => undefined));
  const { duration } = cast;
  return (
    <div className="position">
      <span>{clock(time)}</span>
      <Slider label="Position" value={time} max={duration || 1} step={1} text={`${clock(time)} of ${clock(duration)}`} onChange={change} />
      <span>{clock(duration)}</span>
    </div>
  );
}

function Volume({ cast }: { cast: KnownCast }) {
  const [volume, change] = useSlow(cast.volume ?? 0, (value) => command(cast.id, { command: 'volume', volume: value }).catch(() => undefined));
  if (cast.volume === null) return null; // it can only be changed on the device
  return (
    <div className="volume">
      <button
        type="button"
        className="icon"
        onClick={() => void command(cast.id, { command: 'mute', muted: !cast.muted }).catch(() => undefined)}
        aria-label={cast.muted ? 'Unmute' : 'Mute'}
      >
        {cast.muted || volume === 0 ? <VolumeX aria-hidden /> : <Volume2 aria-hidden />}
      </button>
      <Slider label="Volume" value={volume} max={100} step={1} text={`${volume}%`} onChange={change} />
    </div>
  );
}
