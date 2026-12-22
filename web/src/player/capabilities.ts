// Finds out what this browser can play, by asking it. The server decides what
// to do about it. See playback.Capabilities on the server.

import { mediaSource } from './hls';

export interface Capabilities {
  containers: { name: string; video?: string[]; audio?: string[] }[];
  video: Record<string, { width?: number; height?: number; bit_depth?: number }>;
  audio: Record<string, { channels?: number }>;
  hdr: string[];
  photos: string[];
  subtitles: 'shown'; // text, which every browser does, with our help
}

/** The parts of a browser that know. Tests supply their own. */
export interface Browser {
  decodingInfo?: (config: MediaDecodingConfiguration) => Promise<{ supported: boolean }>;
  canPlayType: (type: string) => string;
  /** Whether it plays pieces of a type that a script gives it. */
  canPlayPieces?: (type: string) => boolean;
}

function thisBrowser(): Browser {
  const probe = document.createElement('video');
  const pieces = mediaSource();
  // Older types, and pages without it, make this possibly undefined.
  const info = navigator.mediaCapabilities as MediaCapabilities | undefined;
  return {
    ...(info && { decodingInfo: (config: MediaDecodingConfiguration) => info.decodingInfo(config) }),
    canPlayType: (type) => probe.canPlayType(type),
    ...(pieces && { canPlayPieces: (type: string) => pieces.isTypeSupported(type) }),
  };
}

// Names on the left are the server's, which are ffmpeg's for codecs.
const videoContainers: Record<string, string> = {
  mp4: 'video/mp4',
  webm: 'video/webm',
  mkv: 'video/x-matroska',
  mpegts: 'video/mp2t',
};
const audioContainers: Record<string, string> = {
  mp4: 'audio/mp4',
  webm: 'audio/webm',
  mkv: 'audio/x-matroska',
  mpegts: 'video/mp2t',
  ogg: 'audio/ogg',
  mp3: 'audio/mpeg',
  flac: 'audio/flac',
  aac: 'audio/aac',
  wav: 'audio/wav',
};
// Each at a level that covers 4K. The second is the same codec in 10 bits.
const videoCodecs: Record<string, [string, string?]> = {
  h264: ['avc1.640033', 'avc1.6E0033'],
  hevc: ['hvc1.1.6.L150.90', 'hvc1.2.4.L150.90'],
  vp8: ['vp8'],
  vp9: ['vp09.00.50.08', 'vp09.02.50.10'],
  av1: ['av01.0.12M.08', 'av01.0.12M.10'],
};
const audioCodecs: Record<string, string> = {
  aac: 'mp4a.40.2',
  mp3: 'mp3',
  opus: 'opus',
  vorbis: 'vorbis',
  flac: 'flac',
  ac3: 'ac-3',
  eac3: 'ec-3',
  pcm_s16le: '1',
};
// These hold one codec each, which isn't named in their type.
const singleCodec: Record<string, string> = { mp3: 'mp3', flac: 'flac', aac: 'aac' };

// What we can put in HLS, less what hls.js can't tell apart.
const hlsVideo = ['h264', 'hevc', 'vp9', 'av1'];
const hlsAudio = ['aac', 'ac3', 'eac3', 'opus', 'flac'];

// Every current browser shows these.
const photos = ['jpeg', 'png', 'gif', 'webp', 'bmp'];

export async function detect(browser: Browser): Promise<Capabilities> {
  const ask = async (type: string, config: MediaDecodingConfiguration): Promise<boolean> => {
    if (browser.decodingInfo) {
      try {
        return (await browser.decodingInfo(config)).supported;
      } catch {
        // It doesn't understand the question, such as for an unknown codec.
      }
    }
    return browser.canPlayType(type) !== '';
  };
  const hasVideo = (contentType: string, more: Partial<VideoConfiguration> = {}) =>
    ask(contentType, {
      type: 'file',
      video: { contentType, width: 1920, height: 1080, bitrate: 8_000_000, framerate: 30, ...more },
    });
  const hasAudio = (contentType: string) =>
    ask(contentType, { type: 'file', audio: { contentType, channels: '2', bitrate: 192_000, samplerate: 48_000 } });
  const keep = async (names: string[], test: (name: string) => Promise<boolean>) => {
    const answers = await Promise.all(names.map(test));
    return names.filter((_, i) => answers[i]);
  };

  const containers = await Promise.all(
    [...new Set([...Object.keys(videoContainers), ...Object.keys(audioContainers)])].map(async (name) => {
      const [videoType, audioType, single] = [videoContainers[name], audioContainers[name], singleCodec[name]];
      const video = videoType
        ? await keep(Object.keys(videoCodecs), (codec) => hasVideo(`${videoType}; codecs="${videoCodecs[codec]?.[0]}"`))
        : [];
      let audio: string[] = [];
      if (audioType && single) {
        audio = (await hasAudio(audioType)) ? [single] : [];
      } else if (audioType) {
        audio = await keep(Object.keys(audioCodecs), (codec) => hasAudio(`${audioType}; codecs="${audioCodecs[codec]}"`));
      }
      return { name, video, audio };
    }),
  );

  // Converted films come in pieces, which only a script or Apple's browsers
  // can put together.
  const playlists = (kind: string, codec = '') =>
    browser.canPlayPieces
      ? browser.canPlayPieces(`${kind}/mp4; codecs="${codec}"`)
      : browser.canPlayType(`application/vnd.apple.mpegurl; codecs="${codec}"`) !== '';
  containers.push({
    name: 'hls',
    video: hlsVideo.filter((codec) => playlists('video', videoCodecs[codec]?.[0])),
    audio: hlsAudio.filter((codec) => playlists('audio', audioCodecs[codec])),
  });

  // Limits are asked about in a container known to work.
  const video: Capabilities['video'] = {};
  const hdr = new Set<string>();
  await Promise.all(
    Object.entries(videoCodecs).map(async ([codec, [plain, deep]]) => {
      const container = containers.find((c) => c.name in videoContainers && c.video.includes(codec));
      if (!container) return;
      const type = (codecs: string) => `${videoContainers[container.name]}; codecs="${codecs}"`;
      const limits: Capabilities['video'][string] = {};
      if (!(await hasVideo(type(plain), { width: 3840, height: 2160, bitrate: 30_000_000 }))) {
        Object.assign(limits, { width: 1920, height: 1080 });
      }
      if (deep && (await hasVideo(type(deep)))) {
        for (const [name, transferFunction] of [['hdr10', 'pq'], ['hlg', 'hlg']] as const) {
          if (codec !== 'h264' && (await hasVideo(type(deep), { transferFunction, colorGamut: 'rec2020' }))) hdr.add(name);
        }
      } else {
        limits.bit_depth = 8;
      }
      video[codec] = limits;
    }),
  );
  if (await hasVideo('video/mp4; codecs="dvh1.05.06"')) hdr.add('dolby-vision');

  return {
    containers: containers.filter((c) => c.video.length || c.audio.length),
    video,
    audio: {},
    hdr: [...hdr].sort((a, b) => a.localeCompare(b, 'en')),
    photos,
    subtitles: 'shown',
  };
}

let detected: Promise<Capabilities> | undefined;

/** What this browser can play. It's only worked out once. */
export function capabilities(): Promise<Capabilities> {
  detected ??= detect(thisBrowser());
  return detected;
}
