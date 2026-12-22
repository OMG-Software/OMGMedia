import { useQuery } from '@tanstack/react-query';
import { LogIn, Search, Settings, X } from 'lucide-react';
import { useEffect, useRef, useState } from 'react';
import { Link, NavLink, Outlet, ScrollRestoration, useLocation, useNavigate, useSearchParams } from 'react-router';
import { CastBars } from '../cast/CastBar';
import { setNotice, useNotice } from '../cast/notice';
import { librariesQuery, useGuest } from '../data';
import { useLiveUpdates } from '../live';
import { PhotoView } from '../player/PhotoView';
import { player } from '../player/player';
import { FilmView, MusicBar } from '../player/PlayerView';
import { pageState } from '../player/usePlayer';
import { uploader } from '../upload/uploader';
import { UploadBar } from './UploadPage';

const searchDelay = 250;

/** The frame around every screen. */
export function Shell() {
  useLiveUpdates();
  const libraries = useQuery(librariesQuery).data;
  const guest = useGuest();
  const location = useLocation();
  const covered = pageState(location).cover !== undefined;
  useEffect(
    () => () => {
      player.close();
      uploader.close();
    },
    [], // on logging out
  );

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
          <nav aria-label="Main">
            {libraries?.map((library) => (
              <NavLink key={library.id} to={`/library/${library.id}`}>
                {library.name}
              </NavLink>
            ))}
            {!guest && <NavLink to="/playlists">Playlists</NavLink>}
          </nav>
          <SearchBox />
          {guest ? (
            <Link to="/login" state={{ from: location.pathname + location.search }} className="button">
              <LogIn aria-hidden /> Log in
            </Link>
          ) : (
            <NavLink to="/settings" className="icon" aria-label="Settings">
              <Settings aria-hidden />
            </NavLink>
          )}
        </header>
        <main id="content" tabIndex={-1}>
          <Outlet />
        </main>
        <Bars />
      </div>
      <FilmView />
      <PhotoView />
      <ScrollRestoration />
    </>
  );
}

/** What's playing, here and on other devices, along the bottom of the page. */
function Bars() {
  const box = useRef<HTMLDivElement>(null);
  const uploading = useLocation().pathname === '/upload';
  const notice = useNotice();
  // Leave room for them below the page, however many there are.
  useEffect(() => {
    const element = box.current;
    if (!element) return;
    const observer = new ResizeObserver(() => document.body.style.setProperty('--bar', `${element.offsetHeight}px`));
    observer.observe(element);
    return () => {
      observer.disconnect();
      document.body.style.removeProperty('--bar');
    };
  }, []);
  return (
    <div className="bars" ref={box}>
      <div role="status">
        {notice && (
          <p className="notice">
            {notice}
            <button type="button" className="icon" onClick={() => setNotice('')} aria-label="Dismiss">
              <X aria-hidden />
            </button>
          </p>
        )}
      </div>
      {!uploading && <UploadBar />}
      <CastBars />
      <MusicBar />
    </div>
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
