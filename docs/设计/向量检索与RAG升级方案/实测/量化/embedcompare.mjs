// Compares two embedding services on the development corpus: the cosine of each chunk's two
// vectors, and exact nearest-neighbour retrieval with documents and queries embedded on either
// side, against all-A. Used for CPU / GPU (#165) and for quantizations and runtimes.
//
//   node embedcompare.mjs <chunkdump.json> <A url> <A model> <B url> <B model> [out.json]
//   e.g. node embedcompare.mjs chunkdump.json http://127.0.0.1:11434/v1 bge-m3 http://127.0.0.1:11437/v1 bge-m3
//
// chunkdump.json is written by the chunk audit (切片实测/chunkaudit_test.go.txt, CHUNKAUDIT_DUMP):
// the embedding inputs of the development corpus and the 56 development queries with their topics.
// Requests are sent one batch at a time (single-slot servers). With EMBEDCOMPARE_CACHE=<dir>, each
// service's vectors are kept there (by URL and model) and reused, so one service is embedded once
// for several comparisons.
import crypto from 'node:crypto';
import fs from 'node:fs';

const [dumpFile, aURL, aModel, bURL, bModel, outFile] = process.argv.slice(2);
const dump = JSON.parse(fs.readFileSync(dumpFile, 'utf8'));
const post = async (url, body) => {
  const r = await fetch(url, { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(body) });
  if (!r.ok) throw new Error(`${url} ${r.status} ${await r.text()}`);
  return r.json();
};
const embedAll = async (base, model, inputs, batch = 16) => {
  const out = [];
  const t0 = Date.now();
  for (let i = 0; i < inputs.length; i += batch) {
    const j = await post(`${base}/embeddings`, { model, input: inputs.slice(i, i + batch) });
    for (const d of j.data) out[i + d.index] = d.embedding;
  }
  return { vecs: out, ms: Date.now() - t0 };
};
const norm = v => { const n = Math.hypot(...v); return v.map(x => x / n); };
const dot = (a, b) => { let s = 0; for (let i = 0; i < a.length; i++) s += a[i] * b[i]; return s; };

const chunks = dump.chunks, inputs = chunks.map(c => c.Input), queries = dump.queries.map(q => q.q);
const cacheDir = process.env.EMBEDCOMPARE_CACHE;
const embedService = async (url, model) => {
  const key = crypto.createHash('sha256').update(`${url}
${model}
${JSON.stringify(inputs)}
${JSON.stringify(queries)}`).digest('hex').slice(0, 16);
  const file = cacheDir && `${cacheDir}/${key}.json`;
  if (file && fs.existsSync(file)) return JSON.parse(fs.readFileSync(file, 'utf8'));
  const got = { docs: await embedAll(url, model, inputs), queries: await embedAll(url, model, queries) };
  if (file) fs.writeFileSync(file, JSON.stringify(got));
  return got;
};
const a = await embedService(aURL, aModel), b = await embedService(bURL, bModel);
const aD = a.docs, aQ = a.queries, bD = b.docs, bQ = b.queries;
const A = aD.vecs.map(norm), B = bD.vecs.map(norm), QA = aQ.vecs.map(norm), QB = bQ.vecs.map(norm);
const cosines = A.map((v, i) => dot(v, B[i])).sort((x, y) => x - y);
const q = p => +cosines[Math.min(cosines.length - 1, Math.floor(cosines.length * p))].toFixed(5);

const search = (docs, qv) => {
  const s = docs.map((v, i) => [dot(v, qv), i]).sort((x, y) => y[0] - x[0]).slice(0, 50);
  const seen = new Set(), files = [];
  for (const [, i] of s) if (!seen.has(chunks[i].File)) { seen.add(chunks[i].File); files.push(chunks[i].File); }
  return { files: files.slice(0, 10), scores: s.map(x => x[0]) };
};
const metrics = res => {
  let top1 = 0, top5 = 0, mrr = 0, n = 0;
  dump.queries.forEach((dq, i) => {
    if (!dq.topic) return;
    n++;
    const ans = new Set(dump.topics[dq.topic] || []);
    const r = res[i].files.findIndex(f => ans.has(f)) + 1;
    if (r === 1) top1++;
    if (r >= 1 && r <= 5) top5++;
    if (r) mrr += 1 / r;
  });
  return { answerable: n, top1, top5, mrr10: +(mrr / n).toFixed(4) };
};
const base = queries.map((_, i) => search(A, QA[i]));
const mixed = A.map((v, i) => (i % 2 ? B[i] : v));
const configs = { a_docs_a_query: [A, QA], b_docs_a_query: [B, QA], a_docs_b_query: [A, QB], mixed_docs_a_query: [mixed, QA], b_docs_b_query: [B, QB] };
const report = {
  a: `${aModel} @ ${aURL}`, b: `${bModel} @ ${bURL}`, chunks: chunks.length, queries: queries.length,
  embed_ms: { a: aD.ms, b: bD.ms },
  chunk_cosine: { min: q(0), p01: q(0.01), p05: q(0.05), p50: q(0.5), max: q(0.999999) },
  query_cosine_min: +Math.min(...QA.map((v, i) => dot(v, QB[i]))).toFixed(5),
  configs: {},
};
for (const [name, [docs, qs]] of Object.entries(configs)) {
  const res = queries.map((_, i) => search(docs, qs[i]));
  let sameOrder = 0, sameSet = 0, top1Changed = 0;
  res.forEach((r, i) => {
    const b = base[i];
    if (r.files.join('|') === b.files.join('|')) sameOrder++;
    if ([...r.files].sort().join('|') === [...b.files].sort().join('|')) sameSet++;
    if (r.files[0] !== b.files[0]) top1Changed++;
  });
  report.configs[name] = { ...metrics(res), same_top10_in_order: sameOrder, same_top10_set: sameSet, first_place_changed: top1Changed };
}
console.log(JSON.stringify(report, null, 1));
if (outFile) fs.writeFileSync(outFile, JSON.stringify(report, null, 1));
