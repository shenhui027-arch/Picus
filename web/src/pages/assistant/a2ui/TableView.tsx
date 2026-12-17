import { ArrowDown, ArrowUp, ArrowUpDown, Copy, MessageSquarePlus, Square, SquareCheck, X } from 'lucide-react';
import { useContext, useMemo, useState, type MouseEvent } from 'react';
import { useTranslation } from 'react-i18next';
import { Button, CopyButton, IconButton, Pagination, Popover, PopoverContent, PopoverTrigger, SearchBox } from '../../../ui';
import { useA2uiReply } from './context';
import { RankingWarnings } from './evidence';
import { tableReading } from './format';
import { useSource } from './source';
import { rowTsv, selectedRows, tablePageSize, tableSelectionLimit, visibleRows, type TableCell, type TableSort } from './tableRows';

interface TableProps {
  componentId: string;
  columns: string[];
  rows: TableCell[][];
  caption?: string;
}

function CopyRow({ columns, cells, index }: { columns: string[]; cells: string[]; index: number }) {
  const { t } = useTranslation('assistant', { keyPrefix: 'a2ui.table' });
  const label = t('copyRow', { row: index + 1 });
  return (
    <Popover>
      <PopoverTrigger asChild>
        <IconButton label={label} tooltip={false}><Copy size={14} aria-hidden /></IconButton>
      </PopoverTrigger>
      <PopoverContent align="end" className="max-h-72 w-80 max-w-[calc(100vw-24px)] overflow-auto">
        <div className="flex items-center justify-between gap-2 border-b border-line pb-1 text-[13px] font-medium">
          {label}<CopyButton text={rowTsv(cells)} label={label} showText={false} />
        </div>
        {cells.map((value, c) => (
          <div key={c} className="flex items-center gap-2 pt-1 text-xs">
            <span className="max-w-24 truncate text-muted" title={columns[c]}>{columns[c]}</span>
            <span className="ml-auto truncate tabular-nums" title={value}>{value}</span>
            <CopyButton text={value} label={t('copyCell', { column: columns[c] })} showText={false} />
          </div>
        ))}
      </PopoverContent>
    </Popover>
  );
}

function clickedRow(event: MouseEvent<HTMLTableRowElement>) {
  const target = event.target;
  if (!(target instanceof Element) || !event.currentTarget.contains(target)
    || target.closest('a,button,input,select,textarea,[role="button"],[contenteditable]')) return false;
  const range = window.getSelection();
  return !range || range.isCollapsed || !range.containsNode(event.currentTarget, true);
}

