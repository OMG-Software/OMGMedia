// Plays things. It lives outside React, so that music carries on whatever is
// on the screen.

import { APIError, call, qualities, rememberSound, rememberSubtitles, type Decision, type Item, type Progress, type Quality } from '../api';
import { isGuest, setProgress } from '../data';
import { subtitle } from '../format';
import { capabilities } from './capabilities';
import { playHLS, type HLS } from './hls';
import { chosen, neighbours, type Neighbours, type Place, type Queue } from './queue';
import { Subtitles } from './subtitles';

export interface State {
  item?: Item | undefined;
  queue?: Queue | undefined;
  neighbours: Neighbours;
  /** Why it isn't playing, when it can't be. */
  problems: string[];
  /** How it's played, once that's known. */
  decision?: Decision | undefined;
  /** The most to be sent. It's remembered for this browser. */
  quality: Quality;
  /** Why the subtitles that were chosen don't show. */
  subtitleProblem?: string | undefined;
  loading: boolean;
  paused: boolean;
  time: number; // in the item, as are all times here unless they say otherwise
  duration: number;
  volume: number; // 0 to 1
  muted: boolean;
}

const saveEvery = 10; // seconds
const worthResuming = 10; // seconds: before this, start again
const skip = 10; // seconds
const volumeKey = 'omgmedia-volume';
const qualityKey = 'omgmedia-quality';
const tellEvery = 30_000; // ms
const settle = 250; // ms: how long to wait for a slider to stop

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
    quality: qualities.find((q) => q === localStorage.getItem(qualityKey)) ?? '',
    loading: false,
    paused: true,
    time: 0,
    duration: 0,
    volume: 1,
    muted: false,
  };
  private listeners = new Set<() => void>();
  private attempt = 0; // goes up with each item, so late answers can be ignored
  private startAt = 0; // by the media element's clock
  private started = false; // the position means something
  private saved = -1;

  // What's converted starts at the place that was asked for, not at the start
  // of the film, and can only be moved about in as far as it has got. For
  // anywhere else the server has to start again from there.
  private offset = 0; // where in the item the media element's clock starts
  private hls?: HLS | undefined;
  /** A move that needs something new from the server. */
  private going?: { to: number; play: boolean } | undefined;
  private timer?: ReturnType<typeof setTimeout>;
  private requests = 0; // goes up with each, so that only the newest counts
  private answered = 0; // the newest that was
  private converting = false; // the server may be
  private failed = false; // the original didn't play
  private copyFailed = false; // nor did the prepared copy
  private lostAt = -1;
  private told?: { id: number; prepared: boolean; at: number } | undefined; // what the server thinks we're playing
  private readonly text = new Subtitles(this.media, (subtitleProblem) => this.set({ subtitleProblem }));
  // What was chosen for this item. Without a choice, the server makes one.
  private track = ''; // the ID of a track, or 'off'
  private draw = false;
  private lastTrack = ''; // to turn on again
  private sound = ''; // the ID of a sound track
  // The server ends what it's converting for a player when that wants something
  // else, so each page needs a name.
  private readonly name = Array.from(crypto.getRandomValues(new Uint8Array(8)), (b) => b.toString(16).padStart(2, '0')).join('');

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
    for (const event of ['playing', 'canplay', 'seeked', 'pause']) {
      media.addEventListener(event, () => {
        // A pause may be our own, while waiting for the server.
        const there = event === 'playing' || (event !== 'pause' && Math.abs(this.offset + media.currentTime - (this.going?.to ?? 0)) < 2);
        if (there && this.requests === this.answered) this.going = undefined;
        if (!this.going) this.set({ loading: false });
        this.refresh();
      });
    }
    media.addEventListener('loadedmetadata', () => {
      if (!this.hls && this.startAt > 0 && this.startAt < media.duration) media.currentTime = this.startAt;
      this.started = true;
    });
    media.addEventListener('timeupdate', () => {
      if (!media.paused && Math.abs(this.position() - this.saved) >= saveEvery) this.save();
      this.tell();
    });
    for (const event of ['playing', 'pause', 'ended']) media.addEventListener(event, () => this.tell());
    media.addEventListener('pause', () => this.save());
    media.addEventListener('volumechange', () => localStorage.setItem(volumeKey, String(media.volume)));
    media.addEventListener('ended', () => void this.ended());
    media.addEventListener('error', () => {
      if (!media.getAttribute('src') || media.src.startsWith('blob:')) return; // only cleared, or hls.js sees to it
      // A copy can go at any time, as when its drive does. Then there's still the film.
      const copy = this.state.decision?.method === 'prepared' && !this.copyFailed;
      if (media.error?.code === MediaError.MEDIA_ERR_NETWORK && !copy) this.giveUp('The connection to the server was lost.');
      else this.cannotPlay();
    });
    // Closing a tab doesn't pause it first.
    window.addEventListener('pagehide', () => {
      this.save();
      this.release();
      this.tell(false);
    });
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
    this.attempt++;
    this.unload();
    this.set({ item, queue, neighbours: {}, problems: [], loading: true, time: 0, duration: item.duration ?? 0 });
    this.describe(item);
    this.lookAround();
    await this.load(start && Math.min(start, Math.max(0, (item.duration ?? start) - 2)));
  }

  /** Finds what comes before and after, which changes with the list. */
  lookAround() {
    const { item, queue } = this.state;
    const { attempt } = this;
    if (!item || !queue) return;
    void neighbours(item, queue).then(
      (found) => attempt === this.attempt && this.set({ neighbours: found }),
      () => undefined, // only the buttons for them are missing
    );
  }

  /**
   * Asks the server how to play the item from a time, or from where the user
   * got to, and does so.
   */
  private async load(at?: number) {
    const { item, quality } = this.state;
    if (!item) return;
    const request = ++this.requests;
    const now = () => request === this.requests;
    try {
      const decision = await call<Decision>('POST', `/items/${item.id}/playback`, {
        capabilities: await capabilities(),
        quality,
        failed: this.failed,
        copy_failed: this.copyFailed,
        position: at,
        player: this.name,
        subtitle: this.track,
        sound: this.sound,
        draw: this.draw,
      });
      const { method, url, reasons } = decision;
      this.converting = method === 'remux' || method === 'transcode';
      if (!now()) {
        if (!this.state.item) this.release(); // it was closed in the meantime
        return;
      }
      this.answered = request;
      if (method === 'none' || !url) {
        this.detach();
        this.set({ loading: false, problems: reasons });
        return;
      }
      const start = at ?? resumePosition({ ...item, progress: { position: decision.position, completed: false } });
      const play = this.going?.play ?? true;
      this.detach();
      this.offset = decision.offset;
      this.startAt = Math.max(0, start - decision.offset);
      this.set({ decision, problems: [], duration: item.duration ?? 0 });
      this.showText();
      if (method === 'direct' || method === 'prepared') {
        this.media.src = url;
      } else {
        const hls = await playHLS(
          this.media,
          url,
          this.startAt,
          () => now() && this.lost(),
          () => now() && this.cannotPlay(),
        );
        if (!now()) {
          hls.close();
          return;
        }
        this.hls = hls;
      }
      if (this.going?.play ?? play) await this.media.play();
    } catch (error) {
      if (!now()) return;
      if (error instanceof APIError) this.giveUp(error.message);
      // Otherwise the browser wants a press of the play button first, or the
      // error event has more to say.
      else this.set({ loading: false });
    }
  }

  /** Starts again from a time, with something new from the server. */
  private go(to: number, wait = 0) {
    to = Math.min(to, Math.max(0, this.state.duration - 2)); // there's nothing to convert at the end
    this.going = { to, play: this.going?.play ?? !this.media.paused };
    this.requests++; // so that no answer to an earlier one counts
    this.media.pause();
    this.set({ loading: true });
    this.refresh();
    clearTimeout(this.timer);
    this.timer = setTimeout(() => void this.load(to), wait);
  }

  /** The server no longer has what was playing, such as after a long pause. */
  private lost() {
    const at = this.position();
    if (Math.abs(at - this.lostAt) < 1) {
      this.giveUp('The connection to the server was lost.');
      return;
    }
    this.lostAt = at;
    this.go(at);
  }

  private cannotPlay() {
    // Then it's worth trying what any browser can play.
    if (this.state.decision?.method === 'prepared' && !this.copyFailed) this.copyFailed = true;
    else if (!this.failed) this.failed = true;
    else {
      this.giveUp("The browser couldn't play this file.");
      return;
    }
    const start = this.startAt + this.offset;
    if (!this.going && !this.started) this.going = { to: start, play: true };
    this.go(this.started ? this.position() : start);
  }

  private giveUp(problem: string) {
    this.going = undefined;
    this.media.pause();
    this.set({ loading: false, problems: [problem] });
  }

  /** Where in the item it is, or is going to be. */
  private position(): number {
    return this.going?.to ?? this.offset + this.media.currentTime;
  }

  /** Stops, and forgets what was playing. */
  close() {
    this.attempt++;
    this.unload();
    this.release();
    this.set({ item: undefined, queue: undefined, neighbours: {}, problems: [], loading: false, time: 0, duration: 0 });
    if ('mediaSession' in navigator) navigator.mediaSession.metadata = null;
  }

  /**
   * Passes what's playing on to somewhere else, such as a TV. Here it only
   * stops, and carries on if that fails. Call close if it works.
   */
  async handOver(to: (position?: number) => Promise<unknown>) {
    const { attempt, started } = this;
    const playing = started && !this.state.paused;
    if (this.going) this.going.play = false;
    this.media.pause();
    try {
      await to(started ? this.position() : undefined);
    } catch (error) {
      if (playing && attempt === this.attempt) this.toggle();
      throw error;
    }
  }

  toggle() {
    if (this.going) {
      this.going.play = !this.going.play;
      this.refresh();
    } else if (this.media.paused) void this.media.play().catch(() => undefined);
    else this.media.pause();
  }

  seek(time: number) {
    if (!this.started) return;
    const to = Math.min(Math.max(0, time), this.state.duration);
    if (this.going || (this.hls && !this.hls.reaches(to - this.offset))) this.go(to, settle);
    else this.media.currentTime = to - this.offset;
  }

  skip(direction: 1 | -1) {
    this.seek(this.position() + direction * skip);
  }

  setQuality(quality: Quality) {
    localStorage.setItem(qualityKey, quality);
    this.set({ quality });
    if (this.state.item && this.started) this.go(this.position());
  }

  /**
   * Shows the track with this ID, or none for 'off'. Only what's drawn onto the
   * picture, or was, needs something new from the server.
   */
  setSubtitle(id: string, draw = false) {
    const { item, decision } = this.state;
    if (!item || !decision) return;
    const track = decision.subtitles.find((s) => s.id === id);
    const before = decision.subtitle;
    this.track = track?.id ?? 'off';
    this.draw = draw;
    if (before) this.lastTrack = before.id;
    if (!isGuest()) rememberSubtitles(track).catch(() => undefined); // it's only for next time
    const drawn = draw || track?.method === 'draw';
    // The server's own answer follows if it has to do something.
    const subtitle = track ? { id: track.id, method: drawn ? 'draw' : track.method, ...(track.reason && { reason: track.reason }) } as const : null;
    this.set({ decision: { ...decision, subtitle }, subtitleProblem: undefined });
    if (drawn || before?.method === 'draw') this.go(this.started ? this.position() : this.startAt + this.offset);
    else this.showText();
  }

  /** Plays another sound track. Browsers can't switch, so the server has to. */
  setSound(id: string) {
    const { item, decision } = this.state;
    const track = decision?.sounds.find((s) => s.id === id);
    if (!item || !decision || !track || id === decision.sound?.id) return;
    this.sound = id;
    if (!isGuest()) rememberSound(track).catch(() => undefined); // it's only for next time
    this.set({ decision: { ...decision, sound: { id } } }); // and the server's own answer follows
    this.go(this.started ? this.position() : this.startAt + this.offset);
  }

  /** Turns subtitles off, or on again. */
  toggleSubtitles() {
    const { subtitle, subtitles = [] } = this.state.decision ?? {};
    const again = subtitles.find((s) => s.id === this.lastTrack) ?? subtitles.find((s) => s.method === 'text');
    if (subtitle) this.setSubtitle('off');
    else if (again) this.setSubtitle(again.id, this.draw);
  }

  /** What was chosen here, for playing the same thing elsewhere. */
  chosenTracks(): { subtitle?: string | undefined; sound?: string | undefined } {
    return { subtitle: this.track || undefined, sound: this.sound || undefined };
  }

  /** Keeps subtitles clear of the controls. */
  raiseSubtitles(up: boolean) {
    this.text.raise(up);
  }

  private showText() {
    const { item, decision } = this.state;
    if (item && decision?.subtitle?.method === 'text') this.text.show(item.id, decision.subtitle.id, this.offset);
    else this.text.hide();
  }

  next() {
    const { next } = this.state.neighbours;
    if (next) void this.play(next.item, next.queue);
  }

  /** Goes back to the start, or, if it's there already, to the one before. */
  previous() {
    const { previous } = this.state.neighbours;
    if (previous && this.position() < 5) void this.play(previous.item, previous.queue);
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
    let next: Place | undefined;
    try {
      ({ next } = await neighbours(item, queue));
    } catch {
      return; // the list may be gone
    }
    if (!next || attempt !== this.attempt) return;
    // Albums, series and playlists carry on. One film doesn't lead to another.
    if (item.kind === 'audio' || chosen(queue) || (item.series && item.series === next.item.series)) void this.play(next.item, next.queue);
  }

  private unload() {
    this.save();
    clearTimeout(this.timer);
    this.requests++;
    this.going = undefined;
    this.failed = false;
    this.copyFailed = false;
    this.lostAt = -1;
    this.saved = -1;
    this.offset = 0;
    this.startAt = 0;
    this.track = '';
    this.draw = false;
    this.lastTrack = '';
    this.sound = '';
    this.text.hide();
    this.detach();
    this.set({ decision: undefined, subtitleProblem: undefined });
  }

  /** Takes away what the media element is playing. */
  private detach() {
    this.started = this.going !== undefined; // when moving, it's known where to
    this.tell(false);
    this.hls?.close();
    this.hls = undefined;
    if (this.media.getAttribute('src')) {
      this.media.removeAttribute('src');
      this.media.load();
    }
  }

  /** Lets the server stop converting. It would anyway, but not at once. */
  private release() {
    if (!this.converting) return;
    this.converting = false;
    call('DELETE', `/players/${this.name}`, undefined, { keepalive: true }).catch(() => undefined);
  }

  /**
   * Tells the server whether we're playing a file as it is, or its copy, so that
   * nobody deletes it. It may have sent all of it long ago, and can't tell.
   */
  private tell(playing = !this.media.paused && !this.media.ended && ['direct', 'prepared'].includes(this.state.decision?.method ?? '')) {
    const { item } = this.state;
    const prepared = this.state.decision?.method === 'prepared';
    const { told } = this;
    const say = (id: number, prepared: boolean, playing: boolean) => {
      call('PUT', `/items/${id}/playing`, { playing, prepared }, { keepalive: true }).catch(() => undefined);
    };
    if (playing && item) {
      if (told?.id === item.id && performance.now() - told.at < tellEvery) return;
      this.told = { id: item.id, prepared, at: performance.now() };
      say(item.id, prepared, true);
    } else if (told) {
      this.told = undefined;
      say(told.id, told.prepared, false);
    }
  }

  private save() {
    const { item } = this.state;
    const position = this.position();
    if (isGuest() || !item || !this.started || !resumes(item) || position === this.saved) return;
    this.saved = position;
    call<Progress>('PUT', `/items/${item.id}/progress`, { position }, { keepalive: true }).then(
      (progress) => setProgress(item.id, progress),
      () => undefined, // there'll be another in a few seconds
    );
  }

  private refresh() {
    const { media } = this;
    const paused = this.going ? !this.going.play : media.paused;
    const time = this.started ? this.position() : this.state.time;
    // What's converted only knows how much there is so far.
    const known = !this.hls && !this.going && Number.isFinite(media.duration);
    const duration = known ? media.duration : (this.state.item?.duration ?? 0);
    this.set({
      paused,
      time,
      duration,
      volume: media.volume,
      muted: media.muted,
    });
    if ('mediaSession' in navigator) {
      navigator.mediaSession.playbackState = this.state.item ? (paused ? 'paused' : 'playing') : 'none';
      if (this.started && duration > 0 && time <= duration) {
        navigator.mediaSession.setPositionState({ duration, position: time });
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
      play: () => this.state.paused && this.toggle(),
      pause: () => this.state.paused || this.toggle(),
      stop: () => this.state.paused || this.toggle(),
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
