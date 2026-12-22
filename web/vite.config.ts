import react from '@vitejs/plugin-react';
import { defineConfig } from 'vitest/config';

export default defineConfig({
  plugins: [react()],
  build: {
    target: 'es2022',
    assetsInlineLimit: 0, // the server's content policy forbids data: addresses
    license: { fileName: 'licenses.md' },
  },
  server: {
    // "make dev" runs the server that this passes requests on to.
    proxy: { '/api': process.env.OMGMEDIA_DEV_SERVER ?? 'http://localhost:8080' },
  },
  test: { include: ['src/**/*.test.ts'] },
});
