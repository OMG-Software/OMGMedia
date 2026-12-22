// Plays things. It lives outside React, so that music carries on whatever is
// on the screen.

import { APIError, call, type Decision, type Item, type Progress } from '../api';
import { setProgress } from '../data';
import { subtitle } from '../format';
import { capabilities } from './capabilities';
import { neighbours, type Neighbours, type Queue } from './queue';

export interface State {
  item?: Item | undefined;
  queue?: Queue | undefined;
  neighbours: Neighbours;
  /** Why it isn't playing, when it can't be. */
  problems: string[];
  loading: boolean;
  paused: boolean;
  time: number;
  duration: number;
  volume: number; // 0 to 1
  muted: boolean;
}

const saveEvery = 10; // seconds
const worthResuming = 10; // seconds: before this, start again
const skip = 10; // seconds
const volumeKey = 'omgmedia-volume';

/** Songs start from the beginning, but films and audiobooks resume. */
export function resumes(item: Item): boolean {
  return item.kind === 'video' || (item.kind === 'audio' && (item.duration ?? 0) >= 600);
}

/** Where an item would resume from, or 0. */
export function resumePosition(item: Item): number {
  const position = item.progress?.position ?? 0;
  return resumes(item) && position >= worthResuming ? position : 0;
}

export class Player {
  readonly media = document.createElement('video');

  private state: State = {
    neighbours: {},
    problems: [],
    loading: false,
    paused: true,
    time: 0,
    duration: 0,
    volume: 1,
    muted: false,
  };
  private listeners = new Set<() => void>();
  private attempt = 0; // goes up with each item, so late answers can be ignored
  private startAt = 0;
  private started = false; // the position means something
  private saved = -1;

  constructor() {
    const { media } = this;
    media.playsInline = true;
    media.preload = 'auto';
    media.volume = Math.min(1, Math.max(0, Number(localStorage.getItem(volumeKey) ?? 1) || 0));
    const refresh = () => this.refresh();
    for (const event of ['play', 'pause', 'timeupdate', 'durationchange', 'volumechange', 'seeking', 'seeked']) {
      media.addEventListener(event, refresh);
    }
    media.addEventListener('waiting', () => this.set({ loading: true }));
    for (const event of ['playing', 'canplay', 'pause']) media.addEventListener(event, () => this.set({ loading: false }));
    media.addEventListener('loadedmetadata', () => {
      if (this.startAt > 0 && this.startAt < media.duration) media.currentTime = this.startAt;
      this.started = true;
    });
    media.addEventListener('timeupdate', () => {
      if (!media.paused && Math.abs(media.currentTime - this.saved) >= saveEvery) this.save();
    });
    media.addEventListener('pause', () => this.save());
    media.addEventListener('volumechange', () => localStorage.setItem(volumeKey, String(media.volume)));
    media.addEventListener('ended', () => void this.ended());
    media.addEventListener('error', () => {
      if (!media.getAttribute('src')) return; // only cleared
      this.set({
        loading: false,
        problems: [
          media.error?.code === MediaError.MEDIA_ERR_NETWORK
            ? 'The connection to the server was lost.'
            : "The browser couldn't play this file.",
        ],
      });
    });
    // Closing a tab doesn't pause it first.
    window.addEventListener('pagehide', () => this.save());
    this.refresh();
    this.offerMediaKeys();
  }

  subscribe = (listener: () => void) => {
    this.listeners.add(listener);
    return () => this.listeners.delete(listener);
  };

  current = () => this.state;

  /** Plays an item. Without a time to start at, it resumes. */
  async play(item: Item, queue?: Queue, start?: number) {
    const attempt = ++this.attempt;
    this.unload();
    this.set({ item, queue, neighbours: {}, problems: [], loading: true, time: 0, duration: item.duration ?? 0 });
    this.describe(item);
    if (queue) {
      void neighbours(item, queue).then(
        (found) => attempt === this.attempt && this.set({ neighbours: found }),
        () => undefined, // only the buttons for them are missing
      );
    }
    try {
      const decision = await call<Decision>('POST', `/items/${item.id}/playback`, { capabilities: await capabilities() });
      if (attempt !== this.attempt) return;
      if (decision.method !== 'direct' || !decision.url) {
        this.set({ loading: false, problems: decision.reasons });
        return;
      }
      this.startAt = start ?? resumePosition({ ...item, progress: { position: decision.position, completed: false } });
      this.media.src = decision.url;
      await this.media.play();
    } catch (error) {
      if (attempt !== this.attempt) return;
      if (error instanceof APIError) this.set({ loading: false, problems: [error.message] });
      // Otherwise the browser wants a press of the play button first, or the
      // error event has more to say.
      else this.set({ loading: false });
    }
  }

