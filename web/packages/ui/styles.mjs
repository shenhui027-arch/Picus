import { readFile, writeFile } from 'node:fs/promises';

const sections = ['palette', 'theme', 'controls', 'data', 'detail'];
const css = await Promise.all(sections.map(name => readFile(`src/${name}.css`, 'utf8')));
await writeFile('dist/styles.css', css.join('\n'));
await writeFile('dist/styles.d.ts', 'export {};\n');
