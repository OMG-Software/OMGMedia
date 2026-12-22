import { useQuery } from '@tanstack/react-query';
import { Clapperboard, Image, Music } from 'lucide-react';
import { Link } from 'react-router';
import type { LibraryKind } from '../api';
import { librariesQuery, meQuery, scansQuery } from '../data';
import { count } from '../format';
import { AddLibrary } from '../parts/AddLibrary';
import { Message, Problem } from '../parts/Message';
import { useTitle } from '../parts/useTitle';

const icons = { videos: Clapperboard, music: Music, photos: Image };
const nouns: Record<LibraryKind, string> = { videos: 'video', music: 'song', photos: 'photo' };

export function Home() {
  useTitle(undefined);
  const me = useQuery(meQuery).data;
  const scans = useQuery(scansQuery).data ?? {};
  const scanning = Object.values(scans).some((s) => s.scanning);
  const libraries = useQuery({ ...librariesQuery, refetchInterval: scanning ? 3000 : false });

  if (libraries.error && !libraries.data) return <Problem error={libraries.error} retry={() => void libraries.refetch()} />;
  if (!libraries.data) return <p className="loading">Loading…</p>;
  if (libraries.data.length === 0) {
    if (me?.role === 'guest') {
      return (
        <div className="narrow">
          <h1>Nothing here for guests</h1>
          <p>
            <Link to="/login">Log in</Link> to see your libraries.
          </p>
        </div>
      );
    }
    if (me?.role !== 'admin') {
      return (
        <Message title="Nothing here yet">
          <p>Ask whoever runs this server to add a library.</p>
        </Message>
      );
    }
    return (
      <div className="narrow">
        <h1>Add your first library</h1>
        <p>A library is a folder of videos, music or photos on the server. Your files are only read, never changed, unless you allow it later.</p>
        <AddLibrary />
      </div>
    );
  }
  return (
    <>
      <h1>{me?.role === 'guest' ? 'Libraries' : 'Your libraries'}</h1>
      <ul className="libraries">
        {libraries.data.map((library) => {
          const Icon = icons[library.kind];
          const scan = scans[library.id];
          return (
            <li key={library.id}>
              <Link to={`/library/${library.id}`}>
                <Icon aria-hidden />
                <span className="card-title">{library.name}</span>
                <span className="card-subtitle">
                  {count(library.items, nouns[library.kind])}
                  {scan?.scanning && ' · Scanning…'}
                  {scan?.unavailable && !scan.scanning && ' · Folder unavailable'}
                </span>
              </Link>
            </li>
          );
        })}
      </ul>
    </>
  );
}
