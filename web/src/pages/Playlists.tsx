import { useQuery } from '@tanstack/react-query';
import { Plus } from 'lucide-react';
import { useState } from 'react';
import { Link, useNavigate, useParams } from 'react-router';
import { APIError, call, type Playlist } from '../api';
import { castTo } from '../cast/cast';
import { CastButton } from '../cast/CastButton';
import { setNotice } from '../cast/notice';
import { playlistQuery, playlistsQuery, refreshPlaylists, type Entry } from '../data';
import { count } from '../format';
import { PlayList } from '../manage/PlayList';
import { EntryList, type Changes } from '../parts/EntryList';
import { Field } from '../parts/Field';
import { Confirm, FormDialog } from '../parts/FormDialog';
import { Message, NotFound, Problem } from '../parts/Message';
import { Picture } from '../parts/Picture';
import { useTitle } from '../parts/useTitle';
import { firstOf } from '../player/queue';

const about = (p: Playlist) => [count(p.items, 'item'), !p.mine && `by ${p.owner}`, p.mine && p.shared && 'shared'].filter(Boolean).join(' · ');

export function Playlists() {
  useTitle('Playlists');
  const playlists = useQuery(playlistsQuery);
  const [making, setMaking] = useState(false);
  if (playlists.error && !playlists.data) return <Problem error={playlists.error} retry={() => void playlists.refetch()} />;
  if (!playlists.data) return <p className="loading">Loading…</p>;
  return (
    <>
      <div className="heading apart">
        <h1>Playlists</h1>
        <button type="button" onClick={() => setMaking(true)}>
          <Plus aria-hidden /> New playlist
        </button>
      </div>
      {playlists.data.length === 0 && (
        <Message title="No playlists yet">
          <p>Make one here, or choose Select in any list and add things to a new one.</p>
        </Message>
      )}
      <ul className="cards">
        {playlists.data.map((p) => (
          <li key={p.id}>
            <Link to={`/playlist/${p.id}`}>
              <span className="card-picture">
                <Picture of={p} />
              </span>
              <span className="card-title">{p.name}</span>
              <span className="card-subtitle">{about(p)}</span>
            </Link>
          </li>
        ))}
      </ul>
      {making && <MakePlaylist onClose={() => setMaking(false)} />}
    </>
  );
}

function MakePlaylist({ onClose }: { onClose: () => void }) {
  const navigate = useNavigate();
  const [name, setName] = useState('');
  const make = async () => {
    const made = await call<Playlist>('POST', '/playlists', { name });
    void navigate(`/playlist/${made.id}`);
  };
  return (
    <FormDialog title="New playlist" action="Make playlist" run={make} onDone={() => void refreshPlaylists()} onClose={onClose}>
      <Field label="Name" value={name} onChange={(e) => setName(e.target.value)} maxLength={100} autoComplete="off" required />
    </FormDialog>
  );
}

export function PlaylistPage() {
  const id = Number(useParams().id);
  const query = useQuery(playlistQuery(id));
  const navigate = useNavigate();
  const [doing, setDoing] = useState<'edit' | 'delete'>();
  const playlist = query.data;
  useTitle(playlist?.name);
  if (query.error && (!playlist || isGone(query.error))) {
    return isGone(query.error) ? <NotFound /> : <Problem error={query.error} retry={() => void query.refetch()} />;
  }
  if (!playlist) return <p className="loading">Loading…</p>;

  const path = `/playlists/${id}/items`;
  const cast = async (rendererID: string) => {
    const first = await firstOf(path);
    if (!first) throw new Error("There's nothing here to play.");
    return castTo(rendererID, first.item, undefined, first.queue);
  };
  const changes: Changes = {
    move: async (entry, before) => {
      await call('POST', `/playlists/${id}/move`, { entry: placeOf(entry), before: before ? placeOf(before) : 0 });
      await refreshPlaylists();
    },
    remove: (entry) => {
      call('POST', `/playlists/${id}/remove`, { entries: [placeOf(entry)] }).then(
        () => void refreshPlaylists(),
        (error: Error) => setNotice(error.message),
      );
    },
  };
  return (
    <>
      <nav className="crumbs" aria-label="Where this is">
        <Link to="/playlists">Playlists</Link>
      </nav>
      <div className="heading with-picture">
        <Picture of={playlist} size="medium" />
        <div>
          <h1>{playlist.name}</h1>
          <p>{about(playlist)}</p>
          <div className="actions">
            {playlist.items > 0 && (
              <>
                <PlayList path={path} />
                <CastButton text="Play on…" start={cast} />
              </>
            )}
            {playlist.mine && (
              <>
                <button type="button" onClick={() => setDoing('edit')}>
                  Edit
                </button>
                <button type="button" onClick={() => setDoing('delete')}>
                  Delete
                </button>
              </>
            )}
          </div>
        </div>
      </div>
      <EntryList
        path={path}
        layout="rows"
        changes={playlist.mine ? changes : undefined}
        empty={
          <Message title="Nothing in this yet">
            {playlist.mine && <p>Choose Select in any list, then Add to playlist.</p>}
          </Message>
        }
      />
      {doing === 'edit' && <EditPlaylist playlist={playlist} onClose={() => setDoing(undefined)} />}
      {doing === 'delete' && (
        <Confirm
          title={`Delete ${playlist.name}?`}
          action="Delete playlist"
          run={async () => {
            await call('DELETE', `/playlists/${id}`);
            await navigate('/playlists', { replace: true });
          }}
          onDone={() => void refreshPlaylists()}
          onClose={() => setDoing(undefined)}
        >
          <p>What's in it stays in your libraries.</p>
        </Confirm>
      )}
    </>
  );
}

const isGone = (error: Error) => error instanceof APIError && error.status === 404;
const placeOf = (entry: Entry) => (entry.type === 'item' ? entry.place : undefined);

function EditPlaylist({ playlist, onClose }: { playlist: Playlist; onClose: () => void }) {
  const [name, setName] = useState(playlist.name);
  const [shared, setShared] = useState(playlist.shared);
  return (
    <FormDialog title={`Edit ${playlist.name}`} action="Save" run={() => call('PATCH', `/playlists/${playlist.id}`, { name, shared })} onDone={() => void refreshPlaylists()} onClose={onClose}>
      <Field label="Name" value={name} onChange={(e) => setName(e.target.value)} maxLength={100} autoComplete="off" required />
      <label className="check">
        <input type="checkbox" checked={shared} onChange={(e) => setShared(e.target.checked)} aria-describedby="shared-hint" />
        Share it
      </label>
      <small id="shared-hint">Everyone who logs in here can play it, and so can TVs and other devices on the network. Devices only see what's in libraries that are shared with them. Only you can change it.</small>
    </FormDialog>
  );
}
