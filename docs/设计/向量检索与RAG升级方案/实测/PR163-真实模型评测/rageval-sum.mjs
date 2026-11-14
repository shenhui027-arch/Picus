// Recomputes the numbers in PR #163's evaluation table from a rageval result file.
//   node rageval-sum.mjs rageval-out.json                    the table and the per-query ranks
//   node rageval-sum.mjs rageval-out.json "<query>" [run]    what the reranker was sent for one query
// Same definitions as TestRetrievalEval (server/internal/knowledge/rageval_test.go):
// rank = position of the first answer in the top 10 (0 = none); answerable = queries with a topic.
import fs from 'node:fs';

const [file, query, runName = 'hybrid+rerank'] = process.argv.slice(2);
const res = JSON.parse(fs.readFileSync(file, 'utf8'));
const queries = res.queries; // [{cat, q, topic}]
const answerable = queries.filter(q => q.topic).length;
const keyword = res.runs.keyword;

if (query) {
  const run = res.runs[runName];
  const call = run?.rerank?.[query];
  if (!call) { console.log(`no rerank call for ${JSON.stringify(query)} in ${runName}`); process.exit(0); }
  const gold = new Set((res.topics || {})[queries.find(q => q.q === query)?.topic] || []);
  console.log(`${runName} · ${query}`);
  console.log(`top 10 after: ${run.top10[query].map(p => (gold.has(p) ? '★' : '') + p).join(', ')}`);
  const order = call.scores.map((s, i) => [s, i]).sort((a, b) => b[0] - a[0]);
  for (const [score, i] of order) {
    const text = res.passages[call.passages[i]].replace(/\s+/g, ' ');
    console.log(`  sent #${i + 1}  score ${score.toFixed(3)}  ${text.slice(0, 120)}…`);
  }
  process.exit(0);
}

console.log(`嵌入：${res.embedding}；${res.chunks} 个片段，建索引 ${Math.round(res.index_seconds)} 秒`);
console.log('| 方法 | 第 1 名 | 前 5 名 | MRR@10 | nDCG@10 | 零结果 | 负例返回空 | 丢掉关键词前 5 的命中 | 原词 / 智能体查询名次变差 | 原词 / 智能体第 1 名（关键词） | 查询中位耗时 | 实际重排的查询 |');
console.log('|---|---|---|---|---|---|---|---|---|---|---|---|');
for (const name of Object.keys(res.runs).sort()) {
  const r = res.runs[name];
  let top1 = 0, top5 = 0, mrr = 0, ndcg = 0, zero = 0, empty = 0, lost = 0, worse = 0, ai = 0, aiBase = 0;
  for (const q of queries) {
    const rank = r.ranks[q.q] || 0, base = keyword.ranks[q.q] || 0;
    if (!q.topic) { if (!r.counts[q.q]) empty++; continue; }
    if (rank === 1) top1++;
    if (rank >= 1 && rank <= 5) top5++;
    if (rank) mrr += 1 / rank;
    ndcg += r.ndcg[q.q] || 0;
    if (!r.counts[q.q]) zero++;
    if (base >= 1 && base <= 5 && (!rank || rank > 5)) lost++;
    if (/^[AI]/.test(q.cat)) {
      if (base && (!rank || rank > base)) worse++;
      if (rank === 1) ai++;
      if (base === 1) aiBase++;
    }
  }
  const lat = [...r.latency_ms].sort((a, b) => a - b);
  console.log(`| ${name} | ${top1} | ${top5} | ${(mrr / answerable).toFixed(3)} | ${(ndcg / answerable).toFixed(3)} | ${zero} | ${empty} | ${lost} | ${worse} | ${ai}（${aiBase}） | ${lat[Math.floor(lat.length / 2)]} ms | ${r.reranked} |`);
}
console.log('\n逐条名次（0 = 前 10 名里没有答案；只列各方法不一致的）：');
const names = Object.keys(res.runs).sort();
for (const q of queries) {
  const ranks = names.map(n => res.runs[n].ranks[q.q] || 0);
  if (new Set(ranks).size > 1) console.log(`- ${q.cat} \`${q.q}\`: ${names.map((n, i) => `${n}=${ranks[i]}`).join(' ')}`);
}