  /** Stops, and forgets what was playing. */
  close() {
    this.attempt++;
    this.unload();
    this.set({ item: undefined, queue: undefined, neighbours: {}, problems: [], loading: false, time: 0, duration: 0 });
    if ('mediaSession' in navigator) navigator.mediaSession.metadata = null;
  }

  /**
   * Passes what's playing on to somewhere else, such as a TV. Here it only
   * stops, and carries on if that fails. Call close if it works.
   */
  async handOver(to: (position?: number) => Promise<unknown>) {
    const { attempt, started } = this;
    const playing = started && !this.media.paused;
    this.media.pause();
    try {
      await to(started ? this.media.currentTime : undefined);
    } catch (error) {
      if (playing && attempt === this.attempt) this.toggle();
      throw error;
    }
  }

  toggle() {
    if (this.media.paused) void this.media.play().catch(() => undefined);
    else this.media.pause();
  }

  seek(time: number) {
    if (this.media.readyState > 0) this.media.currentTime = Math.min(Math.max(0, time), this.state.duration);
  }

  skip(direction: 1 | -1) {
    this.seek(this.media.currentTime + direction * skip);
  }

  next() {
    const { next } = this.state.neighbours;
    if (next) void this.play(next.item, next.queue);
  }

  /** Goes back to the start, or, if it's there already, to the one before. */
  previous() {
    const { previous } = this.state.neighbours;
    if (previous && this.media.currentTime < 5) void this.play(previous.item, previous.queue);
    else this.seek(0);
  }

  setVolume(volume: number) {
    this.media.volume = volume;
    this.media.muted = false;
  }

  toggleMute() {
    this.media.muted = !this.media.muted;
  }

  private async ended() {
    this.save();
    const { item, queue } = this.state;
    if (!item || !queue) return;
    const attempt = this.attempt;
    const { next } = await neighbours(item, queue);
    if (!next || attempt !== this.attempt) return;
    // Albums and series carry on. One film doesn't lead to another.
    if (item.kind === 'audio' || (item.series && item.series === next.item.series)) void this.play(next.item, next.queue);
  }

  private unload() {
    this.save();
    this.started = false;
    this.startAt = 0;
    this.saved = -1;
    if (this.media.getAttribute('src')) {
      this.media.removeAttribute('src');
      this.media.load();
    }
  }

  private save() {
    const { item } = this.state;
    const position = this.media.currentTime;
    if (!item || !this.started || !resumes(item) || position === this.saved) return;
    this.saved = position;
    call<Progress>('PUT', `/items/${item.id}/progress`, { position }, { keepalive: true }).then(
      (progress) => setProgress(item.id, progress),
      () => undefined, // there'll be another in a few seconds
    );
  }

  private refresh() {
    const { media } = this;
    this.set({
      paused: media.paused,
      time: this.started ? media.currentTime : this.state.time,
      duration: Number.isFinite(media.duration) ? media.duration : (this.state.item?.duration ?? 0),
      volume: media.volume,
      muted: media.muted,
    });
    if ('mediaSession' in navigator) {
      navigator.mediaSession.playbackState = this.state.item ? (media.paused ? 'paused' : 'playing') : 'none';
      if (this.started && Number.isFinite(media.duration) && media.currentTime <= media.duration) {
        navigator.mediaSession.setPositionState({ duration: media.duration, position: media.currentTime });
      }
    }
  }

  private set(change: Partial<State>) {
    this.state = { ...this.state, ...change };
    for (const listener of this.listeners) listener();
  }

  /** Tells the system what's playing, for its own controls. */
  private describe(item: Item) {
    if (!('mediaSession' in navigator)) return;
    navigator.mediaSession.metadata = new MediaMetadata({
      title: item.title,
      artist: item.artist ?? subtitle(item),
      album: item.album ?? '',
      artwork: [{ src: `/api/v1/items/${item.id}/artwork?size=medium`, type: 'image/jpeg' }],
    });
  }

  private offerMediaKeys() {
    if (!('mediaSession' in navigator)) return;
    const actions: Partial<Record<MediaSessionAction, MediaSessionActionHandler>> = {
      play: () => this.media.paused && this.toggle(),
      pause: () => this.media.pause(),
      stop: () => this.media.pause(),
      previoustrack: () => this.previous(),
      nexttrack: () => this.next(),
      seekbackward: () => this.skip(-1),
      seekforward: () => this.skip(1),
      seekto: ({ seekTime }) => seekTime !== undefined && this.seek(seekTime),
    };
    for (const [action, handler] of Object.entries(actions)) {
      try {
        navigator.mediaSession.setActionHandler(action as MediaSessionAction, handler);
      } catch {
        // Not every browser knows every action.
      }
    }
  }
}

export const player = new Player();
