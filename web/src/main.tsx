import { QueryClientProvider } from '@tanstack/react-query';
import { StrictMode } from 'react';
import { createRoot } from 'react-dom/client';
import { createBrowserRouter } from 'react-router';
import { RouterProvider } from 'react-router/dom';
import { client } from './data';
import { Apps } from './pages/Apps';
import { ContainerPage } from './pages/ContainerPage';
import { CopiesPage } from './pages/Copies';
import { Devices } from './pages/Devices';
import { Home } from './pages/Home';
import { ItemPage } from './pages/ItemPage';
import { LibraryPage } from './pages/LibraryPage';
import { PlaylistPage, Playlists } from './pages/Playlists';
import { SearchPage } from './pages/SearchPage';
import { Session } from './pages/Session';
import { Settings } from './pages/Settings';
import { Shell } from './pages/Shell';
import { Trash } from './pages/Trash';
import { UploadPage } from './pages/UploadPage';
import { Crash, NotFound } from './parts/Message';
import './styles.css';

const router = createBrowserRouter([
  {
    element: <Session />,
    errorElement: <Crash />,
    children: [
      {
        element: <Shell />,
        children: [
          {
            errorElement: <Crash />,
            children: [
              { index: true, element: <Home /> },
              { path: 'library/:id/:view?', element: <LibraryPage /> },
              { path: 'container/:id', element: <ContainerPage /> },
              { path: 'item/:id', element: <ItemPage /> },
              { path: 'search', element: <SearchPage /> },
              { path: 'playlists', element: <Playlists /> },
              { path: 'playlist/:id', element: <PlaylistPage /> },
              { path: 'upload', element: <UploadPage /> },
              { path: 'trash', element: <Trash /> },
              { path: 'copies', element: <CopiesPage /> },
              { path: 'apps', element: <Apps /> },
              { path: 'devices', element: <Devices /> },
              { path: 'settings', element: <Settings /> },
              { path: '*', element: <NotFound /> },
            ],
          },
        ],
      },
    ],
  },
]);

const root = document.getElementById('root');
if (!root) throw new Error('index.html has no root');
createRoot(root).render(
  <StrictMode>
    <QueryClientProvider client={client}>
      <RouterProvider router={router} />
    </QueryClientProvider>
  </StrictMode>,
);
