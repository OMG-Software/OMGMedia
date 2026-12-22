import { useCallback, useSyncExternalStore } from 'react';
import { useLocation, useNavigate, type Location } from 'react-router';
import type { Item } from '../api';
import { player } from './player';
import type { Queue } from './queue';

/** Everything about what's playing. It changes several times a second. */
export function usePlayer() {
  return useSyncExternalStore(player.subscribe, player.current);
}

/** Only which item is playing, which changes rarely. */
export function usePlayingID(): number | undefined {
  return useSyncExternalStore(player.subscribe, () => player.current().item?.id);
}

/**
 * What the current history entry holds. Films and photos cover the page, and
 * have an entry of their own, so that the Back button closes them.
 */
export interface PageState {
  queue?: Queue; // the list that led to this page
  cover?: 'video' | { photo: Item; queue?: Queue | undefined };
}

export function pageState(location: Location): PageState {
  return (location.state as PageState | null) ?? {};
}

/** Returns a function that plays an item, or shows a photo. Without a time to start at, it resumes. */
export function useOpen() {
  const navigate = useNavigate();
  const location = useLocation();
  return useCallback(
    (item: Item, queue?: Queue, start?: number) => {
      if (item.kind !== 'photo') void player.play(item, queue, start);
      if (item.kind === 'audio') return;
      const cover = item.kind === 'photo' ? { photo: item, queue } : ('video' as const);
      void navigate(location, {
        state: { ...pageState(location), cover } satisfies PageState,
        replace: pageState(location).cover !== undefined,
        preventScrollReset: true,
      });
    },
    [navigate, location],
  );
}
