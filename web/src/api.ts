// The server's JSON API: how to call it, and what it sends.

export type MediaKind = 'video' | 'audio' | 'photo';
export type LibraryKind = 'videos' | 'music' | 'photos';
export type ContainerKind = 'folder' | 'artist' | 'album' | 'series' | 'season' | 'year' | 'month';
/** A guest is someone who hasn't logged in, and only sees public libraries. */
export type Role = 'admin' | 'viewer' | 'guest';

export interface User {
  id: number;
  name: string;
  role: Role;
}

export interface Library {
  id: number;
  name: string;
  kind: LibraryKind;
  dlna_visible: boolean;
  writable: boolean; // whether admins can change its files
  items: number;
  prepare: Prepare;
  public: boolean; // whether guests may see it
  online_pictures: boolean; // whether it gets pictures from the internet
  // Only admins are sent these.
  root?: string;
  missing?: number;
  unreadable?: number;
}

/** Which films get a copy by themselves: none, those that had to be converted, or all that need it. */
export type Prepare = 'off' | 'played' | 'all';

/** How it's going with pictures from the internet, which only admins are told. */
export interface Online {
  key: boolean; // whether there's one for TMDB, which is never sent
  problems: string[];
  libraries: { id: number; found: number; none: number; refused: number; failed: number; waiting: number; need_key: number }[];
}

/** What came of looking for a picture of one thing. */
export interface OnlineState {
  state: '' | 'waiting' | 'found' | 'none' | 'unsure' | 'refused' | 'failed'; // empty if it wasn't looked for
  kind: '' | 'album' | 'series' | 'film';
  picture: boolean; // whether there's one now
  error: string;
  need_key: boolean;
}

export interface Container {
  id: number;
  library_id: number;
  parent_id?: number;
  kind: ContainerKind;
  title: string;
  parent_title?: string;
}

export interface ContainerDetails extends Container {
  ancestors: Container[]; // outermost first
  starred: boolean;
}

export interface Progress {
  position: number; // seconds
  completed: boolean;
  plays?: number; // in music apps
}

export interface Item {
  id: number;
  library_id: number;
  kind: MediaKind;
  title: string;
  artist?: string;
  album_artist?: string;
  album?: string;
  disc?: number;
  track?: number;
  series?: string;
  season?: number;
  episode?: number;
  year?: number;
  taken?: string; // local time at the camera
  duration?: number; // seconds
  progress?: Progress;
  starred?: boolean;
}

export interface Stream {
  index: number;
  type: 'video' | 'audio' | 'subtitle';
  codec: string;
  language?: string;
  title?: string;
  width?: number;
  height?: number;
  bit_depth?: number;
  hdr?: string;
  channels?: number;
  cover?: boolean;
}

export interface ItemDetails extends Item {
  file: { container: string; size: number; path?: string; streams: Stream[] };
  sounds: Sound[];
  subtitles: Subtitle[];
  prepared?: { needed: boolean; copy: Copy | null }; // of films, for admins
}

export type CopyState = 'waiting' | 'ready' | 'failed' | 'deleted';

/** A copy that's being made. */
export interface CopyMaking {
  item_id: number;
  title: string;
  step: 'converting' | 'paused' | 'finishing' | 'no_room';
  reached: number; // the place in the film, in seconds
  duration: number; // of the film
  speed: number; // times as fast as playing, or 0 if it isn't known yet
}

/** What's known about the copy of a film. It's only there if it's ready. */
export interface Copy {
  state: CopyState;
  error?: string; // why it failed
  note?: string; // why it can't be made for now
  size?: number;
  made?: string;
  played?: string; // last
  making?: CopyMaking;
}

export interface CopyEntry extends Copy {
  item_id?: number; // left out if the film has been forgotten
  library_id?: number;
  title: string;
}

/** How things are with the copies. Sizes are in bytes. */
export interface Copies {
  on: boolean; // whether any are made
  folder: string;
  problem: string; // why the folder can't be used, or ''
  limit: number;
  used: number;
  free: number | null; // on the drive, for copies; null if that isn't known
  ready: number;
  waiting: number;
  failed: number;
  making: CopyMaking | null;
}

/** A sound track of a film. */
export interface Sound {
  id: string; // unique within the item
  language: string; // a tag such as pt-BR, or '' if it isn't known
  title?: string;
  codec: string;
  channels?: number;
}

export interface HeardSound {
  id: string;
  reason?: string; // why it isn't the one that was chosen
}

/** A track of subtitles, in a film or in a file beside it. */
export interface Subtitle {
  id: string; // unique within the item
  language: string; // a tag such as pt-BR, or '' if it isn't known
  title?: string;
  forced: boolean; // only what isn't in the film's own language
  hearing_impaired: boolean;
  pictures: boolean; // rather than text
  styled: boolean; // it loses its look unless it's drawn onto the picture
  file: boolean; // beside the film
}

