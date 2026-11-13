import tailwindcss from '@tailwindcss/vite';
import react from '@vitejs/plugin-react';
import { defineConfig } from 'vite';

// In development the console runs on its own port and forwards API calls to the server.
export default defineConfig({
  plugins: [react(), tailwindcss()],
  server: { port: 5290, proxy: { '/api': { target: 'http://127.0.0.1:8080', ws: true } } },
});
