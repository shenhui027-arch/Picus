// An offline preview of the same documentation, with no console, CDN or backend.
import { mkdir, readFile, writeFile } from 'node:fs/promises';
import { build } from 'vite';
import react from '@vitejs/plugin-react';

const demo = 'packages/ui/demo';
const result = await build({
  configFile: false,
  publicDir: false,
  plugins: [react()],
  define: { 'process.env.NODE_ENV': '"production"' },
  build: {
    write: false,
    lib: { entry: `${demo}/main.tsx`, formats: ['iife'], name: 'PicusPreview' },
    cssCodeSplit: false,
  },
});
const files = [result].flat().flatMap(bundle => bundle.output);
const js = files.filter(item => item.type === 'chunk');
const css = files.filter(item => item.fileName.endsWith('.css'));
if (js.length !== 1 || css.length !== 1 || files.length !== 2) throw new Error('The offline preview requires one script and one stylesheet');
const html = (await readFile(`${demo}/index.html`, 'utf8'))
  .replace('</head>', () => `<style>${css[0].source}</style></head>`)
  .replace('<script type="module" src="./main.tsx"></script>', () => `<script>${js[0].code.replace(/<\\?\/script/gi, '<\\/script')}</script>`);
await mkdir('ui-preview', { recursive: true });
await writeFile('ui-preview/index.html', html);
console.log('ui-preview/index.html');
