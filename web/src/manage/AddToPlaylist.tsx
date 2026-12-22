import { useMutation, useQuery } from '@tanstack/react-query';
import { ListMusic } from 'lucide-react';
import { useState } from 'react';
import { call, type Playlist } from '../api';
import { setNotice } from '../cast/notice';
import { playlistsQuery, refreshPlaylists } from '../data';
import { count } from '../format';
import { Dialog } from '../parts/Dialog';

interface Props {
  /** Items, or a container for everything in it. */
  add: { item_ids: number[] } | { container_id: number };
  onDone?: () => void;
  onClose: () => void;
}

/** Chooses one of the user's own playlists, or makes one. */
export function AddToPlaylist({ add, onDone, onClose }: Props) {
  const playlists = useQuery(playlistsQuery);
  const [name, setName] = useState('');
  const own = playlists.data?.filter((p) => p.mine) ?? [];
  const put = useMutation({
    mutationFn: async (to: Playlist | string) => {
      const list = typeof to === 'string' ? await call<Playlist>('POST', '/playlists', { name: to }) : to;
      try {
        return { list, ...(await call<{ added: number }>('POST', `/playlists/${list.id}/items`, add)) };
      } catch (error) {
        // An empty one that nobody asked for would only be in the way.
        if (typeof to === 'string') await call('DELETE', `/playlists/${list.id}`).catch(() => undefined);
        throw error;
      }
    },
    onSuccess: ({ list, added }) => {
      void refreshPlaylists();
      setNotice(`Added ${count(added, 'item')} to ${list.name}.`);
      onDone?.();
      onClose();
    },
  });
  return (
    <Dialog title="Add to a playlist" onClose={onClose}>
      <form
        onSubmit={(e) => {
          e.preventDefault();
          put.mutate(name);
        }}
      >
        {own.length > 0 && (
          <ul className="folders small" aria-label="Your playlists">
            {own.map((p) => (
              <li key={p.id}>
                <button type="button" disabled={put.isPending} onClick={() => put.mutate(p)}>
                  <ListMusic aria-hidden /> {p.name}
                </button>
              </li>
            ))}
          </ul>
        )}
        <div className="field">
          <label htmlFor="new-playlist">New playlist</label>
          <span className="with-button">
            <input id="new-playlist" value={name} onChange={(e) => setName(e.target.value)} placeholder="Its name" maxLength={100} autoComplete="off" required />
            <button type="submit" disabled={put.isPending}>
              Make and add
            </button>
          </span>
        </div>
        {(put.error ?? playlists.error) && <p role="alert">{(put.error ?? playlists.error)?.message}</p>}
        <div className="actions">
          <button type="button" onClick={onClose}>
            Cancel
          </button>
        </div>
      </form>
    </Dialog>
  );
}
