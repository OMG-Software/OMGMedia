import { expect, test } from 'vitest';
import { detect, type Browser } from './capabilities';

/** A browser that supports types matching a pattern, up to a height. */
function fake(pattern: RegExp, { height = 2160, hdr = false, pieces = /^$/ } = {}): Browser {
  return {
    canPlayPieces: (type) => pieces.test(type),
    canPlayType: () => '',
    decodingInfo: async ({ video, audio }) => {
      if (video?.transferFunction && !hdr) return { supported: false };
      return { supported: pattern.test((video ?? audio)?.contentType ?? '') && (video?.height ?? 0) <= height };
    },
  };
}

test('reports codecs by container', async () => {
  const caps = await detect(fake(/^(video|audio)\/mp4.*(avc1.64|mp4a)|^audio\/mpeg$/));
  expect(caps.containers).toEqual([
    { name: 'mp4', video: ['h264'], audio: ['aac'] },
    { name: 'mp3', video: [], audio: ['mp3'] },
  ]);
  expect(caps.video).toEqual({ h264: { bit_depth: 8 } });
  expect(caps.hdr).toEqual([]);
});

test('reports limits and HDR', async () => {
  expect((await detect(fake(/hvc1/, { height: 1080 }))).video).toEqual({ hevc: { width: 1920, height: 1080 } });
  const caps = await detect(fake(/vp09/, { hdr: true }));
  expect(caps.video).toEqual({ vp9: {} });
  expect(caps.hdr).toEqual(['hdr10', 'hlg']);
});

test('falls back when a browser cannot answer in detail', async () => {
  const canPlayType = (type: string) => (/^video\/mp4; codecs="avc1.64/.test(type) ? 'probably' : '');
  const refuses = () => Promise.reject(new TypeError('what?'));
  for (const browser of [{ canPlayType }, { canPlayType, decodingInfo: refuses }]) {
    expect((await detect(browser)).containers).toEqual([{ name: 'mp4', video: ['h264'], audio: [] }]);
  }
});

test('reports what a script can put together, or the browser itself', async () => {
  const caps = await detect(fake(/^video\/mp4.*avc1.64/, { pieces: /^video\/mp4.*(avc1|hvc1.1)|^audio\/mp4.*mp4a/ }));
  expect(caps.containers).toContainEqual({ name: 'hls', video: ['h264', 'hevc'], audio: ['aac'] });
  const apple = await detect({ canPlayType: (type) => (/mpegurl.*(avc1|mp4a)/.test(type) ? 'maybe' : '') });
  expect(apple.containers).toEqual([{ name: 'hls', video: ['h264'], audio: ['aac'] }]);
});