/** Whether the player shows a track, or it's made part of the picture, or neither. */
export type SubtitleMethod = 'text' | 'draw' | 'hidden';

export interface SubtitleOption extends Subtitle {
  method: SubtitleMethod; // unless someone wants it drawn
  reason?: string;
  drawable: boolean;
}

export interface ShownSubtitle {
  id: string;
  method: SubtitleMethod;
  reason?: string;
  unsure?: boolean; // the device doesn't say whether it shows text
}

export interface Cue {
  start: number; // seconds, in the film
  end: number;
  text: string; // as WebVTT has it
  top?: boolean;
}

export interface Cues {
  complete: boolean; // if not, there'll be more
  cues: Cue[];
}

export interface List {
  containers: Container[];
  items: Item[];
  total: number;
  entries?: number[]; // in a playlist, the ID of each item's place
}

export interface Playlist {
  id: number;
  name: string;
  owner: string;
  mine: boolean; // only its owner can change it
  shared: boolean; // with everyone here, and with devices
  items: number;
}

/** A password for a music app. */
export interface App {
  id: number;
  name: string;
  created: number; // Unix seconds, as are all times here
  used?: number; // to within an hour
  used_by?: string; // what the app calls itself
  works: boolean; // it doesn't once the server has lost its key
}

export interface Apps {
  apps: App[];
  addresses: string[]; // the server's own on the network
}

/** Something about an item that can be changed. */
export interface EditableField {
  name: string;
  value: string;
  found: string; // in the file
  edited: boolean;
}

export interface Edits {
  fields: EditableField[];
  picture: boolean; // whether someone chose one
}

/** What came of doing something to many things. */
export interface BulkResult<ID = number> {
  done: number;
  failed: { id: ID; title: string; message: string }[];
}

export interface Trashed {
  id: string;
  library_id: number;
  kind: MediaKind;
  title: string;
  path: string; // where it was
  size: number;
  others: number; // files that went with it
  user: string;
  deleted_at: string;
}

/** A file that's being sent to the server. */
export interface Upload {
  id: string;
  library_id: number;
  folder: string;
  name: string;
  size: number;
  received: number;
  modified: number; // milliseconds since 1970
  user: string;
}

/** 'prepared' is a copy that was made beforehand. */
export type Method = 'direct' | 'prepared' | 'remux' | 'transcode' | 'none';

/** What's done to the picture or the sound. */
export interface Track {
  codec: string;
  converted: boolean;
  width?: number;
  height?: number;
  tone_map?: boolean; // from HDR to normal
  channels?: number;
}

export interface Decision {
  method: Method;
  url?: string;
  mime_type?: string;
  reasons: string[]; // why it isn't sent as it is
  position: number; // where the user got to
  offset: number; // where in the item what's at the URL starts
  video?: Track; // if it's converted
  audio?: Track;
  sound: HeardSound | null; // null without any
  sounds: Sound[]; // all there are
  subtitle: ShownSubtitle | null;
  subtitles: SubtitleOption[]; // all there are
}

/** Remembers the subtitles that someone chose, for what they play next. */
export function rememberSubtitles(track: Subtitle | undefined): Promise<void> {
  // Those that are forced are shown to everyone who doesn't want more.
  const language = !track ? 'off' : track.forced ? '' : track.language || 'und';
  return call('PUT', '/me/subtitles', { language, hearing_impaired: track?.hearing_impaired ?? false });
}

/** Remembers the language of the sound that someone chose, for what they play next. */
export function rememberSound(track: Sound | undefined): Promise<void> {
  return call('PUT', '/me/sound', { language: track?.language ?? '' });
}

/** Something that the server is converting. */
export interface Transcode {
  id: string;
  item_id: number;
  title: string;
  for: string[]; // users and devices
  method: Method;
  reasons: string[];
  container: string;
  video?: Track;
  audio?: Track;
  encoder?: string; // for the picture
  state: 'starting' | 'converting' | 'waiting' | 'finished';
  start: number; // seconds
  reached: number; // the place in the film
  duration: number; // of the film
  speed: number; // times as fast as playing, or 0 if it isn't known yet
}

export interface Transcodes {
  limit: number; // how many at once, or 0 if it's turned off
  hardware: string[]; // what can convert pictures, best first
  checked: boolean; // whether that's known yet
  jobs: Transcode[];
}

/** The most to send. An empty name has no limit. */
export const qualities = ['', '1080p', '720p', '480p', '360p'] as const;
export type Quality = (typeof qualities)[number];

export interface Scan {
  library_id: number;
  scanning: boolean;
  last_scan?: string;
  failed: boolean;
  unavailable: boolean;
}

