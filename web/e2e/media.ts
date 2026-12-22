// Makes small films, songs and photos to play. Unlike the samples in
// testdata, some are long enough to seek in.

import { execFileSync } from 'node:child_process';
import { mkdirSync, utimesSync } from 'node:fs';
import { dirname, join } from 'node:path';

function ffmpeg(root: string, name: string, ...args: string[]) {
  const path = join(root, name);
  mkdirSync(dirname(path), { recursive: true });
  execFileSync('ffmpeg', ['-v', 'error', '-nostdin', '-y', ...args, path]);
  const old = new Date(Date.now() - 3_600_000); // or it might still be being copied
  if (!name.includes('%')) utimesSync(path, old, old);
}

const picture = (seconds: number) => ['-f', 'lavfi', '-i', `testsrc2=size=320x180:rate=12:duration=${seconds}`];
const tone = (seconds: number, pitch = 440) => ['-f', 'lavfi', '-i', `sine=${pitch}:duration=${seconds}`];
const h264 = ['-c:v', 'libx264', '-preset', 'ultrafast', '-pix_fmt', 'yuv420p', '-g', '12', '-c:a', 'aac'];

export function makeVideos(root: string) {
  ffmpeg(root, 'Long Film (2020).mp4', ...picture(90), ...tone(90), ...h264, '-movflags', '+faststart');
  ffmpeg(root, 'Open Film (2021).webm', ...picture(20), ...tone(20), '-c:v', 'libvpx', '-deadline', 'realtime', '-c:a', 'libopus');
  ffmpeg(root, 'Old Film (1999).mpg', ...picture(2), ...tone(2), '-r', '25', '-c:v', 'mpeg2video', '-c:a', 'mp2');
  // Browsers play the picture but not the sound. Its brightness tells the time:
  // it goes up by two every second.
  ffmpeg(
    root,
    'Disc Film (2003).mkv',
    ...['-f', 'lavfi', '-i', "color=black:size=640x480:rate=12:duration=100,geq=lum='20+2*T':cb=128:cr=128"],
    ...tone(100),
    ...h264,
    ...['-g', '60', '-c:a', 'dca', '-strict', '-2', '-ar', '48000', '-ac', '2'],
  );
  for (const episode of [1, 2]) {
    ffmpeg(root, `Harbour/Harbour S01E0${episode}.mp4`, ...picture(3), ...tone(3), ...h264);
  }
}

export function makeMusic(root: string) {
  for (const track of [1, 2, 3]) {
    const tags = { title: `Song ${track}`, artist: 'The Testers', album: 'First Album', track: String(track) };
    ffmpeg(
      root,
      `The Testers/First Album/0${track}.mp3`,
      ...tone(track === 1 ? 3 : 30, 220 * track),
      ...Object.entries(tags).flatMap(([k, v]) => ['-metadata', `${k}=${v}`]),
    );
  }
}

/** A long recording in a format that only Apple's browsers play. */
export function makeRecording(root: string) {
  ffmpeg(root, 'Lecture.m4a', ...tone(700, 330), '-ar', '16000', '-c:a', 'alac', '-metadata', 'title=Lecture');
}

export function makePhotos(root: string, howMany: number) {
  ffmpeg(root, 'Photo %03d.jpg', '-f', 'lavfi', '-i', `testsrc2=size=160x120:rate=1:duration=${howMany}`, '-q:v', '8');
  const old = new Date(Date.now() - 3_600_000);
  for (let i = 1; i <= howMany; i++) utimesSync(join(root, `Photo ${String(i).padStart(3, '0')}.jpg`), old, old);
}
