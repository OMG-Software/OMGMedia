import { Maximize, Minimize, Pause, Play, RotateCcw, RotateCw, SkipBack, SkipForward, Volume2, VolumeX, X } from 'lucide-react';
import { useCallback, useEffect, useRef, useState, type PointerEvent } from 'react';
import { Link, useLocation, useNavigate } from 'react-router';
import type { Item } from '../api';
import { castTo } from '../cast/cast';
import { CastButton } from '../cast/CastButton';
import { clock, subtitle } from '../format';
import { Picture } from '../parts/Picture';
import { Slider } from '../parts/Slider';
import { ConversionButton, isConverted } from './Conversion';
import { player, type State } from './player';
import { TracksButton } from './SubtitleChoice';
import { pageState, usePlayer } from './usePlayer';

const hideAfter = 3000;

/** Shows the film that's playing, over the page. */
export function FilmView() {
  const state = usePlayer();
  const covering = useVideoCover(state);
  return covering && state.item ? <Film state={state} /> : null;
}

/** Shows the music that's playing. */
export function MusicBar() {
  const state = usePlayer();
  return state.item?.kind === 'audio' ? <Music state={state} item={state.item} /> : null;
}

/** Reports whether a film covers the page, and stops it on leaving. */
function useVideoCover(state: State): boolean {
  const location = useLocation();
  const navigate = useNavigate();
  const { cover } = pageState(location);
  const isVideo = state.item?.kind === 'video';
  const was = useRef(false);
  useEffect(() => {
    if (cover === 'video') {
      // After a reload nothing is playing, so there's nothing to show.
      if (!player.current().item) {
        void navigate(location, { replace: true, state: { ...pageState(location), cover: undefined }, preventScrollReset: true });
      }
    } else if (was.current && player.current().item?.kind === 'video') {
      player.close();
    }
    was.current = cover === 'video';
  }, [cover, location, navigate]);
  return cover === 'video' && isVideo;
}

function Film({ state }: { state: State }) {
  const navigate = useNavigate();
  const box = useRef<HTMLDivElement>(null);
  const [visible, setVisible] = useState(true);
  const [full, setFull] = useState(false);
  const timer = useRef<ReturnType<typeof setTimeout>>(undefined);
  const item = state.item;

  // While the mouse is over the controls, or a finger is on one, they stay.
  // Hiding just as someone presses a button would lose the click.
  const busy = useRef(false);

  const wake = useCallback(() => {
    setVisible(true);
    clearTimeout(timer.current);
    const hide = () => {
      if (busy.current) timer.current = setTimeout(hide, hideAfter);
      else setVisible(false);
    };
    timer.current = setTimeout(hide, hideAfter);
  }, []);
  const touch = (event: PointerEvent) => {
    const control = (event.target as HTMLElement).closest('.film-top > .icon, .film-controls > *') !== null;
    busy.current = control && (event.pointerType === 'mouse' || event.type === 'pointerdown');
    if (event.pointerType === 'mouse' || control) wake();
  };

  useEffect(() => {
    const element = box.current;
    if (!element) return;
    const before = document.activeElement;
    element.prepend(player.media);
    element.focus();
    wake();
    const onChange = () => setFull(document.fullscreenElement === element);
    document.addEventListener('fullscreenchange', onChange);
    return () => {
      clearTimeout(timer.current);
      document.removeEventListener('fullscreenchange', onChange);
      if (document.fullscreenElement) void document.exitFullscreen();
      player.media.remove();
      if (before instanceof HTMLElement) before.focus({ preventScroll: true });
    };
  }, [wake]);

  const toggleFull = useCallback(() => {
    if (document.fullscreenElement) void document.exitFullscreen();
    else if (box.current?.requestFullscreen) void box.current.requestFullscreen().catch(() => undefined);
    // An iPhone only lets the video itself fill the screen.
    else (player.media as { webkitEnterFullscreen?: () => void }).webkitEnterFullscreen?.();
  }, []);

  useEffect(() => {
    const onKey = (event: KeyboardEvent) => {
      if (event.altKey || event.ctrlKey || event.metaKey) return;
      wake();
      const target = event.target as HTMLElement;
      if (document.querySelector('dialog[open]')) return; // a box over the film
      const keys: Record<string, () => void> = {
        ' ': () => player.toggle(),
        k: () => player.toggle(),
        ArrowLeft: () => player.skip(-1),
        ArrowRight: () => player.skip(1),
        ArrowUp: () => player.setVolume(Math.min(1, player.media.volume + 0.1)),
        ArrowDown: () => player.setVolume(Math.max(0, player.media.volume - 0.1)),
        m: () => player.toggleMute(),
        f: toggleFull,
        c: () => player.toggleSubtitles(),
        n: () => player.next(),
        p: () => player.previous(),
        Escape: () => void navigate(-1), // in full screen, the browser takes this first
      };
      const action = keys[event.key];
      // Buttons and sliders have their own uses for these.
      if (!action || (event.key === ' ' && target.closest('button, a')) || (event.key.startsWith('Arrow') && target.closest('input'))) return;
      event.preventDefault();
      action();
    };
    window.addEventListener('keydown', onKey);
    return () => window.removeEventListener('keydown', onKey);
  }, [navigate, toggleFull, wake]);

  const onPicture = (event: PointerEvent) => {
    if ((event.target as HTMLElement) !== player.media) return;
    if (event.pointerType === 'mouse') player.toggle();
    else if (visible) setVisible(false);
    else wake();
  };

  const showControls = visible || state.paused || state.problems.length > 0;
  useEffect(() => player.raiseSubtitles(showControls), [showControls]);

  if (!item) return null;
  return (
    <div
      ref={box}
      className={showControls ? 'film' : 'film idle'}
      role="dialog"
      aria-modal
      aria-label={item.title}
      tabIndex={-1}
      onPointerMove={(e) => e.pointerType === 'mouse' && touch(e)}
      onPointerDown={touch}
      onPointerUp={(e) => {
        if (e.pointerType !== 'mouse') busy.current = false;
        onPicture(e);
      }}
      onPointerCancel={() => (busy.current = false)}
      onPointerLeave={() => (busy.current = false)}
      onFocus={wake}
      onDoubleClick={(e) => e.target === player.media && toggleFull()}
    >
      <div className="film-top">
        <button type="button" className="icon" onClick={() => void navigate(-1)} aria-label="Close">
          <X aria-hidden />
        </button>
        <div>
          <h2>{item.title}</h2>
          <p>{subtitle(item)}</p>
          {state.decision && isConverted(state.decision) && <p>Converted: {state.decision.reasons.join(', ')}</p>}
          {state.decision?.method === 'prepared' && <p>Prepared copy: {state.decision.reasons.join(', ')}</p>}
        </div>
      </div>
      {state.loading && !state.problems.length && <div className="spinner" role="status" aria-label="Loading" />}
      <Problems state={state} />
      <div className="film-controls">
        <Position state={state} />
        <div className="buttons">
          <Transport state={state} skips />
          <span className="spacer" />
          <Volume state={state} />
          {/* Those that appear late go on the left, or the rest would move from under a finger. */}
          <CastButton
            kind={item.kind}
            start={async (id) => {
              await player.handOver((position) => castTo(id, item, position, state.queue, player.chosenTracks()));
              if (player.current().item === item) void navigate(-1); // which closes it here
            }}
          />
          <TracksButton state={state} />
          <ConversionButton item={item} decision={state.decision} quality={state.quality} />
          <button type="button" className="icon" onClick={toggleFull} aria-label={full ? 'Leave full screen' : 'Full screen'}>
            {full ? <Minimize aria-hidden /> : <Maximize aria-hidden />}
          </button>
        </div>
      </div>
    </div>
  );
}

