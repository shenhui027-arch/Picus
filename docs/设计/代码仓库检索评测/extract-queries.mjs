// Draws the evaluation queries from the repositories themselves, by fixed rules and a fixed seed,
// so that nobody (and no model) writes a query knowing the answer.
//
//   node extract-queries.mjs <clones dir> > queries.json
//
// Three kinds, each answerable from the repository at its HEAD:
//   error  - an error message literal in the code (errors.New, raise, throw new Error, new ...Exception),
//            placeholders removed: what an operator copies from a log. Gold: the file and line.
//   ident  - a name defined exactly once outside tests (found by a per-language regular expression,
//            not by Picus's parsers). Gold: the defining file and line.
//   commit - the subject of a bug-fix commit. Gold: the non-test code files it changed that still exist.
import { execFileSync } from 'node:child_process';
import { readFileSync } from 'node:fs';
import { join } from 'node:path';

const REPOS = [
  { dir: 'go-chi_chi', set: 'dev' },
  { dir: 'psf_requests', set: 'dev' },
  { dir: 'expressjs_express', set: 'dev' },
  { dir: 'square_javapoet', set: 'dev' },
  { dir: 'gorilla_mux', set: 'holdout' },
  { dir: 'pallets_click', set: 'holdout' },
  { dir: 'sindresorhus_ky', set: 'holdout' },
  { dir: 'google_gson', set: 'holdout' },
];
const PER_KIND = 15;
const CODE = /\.(go|py|js|mjs|cjs|ts|tsx|java)$/;
const TEST = /(^|\/)(tests?|__tests__|testdata|test_[^/]*\.py|[^/]*_test\.(go|py)|[^/]*\.(test|spec)\.[jt]sx?|src\/test)(\/|$)/;

// mulberry32: a small seeded generator, so the sample is the same on every run.
function rng(seed) {
  return () => {
    seed |= 0; seed = (seed + 0x6d2b79f5) | 0;
    let t = Math.imul(seed ^ (seed >>> 15), 1 | seed);
    t = (t + Math.imul(t ^ (t >>> 7), 61 | t)) ^ t;
    return ((t ^ (t >>> 14)) >>> 0) / 4294967296;
  };
}
function sample(items, n, seed) {
  const r = rng(seed), a = items.slice();
  for (let i = a.length - 1; i > 0; i--) { const j = Math.floor(r() * (i + 1)); [a[i], a[j]] = [a[j], a[i]]; }
  return a.slice(0, n);
}
const git = (dir, ...args) => execFileSync('git', ['-C', dir, ...args], { encoding: 'utf8', maxBuffer: 64 << 20 });

const ERROR_PATTERNS = {
  go: /(?:errors\.New|fmt\.Errorf|panic)\(\s*"((?:[^"\\]|\\.)*)"/g,
  py: /raise\s+\w+(?:\.\w+)*\(\s*f?(["'])((?:(?!\1)[^\\]|\\.)*)\1/g,
  js: /new\s+\w*Error\(\s*(["'`])((?:(?!\1)[^\\]|\\.)*)\1/g,
  java: /new\s+\w*(?:Exception|Error)\(\s*"((?:[^"\\]|\\.)*)"/g,
};
const DEF_PATTERNS = {
  go: [/^func\s+(?:\([^)]*\)\s*)?([A-Za-z_]\w*)/gm, /^type\s+([A-Za-z_]\w*)/gm],
  py: [/^\s*(?:async\s+)?(?:def|class)\s+([A-Za-z_]\w*)/gm],
  js: [/^\s*(?:export\s+)?(?:default\s+)?(?:async\s+)?(?:function\*?|class)\s+([A-Za-z_$][\w$]*)/gm],
  java: [/^\s*(?:public|protected|private)?\s*(?:abstract\s+|static\s+|final\s+)*(?:class|interface|enum|record)\s+([A-Za-z_]\w*)/gm,
    /^\s*(?:public|protected|private)\s+(?:static\s+|final\s+|abstract\s+|synchronized\s+)*(?:<[^>]*>\s*)?[\w.<>\[\], ?]+\s+([A-Za-z_]\w*)\s*\(/gm],
};
const langOf = f => ({ go: 'go', py: 'py', js: 'js', mjs: 'js', cjs: 'js', ts: 'js', tsx: 'js', java: 'java' })[f.split('.').pop()];
const lineAt = (text, offset) => text.slice(0, offset).split('\n').length;

// Placeholders (%s, {name}, ${x}, string concatenation) become breaks; what is left is the
// constant text a log line would show.
function messageWords(literal) {
  const words = literal.replace(/\\[nt"'`\\]/g, ' ').replace(/%[-+# 0-9.*]*[a-zA-Z]|\{[^}]*\}|\$\{[^}]*\}/g, ' ')
    .split(/[^\p{L}\p{N}_.-]+/u).map(w => w.replace(/^[.-]+|[.-]+$/g, '')).filter(Boolean);
  return words.length >= 3 && words.join(' ').length >= 12 ? words.join(' ') : null;
}

const out = [];
const root = process.argv[2];
REPOS.forEach(({ dir, set }, repoIndex) => {
  const path = join(root, dir);
  const files = git(path, 'ls-files').split('\n').filter(f => CODE.test(f));
  const texts = new Map(files.map(f => [f, readFileSync(join(path, f), 'utf8')]));
  const seed = 20261114 + repoIndex;

  const errors = new Map();
  for (const [f, text] of texts) {
    if (TEST.test(f)) continue;
    for (const m of text.matchAll(ERROR_PATTERNS[langOf(f)])) {
      const q = messageWords(m[m.length - 1]);
      if (!q) continue;
      const gold = errors.get(q) ?? [];
      gold.push({ path: f, line: lineAt(text, m.index) });
      errors.set(q, gold);
    }
  }
  for (const [q, gold] of sample([...errors].sort(), PER_KIND, seed)) out.push({ repo: dir, set, kind: 'error', q, gold });

  const defs = new Map();
  for (const [f, text] of texts) {
    if (TEST.test(f)) continue;
    for (const re of DEF_PATTERNS[langOf(f)]) {
      for (const m of text.matchAll(re)) {
        const name = m[1];
        if (name.length < 4 || /^(main|init|test|Test)/.test(name)) continue;
        const list = defs.get(name) ?? [];
        list.push({ path: f, line: lineAt(text, m.index + m[0].lastIndexOf(name)) });
        defs.set(name, list);
      }
    }
  }
  const unique = [...defs].filter(([, list]) => list.length === 1).sort();
  for (const [q, gold] of sample(unique, PER_KIND, seed + 1000)) out.push({ repo: dir, set, kind: 'ident', q, gold });

  const commits = [];
  for (const line of git(path, 'log', '--no-merges', '--format=%H%x09%s').split('\n')) {
    const [hash, subject] = line.split('\t');
    if (!subject || !/\b(fix(es|ed)?|bug|crash|panic|regression|incorrect|wrong)\b/i.test(subject)) continue;
    const changed = git(path, 'show', '--name-only', '--format=', hash).split('\n')
      .filter(f => texts.has(f) && !TEST.test(f));
    if (changed.length > 0 && changed.length <= 5) commits.push({ q: subject.replace(/\(#\d+\)|#\d+/g, '').trim(), gold: changed.map(path => ({ path })) });
  }
  for (const c of sample(commits, PER_KIND, seed + 2000)) out.push({ repo: dir, set, kind: 'commit', ...c });
  console.error(`${dir}: ${files.length} code files, ${errors.size} messages, ${unique.length} unique names, ${commits.length} fix commits`);
});
console.log(JSON.stringify(out, null, 1));
