// Compares two chunk integrity runs (tools/chunkeval.sh), group by group:
//   node tools/chunkeval-diff.mjs before.json after.json
import fs from 'node:fs';

const runs = process.argv.slice(2).map(f => JSON.parse(fs.readFileSync(f, 'utf8')));
const [a, b] = runs.map(r => r.groups);
const basis = r => r.fit_tokens ?? '未标明';
console.log(`「放得下」与 token 数的口径：之前 ${basis(runs[0])}，之后 ${basis(runs[1])}（real = 真实分词，estimate = 估算，mixed = 分词服务报错的部分退回了估算）`);
runs.forEach((r, i) => { if (r.tokenize_fallbacks) console.log(`注意：${i ? '之后' : '之前'}那次有 ${r.tokenize_fallbacks} 次分词失败退回估算，两次不在同一口径上`); });
const fit = (g, kind) => g.Elements?.[kind]?.CutThatFit ?? 0;
const rows = [
  ['整节放得下却被切开', g => g.SectionsCutThatFit ?? '—'],
  ['放得下的表格被切开', g => fit(g, 'table')], ['放得下的列表被切开', g => fit(g, 'list') + fit(g, 'ordered_list')],
  ['放得下的代码块被切开', g => fit(g, 'code')],
  ['定位不到的切口', g => g.UnlocatedCuts ?? '—'], ['跨节合并', g => g.MergedAcrossSections ?? '—'],
  ['片段', g => g.Chunks], ['只有标题', g => g.Empty], ['切出来的碎片（< 60 token）', g => g.Short], ['整节过短', g => g.ShortWhole ?? '—'],
  ['token P50', g => g.TokensP10P50P90Max[1]], ['token P90', g => g.TokensP10P50P90Max[2]], ['token 最大', g => g.TokensP10P50P90Max[3]],
  ['超过 450', g => g.OverCap], ['其中一行就超过 450、切不开的', g => g.OverCapLongLine ?? '—'],
  ['字符兜底的切口（切片器自计）', g => g.ForcedCuts ?? '—'], ['整行或整行表格超限保留（切片器自计）', g => g.LongLines ?? '—'], ['超过嵌入实测上限', g => g.OverEmbed], ['超过重排 512', g => g.OverRerank],
  ['重排看不到的 token', g => g.RerankTokensCut],
  ['切口', g => g.Cuts], ['行中切口', g => g.MidLineCuts], ['句中切口', g => g.MidSentenceCuts],
  ['表格被切开', g => g.Elements?.table?.Cut ?? 0], ['表格续片缺表头', g => g.Elements?.table?.HeaderMissing ?? 0],
  ['列表被切开', g => (g.Elements?.list?.Cut ?? 0) + (g.Elements?.ordered_list?.Cut ?? 0)],
  ['代码块被切开', g => g.Elements?.code?.Cut ?? 0], ['引导句分离', g => g.IntroApart],
  ['跨页段落', g => g.PageBreaks], ['跨页段落被切开', g => g.PageBreaksCut], ['跨页段落定位不到', g => g.PageBreaksUnlocated ?? '—'],
  ['代码切在语句中间', g => g.CodeCutsMidStmt], ['找不到的单元', g => g.Unmatched],
];
for (const name of [...new Set([...Object.keys(a), ...Object.keys(b)])].sort()) {
  console.log(`\n### ${name}\n\n| 指标 | 之前 | 之后 |\n|---|---|---|`);
  for (const [label, f] of rows) {
    const x = a[name] ? f(a[name]) : '—', y = b[name] ? f(b[name]) : '—';
    console.log(`| ${label} | ${x} | ${y} |`);
  }
}
