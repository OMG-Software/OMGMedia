// Makes small films, songs and photos to play. Unlike the samples in
// testdata, some are long enough to seek in.

import { execFileSync } from 'node:child_process';
import { mkdirSync, utimesSync, writeFileSync } from 'node:fs';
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

/** Writes subtitles that say what time it is, every five seconds. */
function subtitles(root: string, name: string, seconds: number, say: string, charset: BufferEncoding = 'utf8') {
  const time = (s: number) => `00:0${Math.floor(s / 60)}:${String(s % 60).padStart(2, '0')},000`;
  let text = '';
  for (let s = 0; s < seconds; s += 5) text += `${s / 5 + 1}\n${time(s)} --> ${time(s + 5)}\n${say} ${s}\n\n`;
  writeFileSync(join(root, name), Buffer.from(text, charset));
}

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
  subtitles(root, 'Long Film (2020).en.srt', 90, 'The <i>time</i> is');
  subtitles(root, 'Long Film (2020).de.srt', 90, 'Es ist spät, schöne Grüße:', 'latin1');
  subtitles(root, 'Disc Film (2003).en.srt', 100, 'The time is');
  for (const episode of [1, 2]) {
    ffmpeg(root, `Harbour/Harbour S01E0${episode}.mp4`, ...picture(3), ...tone(3), ...h264);
  }
}

/** A film with two sound tracks, whose picture browsers and TVs play as it is. */
export function makeVoices(root: string) {
  ffmpeg(
    root,
    'Two Voices (2022).mp4',
    ...picture(80),
    ...tone(80),
    ...tone(80, 880),
    ...['-map', '0', '-map', '1', '-map', '2', ...h264, '-movflags', '+faststart'],
    ...['-metadata:s:a:0', 'language=eng', '-metadata:s:a:1', 'language=ger', '-disposition:a:0', 'default', '-disposition:a:1', '0'],
  );
  subtitles(root, 'Two Voices (2022).en.srt', 80, 'The time is');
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
