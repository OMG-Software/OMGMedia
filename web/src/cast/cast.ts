// What's playing on other devices. The server is in charge of that, so it
// carries on when this page is closed, and every browser sees the same.

import { queryOptions } from '@tanstack/react-query';
import { call, type Cast, type CastEnd, type Item, type Quality, type Renderer, type Renderers } from '../api';
import { client } from '../data';
import type { Queue } from '../player/queue';

/** The devices there are. Live updates fill it in. */
export const renderersQuery = queryOptions({
  queryKey: ['renderers'],
  queryFn: (): Renderers => client.getQueryData<Renderers>(['renderers']) ?? { available: false, renderers: [] },
  staleTime: Infinity,
  gcTime: Infinity,
});

/** A device in a list that someone may be about to press. */
export type ListedRenderer = Renderer & { gone?: true };

/**
 * Brings a list up to date without moving anything in it, or someone could press
 * a device just as another takes its place. What has gone keeps its place, and
 * gets it back even if it has another ID since, as some do. What's new comes
 * last.
 */
export function steady(shown: ListedRenderer[], now: Renderer[]): ListedRenderer[] {
  const added = now.filter((r) => !shown.some((old) => old.id === r.id));
  const kept = shown.map((old): ListedRenderer => {
    const again = added.findIndex((r) => r.name === old.name && r.kind === old.kind);
    const same = now.find((r) => r.id === old.id) ?? (again < 0 ? undefined : added.splice(again, 1)[0]);
    if (!same) return old.gone ? old : { ...old, gone: true };
    return !old.gone && old.name === same.name && old.model === same.model && old.sound_only === same.sound_only ? old : same;
  });
  return added.length === 0 && kept.every((r, i) => r === shown[i]) ? shown : [...kept, ...added];
}

/** A cast, and when we were told, by the clock that performance.now() uses. */
export type KnownCast = Cast & { at: number };

/** What's playing on them. Live updates fill it in. */
export const castsQuery = queryOptions({
  queryKey: ['casts'],
  queryFn: (): KnownCast[] => client.getQueryData<KnownCast[]>(['casts']) ?? [],
  staleTime: Infinity,
  gcTime: Infinity,
});

/** Picks the newer, as answers and events can arrive in either order. */
function newer(known: KnownCast | undefined, cast: Cast): KnownCast {
  return known && known.revision > cast.revision ? known : { ...cast, at: performance.now() };
}

export function setCasts(casts: Cast[]) {
  client.setQueryData(castsQuery.queryKey, (known) =>
    casts.map((cast) =>
      newer(
        known?.find((k) => k.id === cast.id),
        cast,
      ),
    ),
  );
}

/** The position at a moment. It moves on by itself. */
export function positionAt(cast: KnownCast, now: number): number {
  if (cast.status !== 'playing') return cast.position;
  const position = cast.position + Math.max(0, now - cast.at) / 1000;
  return cast.duration ? Math.min(position, cast.duration) : position;
}

/** Plays an item on a device. Without a position, it carries on from where the user got to. */
export function castTo(rendererID: string, item: Item, position?: number, queue?: Queue, tracks: { subtitle?: string | undefined; sound?: string | undefined } = {}): Promise<Cast> {
  return call<Cast>('POST', '/cast/sessions', { renderer_id: rendererID, item_id: item.id, position, queue, ...tracks });
}

export type Command =
  | { command: 'play' | 'pause' | 'stop' | 'next' | 'previous' }
  | { command: 'seek'; position: number }
  | { command: 'volume'; volume: number }
  | { command: 'mute'; muted: boolean }
  | { command: 'subtitle'; subtitle: string }
  | { command: 'sound'; sound: string };

/** Sends a command, and returns how things are afterwards. */
export async function command(id: string, what: Command): Promise<Cast> {
  const cast = await call<Cast>('POST', `/cast/sessions/${id}/commands`, what);
  if (what.command !== 'stop') {
    client.setQueryData(castsQuery.queryKey, (all) => all?.map((c) => (c.id === id ? newer(c, cast) : c)));
  }
  return cast;
}

/** Chooses the most to send to a device. The server remembers it, for everyone. */
export function setQuality(rendererID: string, quality: Quality): Promise<void> {
  return call('PATCH', `/renderers/${rendererID}`, { quality });
}

/** Chooses whether subtitles are always drawn onto the picture for a device. */
export function setDrawSubtitles(rendererID: string, draw: boolean): Promise<void> {
  return call('PATCH', `/renderers/${rendererID}`, { draw_subtitles: draw });
}

/** Why something is no longer playing, if that isn't obvious. */
export function explainEnd({ reason, renderer, item }: CastEnd): string {
  switch (reason) {
    case 'taken_over':
      return `Another app is using ${renderer.name} now.`;
    case 'lost':
      return `${renderer.name} can't be reached any more.`;
    case 'idle':
      return `${renderer.name} never played “${item.title}”.`;
    default:
      return '';
  }
}
