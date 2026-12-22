import { expect, test } from 'vitest';
import type { Item } from './api';
import type { Subtitle } from './api';
import { clock, describeConversion, fileSize, length, soundNames, subtitle, subtitleNames } from './format';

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

test('describeConversion says what changed', () => {
  const picture = { codec: 'h264', converted: true, width: 1280, height: 720, tone_map: true };
  const sound = { codec: 'aac', converted: true, channels: 2 };
  expect(describeConversion({ video: picture, audio: { ...sound, converted: false } })).toBe(
    'The picture is converted to H.264, 1280×720, and from HDR to normal colours. The sound is the original.',
  );
  expect(describeConversion({ video: { codec: 'h264', converted: false }, audio: sound })).toBe(
    'The sound is converted to AAC, stereo. The picture is the original.',
  );
  expect(describeConversion({ video: { codec: 'hevc', converted: false }, audio: { codec: 'aac', converted: false } })).toBe(
    'The picture and sound are the original, in another kind of file.',
  );
  expect(describeConversion({ audio: { codec: 'flac', converted: false } })).toBe('The sound is the original, in another kind of file.');
});

test('soundNames tells tracks apart', () => {
  const track = { id: '', codec: 'aac', language: '' };
  expect(
    soundNames([
      { ...track, language: 'en', channels: 6 },
      { ...track, language: 'en', channels: 2, title: 'Commentary' },
      { ...track, language: 'de', channels: 6, title: 'Deutsch' },
      { ...track, language: 'fr', channels: 6, title: 'VFF Surround 5.1' },
      { ...track, title: 'Isolated score' },
      track,
      track,
    ]),
  ).toEqual(['English (5.1)', 'English (Commentary, stereo)', 'German (Deutsch, 5.1)', 'French (VFF Surround 5.1)', 'Isolated score', 'Unknown language', 'Unknown language 2']);
});

test('subtitleNames tells tracks apart', () => {
  const track = (more: Partial<Subtitle>): Subtitle => ({ id: 'x', language: '', forced: false, hearing_impaired: false, pictures: false, styled: false, file: false, ...more });
  expect(
    subtitleNames([
      track({ language: 'en', title: 'English' }),
      track({ language: 'en', hearing_impaired: true, title: 'SDH' }),
      track({ language: 'pt-BR', forced: true }),
      track({ language: 'en', title: 'Commentary', pictures: true }),
      track({}),
      track({ title: 'Mystery' }),
      track({ language: 'en' }),
      track({ language: 'not a tag' }),
    ]),
  ).toEqual([
    'English',
    'English (for the hard of hearing)',
    'Brazilian Portuguese (only foreign parts)',
    'English (Commentary, pictures)',
    'Unknown language',
    'Mystery',
    'English 2',
    'not a tag',
  ]);
});
