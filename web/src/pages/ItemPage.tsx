import { useMutation, useQuery } from '@tanstack/react-query';
import { Check, Play, RotateCcw } from 'lucide-react';
import { useLocation, useParams } from 'react-router';
import { APIError, call, type Progress } from '../api';
import { castTo } from '../cast/cast';
import { CastButton } from '../cast/CastButton';
import { itemQuery, setProgress } from '../data';
import { clock, describeStream, episodeNumber, fileSize, length, subtitleNames, takenOn } from '../format';
import { ProgressBar } from '../parts/Entry';
import { NotFound, Problem } from '../parts/Message';
import { Picture } from '../parts/Picture';
import { useTitle } from '../parts/useTitle';
import { resumePosition } from '../player/player';
import { pageState, useOpen } from '../player/usePlayer';

export function ItemPage() {
  const id = Number(useParams().id);
  const { queue } = pageState(useLocation());
  const query = useQuery(itemQuery(id));
  const open = useOpen();
  const mark = useMutation({
    mutationFn: (completed: boolean) => call<Progress>('PUT', `/items/${id}/progress`, { completed }),
    onSuccess: (progress) => setProgress(id, progress),
  });
  useTitle(query.data?.title);
  if (query.error && !query.data) {
    const gone = query.error instanceof APIError && query.error.status === 404;
    return gone ? <NotFound /> : <Problem error={query.error} retry={() => void query.refetch()} />;
  }
  const item = query.data;
  if (!item) return <p className="loading">Loading…</p>;

  const resume = resumePosition(item);
  const watched = item.progress?.completed ?? false;
  const facts = [item.series, episodeNumber(item), item.artist, item.album, item.year, item.duration && length(item.duration), item.taken && takenOn(item.taken)];
  const streams = item.file.streams.filter((s) => !s.cover);
  return (
    <article className="item">
      <div className="card-picture">
        <Picture of={item} size="medium" />
        <ProgressBar progress={item.progress} duration={item.duration} />
      </div>
      <div>
        <h1>{item.title}</h1>
        <p>{facts.filter(Boolean).join(' · ')}</p>
        <div className="actions">
          <button type="button" className="primary" onClick={() => open(item, queue)}>
            <Play aria-hidden /> {resume ? `Resume from ${clock(resume)}` : 'Play'}
          </button>
          {resume > 0 && (
            <button type="button" onClick={() => open(item, queue, 0)}>
              <RotateCcw aria-hidden /> Start again
            </button>
          )}
          {item.kind !== 'photo' && <CastButton text="Play on…" start={(id) => castTo(id, item, undefined, queue)} />}
          {item.kind === 'video' && (
            <button type="button" aria-pressed={watched} disabled={mark.isPending} onClick={() => mark.mutate(!watched)}>
              <Check aria-hidden /> {watched ? 'Watched' : 'Mark as watched'}
            </button>
          )}
        </div>
        {mark.error && <p role="alert">{mark.error.message}</p>}
        <h2>File</h2>
        <dl>
          <dt>Format</dt>
          <dd>
            {item.file.container.toUpperCase()}, {fileSize(item.file.size)}
          </dd>
          {(['video', 'audio'] as const).map((type) => {
            const some = streams.filter((s) => s.type === type);
            if (!some.length || item.kind === 'photo') return null;
            return (
              <div key={type}>
                <dt>{{ video: 'Video', audio: 'Sound' }[type]}</dt>
                {some.map((s) => (
                  <dd key={s.index}>{describeStream(s)}</dd>
                ))}
              </div>
            );
          })}
          {item.subtitles.length > 0 && (
            <div>
              <dt>Subtitles</dt>
              {subtitleNames(item.subtitles).map((name, i) => (
                <dd key={item.subtitles[i]?.id}>
                  {name}
                  {item.subtitles[i]?.file && ', in a separate file'}
                </dd>
              ))}
            </div>
          )}
          {item.file.path && (
            <>
              <dt>Path</dt>
              <dd className="path">{item.file.path}</dd>
            </>
          )}
        </dl>
      </div>
    </article>
  );
}