/** A device that things can be played on, such as a TV. */
export interface Renderer {
  id: string;
  name: string;
  model?: string;
  kind: 'dlna' | 'cast' | 'fcast';
  sound_only?: boolean; // it's a speaker, so not for films
}

export interface Renderers {
  available: boolean; // false if it's turned off
  renderers: Renderer[];
}

/** Something playing on a device. */
export interface Cast {
  id: string;
  user: string; // who started it
  renderer: Renderer;
  item: Item;
  queue?: { path: string; index: number };
  previous: boolean; // whether there is one
  next: boolean;
  status: 'loading' | 'playing' | 'paused' | 'stopped';
  position: number; // seconds, when it was sent
  duration: number; // or 0 if it isn't known
  volume: number | null; // percent, or null if it can't be changed
  muted: boolean;
  problem?: string;
  quality: Quality; // the most to send to the device
  method: Method;
  reasons: string[]; // why it isn't sent as it is
  sound: HeardSound | null;
  subtitle: ShownSubtitle | null;
  draw_subtitles: boolean; // always, for this device
  revision: number; // goes up with every change
}

export interface CastEnd extends Cast {
  reason: 'stopped' | 'finished' | 'taken_over' | 'lost' | 'replaced' | 'idle' | 'shutdown';
}

/** A device that has been here, as admins see it. */
export interface Device {
  id: string;
  name: string; // what to call it
  says_name: string; // what it calls itself, or ''
  label: string; // what an admin calls it, or ''
  maker?: string;
  model?: string;
  address: string;
  agent?: string; // how its software introduces itself
  renderer: boolean; // things can be played on it from here
  here: boolean; // and it's there now
  seen: string | null;
  profile: string; // the one that an admin chose, or '' to find one
  using: string; // the one that it gets
  blocked: boolean;
  quality: Quality;
  draw_subtitles: boolean;
}

export type DeviceChange = Partial<Pick<Device, 'label' | 'profile' | 'blocked' | 'quality' | 'draw_subtitles'>>;

/** What a device and the server said to each other. */
export interface Recording {
  device: string; // its ID
  started: string;
  ends: string; // at the latest, while it's running
  running: boolean;
  full: boolean; // which ended it
  exchanges: number;
}

export interface Devices {
  available: boolean; // false if DLNA is turned off, and all other ways to play on a device with it
  devices: Device[];
  recording: Recording | null;
}

/** How to treat a kind of device. */
export interface Profile {
  id: string;
  name: string;
  own: boolean; // from the data directory
  tested: boolean; // with the device itself
  evidence?: string;
}

export interface Profiles {
  profiles: Profile[];
  problems: { file: string; error: string }[]; // files that can't be used
  folder: string; // where to put more
}

export interface Folders {
  path: string;
  parent?: string;
  folders: { name: string; path: string }[];
}

/** A request that failed. The message can be shown to people. */
export class APIError extends Error {
  constructor(
    readonly status: number, // 0 if there was no answer
    readonly code: string,
    message: string,
  ) {
    super(message);
  }
}

export function loggedOut(error: unknown): boolean {
  return error instanceof APIError && error.code === 'not_logged_in';
}

export async function call<T = void>(
  method: 'GET' | 'POST' | 'PUT' | 'PATCH' | 'DELETE',
  path: string,
  body?: unknown,
  options: { signal?: AbortSignal; keepalive?: boolean } = {},
): Promise<T> {
  let response: Response;
  try {
    response = await fetch('/api/v1' + path, {
      ...options,
      method,
      headers: body === undefined ? {} : { 'Content-Type': 'application/json' },
      body: body === undefined ? null : JSON.stringify(body),
    });
  } catch (error) {
    if (options.signal?.aborted) throw error;
    throw new APIError(0, 'offline', "The server can't be reached. Check that it's running.");
  }
  return answer<T>(response);
}

/** Sends a picture as it is. */
export async function sendPicture(path: string, file: File): Promise<void> {
  let response: Response;
  try {
    // Some systems don't know what kind of file it is, but the server finds out.
    response = await fetch('/api/v1' + path, { method: 'PUT', headers: { 'Content-Type': file.type || 'image/unknown' }, body: file });
  } catch {
    throw new APIError(0, 'offline', "The picture couldn't be sent.");
  }
  return answer(response);
}

async function answer<T>(response: Response): Promise<T> {
  const isJSON = response.headers.get('Content-Type')?.startsWith('application/json');
  const data: unknown = isJSON ? await response.json() : undefined;
  if (!response.ok) {
    const { code, message } = (data as { error?: { code: string; message: string } } | undefined)?.error ?? {
      code: 'unknown',
      message: `The server answered with an error (${response.status}).`,
    };
    throw new APIError(response.status, code, message);
  }
  return data as T;
}
