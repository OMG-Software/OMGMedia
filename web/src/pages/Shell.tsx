import { useQuery } from '@tanstack/react-query';
import { Search, Settings } from 'lucide-react';
import { useEffect, useState } from 'react';
import { Link, NavLink, Outlet, ScrollRestoration, useLocation, useNavigate, useSearchParams } from 'react-router';
import { librariesQuery } from '../data';
import { useLiveUpdates } from '../live';
import { PhotoView } from '../player/PhotoView';
import { player } from '../player/player';
import { PlayerView } from '../player/PlayerView';
import { pageState } from '../player/usePlayer';

const searchDelay = 250;

/** The frame around every screen. */
export function Shell() {
  useLiveUpdates();
  const libraries = useQuery(librariesQuery).data;
  const covered = pageState(useLocation()).cover !== undefined;
  useEffect(() => () => player.close(), []); // on logging out

  return (
    <>
      <div className="shell" inert={covered}>
        <a className="skip" href="#content">
          Skip to content
        </a>
        <header>
          <Link to="/" className="brand" aria-label="OMGMedia, your libraries">
            <img src="/favicon.svg" alt="" width="28" height="28" />
            <span>OMGMedia</span>
          </Link>
          <nav aria-label="Libraries">
            {libraries?.map((library) => (
              <NavLink key={library.id} to={`/library/${library.id}`}>
                {library.name}
              </NavLink>
            ))}
          </nav>
          <SearchBox />
          <NavLink to="/settings" className="icon" aria-label="Settings">
            <Settings aria-hidden />
          </NavLink>
        </header>
        <main id="content" tabIndex={-1}>
          <Outlet />
        </main>
      </div>
      <PlayerView />
      <PhotoView />
      <ScrollRestoration />
    </>
  );
}

function SearchBox() {
  const navigate = useNavigate();
  const searching = useLocation().pathname === '/search';
  const query = useSearchParams()[0].get('q') ?? '';
  const [text, setText] = useState(query);
  const [shown, setShown] = useState(query);
  if (shown !== query) {
    // The address changed, such as with the Back button.
    setShown(query);
    if (text.trim() !== query) setText(query);
  }

  // Search while typing, once it pauses.
  useEffect(() => {
    const wanted = text.trim();
    if (wanted === query || (!wanted && !searching)) return;
    const timer = setTimeout(() => {
      void navigate(wanted ? `/search?q=${encodeURIComponent(wanted)}` : '/search', { replace: searching });
    }, searchDelay);
    return () => clearTimeout(timer);
  }, [text, query, searching, navigate]);

  return (
    <form role="search" onSubmit={(e) => e.preventDefault()}>
      <Search aria-hidden />
      <input type="search" value={text} onChange={(e) => setText(e.target.value)} placeholder="Search" aria-label="Search" maxLength={100} />
    </form>
  );
}
