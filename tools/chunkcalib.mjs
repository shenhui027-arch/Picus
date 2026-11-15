// Calibrates the chunker's token estimate (server/internal/knowledge/pack.go chunkTokens) against
// a real tokenizer, on the development corpus only:
//
//   CHUNKEVAL_DUMP=1 bash tools/chunkeval.sh                       # writes chunkeval-dump.jsonl
//   node tools/chunkcalib.mjs chunkeval-dump.jsonl [http://127.0.0.1:11435]
//
// The tokenizer is llama.cpp's /tokenize with a bge model (XLM-RoBERTa's SentencePiece, the one
// bge-m3 uses). Every chunk and every paragraph of a chunk is tokenized; a weight per class of
// rune is fitted by least squares on the relative error; then the estimate in the code and the
// fitted one are scored by estimate / real on whole chunks, which is where the estimate decides.
// `weights` below must stay the same as pack.go's.
import fs from 'node:fs';

const [file, url = 'http://127.0.0.1:11435'] = process.argv.slice(2);
const tok = async s => {
  const r = await fetch(url + '/tokenize', {method: 'POST', headers: {'Content-Type': 'application/json'}, body: JSON.stringify({content: s, add_special: false})});
  if (!r.ok) throw new Error('tokenize: ' + r.status);
  return (await r.json()).tokens.length;
};

const isCJK = c => /[\p{Script=Han}\p{Script=Hiragana}\p{Script=Katakana}\p{Script=Hangul}]/u.test(c);
const denseFrom = 16; // an unbroken run of ASCII letters this long is no word
// The classes pack.go counts. A run of ASCII letters and digits is a word (letters only, short),
// a number (digits only), or dense (letters and digits mixed, or long: hashes, base64, ids).
function classes(s) {
  const f = {cjk: 0, words: 0, wordChars: 0, digit: 0, mixed: 0, dense: 0, letter: 0, punct: 0, symbol: 0, gap: 0};
  let run = '', spaced = true; // the start of a text counts as after a space
  const flush = () => {
    if (!run) return;
    if (/^[0-9]+$/.test(run)) f.digit += run.length;
    else if (run.length >= denseFrom) f.dense += run.length;
    else if (/^[A-Za-z]+$/.test(run)) { f.words++; f.wordChars += run.length; }
    else f.mixed += run.length;
    run = '';
  };
  for (const c of s) {
    if (/[A-Za-z0-9]/.test(c)) { run += c; spaced = false; continue; }
    flush();
    if (/\s/.test(c)) { spaced = true; continue; }
    // SentencePiece marks a space with a piece of its own unless a Latin word or number follows.
    if (spaced) f.gap++;
    spaced = false;
    if (isCJK(c)) f.cjk++;
    else if (/\p{L}|\p{N}/u.test(c)) f.letter++;
    else if (c.codePointAt(0) < 0x80) f.punct++;
    else f.symbol++;
  }
  flush();
  return f;
}
const keys = ['cjk', 'words', 'wordChars', 'digit', 'mixed', 'dense', 'letter', 'punct', 'symbol', 'gap'];
const estimate = w => s => { const f = classes(s); return keys.reduce((a, k) => a + w[k] * f[k], 0); };
// pack.go's weights.
const weights = {cjk: 0.7, words: 0.6, wordChars: 0.15, digit: 0.5, mixed: 0.6, dense: 0.9, letter: 1, punct: 1, symbol: 1, gap: 0.9};
if (process.env.WEIGHTS) Object.assign(weights, JSON.parse(process.env.WEIGHTS));

const chunks = fs.readFileSync(file, 'utf8').split('\n').filter(Boolean).map(l => JSON.parse(l));
const rows = [];
for (const c of chunks) {
  c.real = await tok(c.text);
  c.f = classes(c.text);
  rows.push(c);
  const parts = c.text.split('\n\n').filter(p => p.trim());
  if (parts.length > 1) for (const p of parts) rows.push({text: p, real: await tok(p), f: classes(p)});
}
console.log(`${chunks.length} chunks, ${rows.length} texts, ${chunks.reduce((a, c) => a + c.real, 0)} real tokens`);

function solve(rows, use) {
  const n = use.length, A = Array.from({length: n}, () => Array(n + 1).fill(0));
  for (const r of rows) {
    const w = 1 / (r.real * r.real + 25); // relative error, short texts damped
    for (let i = 0; i < n; i++) { for (let j = 0; j < n; j++) A[i][j] += w * r.f[use[i]] * r.f[use[j]]; A[i][n] += w * r.f[use[i]] * r.real; }
  }
  for (let i = 0; i < n; i++) {
    A[i][i] += 1e-9;
    let m = i; for (let r = i + 1; r < n; r++) if (Math.abs(A[r][i]) > Math.abs(A[m][i])) m = r;
    [A[i], A[m]] = [A[m], A[i]];
    for (let r = 0; r < n; r++) if (r !== i) { const k = A[r][i] / A[i][i]; for (let c = i; c <= n; c++) A[r][c] -= k * A[i][c]; }
  }
  return Object.fromEntries(use.map((k, i) => [k, A[i][n] / A[i][i]]));
}
function fit(rows, use = keys) {
  const sol = solve(rows, use), neg = use.filter(k => sol[k] < 0);
  return neg.length ? fit(rows, use.filter(k => !neg.includes(k))) : Object.fromEntries(keys.map(k => [k, sol[k] ?? 0]));
}
const fitted = fit(rows);
const show = w => keys.map(k => `${k} ${w[k].toFixed(2)}`).join(', ');
console.log('fitted :', show(fitted));
console.log('pack.go:', show(weights));
console.log('share of real tokens by class (fitted):', keys.map(k => `${k} ${(100 * fitted[k] * rows.reduce((a, r) => a + r.f[k], 0) / rows.reduce((a, r) => a + r.real, 0)).toFixed(0)}%`).join(', '));

const q = (a, p) => a[Math.min(a.length - 1, Math.floor(a.length * p))];
function score(name, est, set) {
  const r = set.map(c => est(c.text) / c.real).sort((a, b) => a - b);
  console.log(`  ${name.padEnd(8)} n=${String(r.length).padStart(4)}  min ${r[0].toFixed(2)}  p1 ${q(r, .01).toFixed(2)}  p5 ${q(r, .05).toFixed(2)}  p50 ${q(r, .5).toFixed(2)}  p95 ${q(r, .95).toFixed(2)}  p99 ${q(r, .99).toFixed(2)}  max ${r[r.length - 1].toFixed(2)}`);
}
const groups = [...new Set(chunks.map(c => c.group))];
for (const g of ['all', ...groups]) {
  const set = chunks.filter(c => (g === 'all' || c.group === g) && c.real >= 100);
  if (!set.length) continue;
  console.log(`estimate / real, chunks of 100 real tokens and more: ${g}`);
  score('fitted', estimate(fitted), set);
  score('pack.go', estimate(weights), set);
}
const worst = chunks.filter(c => c.real >= 100).map(c => ({r: estimate(weights)(c.text) / c.real, c})).sort((a, b) => a.r - b.r);
console.log('pack.go, lowest and highest:');
for (const w of [...worst.slice(0, 6), ...worst.slice(-4)]) console.log(`  ${w.r.toFixed(2)}  real ${w.c.real}  ${w.c.file}  ${JSON.stringify(w.c.text.slice(0, 60))}`);
