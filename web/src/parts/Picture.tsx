import { CalendarDays, Clapperboard, Disc3, Folder, Image, Music, Tv, UserRound, type LucideIcon } from 'lucide-react';
import { useState } from 'react';
import type { Container, ContainerKind, Item, MediaKind } from '../api';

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

/** An item's or container's picture, or an icon if it has none. */
export function Picture({ of, size = 'small' }: { of: Item | Container; size?: 'thumbnail' | 'small' | 'medium' }) {
  const isContainer = !['video', 'audio', 'photo'].includes(of.kind);
  const source = `/api/v1/${isContainer ? 'containers' : 'items'}/${of.id}/artwork?size=${size}`;
  const [broken, setBroken] = useState('');
  const Icon = icons[of.kind];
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
