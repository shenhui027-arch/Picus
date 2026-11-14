// Compares two chunk integrity runs (tools/chunkeval.sh), group by group:
//   node tools/chunkeval-diff.mjs before.json after.json
import fs from 'node:fs';

const [a, b] = process.argv.slice(2).map(f => JSON.parse(fs.readFileSync(f, 'utf8')).groups);
const rows = [
  ['片段', g => g.Chunks], ['只有标题', g => g.Empty], ['切出来的碎片（< 60 token）', g => g.Short], ['整节过短', g => g.ShortWhole ?? '—'],
  ['token P50', g => g.TokensP10P50P90Max[1]], ['token P90', g => g.TokensP10P50P90Max[2]], ['token 最大', g => g.TokensP10P50P90Max[3]],
  ['超过 450', g => g.OverCap], ['超过嵌入实测上限', g => g.OverEmbed], ['超过重排 512', g => g.OverRerank],
  ['重排看不到的 token', g => g.RerankTokensCut],
  ['切口', g => g.Cuts], ['行中切口', g => g.MidLineCuts], ['句中切口', g => g.MidSentenceCuts],
  ['表格被切开', g => g.Elements?.table?.Cut ?? 0], ['表格续片缺表头', g => g.Elements?.table?.HeaderMissing ?? 0],
  ['列表被切开', g => (g.Elements?.list?.Cut ?? 0) + (g.Elements?.ordered_list?.Cut ?? 0)],
  ['代码块被切开', g => g.Elements?.code?.Cut ?? 0], ['引导句分离', g => g.IntroApart],
  ['跨页断句', g => g.PageBreaksCut], ['代码切在语句中间', g => g.CodeCutsMidStmt], ['找不到的单元', g => g.Unmatched],
];
for (const name of [...new Set([...Object.keys(a), ...Object.keys(b)])].sort()) {
  console.log(`\n### ${name}\n\n| 指标 | 之前 | 之后 |\n|---|---|---|`);
  for (const [label, f] of rows) {
    const x = a[name] ? f(a[name]) : '—', y = b[name] ? f(b[name]) : '—';
    console.log(`| ${label} | ${x} | ${y} |`);
  }
}
