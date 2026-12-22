import { useQuery } from '@tanstack/react-query';
import { Trash2, Upload } from 'lucide-react';
import { Link, NavLink, useParams } from 'react-router';
import type { ContainerKind, Library, LibraryKind } from '../api';
import { librariesQuery, meQuery, pageQuery, scansQuery } from '../data';
import { PlayList } from '../manage/PlayList';
import { EntryList, type Layout } from '../parts/EntryList';
import { Message, NotFound, Problem } from '../parts/Message';
import { useTitle } from '../parts/useTitle';
import { uploadTo } from '../upload/address';

interface View {
  name: string; // in the address
  title: string;
  kind?: ContainerKind; // or every item
  layout: Layout;
}

// The first is what the library opens with.
const views: Record<LibraryKind, View[]> = {
  videos: [
    { name: 'all', title: 'All', layout: 'wide' },
    { name: 'series', title: 'Series', kind: 'series', layout: 'wide' },
    { name: 'folders', title: 'Folders', kind: 'folder', layout: 'wide' },
  ],
  music: [
    { name: 'albums', title: 'Albums', kind: 'album', layout: 'square' },
    { name: 'artists', title: 'Artists', kind: 'artist', layout: 'square' },
    { name: 'songs', title: 'Songs', layout: 'rows' },
    { name: 'folders', title: 'Folders', kind: 'folder', layout: 'rows' },
  ],
  photos: [
    { name: 'months', title: 'Months', kind: 'month', layout: 'square' },
    { name: 'all', title: 'All', layout: 'square' },
    { name: 'folders', title: 'Folders', kind: 'folder', layout: 'square' },
  ],
};

export function LibraryPage() {
  const { id, view: name } = useParams();
  const libraries = useQuery(librariesQuery);
  const admin = useQuery(meQuery).data?.role === 'admin';
  const library = libraries.data?.find((l) => l.id === Number(id));
  useTitle(library?.name);
  if (libraries.error && !libraries.data) return <Problem error={libraries.error} retry={() => void libraries.refetch()} />;
  if (!libraries.data) return <p className="loading">Loading…</p>;
  if (!library) return <NotFound />;
  const all = views[library.kind];
  const view = name ? all.find((v) => v.name === name) : all[0];
  if (!view) return <NotFound />;
  return (
    <>
      <div className="heading apart">
        <h1>{library.name}</h1>
        <div className="actions">
          {library.kind !== 'photos' && library.items > 0 && <PlayList path={`/libraries/${library.id}/items`} inOrder={false} />}
          {admin && (
            <Link className="button" to={uploadTo(library.id)}>
              <Upload aria-hidden /> Upload
            </Link>
          )}
          {admin && library.writable && (
            <Link className="button" to="/trash">
              <Trash2 aria-hidden /> Trash
            </Link>
          )}
        </div>
      </div>
      <nav className="tabs" aria-label="Views">
        {all.map((v, i) => (
          <NavLink key={v.name} to={i === 0 ? `/library/${library.id}` : `/library/${library.id}/${v.name}`} end>
            {v.title}
          </NavLink>
        ))}
      </nav>
      <ViewList library={library} view={view} />
    </>
  );
}

function ViewList({ library, view }: { library: Library; view: View }) {
  const base = `/libraries/${library.id}`;
  const scan = useQuery(scansQuery).data?.[library.id];
  const isFolders = view.kind === 'folder';
  // There's one folder at the top, standing for the library. Go straight in.
  const top = useQuery({ ...pageQuery(`${base}/containers?kind=folder`, 0), enabled: isFolders });
  const topEntry = top.data?.entries[0];
  let path = view.kind ? `${base}/containers?kind=${view.kind}` : `${base}/items`;
  if (isFolders && topEntry?.type === 'container') path = `/containers/${topEntry.container.id}/children`;
  if (isFolders && top.isPending) return <p className="loading">Loading…</p>;

  const empty = scan?.scanning ? (
    <Message title="Looking through the folder…">
      <p>Things will appear here as they're found.</p>
    </Message>
  ) : scan?.unavailable ? (
    <Message title="The folder isn't available">
      <p>Its drive may be disconnected. Everything will come back when the drive does.</p>
    </Message>
  ) : (
    <Message title={view.kind === 'series' ? 'No series' : 'Nothing here yet'}>
      {view.kind === 'series' && <p>Episodes are recognised by names such as “Show S01E02”.</p>}
    </Message>
  );
  const posters = view.kind === 'series' && library.online_pictures;
  return <EntryList path={path} layout={posters ? 'tall' : view.layout} libraryID={library.id} empty={empty} />;
}