function Music({ state, item }: { state: State; item: Item }) {
  return (
    <section className="bar music-bar" aria-label="Now playing">
      <Link className="bar-title" to={`/item/${item.id}`}>
        <Picture of={item} size="thumbnail" />
        <span className="row-text">
          <span className="card-title">{item.title}</span>
          <span className="card-subtitle">{subtitle(item)}</span>
        </span>
      </Link>
      {state.problems.length > 0 ? <Problems state={state} /> : <Position state={state} />}
      <div className="buttons">
        <Transport state={state} />
        <Volume state={state} />
        <ConversionButton item={item} decision={state.decision} quality={state.quality} />
        <CastButton
          kind={item.kind}
          start={async (id) => {
            await player.handOver((position) => castTo(id, item, position, state.queue));
            player.close();
          }}
        />
        <button type="button" className="icon" onClick={() => player.close()} aria-label="Stop">
          <X aria-hidden />
        </button>
      </div>
    </section>
  );
}

function Problems({ state }: { state: State }) {
  const { item, problems } = state;
  if (!problems.length || !item) return null;
  return (
    <div className="problems" role="alert">
      <strong>This can't be played here</strong>
      <ul>
        {problems.map((problem) => (
          <li key={problem}>{problem}</li>
        ))}
      </ul>
      {item.kind === 'video' && (
        <Link to={`/item/${item.id}`} replace>
          About this file
        </Link>
      )}
    </div>
  );
}

function Transport({ state, skips = false }: { state: State; skips?: boolean }) {
  const { previous, next } = state.neighbours;
  return (
    <>
      {(previous || next || !skips) && (
        <button type="button" className="icon" onClick={() => player.previous()} aria-label="Previous">
          <SkipBack aria-hidden />
        </button>
      )}
      {skips && (
        <button type="button" className="icon" onClick={() => player.skip(-1)} aria-label="Back 10 seconds">
          <RotateCcw aria-hidden />
        </button>
      )}
      <button type="button" className="icon main" onClick={() => player.toggle()} aria-label={state.paused ? 'Play' : 'Pause'}>
        {state.paused ? <Play aria-hidden /> : <Pause aria-hidden />}
      </button>
      {skips && (
        <button type="button" className="icon" onClick={() => player.skip(1)} aria-label="Forward 10 seconds">
          <RotateCw aria-hidden />
        </button>
      )}
      {(previous || next || !skips) && (
        <button type="button" className="icon" onClick={() => player.next()} disabled={!next} aria-label="Next">
          <SkipForward aria-hidden />
        </button>
      )}
    </>
  );
}

function Position({ state }: { state: State }) {
  const { time, duration } = state;
  return (
    <div className="position">
      <span>{clock(time)}</span>
      <Slider
        label="Position"
        value={time}
        max={duration || 1}
        step={duration > 60 ? 1 : 0.1}
        text={`${clock(time)} of ${clock(duration)}`}
        onChange={(to) => player.seek(to)}
      />
      <span>{clock(duration)}</span>
    </div>
  );
}

function Volume({ state }: { state: State }) {
  const volume = state.muted ? 0 : state.volume;
  return (
    <div className="volume">
      <button type="button" className="icon" onClick={() => player.toggleMute()} aria-label={state.muted ? 'Unmute' : 'Mute'}>
        {volume === 0 ? <VolumeX aria-hidden /> : <Volume2 aria-hidden />}
      </button>
      <Slider
        label="Volume"
        value={volume}
        max={1}
        step={0.05}
        text={`${Math.round(volume * 100)}%`}
        onChange={(to) => player.setVolume(to)}
      />
    </div>
  );
}
