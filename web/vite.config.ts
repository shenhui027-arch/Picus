import tailwindcss from '@tailwindcss/vite';
import react from '@vitejs/plugin-react';
import { defineConfig } from 'vite';

// In development the console runs on its own port and forwards API calls to the server.
export default defineConfig({
  plugins: [react(), tailwindcss()],
  build: {
    rolldownOptions: {
      output: {
        codeSplitting: {
          groups: [
            // Keep the shell separate so route-only dependencies stay lazy.
            { name: 'framework', tags: ['$initial'], test: /[\\/]node_modules[\\/](react-dom|react-router|@tanstack)[\\/]/ },
            { name: 'shell', tags: ['$initial'] },
            { name: 'icons', test: /[\\/]node_modules[\\/]lucide-react[\\/]/, minShareCount: 2 },
            { name: 'telemetry-shared', test: /[\\/]telemetry[\\/](common|apmApi|ServiceTrend)\.tsx?$/ },
            { name: 'telemetry-links', test: /[\\/]telemetry[\\/](links|serviceContext)\.ts$/ },
            { name: 'topology-shared', test: /[\\/]topology[\\/](api|rules[\\/]api|format|motion|map[\\/]visual)\.ts$/ },
            { name: 'echarts-shared', test: /[\\/]node_modules[\\/](echarts|zrender)[\\/]/, minShareCount: 3 },
          ],
        },
      },
    },
  },
  server: { port: 5290, proxy: { '/api': { target: 'http://127.0.0.1:8080', ws: true } } },
});
