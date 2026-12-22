// The browser keeps showing a picture for as long as its address stays the
// same. So once someone has chosen another here, or the server has found some,
// all of them get new ones.

import { useSyncExternalStore } from 'react';

let version = 0;
const listeners = new Set<() => void>();

export function picturesChanged() {
  version++;
  for (const listener of listeners) listener();
}

const subscribe = (listener: () => void) => {
  listeners.add(listener);
  return () => listeners.delete(listener);
};

/** What to add to a picture's address. */
export function usePictureVersion(): string {
  const now = useSyncExternalStore(subscribe, () => version);
  return now ? `&v=${now}` : '';
}
