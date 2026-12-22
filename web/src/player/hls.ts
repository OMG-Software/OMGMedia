// Plays what the server converts, which comes as HLS: a playlist that grows,
// of pieces a few seconds long. Only Apple's browsers can be relied on to play
// it by themselves, so elsewhere hls.js does.

/** The parts of the browser that put pieces together, if it has any. */
export function mediaSource(): { isTypeSupported: (type: string) => boolean } | undefined {
  const { ManagedMediaSource, MediaSource } = window as {
    ManagedMediaSource?: typeof globalThis.MediaSource; // on an iPhone
    MediaSource?: typeof globalThis.MediaSource;
  };
  return ManagedMediaSource ?? MediaSource;
}

const pauseAfter = 60_000; // ms

export interface HLS {
  /** Reports whether it can go to a time, by the clock of the media element. */
  reaches: (time: number) => boolean;
  close: () => void;
}

/**
 * Plays a playlist from a time in it. It calls `lost` if the server no longer
 * has it, and `failed` if the browser can't play it.
 */
export async function playHLS(media: HTMLVideoElement, url: string, start: number, lost: () => void, failed: () => void): Promise<HLS> {
  if (!mediaSource()) {
    media.src = url;
    media.addEventListener('loadedmetadata', () => (media.currentTime = start), { once: true });
    return {
      reaches: (time) => inside(media.seekable, time),
      close: () => undefined,
    };
  }
  const { default: Hls } = await import('hls.js/light');
  const hls = new Hls({
    enableWorker: false, // the content policy forbids it, and our pieces need little work
    startPosition: start, // or it would start with the newest, as for live television
    backBufferLength: 60,
  });
  let repaired = false;
  hls.on(Hls.Events.ERROR, (_, { fatal, type }) => {
    if (!fatal) return;
    if (type === Hls.ErrorTypes.NETWORK_ERROR) {
      lost();
    } else if (type === Hls.ErrorTypes.MEDIA_ERROR && !repaired) {
      repaired = true;
      hls.recoverMediaError();
    } else {
      failed();
    }
  });
  // While it's loading, the server keeps a place for it, and there are few.
  let timer: ReturnType<typeof setTimeout> | undefined;
  let resting = false;
  let playing = false;
  const onPause = () => {
    playing = false;
    clearTimeout(timer);
    timer = setTimeout(() => {
      resting = true;
      hls.stopLoad();
    }, pauseAfter);
  };
  const onPlay = () => {
    playing = true;
    clearTimeout(timer);
    if (resting) hls.startLoad();
    resting = false;
  };
  // After an error, hls.js starts afresh with the media element, sometimes
  // without telling us. That pauses it, and without a pause event.
  const onEmptied = () => {
    if (playing && media.paused) void media.play().catch(() => undefined);
  };
  media.addEventListener('emptied', onEmptied);
  media.addEventListener('pause', onPause);
  media.addEventListener('play', onPlay);
  hls.loadSource(url);
  hls.attachMedia(media);
  return {
    reaches: (time) => {
      if (inside(media.buffered, time)) return true;
      const list = hls.latestLevelDetails;
      return !!list && !resting && time >= list.fragmentStart && time < list.edge;
    },
    close: () => {
      clearTimeout(timer);
      media.removeEventListener('emptied', onEmptied);
      media.removeEventListener('pause', onPause);
      media.removeEventListener('play', onPlay);
      hls.destroy();
    },
  };
}

function inside(ranges: TimeRanges, time: number): boolean {
  for (let i = 0; i < ranges.length; i++) {
    if (time >= ranges.start(i) && time <= ranges.end(i)) return true;
  }
  return false;
}
