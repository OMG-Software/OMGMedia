import { useMutation, useQuery } from '@tanstack/react-query';
import { call, type Container, type OnlineState } from '../api';
import { librariesQuery, meQuery, onlineStateQuery, refreshOnline } from '../data';
import { Dialog } from '../parts/Dialog';
import { Picture } from '../parts/Picture';

const things = { album: 'the cover of its album', series: 'the poster of its series', film: 'its poster', '': '' };

function explain({ state, kind, picture, error, need_key }: OnlineState): string {
  const thing = things[kind];
  if (picture) return `The server got ${thing} from the internet.`;
  if (state === 'refused') return `You turned down ${thing} from the internet.`;
  if (need_key) return `Looking for ${thing} needs a key for TMDB, which can be added in Settings.`;
  if (state === 'failed') return `Looking for ${thing} didn't work, and is tried again later. ${error}`;
  if (state === 'none') return `Nothing was found on the internet for ${thing}.`;
  if (state === 'unsure') return `It isn't certain which picture on the internet is ${thing}, so none was taken.`;
  return `The server is still to look for ${thing} on the internet.`;
}

/** Lets admins turn down a picture from the internet, or look for one again. The path is that of an item or a container. */
export function OnlinePicture({ path, libraryID }: { path: string; libraryID: number }) {
  const enabled = useQuery(librariesQuery).data?.find((l) => l.id === libraryID)?.online_pictures ?? false;
  const { data } = useQuery({ ...onlineStateQuery(path), enabled });
  const change = useMutation({
    mutationFn: (method: 'DELETE' | 'POST') => call(method, `${path}/online`),
    onSettled: refreshOnline,
  });
  if (!enabled || !data?.state) return null; // it has a picture of its own, or can't have one of these
  return (
    <div className="online-picture">
      <p role="status">{explain(data)}</p>
      {data.picture ? (
        <button type="button" disabled={change.isPending} onClick={() => change.mutate('DELETE')}>
          Not this one
        </button>
      ) : (
        data.state !== 'waiting' && (
          <button type="button" disabled={change.isPending} onClick={() => change.mutate('POST')}>
            Look again
          </button>
        )
      )}
      {change.error && <p role="alert">{change.error.message}</p>}
    </div>
  );
}

/** Whether an album or a series can have its picture changed by whoever is here. */
export function useOnlinePicture(of: Container | undefined): boolean {
  const admin = useQuery(meQuery).data?.role === 'admin';
  const library = useQuery(librariesQuery).data?.find((l) => l.id === of?.library_id);
  return admin && library?.online_pictures === true && (of?.kind === 'album' || of?.kind === 'series');
}

export function ContainerPicture({ of, onClose }: { of: Container; onClose: () => void }) {
  const path = `/containers/${of.id}`;
  const { data } = useQuery(onlineStateQuery(path));
  return (
    <Dialog title={`Picture of “${of.title}”`} onClose={onClose}>
      <div className="picture-choice">
        <Picture of={of} size="small" />
        <OnlinePicture path={path} libraryID={of.library_id} />
        {data?.state === '' && <p>Nothing is looked for on the internet: there's a picture among your files, or the name doesn't say enough.</p>}
      </div>
    </Dialog>
  );
}
