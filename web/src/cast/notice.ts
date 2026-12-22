// A line of news at the bottom of the page, for a few seconds.

import { useSyncExternalStore } from 'react';

const showFor = 10_000;

let text = '';
let timer: ReturnType<typeof setTimeout> | undefined;
const listeners = new Set<() => void>();

export function setNotice(next: string) {
  clearTimeout(timer);
  text = next;
  if (next) timer = setTimeout(() => setNotice(''), showFor);
  for (const listener of listeners) listener();
}

const subscribe = (listener: () => void) => {
  listeners.add(listener);
  return () => listeners.delete(listener);
};

export function useNotice(): string {
  return useSyncExternalStore(subscribe, () => text);
}
