import { useQuery } from '@tanstack/react-query';
import { ChevronRight, Image, ListPlus, Play, Upload } from 'lucide-react';
import { useState } from 'react';
import { Link, useParams } from 'react-router';
import { APIError } from '../api';
import { containerQuery, librariesQuery, meQuery, pageQuery, useGuest } from '../data';
import { count } from '../format';
import { AddToPlaylist } from '../manage/AddToPlaylist';
import { ContainerPicture, useOnlinePicture } from '../manage/OnlinePicture';
import { PlayList } from '../manage/PlayList';
import { EntryList, type Layout } from '../parts/EntryList';
import { Message, NotFound, Problem } from '../parts/Message';
import { Picture } from '../parts/Picture';
import { StarButton } from '../parts/StarButton';
import { useTitle } from '../parts/useTitle';
import { useOpen } from '../player/usePlayer';
import { uploadTo } from '../upload/address';

export function ContainerPage() {
  const id = Number(useParams().id);
  const container = useQuery(containerQuery(id));
  const library = useQuery(librariesQuery).data?.find((l) => l.id === container.data?.library_id);
  const path = `/containers/${id}/children`;
  const first = useQuery(pageQuery(path, 0)).data;
  const open = useOpen();
  const guest = useGuest();
  const admin = useQuery(meQuery).data?.role === 'admin';
  const [adding, setAdding] = useState(false);
  const changeable = useOnlinePicture(container.data);
  const [picturing, setPicturing] = useState(false);
  useTitle(container.data?.title);
  if (container.error && !container.data) {
    const gone = container.error instanceof APIError && container.error.status === 404;
    return gone ? <NotFound /> : <Problem error={container.error} retry={() => void container.refetch()} />;
  }
  if (!container.data) return <p className="loading">Loading…</p>;

  const { kind, title, ancestors } = container.data;
  const isAlbum = kind === 'album';
  // The top folder is the library, so it isn't part of the path.
  const folder = [...ancestors.filter((a) => a.parent_id).map((a) => a.title), title].join('/');
  const pictured = isAlbum || (kind === 'series' && library?.online_pictures);
  const layout: Layout = isAlbum || (kind === 'folder' && library?.kind === 'music') ? 'rows' : library?.kind === 'videos' ? 'wide' : 'square';
  const index = first?.entries.findIndex((e) => e.type === 'item' && e.item.kind === 'audio') ?? -1;
  const start = first?.entries[index];
  return (
    <>
      <nav className="crumbs" aria-label="Where this is">
        {library && <Link to={kind === 'folder' ? `/library/${library.id}/folders` : `/library/${library.id}`}>{library.name}</Link>}
        {ancestors
          .filter((a) => a.kind !== 'folder' || a.parent_id) // the top folder is the library
          .map((a) => (
            <span key={a.id}>
              <ChevronRight aria-hidden />
              <Link to={`/container/${a.id}`}>{a.title}</Link>
            </span>
          ))}
      </nav>
      <div className={pictured ? 'heading with-picture' : 'heading'}>
        {pictured && <Picture of={container.data} size="medium" />}
        <div>
          <h1>{title}</h1>
          {isAlbum && first && (
            <p>
              {container.data.parent_title} · {count(first.total, 'song')}
            </p>
          )}
          <div className="actions">
            {start?.type === 'item' && (
              <button type="button" className="primary" onClick={() => open(start.item, { path, index })}>
                <Play aria-hidden /> Play
              </button>
            )}
            {library && library.kind !== 'photos' && <PlayList path={path} inOrder={false} />}
            {!guest && (
              <button type="button" onClick={() => setAdding(true)}>
                <ListPlus aria-hidden /> Add to playlist
              </button>
            )}
            {changeable && (
              <button type="button" onClick={() => setPicturing(true)}>
                <Image aria-hidden /> Picture
              </button>
            )}
            {admin && library && kind === 'folder' && (
              <Link className="button" to={uploadTo(library.id, folder)}>
                <Upload aria-hidden /> Upload
              </Link>
            )}
            {library?.kind === 'music' && kind !== 'folder' && <StarButton path={`/containers/${id}`} starred={container.data.starred} />}
          </div>
        </div>
      </div>
      {adding && <AddToPlaylist add={{ container_id: id }} onClose={() => setAdding(false)} />}
      {picturing && <ContainerPicture of={container.data} onClose={() => setPicturing(false)} />}
      <EntryList path={path} layout={layout} numbered={isAlbum} libraryID={container.data.library_id} empty={<Message title="Nothing here now" />} />
    </>
  );
}
