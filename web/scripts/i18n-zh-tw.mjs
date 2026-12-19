// Generates src/locales/zh-TW/*.json from src/locales/zh-CN/*.json with OpenCC (Taiwan idioms),
// then applies src/locales/zh-TW.overrides.json. Run through `pnpm i18n:tw`.
//
// `--check` writes nothing: it fails when zh-TW is out of date or when en/ and zh-CN/ do not
// have exactly the same keys. `pnpm build` runs it, so neither can ship unnoticed.
import { mkdirSync, readdirSync, readFileSync, rmSync, writeFileSync, existsSync } from 'node:fs';
import { dirname, join } from 'node:path';
import { fileURLToPath } from 'node:url';
import * as OpenCC from 'opencc-js';

const locales = join(dirname(fileURLToPath(import.meta.url)), '..', 'src', 'locales');
const check = process.argv.includes('--check');
const convert = OpenCC.Converter({ from: 'cn', to: 'twp' });

// Placeholder names such as {{count}} must survive conversion. Private-use characters are
// never touched by OpenCC, so the placeholders are swapped out for them and back.
const placeholder = /\{\{[^}]*\}\}/g;
function convertText(text) {
  const saved = [];
  const masked = text.replace(placeholder, match => `\uE000${saved.push(match) - 1}\uE001`);
  return convert(masked).replace(/\uE000(\d+)\uE001/g, (_, index) => saved[Number(index)]);
}

function mapStrings(node, fn) {
  if (typeof node === 'string') return fn(node);
  if (Array.isArray(node)) return node.map(item => mapStrings(item, fn));
  return Object.fromEntries(Object.entries(node).map(([key, value]) => [key, mapStrings(value, fn)]));
}

/** Flattens nested JSON into {"a.b.c": "text"}, keeping key order. */
function flatten(node, prefix = '', into = {}) {
  for (const [key, value] of Object.entries(node)) {
    const path = prefix ? `${prefix}.${key}` : key;
    if (typeof value === 'string') into[path] = value;
    else flatten(value, path, into);
  }
  return into;
}

function setPath(tree, path, text) {
  const keys = path.split('.');
  const last = keys.pop();
  let node = tree;
  for (const key of keys) node = node[key];
  node[last] = text;
}

const read = file => JSON.parse(readFileSync(file, 'utf8'));
const jsonFiles = dir => (existsSync(dir) ? readdirSync(dir).filter(name => name.endsWith('.json')).sort() : []);
const format = value => `${JSON.stringify(value, null, 2)}\n`;

const sources = jsonFiles(join(locales, 'zh-CN'));
// `$replace` holds word choices to apply to every converted string; the other keys are per-namespace overrides.
const { $replace: wording = {}, ...overrides } = existsSync(join(locales, 'zh-TW.overrides.json')) ? read(join(locales, 'zh-TW.overrides.json')) : {};
const reword = text => Object.entries(wording).reduce((result, [from, to]) => result.replaceAll(from, to), text);
const problems = [];

const generated = new Map();
for (const file of sources) {
  const namespace = file.replace(/\.json$/, '');
  const tree = mapStrings(read(join(locales, 'zh-CN', file)), text => reword(convertText(text)));
  const keys = flatten(tree);
  for (const [path, text] of Object.entries(overrides[namespace] ?? {})) {
    if (!(path in keys)) problems.push(`zh-TW.overrides.json: ${namespace} has no key ${path}`);
    else setPath(tree, path, text);
  }
  generated.set(file, format(tree));
}
for (const namespace of Object.keys(overrides)) {
  if (!sources.includes(`${namespace}.json`)) problems.push(`zh-TW.overrides.json: no zh-CN namespace ${namespace}`);
}

if (!check) {
  mkdirSync(join(locales, 'zh-TW'), { recursive: true });
  for (const file of jsonFiles(join(locales, 'zh-TW'))) if (!generated.has(file)) rmSync(join(locales, 'zh-TW', file));
  for (const [file, content] of generated) writeFileSync(join(locales, 'zh-TW', file), content);
  if (problems.length) {
    console.error(problems.join('\n'));
    process.exit(1);
  }
  console.log(`zh-TW: wrote ${generated.size} files`);
} else {
  const twFiles = jsonFiles(join(locales, 'zh-TW'));
  for (const file of sources) {
    if (!twFiles.includes(file)) problems.push(`zh-TW/${file} is missing; run pnpm i18n:tw`);
    else if (readFileSync(join(locales, 'zh-TW', file), 'utf8') !== generated.get(file)) problems.push(`zh-TW/${file} is out of date; run pnpm i18n:tw`);
  }
  for (const file of twFiles) if (!sources.includes(file)) problems.push(`zh-TW/${file} has no zh-CN source; run pnpm i18n:tw`);

  const enFiles = jsonFiles(join(locales, 'en'));
  for (const file of sources) if (!enFiles.includes(file)) problems.push(`en/${file} is missing`);
  for (const file of enFiles) if (!sources.includes(file)) problems.push(`en/${file} has no zh-CN counterpart`);
  for (const file of sources.filter(name => enFiles.includes(name))) {
    // English has "_one" and "_other" where Chinese has only "_other" (i18next plural forms), so compare the base keys.
    const base = key => key.replace(/_(zero|one|two|few|many|other)$/, '');
    const zh = new Set(Object.keys(flatten(read(join(locales, 'zh-CN', file)))).map(base));
    const en = new Set(Object.keys(flatten(read(join(locales, 'en', file)))).map(base));
    for (const key of zh) if (!en.has(key)) problems.push(`en/${file}: missing key ${key}`);
    for (const key of en) if (!zh.has(key)) problems.push(`en/${file}: extra key ${key}`);
  }
  if (problems.length) {
    console.error(problems.join('\n'));
    process.exit(1);
  }
  console.log('i18n: zh-TW is up to date and en matches zh-CN');
}
