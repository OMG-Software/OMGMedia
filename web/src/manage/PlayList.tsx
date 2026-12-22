import { Play, Shuffle } from 'lucide-react';
import { setNotice } from '../cast/notice';
import { firstOf, shuffled } from '../player/queue';
import { useOpen } from '../player/usePlayer';

/** Plays all of a list, in order or not. */
export function PlayList({ path, inOrder = true }: { path: string; inOrder?: boolean }) {
  const open = useOpen();
  const start = async (list: string) => {
    try {
      const first = await firstOf(list);
      if (first) open(first.item, first.queue);
      else setNotice("There's nothing here to play.");
    } catch (error) {
      setNotice(error instanceof Error ? error.message : "It couldn't be played.");
    }
  };
  return (
    <>
      {inOrder && (
        <button type="button" className="primary" onClick={() => void start(path)}>
          <Play aria-hidden /> Play
        </button>
      )}
      <button type="button" onClick={() => void start(shuffled(path))}>
        <Shuffle aria-hidden /> Shuffle
      </button>
    </>
  );
}
