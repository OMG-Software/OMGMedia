import { useMutation, useQuery } from '@tanstack/react-query';
import { Check, FolderInput, ListPlus, Pencil, Play, RotateCcw, Trash2 } from 'lucide-react';
import { useState } from 'react';
import { Link, useLocation, useNavigate, useParams } from 'react-router';
import { APIError, call, type Item, type Progress } from '../api';
import { castTo } from '../cast/cast';
import { CastButton } from '../cast/CastButton';
import { itemQuery, meQuery, setProgress, useGuest } from '../data';
import { clock, count, describeStream, episodeNumber, fileSize, length, subtitleNames, takenOn } from '../format';
import { AddToPlaylist } from '../manage/AddToPlaylist';
import { DeleteItems, EditItem, RenameItem, useManageable } from '../manage/items';
import { ProgressBar } from '../parts/Entry';
import { NotFound, Problem } from '../parts/Message';
import { Picture } from '../parts/Picture';
import { StarButton } from '../parts/StarButton';
import { useTitle } from '../parts/useTitle';
import { resumePosition } from '../player/player';
import { pageState, useOpen } from '../player/usePlayer';
import { ItemCopy } from './Copies';

export function ItemPage() {
  const id = Number(useParams().id);
  const { queue } = pageState(useLocation());
  // How far its copy has got isn't among the live updates.
  const query = useQuery({ ...itemQuery(id), refetchInterval: (q) => (q.state.data?.prepared?.copy?.making ? 2000 : false) });
  const open = useOpen();
  const guest = useGuest();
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
  const plays = item.progress?.plays ?? 0;
  const facts = [item.series, episodeNumber(item), item.artist, item.album, item.year, item.duration && length(item.duration), item.taken && takenOn(item.taken), plays > 0 && `played ${count(plays, 'time')} in apps`];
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
          {item.kind !== 'photo' && <CastButton text="Play on…" kind={item.kind} start={(id) => castTo(id, item, undefined, queue)} />}
          {item.kind === 'video' && !guest && (
            <button type="button" aria-pressed={watched} disabled={mark.isPending} onClick={() => mark.mutate(!watched)}>
              <Check aria-hidden /> {watched ? 'Watched' : 'Mark as watched'}
            </button>
          )}
          {item.kind === 'audio' && <StarButton path={`/items/${id}`} starred={item.starred ?? false} />}
          {!guest && <Managing item={item} />}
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
        <ItemCopy item={item} />
      </div>
    </article>
  );
}

/** What can be done to it besides playing. */
function Managing({ item }: { item: Item }) {
  const admin = useQuery(meQuery).data?.role === 'admin';
  const { writable } = useManageable([item]);
  const navigate = useNavigate();
  const [doing, setDoing] = useState<'playlist' | 'edit' | 'move' | 'delete'>();
  const close = () => setDoing(undefined);
  return (
    <>
      <button type="button" onClick={() => setDoing('playlist')}>
        <ListPlus aria-hidden /> Add to playlist
      </button>
      {admin && (
        <button type="button" onClick={() => setDoing('edit')}>
          <Pencil aria-hidden /> Edit
        </button>
      )}
      {admin && writable && (
        <>
          <button type="button" onClick={() => setDoing('move')}>
            <FolderInput aria-hidden /> Rename or move
          </button>
          <button type="button" onClick={() => setDoing('delete')}>
            <Trash2 aria-hidden /> Delete
          </button>
        </>
      )}
      {admin && !writable && (
        <p className="card-subtitle wrap">
          This library is read-only, so the file can't be moved or deleted here. That can be changed in <Link to="/settings">Settings</Link>.
        </p>
      )}
      {doing === 'playlist' && <AddToPlaylist add={{ item_ids: [item.id] }} onClose={close} />}
      {doing === 'edit' && <EditItem item={item} onClose={close} />}
      {doing === 'move' && <RenameItem item={item} onClose={close} />}
      {doing === 'delete' && (
        <DeleteItems
          items={[item]}
          onDone={(failed) => {
            if (!failed.length) void navigate(`/library/${item.library_id}`, { replace: true });
          }}
          onClose={close}
        />
      )}
    </>
  );
}
