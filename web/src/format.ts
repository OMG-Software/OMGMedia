// Turning data into words.

import type { Container, Item, Quality, Sound, Stream, Subtitle, Track } from './api';

/** 65 → "1:05", 3725 → "1:02:05" */
export function clock(seconds: number): string {
  const s = Math.max(0, Math.floor(Number.isFinite(seconds) ? seconds : 0));
  const pad = (n: number) => String(n).padStart(2, '0');
  const [hours, minutes, rest] = [Math.floor(s / 3600), Math.floor(s / 60) % 60, s % 60];
  return hours ? `${hours}:${pad(minutes)}:${pad(rest)}` : `${minutes}:${pad(rest)}`;
}

/** 5400 → "1 h 30 min" */
export function length(seconds: number): string {
  if (seconds < 60) return `${Math.round(seconds)} s`;
  const minutes = Math.round(seconds / 60);
  const hours = Math.floor(minutes / 60);
  return [hours && `${hours} h`, minutes % 60 && `${minutes % 60} min`].filter(Boolean).join(' ');
}

export function fileSize(bytes: number): string {
  const units = ['bytes', 'KB', 'MB', 'GB', 'TB'];
  let unit = 0;
  while (bytes >= 1000 && unit < units.length - 1) {
    bytes /= 1000;
    unit++;
  }
  return `${bytes.toLocaleString(undefined, { maximumFractionDigits: bytes < 10 && unit > 0 ? 1 : 0 })} ${units[unit]}`;
}

export function count(n: number, one: string, many = one + 's'): string {
  return `${n.toLocaleString()} ${n === 1 ? one : many}`;
}

export function ago(time: string): string {
  const seconds = (new Date(time).getTime() - Date.now()) / 1000;
  const format = new Intl.RelativeTimeFormat(undefined, { numeric: 'auto' });
  if (seconds > -60) return 'just now';
  if (seconds > -3600) return format.format(Math.round(seconds / 60), 'minute');
  if (seconds > -86400) return format.format(Math.round(seconds / 3600), 'hour');
  return format.format(Math.round(seconds / 86400), 'day');
}

export function takenOn(taken: string, withTime = true): string {
  // Without a zone, this is read as local time, so it's shown as written.
  return new Date(taken).toLocaleString(undefined, withTime ? { dateStyle: 'long', timeStyle: 'short' } : { dateStyle: 'medium' });
}

export function episodeNumber(item: Item): string {
  if (item.episode === undefined) return '';
  return item.season === undefined ? `Episode ${item.episode}` : `S${item.season} E${item.episode}`;
}

/** The line under an item's title. */
export function subtitle(item: Item): string {
  switch (item.kind) {
    case 'video':
      return [item.series, episodeNumber(item), item.year, item.duration && length(item.duration)].filter(Boolean).join(' · ');
    case 'audio':
      return [item.artist, item.album].filter(Boolean).join(' · ');
    case 'photo':
      return item.taken ? takenOn(item.taken, false) : '';
  }
}

/** The line under a container's title. */
export function containerSubtitle(c: Container): string {
  switch (c.kind) {
    case 'album':
    case 'month':
    case 'season':
      return c.parent_title ?? '';
    case 'folder':
      return 'Folder';
    default:
      return '';
  }
}

const channelNames: Record<number, string> = { 1: 'mono', 2: 'stereo', 6: '5.1', 8: '7.1' };
const hdrNames: Record<string, string> = { hdr10: 'HDR10', hlg: 'HLG', 'dolby-vision': 'Dolby Vision' };

export function describeStream(s: Stream): string {
  return [
    s.codec.toUpperCase(),
    s.width && s.height && `${s.width}×${s.height}`,
    s.bit_depth && s.bit_depth > 8 && `${s.bit_depth}-bit`,
    s.hdr && (hdrNames[s.hdr] ?? s.hdr),
    s.channels && (channelNames[s.channels] ?? `${s.channels} channels`),
    s.language,
    s.title,
  ]
    .filter(Boolean)
    .join(', ');
}

function languageName(tag: string): string {
  try {
    return new Intl.DisplayNames('en', { type: 'language' }).of(tag) ?? tag;
  } catch {
    return tag;
  }
}

/** What to call each track, so that they can be told apart. */
export function subtitleNames(tracks: Subtitle[]): string[] {
  const names = tracks.map((track) => {
    const language = track.language && languageName(track.language);
    // Many titles only repeat the rest.
    const title = track.title && !/^(full|forced|sdh|cc|subtitles?|signs( & songs)?)$/i.test(track.title) ? track.title : '';
    const details = [
      language && title && title.toLowerCase() !== language.toLowerCase() && title,
      track.forced && 'only foreign parts',
      track.hearing_impaired && 'for the hard of hearing',
      track.pictures && 'pictures',
    ].filter(Boolean);
    return (language || title || 'Unknown language') + (details.length ? ` (${details.join(', ')})` : '');
  });
  return apart(names);
}

/** Numbers those that would otherwise look the same. */
function apart(names: string[]): string[] {
  return names.map((name, i) => {
    const before = names.slice(0, i).filter((n) => n === name).length;
    return before ? `${name} ${before + 1}` : name;
  });
}

/** What to call each sound track, so that they can be told apart. */
export function soundNames(tracks: Sound[]): string[] {
  return apart(
    tracks.map((track) => {
      const language = track.language && languageName(track.language);
      const title = track.title && track.title.toLowerCase() !== language.toLowerCase() ? track.title : '';
      const channels = track.channels && (channelNames[track.channels] ?? `${track.channels} channels`);
      // Many titles say how many channels there are.
      const details = [language && title, channels && !title.toLowerCase().includes(channels) && channels].filter(Boolean);
      return (language || title || 'Unknown language') + (details.length ? ` (${details.join(', ')})` : '');
    }),
  );
}

const codecNames: Record<string, string> = { h264: 'H.264', ac3: 'Dolby Digital' };

/** What was done to something that couldn't be sent as it is. */
export function describeConversion({ video, audio }: { video?: Track | undefined; audio?: Track | undefined }): string {
  const name = ({ codec }: Track) => codecNames[codec] ?? codec.toUpperCase();
  const said: string[] = [];
  const same: string[] = [];
  if (video?.converted) {
    said.push(`The picture is converted to ${name(video)}, ${video.width}×${video.height}${video.tone_map ? ', and from HDR to normal colours' : ''}.`);
  } else if (video) {
    same.push('picture');
  }
  if (audio?.converted) {
    said.push(`The sound is converted to ${name(audio)}, ${channelNames[audio.channels ?? 0] ?? `${audio.channels} channels`}.`);
  } else if (audio) {
    same.push('sound');
  }
  if (same.length) {
    said.push(`The ${same.join(' and ')} ${same.length > 1 ? 'are' : 'is'} the original${said.length ? '' : ', in another kind of file'}.`);
  }
  return said.join(' ');
}

export function qualityName(quality: Quality): string {
  return quality ? `Up to ${quality}` : 'The best there is';
}
