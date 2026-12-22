import { useQuery } from '@tanstack/react-query';
import type { LibraryKind } from '../api';
import { onlineQuery } from '../data';

const what = {
  videos: {
    label: 'Get posters from the internet',
    sent: 'Titles and years of films are sent to TMDB, and names of series to TVmaze.',
  },
  music: {
    label: 'Get album covers from the internet',
    sent: 'Names of artists and albums are sent to MusicBrainz. The covers come from the Cover Art Archive, which is part of the Internet Archive.',
  },
};

/** Lets admins choose whether a library gets pictures from the internet. */
export function OnlineChoice({ kind, value, onChange }: { kind: LibraryKind; value: boolean; onChange: (online: boolean) => void }) {
  const key = useQuery(onlineQuery).data?.key;
  if (kind === 'photos') return null;
  const { label, sent } = what[kind];
  return (
    <>
      <label className="check">
        <input type="checkbox" checked={value} onChange={(e) => onChange(e.target.checked)} aria-describedby="online-hint" />
        {label}
      </label>
      <small id="online-hint">
        Only for what has no picture of its own. {sent} As with any website, they see this server's internet address too. Your files never change.
        {kind === 'videos' && key === false && ' Films also need a free key from TMDB, under “Pictures from the internet” in Settings. Series work without one.'}
      </small>
    </>
  );
}
