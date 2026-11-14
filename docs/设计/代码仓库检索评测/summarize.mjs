// Summarizes an evaluation output: node summarize.mjs out-dev.json
// Per mode (lines / syntax) and query kind: Top-1 and Top-5 of the gold file, zero results, and for
// queries with a gold line, how often the one chunk shown for the gold file holds that line. Then the
// queries whose outcome differs between the modes.
import { readFileSync } from 'node:fs';

const out = JSON.parse(readFileSync(process.argv[2], 'utf8'));
const pct = (a, n) => (n ? `${a}/${n} (${((100 * a) / n).toFixed(0)}%)` : '-');
const rows = {};
for (const r of out.results) {
  const k = `${r.mode}\t${r.kind}`;
  const v = (rows[k] ??= { n: 0, top1: 0, top5: 0, zero: 0, lined: 0, covers: 0, headed: 0, found: 0 });
  v.n++;
  if (r.rank === 1) v.top1++;
  if (r.rank > 0 && r.rank <= 5) v.top5++;
  if (r.total === 0) v.zero++;
  if (r.rank > 0) { v.found++; if (r.heading) v.headed++; }
  if (r.kind !== 'commit') { v.lined++; if (r.covers) v.covers++; }
}
console.log(`set ${out.set}`);
console.log('mode\tkind\tn\tTop-1\tTop-5\t零结果\t展示片段含答案行\t命中片段带符号路径');
for (const [k, v] of Object.entries(rows).sort()) {
  console.log([k, v.n, pct(v.top1, v.n), pct(v.top5, v.n), pct(v.zero, v.n), v.lined ? pct(v.covers, v.lined) : '-', pct(v.headed, v.found)].join('\t'));
}
for (const kind of ['error', 'ident', 'commit', 'all']) {
  const pick = m => out.results.filter(r => r.mode === m && (kind === 'all' || r.kind === kind));
  const [a, b] = [pick('lines'), pick('syntax')];
  let better = 0, worse = 0;
  a.forEach((r, i) => {
    const s = b[i];
    const score = x => (x.rank === 0 ? 99 : x.rank);
    if (score(s) < score(r) || (score(s) === score(r) && s.covers && !r.covers)) better++;
    if (score(s) > score(r) || (score(s) === score(r) && !s.covers && r.covers)) worse++;
  });
  console.log(`${kind}: 按语法树切比按行切更好 ${better} 条，更差 ${worse} 条，其余相同`);
}
console.log('\n仓库\tmode\t文件\t片段\t切法\t解析失败\t切片总耗时ms\t最慢文件');
for (const s of out.repos) console.log([s.repo, s.mode, s.files, s.chunks, JSON.stringify(s.chunked_by), (s.failed ?? []).length, s.split_ms, `${s.slowest_file_ms}ms ${s.slowest_file}`].join('\t'));
if (process.argv[3] === '-v') {
  const lines = out.results.filter(r => r.mode === 'lines'), syntax = out.results.filter(r => r.mode === 'syntax');
  lines.forEach((r, i) => {
    const s = syntax[i];
    if (r.rank !== s.rank || r.covers !== s.covers) console.log(`\n[${r.repo} ${r.kind}] ${r.q}\n  lines  rank=${r.rank} covers=${r.covers} ${r.lines}\n  syntax rank=${s.rank} covers=${s.covers} ${s.lines} § ${s.heading}`);
  });
}
if (out.symbols?.length) {
  console.log('\n符号工具（对照编译器真值）');
  console.log('仓库\t声明\t查定义命中\t多处同名定义的名字\t返回定义中的错误同名\t查引用精确率\t查引用召回率\t引用被截断');
  const by = {};
  for (const s of out.symbols) (by[s.repo] ??= []).push(s);
  for (const [repo, list] of Object.entries(by)) {
    const sum = f => list.reduce((a, s) => a + f(s), 0);
    const defs = sum(s => s.defs), hits = sum(s => (s.def_hit ? 1 : 0));
    const refs = sum(s => s.refs), right = sum(s => s.refs_right), truth = sum(s => s.truth_refs);
    console.log([repo, list.length, pct(hits, list.length), pct(list.filter(s => s.defs > 1).length, list.length),
      pct(defs - hits, defs), pct(right, refs), pct(right, truth), list.filter(s => s.refs_truncated).length].join('\t'));
  }
}
