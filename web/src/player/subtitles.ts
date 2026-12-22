// Shows subtitles that are text, with the browser's own display. We add the
// lines one by one, as a file of them couldn't be loaded before all of it has
// been read from the film, nor for a film that starts further on.

import { APIError, call, type Cue, type Cues } from '../api';

const askAgain = [1000, 2000, 5000, 10_000]; // ms: how long to wait for more, and longer each time

/** How far up lines go, in lines, so that the controls don't cover them. */
const raised = -5;

export interface Placed {
  start: number;
  end: number;
  cue: Cue;
}

/** Moves cues to the clock of a film that starts at an offset, leaving out those before. */
export function place(cues: Cue[], offset: number): Placed[] {
  return cues.filter((cue) => cue.end > offset).map((cue) => ({ start: Math.max(0, cue.start - offset), end: cue.end - offset, cue }));
}

const key = (cue: Cue) => `${cue.start}|${cue.end}|${cue.text}`;

export class Subtitles {
  private track?: TextTrack;
  private showing = ''; // the address of what's shown, or being fetched
  private offset = 0;
  private known: Cue[] = [];
  private shown = new Set<string>();
  private abort?: AbortController | undefined;
  private timer?: ReturnType<typeof setTimeout>;
  private up = false;

  constructor(
    private media: HTMLVideoElement,
    private failed: (problem: string) => void,
  ) {
    // Some browsers find those in the film as well, and would show both.
    media.textTracks.addEventListener('addtrack', ({ track }) => {
      if (track && track !== this.track) track.mode = 'disabled';
    });
  }

  /** Shows a track of an item. The offset is where in the item the media element's clock starts. */
  show(itemID: number, trackID: string, offset: number) {
    const path = `/items/${itemID}/subtitles/${trackID}`;
    if (path !== this.showing) {
      this.hide();
      this.showing = path;
      void this.fetch(0);
    } else if (offset === this.offset) {
      return;
    }
    this.clear();
    this.offset = offset;
    // It can never be taken away again, so there's only one.
    this.track ??= this.media.addTextTrack('subtitles');
    this.track.mode = 'showing';
    this.add();
  }

  hide() {
    this.abort?.abort();
    clearTimeout(this.timer);
    this.clear();
    this.showing = '';
    this.known = [];
    if (this.track) this.track.mode = 'disabled';
  }

  /** Keeps lines clear of the controls, or lets them go back down. */
  raise(up: boolean) {
    if (up === this.up) return;
    this.up = up;
    // Lines that aren't on the screen are quick to change too.
    for (const cue of this.cues()) {
      if (cue.line !== 0) cue.line = up ? raised : 'auto';
    }
  }

  private cues(): VTTCue[] {
    return Array.from(this.track?.cues ?? []) as VTTCue[];
  }

  private clear() {
    for (const cue of this.cues()) this.track?.removeCue(cue);
    this.shown.clear();
  }

  private add() {
    for (const { start, end, cue } of place(this.known, this.offset)) {
      if (this.shown.has(key(cue))) continue;
      this.shown.add(key(cue));
      const line = new VTTCue(start, end, cue.text);
      line.line = cue.top ? 0 : this.up ? raised : 'auto';
      this.track?.addCue(line);
    }
  }

  private async fetch(tries: number) {
    const abort = (this.abort = new AbortController());
    let complete = false;
    try {
      const answer = await call<Cues>('GET', this.showing, undefined, { signal: abort.signal });
      if (abort.signal.aborted) return;
      this.known = answer.cues;
      complete = answer.complete;
      this.add();
    } catch (error) {
      if (abort.signal.aborted) return;
      if (error instanceof APIError && error.status > 0 && error.status !== 503) {
        this.failed(error.message);
        return;
      }
    }
    if (!complete) this.timer = setTimeout(() => void this.fetch(tries + 1), askAgain[Math.min(tries, askAgain.length - 1)]);
  }
}
