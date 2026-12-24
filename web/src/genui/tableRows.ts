import { tableReading } from './format';
import { compareInstant, parseTableInstant, type ParsedInstant } from './instant';

export type TableCell = string | number | boolean | null;
export type TableSort = { column: number; direction: 'ascending' | 'descending' };
export const tableSelectionLimit = 100;
export const tablePageSize = 10;

export function selectedRows(previous: number[], index: number, limit = tableSelectionLimit): number[] {
  if (previous.includes(index)) return previous.filter(row => row !== index);
  if (previous.length >= limit) return previous;
  return [...previous, index].sort((a, b) => a - b);
}

/** A range follows the visible order, but the reference always addresses the saved rows. */
export function rowRange(order: number[], previous: number[], anchor: number, end: number, remove = false, limit = tableSelectionLimit) {
  const first = order.indexOf(anchor);
  const last = order.indexOf(end);
  if (first < 0 || last < 0) return previous;
  const next = new Set(previous);
  for (let i = Math.min(first, last); i <= Math.max(first, last); i++) {
    if (remove) next.delete(order[i]);
    else next.add(order[i]);
    if (next.size > limit) return null;
  }
  return [...next].sort((a, b) => a - b);
}

const timeFactors = new Map([
  ['ns', 1e-6], ['μs', 1e-3], ['µs', 1e-3], ['us', 1e-3], ['ms', 1], ['s', 1000], ['min', 60000],
]);

type MeasuredKey =
  | { unit: 'date'; instant: ParsedInstant }
  | { unit: string; value: number };

function measure(text: string, percentColumn: boolean): MeasuredKey | string | null {
  if (!text || /^(?:—|--|n\/a)$/i.test(text)) return null;
  const instant = parseTableInstant(text);
  if (instant) return { unit: 'date', instant };
  const m = /^([+-]?(?:(?:\d{1,3}(?:,\d{3})+|\d+)(?:\.\d+)?|\.\d+))\s*([a-zA-Zµμ/]+|[%％次条])?$/.exec(text);
  if (!m) return text;
  const unit = m[2] ?? (percentColumn ? '%' : '');
  const factor = timeFactors.get(unit);
  const value = Number(m[1].replaceAll(',', '')) * (factor ?? 1);
  if (!Number.isFinite(value) || (Number.isInteger(value) && !Number.isSafeInteger(value))) return text;
  return { unit: factor ? 'duration' : unit.replace('％', '%'), value };
}

/** Only order by magnitude when every populated cell has a compatible unit. Keep missing cells last. */
function orderRows(rows: number[], source: TableCell[][], columns: string[], sort: TableSort, locale: string) {
  const { column, direction } = sort;
  const percentColumn = /[%％]\s*[)）\]]?$/.test(columns[column].trim());
  const keys = rows.map(index => {
    const text = String(source[index][column] ?? '').trim();
    return { index, text, key: measure(text, percentColumn) };
  });
  const first = keys.find(item => item.key != null)?.key;
  const numeric = first && typeof first !== 'string'
    && keys.every(({ key }) => !key || (typeof key !== 'string' && key.unit === first.unit));
  const collator = new Intl.Collator(locale, { numeric: true, sensitivity: 'base' });
  const sign = direction === 'ascending' ? 1 : -1;
  keys.sort((a, b) => {
    if (a.key === null || b.key === null) return Number(a.key === null) - Number(b.key === null);
    if (numeric && typeof a.key !== 'string' && typeof b.key !== 'string') {
      if ('instant' in a.key && 'instant' in b.key) return sign * compareInstant(a.key.instant, b.key.instant);
      if ('value' in a.key && 'value' in b.key) return sign * (a.key.value - b.key.value);
    }
    return sign * collator.compare(a.text, b.text);
  });
  return keys.map(item => item.index);
}

/** Keep indices into the original response through filtering, comparison, sorting and paging. */
export function visibleRows(rows: TableCell[][], columns: string[], query: string, compare: number[] | undefined, sort: TableSort | undefined, locale: string) {
  const needle = query.trim().toLowerCase();
  const indices = compare ?? [];
  if (!compare) {
    rows.forEach((row, index) => {
      if (!needle || row.some((value, c) => {
        const raw = String(value ?? '');
        if (raw.toLowerCase().includes(needle)) return true;
        // Only formatted percentages and missing readings can differ from the raw cell.
        return (!raw.trim() || raw.includes('%') || /[%％]/.test(columns[c])) && tableReading(raw, columns[c]).toLowerCase().includes(needle);
      })) indices.push(index);
    });
  }
  return sort ? orderRows(indices, rows, columns, sort, locale) : indices;
}

export function rowTsv(cells: string[]): string {
  return cells.map(value => /["\t\n\r]/.test(value) ? '"' + value.replaceAll('"', '""') + '"' : value).join('\t');
}
