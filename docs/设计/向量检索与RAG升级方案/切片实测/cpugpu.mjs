// CPU (11434) vs GPU (11436) bge-m3 on the dev corpus: per-chunk cosine, and exact nearest-neighbour
// retrieval with documents and queries embedded on either side, compared with all-CPU.
import fs from 'node:fs';
const dump = JSON.parse(fs.readFileSync(process.argv[2], 'utf8'));
const post = async (url, body) => { const r = await fetch(url, {method:'POST', headers:{'Content-Type':'application/json'}, body: JSON.stringify(body)}); if (!r.ok) throw new Error(url + ' ' + r.status + ' ' + await r.text()); return r.json(); };
const embedAll = async (port, inputs, batch) => { const out = []; const t0 = Date.now();
  for (let i = 0; i < inputs.length; i += batch) { const j = await post(`http://127.0.0.1:${port}/v1/embeddings`, {model:'bge-m3', input: inputs.slice(i, i + batch)}); for (const d of j.data) out[i + d.index] = d.embedding; }
  return {vecs: out, ms: Date.now() - t0}; };
const norm = v => { const n = Math.hypot(...v); return v.map(x => x / n); };
const dot = (a, b) => { let s = 0; for (let i = 0; i < a.length; i++) s += a[i] * b[i]; return s; };
const chunks = dump.chunks, inputs = chunks.map(c => c.Input), queries = dump.queries.map(q => q.q);
const cpuD = await embedAll(11434, inputs, 16), gpuD = await embedAll(11436, inputs, 16);
const cpuQ = await embedAll(11434, queries, 16), gpuQ = await embedAll(11436, queries, 16);
// Batching: the same 16 chunks one by one on each side.
const single = {}; for (const port of [11434, 11436]) { const v = []; for (let i = 0; i < 16; i++) v.push((await post(`http://127.0.0.1:${port}/v1/embeddings`, {model:'bge-m3', input: inputs[i]})).data[0].embedding); single[port] = v; }
const C = cpuD.vecs.map(norm), G = gpuD.vecs.map(norm), QC = cpuQ.vecs.map(norm), QG = gpuQ.vecs.map(norm);
const cosines = C.map((v, i) => dot(v, G[i])).sort((a, b) => a - b);
const q = p => cosines[Math.min(cosines.length - 1, Math.floor(cosines.length * p))];
const batchVsSingle = port => { const ref = port === 11434 ? C : G; return Math.min(...single[port].map((v, i) => dot(norm(v), ref[i]))); };
// Exact search: top 50 chunks (the vector route's candidates), then documents by their best chunk.
const search = (docs, qv) => { const s = docs.map((v, i) => [dot(v, qv), i]).sort((a, b) => b[0] - a[0]).slice(0, 50);
  const seen = new Set(), files = []; for (const [, i] of s) { if (!seen.has(chunks[i].File)) { seen.add(chunks[i].File); files.push(chunks[i].File); } }
  return {chunks: s.map(x => x[1]), files: files.slice(0, 10), scores: s.map(x => x[0])}; };
const mixed = C.map((v, i) => (i % 2 ? G[i] : v));
const configs = {cpu_docs_cpu_query: [C, QC], gpu_docs_cpu_query: [G, QC], cpu_docs_gpu_query: [C, QG], mixed_docs_cpu_query: [mixed, QC], gpu_docs_gpu_query: [G, QG]};
const metrics = res => { let top1 = 0, top5 = 0, mrr = 0, n = 0; dump.queries.forEach((dq, i) => { if (!dq.topic) return; n++; const ans = new Set(dump.topics[dq.topic] || []); const r = res[i].files.findIndex(f => ans.has(f)) + 1; if (r === 1) top1++; if (r >= 1 && r <= 5) top5++; if (r) mrr += 1 / r; }); return {answerable: n, top1, top5, mrr10: +(mrr / n).toFixed(4)}; };
const base = queries.map((_, i) => search(C, QC[i]));
const report = {chunks: chunks.length, queries: queries.length, embed_ms: {cpu: cpuD.ms, gpu: gpuD.ms},
  chunk_cosine: {min: q(0), p001: q(0.001), p01: q(0.01), p05: q(0.05), p50: q(0.5)}, query_cosine_min: Math.min(...QC.map((v, i) => dot(v, QG[i]))),
  batch_vs_single_min_cosine: {cpu: batchVsSingle(11434), gpu: batchVsSingle(11436)}, configs: {}};
for (const [name, [docs, qs]] of Object.entries(configs)) {
  const res = queries.map((_, i) => search(docs, qs[i]));
  let sameTop10 = 0, sameSetTop10 = 0, sameTop50Chunks = 0, maxScoreDiff = 0; const diffs = [];
  res.forEach((r, i) => { const b = base[i];
    if (r.files.join('|') === b.files.join('|')) sameTop10++; else diffs.push({q: queries[i], base: b.files.slice(0, 5), got: r.files.slice(0, 5)});
    if ([...r.files].sort().join('|') === [...b.files].sort().join('|')) sameSetTop10++;
    if (r.chunks.join(',') === b.chunks.join(',')) sameTop50Chunks++;
    r.scores.forEach((s, k) => { maxScoreDiff = Math.max(maxScoreDiff, Math.abs(s - b.scores[k])); }); });
  report.configs[name] = {...metrics(res), same_top10_docs_in_order: sameTop10, same_top10_doc_set: sameSetTop10, same_top50_chunks_in_order: sameTop50Chunks, max_score_diff_at_same_rank: +maxScoreDiff.toExponential(2), differing_queries: diffs.slice(0, 5)};
}
console.log(JSON.stringify(report, null, 1));
fs.writeFileSync('cpugpu.json', JSON.stringify(report, null, 1));
