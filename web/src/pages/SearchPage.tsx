import { useSearchParams } from 'react-router';
import { EntryList } from '../parts/EntryList';
import { Message } from '../parts/Message';
import { useTitle } from '../parts/useTitle';

export function SearchPage() {
  const query = useSearchParams()[0].get('q')?.trim() ?? '';
  useTitle('Search');
  if (!query) {
    return (
      <Message title="Search everything">
        <p>Type part of a title, artist, album or series.</p>
      </Message>
    );
  }
  return (
    <>
      <h1>Results for “{query}”</h1>
      <EntryList path={`/search?q=${encodeURIComponent(query)}`} layout="rows" empty={<Message title="Nothing found" />} />
    </>
  );
}
