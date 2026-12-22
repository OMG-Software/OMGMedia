import { expect, test } from 'vitest';
import type { CastEnd } from '../api';
import { client } from '../data';
import { castsQuery, explainEnd, positionAt, setCasts, steady, type KnownCast } from './cast';

const cast: KnownCast = {
  id: 'x',
  user: 'jo',
  renderer: { id: 'tv', name: 'TV', kind: 'dlna' },
  item: { id: 1, library_id: 1, kind: 'video', title: 'Film' },
  previous: false,
  next: false,
  status: 'playing',
  sound: null, subtitle: null, draw_subtitles: false, quality: '',
  method: 'direct',
  reasons: [],
  position: 10,
  duration: 60,
  volume: 20,
  muted: false,
  revision: 5,
  at: 1000,
};

test('devices keep their place in the list', () => {
  const device = (id: string) => ({ id, name: id, kind: 'dlna' as const });
  const [a, b, c] = [device('a'), device('b'), device('c')];
  const both = steady([], [b, c]);
  expect(both).toEqual([b, c]);
  expect(steady(both, [{ ...b }, { ...c }])).toBe(both); // or the page would never come to rest
  expect(steady(both, [a, b, c])).toEqual([b, c, a]);
  const less = steady(both, [c]);
  expect(less).toEqual([{ ...b, gone: true }, c]);
  expect(steady(less, [c])).toBe(less);
  expect(steady(less, [b, c])).toEqual([b, c]);
  expect(steady(less, [c, { ...b, id: 'new' }, a])).toEqual([{ ...b, id: 'new' }, c, a]);
  expect(steady(both, [{ ...b, name: 'B' }, c])).toEqual([{ ...b, name: 'B' }, c]);
});

test('the position moves on only while playing', () => {
  expect(positionAt(cast, 6000)).toBe(15);
  expect(positionAt(cast, 500)).toBe(10);
  expect(positionAt(cast, 1e6)).toBe(60);
  expect(positionAt({ ...cast, duration: 0 }, 1e6)).toBe(1009);
  expect(positionAt({ ...cast, status: 'paused' }, 6000)).toBe(10);
});

test('an older answer never replaces a newer one', () => {
  const known = () => client.getQueryData(castsQuery.queryKey)?.map((c) => [c.id, c.status]);
  setCasts([{ ...cast, status: 'paused' }]);
  setCasts([{ ...cast, revision: 4 }, { ...cast, id: 'y' }]);
  expect(known()).toEqual([['x', 'paused'], ['y', 'playing']]);
  setCasts([{ ...cast, revision: 6 }]);
  expect(known()).toEqual([['x', 'playing']]);
  setCasts([]);
  expect(known()).toEqual([]);
});

test('says why it ended only if that is news', () => {
  const end = (reason: CastEnd['reason']) => explainEnd({ ...cast, reason });
  expect(end('taken_over')).toContain('Another app');
  expect(end('lost')).toContain('TV');
  expect(end('stopped')).toBe('');
  expect(end('finished')).toBe('');
});
