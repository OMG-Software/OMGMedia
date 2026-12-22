import { expect, test } from 'vitest';
import type { Item } from './api';
import { clock, fileSize, length, subtitle } from './format';

test('clock', () => {
  expect([0, 5, 65, 3725, -1, NaN, Infinity].map(clock)).toEqual(['0:00', '0:05', '1:05', '1:02:05', '0:00', '0:00', '0:00']);
});

test('length', () => {
  expect([2, 90, 3600, 5400, 3599].map(length)).toEqual(['2 s', '2 min', '1 h', '1 h 30 min', '1 h']);
});

test('fileSize', () => {
  expect([999, 1500, 25_000_000, 4_700_000_000].map(fileSize)).toEqual(['999 bytes', '1.5 KB', '25 MB', '4.7 GB']);
});

test('subtitle leaves out what is not known', () => {
  const item: Item = { id: 1, library_id: 1, kind: 'video', title: 'Pilot' };
  expect(subtitle(item)).toBe('');
  expect(subtitle({ ...item, series: 'Show', season: 0, episode: 1, duration: 1500 })).toBe('Show · S0 E1 · 25 min');
});
