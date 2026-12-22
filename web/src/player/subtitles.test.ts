import { expect, test } from 'vitest';
import { place } from './subtitles';

test('moves cues to where a film starts', () => {
  const cue = (start: number, end: number) => ({ start, end, text: `${start}` });
  const cues = [cue(1, 2), cue(9, 11), cue(20, 21)];
  expect(place(cues, 0).map(({ start, end }) => [start, end])).toEqual([[1, 2], [9, 11], [20, 21]]);
  // One that has begun is still shown, for what's left of it.
  expect(place(cues, 10).map(({ start, end, cue: { text } }) => [start, end, text])).toEqual([[0, 1, '9'], [10, 11, '20']]);
  expect(place(cues, 21)).toEqual([]);
});
