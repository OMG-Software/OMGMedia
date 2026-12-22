import { useSyncExternalStore } from 'react';
import { uploader, type Job } from './uploader';

/** The files this browser is sending. It changes several times a second. */
export function useUploads(): Job[] {
  return useSyncExternalStore(uploader.subscribe, uploader.all);
}
