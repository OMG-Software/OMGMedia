// Doing the same to many things. The server takes a limited number at a time,
// which also shows how far it has got.

import { useRef, useState } from 'react';
import type { BulkResult } from '../api';

const batch = 20;

export interface BulkState<ID> {
  running: boolean;
  total: number;
  done: number;
  failed: BulkResult<ID>['failed'];
  problem?: string; // why it stopped altogether
}

/** Goes through all of them in batches, until it's stopped. */
export async function inBatches<ID>(
  ids: ID[],
  run: (some: ID[]) => Promise<BulkResult<ID>>,
  onProgress: (state: BulkState<ID>) => void,
  stopped: () => boolean = () => false,
): Promise<BulkState<ID>> {
  let state: BulkState<ID> = { running: true, total: ids.length, done: 0, failed: [] };
  onProgress(state);
  for (let i = 0; i < ids.length && !stopped(); i += batch) {
    try {
      const { done, failed } = await run(ids.slice(i, i + batch));
      state = { ...state, done: state.done + done, failed: [...state.failed, ...failed] };
    } catch (error) {
      state = { ...state, problem: error instanceof Error ? error.message : 'It failed.' };
      break;
    }
    onProgress(state);
  }
  state = { ...state, running: false };
  onProgress(state);
  return state;
}

export function useBulk<ID>(run: (some: ID[]) => Promise<BulkResult<ID>>) {
  const [state, setState] = useState<BulkState<ID>>();
  const stopped = useRef(false);
  return {
    state,
    start: (ids: ID[]) => {
      stopped.current = false;
      return inBatches(ids, run, setState, () => stopped.current);
    },
    stop: () => {
      stopped.current = true;
    },
  };
}
