/** Where to upload files to a library, and to a folder in it if that isn't ''. */
export function uploadTo(libraryID: number, folder = ''): string {
  const search = new URLSearchParams({ library: String(libraryID) });
  if (folder) search.set('folder', folder);
  return `/upload?${search}`;
}
