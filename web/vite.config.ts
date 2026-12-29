/// <reference types="vitest/config" />
import { fileURLToPath } from 'node:url';
import tailwindcss from '@tailwindcss/vite';
import react from '@vitejs/plugin-react';
import { defineConfig } from 'vite';
import { chartPalettes } from './scripts/chartPalette.ts';

// In development the console runs on its own port and forwards API calls to the server.
export default defineConfig({
  define: { __PICUS_CHART_PALETTES__: JSON.stringify(chartPalettes()) },
  // See the pinned pptxgenjs override in pnpm-workspace.yaml.
  resolve: { alias: [{ find: /^jszip$/, replacement: fileURLToPath(new URL('./src/pages/reports/pptxZip.ts', import.meta.url)) }] },
  plugins: [
    react(),
    tailwindcss(),
    {
      name: 'preload-shell-translations',
      // The HTML language is also i18next's fallback. Every route needs these
      // namespaces before it can render, even when a second locale is selected.
      transformIndexHtml(_, { bundle }) {
        return Object.values(bundle ?? {}).flatMap(chunk =>
          chunk.type === 'chunk' && /[/\\]locales[/\\]zh-CN[/\\](common|errors|ui)\.json$/.test(chunk.facadeModuleId ?? '')
            ? [{ tag: 'link', attrs: { rel: 'modulepreload', crossorigin: true, href: '/' + chunk.fileName } }]
            : [],
        );
      },
    },
  ],
  build: {
    license: { fileName: '.vite/licenses.json' },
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
            // Keep A2UI schema validation lazy and cacheable across catalog updates.
            { name: 'a2ui-schema', test: /[\\/]node_modules[\\/](zod[\\/]v3|zod-to-json-schema)[\\/]/ },
            { name: 'echarts-shared', test: /[\\/]node_modules[\\/](echarts|zrender)[\\/]/, minShareCount: 3 },
          ],
        },
      },
    },
  },
  server: { port: 5290, proxy: { '/api': { target: 'http://127.0.0.1:8080', ws: true } } },
  test: {
    server: { deps: { inline: ['pptxgenjs'] } },
    maxWorkers: 4,
    testTimeout: 15000,
  },
});