export function TableView({ componentId, columns, rows, caption }: TableProps) {
  const { t, i18n } = useTranslation('assistant');
  const mismatch = useContext(RankingWarnings).has(componentId);
  const { messageId, selection, onSelect } = useA2uiReply();
  const source = useSource(componentId);
  const canAsk = !!(onSelect && messageId && source && rows.length);
  const ref = selection?.ref;
  const own = canAsk && ref?.kind === 'table' && ref.message_id === messageId &&
    ref.step_id === source?.step_id && ref.component_id === source?.component_id;
  const selected = own ? ref.rows ?? [] : [];
  const whole = own && !ref.rows;
  const atLimit = selected.length >= tableSelectionLimit;

  const [query, setQuery] = useState('');
  const [sort, setSort] = useState<TableSort>();
  const [page, setPage] = useState(1);
  const [comparing, setComparing] = useState(false);
  // Another table or chart can replace this draft while we are comparing its rows.
  if (comparing && !selected.length) {
    setComparing(false);
    setPage(1);
  }
  const compare = comparing ? selected : undefined;
  const indices = useMemo(() => visibleRows(rows, columns, query, compare, sort, i18n.language),
    [rows, columns, query, compare, sort, i18n.language]);
  const current = Math.min(page, Math.ceil(indices.length / tablePageSize) || 1);
  const shown = indices.slice((current - 1) * tablePageSize, current * tablePageSize);
  // Decide once for the entire column. Filtering and paging must not shift the readings around.
  const numeric = useMemo(() => columns.map((_, c) => {
    let populated = false;
    for (const row of rows) {
      const value = row[c];
      if (value == null || value === '' || value === '—') continue;
      if (typeof value !== 'number' && !(typeof value === 'string' && /^[-+]?[\d,.]+\s*[%a-zA-Z/]*$/.test(value.trim()))) return false;
      populated = true;
    }
    return populated;
  }), [rows, columns]);

  function toggleSort(column: number) {
    setPage(1);
    setSort(sort?.column !== column ? { column, direction: 'ascending' }
      : sort.direction === 'ascending' ? { column, direction: 'descending' } : undefined);
  }

  function choose(index?: number) {
    if (!onSelect || !source || !messageId) return;
    const ids = index == null ? undefined : selectedRows(selected, index);
    if (ids === selected) return;
    if ((!ids && whole) || ids?.length === 0) {
      onSelect(null);
      return;
    }
    const label = ids ? t('a2ui.table.selected', { count: ids.length }) : t('a2ui.table.all', { count: rows.length });
    const detail = ids ? ids.map(id => columns.map((column, c) =>
      `${column}=${tableReading(String(rows[id][c] ?? ''), column)}`).join(' · ')).join('\n') : columns.join(' · ');
    onSelect({
      ref: { message_id: messageId, step_id: source.step_id, component_id: source.component_id, kind: 'table', ...(ids && { rows: ids }) },
      label: caption ? `${caption} · ${label}` : label,
      detail,
    });
  }

  return (
    <div className="min-w-0 max-w-full overflow-hidden rounded-xl border border-panel-2 bg-bg/45">
      {rows.length > 0 && (
        <div className="flex flex-wrap items-center gap-1.5 border-b border-panel-2 px-2 py-1.5">
          {comparing ? <span className="mr-auto px-1 text-xs text-muted">{t('a2ui.table.selected', { count: selected.length })}</span>
            : <SearchBox className="flex-[1_1_9rem]" value={query} label={t('a2ui.table.filter')} placeholder={t('a2ui.table.filter')}
                onChange={value => { setQuery(value); setPage(1); }} />}
          {selected.length > 0 && (
            <Button size="sm" variant="ghost" aria-pressed={comparing} onClick={() => { setComparing(!comparing); setPage(1); }}>
              {comparing ? t('a2ui.table.back') : t('a2ui.table.compare', { count: selected.length })}
            </Button>
          )}
          {canAsk && (
            <Button size="sm" variant="ghost" aria-pressed={whole} className="aria-pressed:bg-accent-soft aria-pressed:text-accent-fg" onClick={() => choose()}>
              <MessageSquarePlus size={14} aria-hidden />{t('a2ui.table.whole')}
            </Button>
          )}
          {own && <IconButton label={t('a2ui.table.clear')} onClick={() => onSelect?.(null)}><X size={14} aria-hidden /></IconButton>}
          {atLimit && <span role="status" className="basis-full px-1 text-xs text-warn">{t('a2ui.table.limit', { count: tableSelectionLimit })}</span>}
        </div>
      )}
      <div className="overflow-x-auto overscroll-x-contain">
        <table className="w-full border-collapse text-[13px] leading-5">
          {(caption || mismatch) && (
            <caption className="px-3 py-2 text-left text-[13px] font-medium text-fg">
              {caption}
              {mismatch && <span className="block text-xs leading-5 text-warn">{t('a2ui.rankingMismatch')}</span>}
            </caption>
          )}
          <thead className="bg-panel-2/60">
            <tr>
              {canAsk && <th scope="col" className="w-9" />}
              {columns.map((column, c) => {
                const direction = sort?.column === c ? sort.direction : undefined;
                const Icon = !direction ? ArrowUpDown : direction === 'ascending' ? ArrowUp : ArrowDown;
                return (
                  <th key={c} scope="col" aria-sort={direction} className="whitespace-nowrap px-3 py-1 text-xs font-medium text-muted">
                    <button type="button" onClick={() => toggleSort(c)}
                      className={`flex min-h-7 w-full items-center gap-1 rounded-sm hover:text-fg ${numeric[c] ? 'justify-end' : ''}`}>
                      {column}<Icon size={12} aria-hidden className={direction ? 'text-accent-fg' : 'text-dim'} />
                    </button>
                  </th>
                );
              })}
              <th scope="col" className="w-9" />
            </tr>
          </thead>
          <tbody>
            {shown.map(index => {
              const checked = selected.includes(index);
              const disabled = !canAsk || (atLimit && !checked);
              const cells = columns.map((column, c) => tableReading(String(rows[index][c] ?? ''), column));
              return (
                <tr key={index} onClick={event => { if (!disabled && clickedRow(event)) choose(index); }}
                  className={`border-t border-panel-2 motion-fast transition-colors ${disabled ? '' : 'cursor-pointer'} ${checked ? 'bg-accent-soft' : 'hover:bg-panel-2/50'}`}>
                  {canAsk && (
                    <td className="pt-1 pl-1 align-top">
                      <button type="button" role="checkbox" aria-checked={checked} disabled={disabled}
                        aria-label={t('a2ui.table.selectRow', { row: index + 1 })} onClick={() => choose(index)}
                        className="grid size-7 place-items-center rounded-md text-dim hover:text-fg disabled:opacity-40 aria-checked:text-accent-fg">
                        {checked ? <SquareCheck size={15} aria-hidden /> : <Square size={15} aria-hidden />}
                      </button>
                    </td>
                  )}
                  {cells.map((value, c) => (
                    <td key={c} className={`min-w-[4.5em] px-3 py-2 align-top ${numeric[c] ? 'whitespace-nowrap text-right tabular-nums' : ''}`}>
                      <span className="inline-block w-max max-w-64 align-top [overflow-wrap:anywhere]">{value}</span>
                    </td>
                  ))}
                  <td className="pr-1 pt-1 align-top" onClick={event => event.stopPropagation()}>
                    <CopyRow columns={columns} cells={cells} index={index} />
                  </td>
                </tr>
              );
            })}
            {!shown.length && (
              <tr><td colSpan={columns.length + (canAsk ? 2 : 1)} className="px-3 py-4 text-center text-xs text-muted">
                {t(query ? 'a2ui.table.noMatch' : 'a2ui.table.empty')}
              </td></tr>
            )}
          </tbody>
        </table>
      </div>
      {indices.length > tablePageSize && <Pagination page={current} pageSize={tablePageSize} total={indices.length} onPage={setPage} jump />}
    </div>
  );
}
