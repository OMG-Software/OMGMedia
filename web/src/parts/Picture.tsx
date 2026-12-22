import { CalendarDays, Clapperboard, Disc3, Folder, Image, ListMusic, Music, Tv, UserRound, type LucideIcon } from 'lucide-react';
import { useState } from 'react';
import type { Container, ContainerKind, Item, MediaKind, Playlist } from '../api';
import { usePictureVersion } from './pictures';

const icons: Record<ContainerKind | MediaKind, LucideIcon> = {
  folder: Folder,
  artist: UserRound,
  album: Disc3,
  series: Tv,
  season: Tv,
  year: CalendarDays,
  month: CalendarDays,
  video: Clapperboard,
  audio: Music,
  photo: Image,
};

/** The picture of an item, a container or a playlist, or an icon if it has none. */
export function Picture({ of, size = 'small' }: { of: Item | Container | Playlist; size?: 'thumbnail' | 'small' | 'medium' }) {
  const kind = 'kind' in of ? of.kind : undefined;
  const where = !kind ? 'playlists' : ['video', 'audio', 'photo'].includes(kind) ? 'items' : 'containers';
  const source = `/api/v1/${where}/${of.id}/artwork?size=${size}${usePictureVersion()}`;
  const [broken, setBroken] = useState('');
  const Icon = kind ? icons[kind] : ListMusic;
  return (
    <span className="picture">
      {broken === source ? (
        <Icon aria-hidden />
      ) : (
        <img src={source} alt="" loading="lazy" decoding="async" onError={() => setBroken(source)} />
      )}
    </span>
  );
}
