import { createContext } from 'react';
import { barRows, type BarListProps } from './figures';
import type { Json, UiArgs } from './format';

export const RankingWarnings = createContext(new Set<string>());

const metric = /错误率|錯誤率|失败率|失敗率|error[ _-]?rate/i;
const details = /服务|服務|明细|明細|详情|詳情|service|detail/i;
const ranking = /\btop(?:\s*\d+|\b)|前\s*\d+|排行|排名/i;

function differs(bar: Json, table: Json) {
  const columns = table.columns as string[];
  const service = columns.findIndex(c => /^(服务|服務)(名|名称|名稱)?$|^service([ _-]?name)?$/i.test(c.trim()));
  const rate = columns.findIndex(c => /^(错误率|錯誤率|失败率|失敗率|error[ _-]?rate)\s*([（(]?[%％][）)]?)?$/i.test(c.trim()));
  if (service < 0 || rate < 0 || !Array.isArray(bar.items) || String(bar.unit).trim() !== '%') return false;

  // Compare exactly the visible order, including the limit. Never join bare service names across domains.
  const bars = barRows(bar as BarListProps, null);
  const rows = table.rows as unknown[][];
  if (bars.length !== rows.length) return true;
  return rows.some((row, index) => {
    const { label, value } = bars[index];
    if (label.trim() !== String(row[service] ?? '').trim()) return true;
    const cell = row[rate];
    const match = /^([+-]?\d+(?:\.(\d+))?)\s*([%％])?$/.exec(String(cell).trim());
    if (!match) return false;
    const reading = Number(match[1]);
    const tolerance = typeof cell === 'number' ? 0 : 0.5 * 10 ** -(match[2]?.length ?? 0);
    if (Math.abs(value - reading) <= tolerance + 1e-10) return false;
    // Without a unit, services.error_rate can also be the original 0–1 fraction.
    return !!match[3] || /[%％]/.test(columns[rate]) || reading <= 0 || reading > 1 ||
      Math.abs(value / 100 - reading) > 1e-9;
  });
}

/** Only a single pair in a named service ranking implies a shared order. */
export function rankingWarnings({ components }: UiArgs) {
  const warnings = new Set<string>();
  const byId = new Map(components.map(node => [node.id, node]));
  for (const section of components) {
    if (section.component !== 'Section' || !Array.isArray(section.children)) continue;
    const children = section.children.map(id => byId.get(id));
    const bars = children.filter(node => node?.component === 'BarList');
    const tables = children.filter(node => node?.component === 'Table');
    if (bars.length !== 1 || tables.length !== 1) continue;
    const bar = bars[0]!;
    const table = tables[0]!;
    const title = [section.title, bar.title].filter(text => typeof text === 'string').join(' ');
    if (!metric.test(title) || !ranking.test(title)) continue;
    if (table.caption && (typeof table.caption !== 'string' || (!metric.test(table.caption) && !details.test(table.caption)))) continue;
    if (differs(bar, table)) warnings.add(String(table.id));
  }
  return warnings;
}
