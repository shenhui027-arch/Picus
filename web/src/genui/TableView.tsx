import { drawRecord } from './drawing';
import { ArrowDown, ArrowUp, ArrowUpDown, Copy, ListFilter, Search, Square, SquareCheck, SquareMinus, X } from 'lucide-react';
import { useContext, useMemo, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { Button, CopyButton, IconButton, Pagination, Popover, PopoverContent, PopoverTrigger, SearchBox, Tooltip } from '../ui';
import { clickedRow, useTableSelection } from './useTableSelection';
import { useLinkedRows } from './linked';
import { useCrossHighlight } from './crossHighlight';
import { useA2uiReply, usePanelState } from './context';
import { RankingWarnings } from './evidence';
import { tableReading } from './format';
import { useSource } from './source';
import { rowTsv, tablePageSize, tableSelectionLimit, visibleRows, type TableCell, type TableSort } from './tableRows';

interface TableProps {
  componentId: string;
  columns: string[];
  rows: TableCell[][];
  title?: string;
  caption?: string;
}

type CellStatusTone = 'ok' | 'warn' | 'bad';

const statusTokens: Record<CellStatusTone, ReadonlySet<string>> = {
  ok: new Set(['ok', 'healthy', 'up', 'running', 'active', 'normal', 'passed', 'pass', 'ready', 'online', '正常', '健康', '成功', '运行中', '在线']),
  warn: new Set(['warn', 'warning', 'degraded', 'slow', 'pending', 'retrying', '告警', '降级', '警告', '待处理', '缓慢']),
  bad: new Set(['bad', 'down', 'error', 'failed', 'fail', 'critical', 'offline', 'unhealthy', 'crash', 'timeout', '异常', '故障', '失败', '离线', '不可用']),
};

const statusPillStyle: Record<CellStatusTone, { pill: string; dot: string }> = {
  ok: { pill: 'bg-ok-soft text-ok', dot: 'bg-ok' },
  warn: { pill: 'bg-warn-soft text-warn', dot: 'bg-warn' },
  bad: { pill: 'bg-bad-soft text-bad-text', dot: 'bg-bad' },
};

function statusCellTone(value: string): CellStatusTone | null {
  const key = value.trim().toLowerCase();
  if (!key || key.length > 16) return null;
  if (statusTokens.ok.has(key)) return 'ok';
  if (statusTokens.warn.has(key)) return 'warn';
  if (statusTokens.bad.has(key)) return 'bad';
  return null;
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

function useTableDisplay({ componentId, columns, rows }: TableProps, selected: number[], locale: string) {
  const [search, setSearch] = usePanelState(componentId, 'search', false);
  const [query, setQuery] = usePanelState(componentId, 'query', '');
  const [savedSort, setSort] = usePanelState<TableSort & { name: string } | undefined>(componentId, 'sort', undefined);
  const [page, setPage] = usePanelState(componentId, 'page', 1);
  // Reordered columns retain their sort only when the same heading is unambiguous.
  let sort = savedSort;
  if (sort && columns[sort.column] !== sort.name) {
    const column = columns.indexOf(sort.name);
    sort = column >= 0 && columns.lastIndexOf(sort.name) === column ? { ...sort, column } : undefined;
    setSort(sort);
  }
  const [comparing, setComparing] = useState(false);
  // Another table or chart can replace this draft while we are comparing its rows.
  if (comparing && !selected.length) {
    setComparing(false);
    setPage(1);
  }
  const compare = comparing ? selected : undefined;
  const indices = useMemo(() => visibleRows(rows, columns, query, compare, sort, locale),
    [rows, columns, query, compare, sort, locale]);
  const current = Math.min(page, Math.ceil(indices.length / tablePageSize) || 1);
  if (current !== page) setPage(current);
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
    setSort(sort?.column !== column ? { column, name: columns[column], direction: 'ascending' }
      : sort.direction === 'ascending' ? { ...sort, direction: 'descending' } : undefined);
  }

  return { search, setSearch, query, setQuery, sort, toggleSort, setPage, comparing, setComparing, indices, current, shown, numeric };
}

function useMessageRows({ componentId, rows }: TableProps, heading?: string) {
  const { t, i18n } = useTranslation('assistant');
  const { messageId, selections, onSelect } = useA2uiReply();
  const source = useSource(componentId);
  const canAsk = !!(onSelect && messageId && source && rows.length);
  const selection = selections?.find(({ ref }) => ref.kind === 'table' && ref.message_id === messageId &&
    ref.step_id === source?.step_id && ref.component_id === source?.component_id &&
    (!ref.rows || (ref.rows.length > 0 && ref.rows.every(i => Number.isInteger(i) && i >= 0 && i < rows.length))));
  const ref = selection?.ref;
  const own = canAsk && ref !== undefined;
  const selected = own ? ref.rows ?? [] : [];
  const whole = own && !ref.rows;
  const atLimit = selected.length >= tableSelectionLimit;

  function commit(ids?: number[]) {
    if (!onSelect || !source || !messageId) return;
    if ((!ids && whole) || ids?.length === 0) {
      onSelect(null, ref);
      return;
    }
    const label = ids ? t('a2ui.table.selected', { count: ids.length }) : t('a2ui.table.all', { count: rows.length });
    const examples = ids?.slice(0, 3).map(id => String(rows[id][0] ?? '').trim()).filter(Boolean);
    onSelect({
      ref: { message_id: messageId, step_id: source.step_id, component_id: source.component_id, kind: 'table', ...(ids && { rows: ids }) },
      label: heading ? `${heading} · ${label}` : label,
      detail: examples?.length ? examples.join(i18n.language.startsWith('zh') ? '、' : ', ') +
        (ids && ids.length > examples.length ? '…' : '') : undefined,
    }, ref);
  }

  const scope = canAsk ? JSON.stringify([messageId, source?.step_id, source?.component_id]) : undefined;
  return { canAsk, scope, own, selected, whole, atLimit, commit };
}

export function TableView(props: TableProps) {
  const { componentId, columns, rows, title, caption } = props;
  const heading = title || caption;
  const { t, i18n } = useTranslation('assistant');
  const linked = useLinkedRows(componentId);
  const { setActiveEntity, matchesEntity } = useCrossHighlight();
  const mismatch = useContext(RankingWarnings).has(componentId);
  const { canAsk, scope, own, selected, whole, atLimit, commit } = useMessageRows(props, heading);
  const { search, setSearch, query, setQuery, sort, toggleSort, setPage, comparing, setComparing, indices, current, shown, numeric } =
    useTableDisplay(props, selected, i18n.language);
  const { body, preview, overflow, choose, cancel, keyDown } =
    useTableSelection({ scope, order: indices, shown, selected, whole, commit });
  const filterable = search || rows.length > tablePageSize;
  const compareLabel = comparing ? t('a2ui.table.back') : t('a2ui.table.compare', { count: selected.length });
  const fade = 'motion-safe:animate-[ui-fade-in_var(--motion-fast)_ease-out]';

  return (
    <div className="min-w-0 max-w-full overflow-hidden picus-a2ui-card picus-a2ui-card--elevated" onContextMenu={cancel} onKeyDown={keyDown}>
      {/* Keep the baseline and hit targets fixed when selection tools appear. */}
      {(heading || canAsk || filterable) && (
        <div className="@container flex min-h-(--row-height) min-w-0 items-center gap-1.5 px-3 py-1.5 text-[13.5px] font-semibold tracking-[-0.01em]">
          {heading && canAsk ? (
            <Tooltip content={<>{heading}<br />{t('a2ui.table.gesture')}</>}>
              <button type="button" aria-pressed={whole} className="min-w-0 truncate rounded px-1 text-left hover:text-selection-ink aria-pressed:text-selection-ink" onClick={() => commit()}>{heading}</button>
            </Tooltip>
          ) : heading ? (
            <span className="min-w-0 px-1 [overflow-wrap:anywhere]">{heading}</span>
          ) : canAsk && (
            <span className="truncate px-1 text-xs font-medium tabular-nums text-muted">{t('a2ui.provenance.count')} {rows.length}</span>
          )}
          <div className="ml-auto flex min-w-0 max-w-[calc(100%-5em)] shrink-0 items-center gap-1.5 empty:hidden">
            {selected.length > 0 && (
              <Button size="sm" variant="ghost" className={`min-w-0 shrink text-selection-ink tabular-nums hover:bg-selection-ink/10 hover:text-selection-ink ${fade}`}
                aria-pressed={comparing} aria-label={compareLabel} title={compareLabel} onClick={() => { setComparing(!comparing); setPage(1); }}>
                <span className={comparing ? 'truncate' : 'truncate @max-[19rem]:hidden'}>{compareLabel}</span>
                {!comparing && <span aria-hidden className="inline-flex items-center gap-1 @[19rem]:hidden"><ListFilter size={14} />{selected.length}</span>}
              </Button>
            )}
            {!comparing && filterable && (
              <IconButton label={t('a2ui.table.filter')} aria-expanded={search} onClick={() => { setSearch(!search); setQuery(''); setPage(1); }}>
                <Search size={15} aria-hidden />
              </IconButton>
            )}
            {own && <IconButton label={t('a2ui.table.clear')} className={fade} onClick={() => commit([])}><X size={14} aria-hidden /></IconButton>}
          </div>
        </div>
      )}
      <div className="grid grid-cols-1 gap-1.5 px-3 pb-2 text-xs empty:hidden">
        {caption && caption !== heading && <span className="px-1 text-muted [overflow-wrap:anywhere]">{caption}</span>}
        {search && !comparing && <SearchBox value={query} label={t('a2ui.table.filter')} placeholder={t('a2ui.table.filter')}
          onChange={value => { setQuery(value); setPage(1); }} />}
        {mismatch && <span className="px-1 leading-5 text-warn">{t('a2ui.rankingMismatch')}</span>}
        {(atLimit || overflow) && <span role="status" className="px-1 text-warn">{t('a2ui.table.limit', { count: tableSelectionLimit })}</span>}
      </div>
      <div className="overflow-x-auto overscroll-x-contain">
        <table aria-label={heading || t('a2ui.table.all', { count: rows.length })} className="w-full border-collapse text-[13px] leading-5">
          <thead className="border-y border-line/80 bg-panel-2/70">
            <tr>
              {canAsk && <th scope="col" className="w-9 pl-1.5">
                <Tooltip content={t('a2ui.table.gesture')}>
                  <button type="button" aria-label={t('a2ui.table.whole')} aria-pressed={whole}
                    className="grid size-7 place-items-center rounded-md text-dim transition-colors duration-[var(--motion-instant,90ms)] hover:text-fg aria-pressed:text-selection-ink" onClick={() => commit()}>
                    {whole ? <SquareCheck size={15} /> : selected.length ? <SquareMinus size={15} /> : <Square size={15} />}
                  </button>
                </Tooltip>
              </th>}
              {columns.map((column, c) => {
                const direction = sort?.column === c ? sort.direction : undefined;
                const Icon = !direction ? ArrowUpDown : direction === 'ascending' ? ArrowUp : ArrowDown;
                return (
                  <th key={c} scope="col" aria-sort={direction} className="whitespace-nowrap px-3.5 py-1.5 text-[11.5px] font-semibold tracking-[0.01em] text-muted">
                    <button type="button" onClick={() => toggleSort(c)}
                      className={`flex min-h-7 w-full items-center gap-1 rounded-sm transition-colors duration-[var(--motion-instant,90ms)] hover:text-fg ${direction ? 'text-fg' : ''} ${numeric[c] ? 'justify-end' : ''}`}>
                      {column}<Icon size={12} aria-hidden className={direction ? 'text-accent-fg' : 'text-dim'} />
                    </button>
                  </th>
                );
              })}
              <th scope="col" className="w-9" />
            </tr>
          </thead>
          <tbody ref={body} data-figure-dragging={preview ? true : undefined} className={preview ? 'select-none' : undefined} onMouseDown={e => { if (canAsk && e.shiftKey && e.button === 0) e.preventDefault(); }}>
            {shown.map((index, position) => {
              const checked = preview ? preview.includes(index) : whole || selected.includes(index);
              const disabled = !canAsk || (atLimit && !checked);
              const cells = columns.map((column, c) => tableReading(String(rows[index][c] ?? ''), column));
              const entityCell = cells.find((val, c) => !numeric[c] && val && val !== '—');
              const crossMatched = !checked && cells.some((val, c) => !numeric[c] && matchesEntity(val));
              return (
                <tr key={index} {...drawRecord(position)} data-figure-row={canAsk || undefined} data-figure-picked={checked || undefined}
                  data-linked={(!checked && linked.has(index)) || undefined}
                  data-cross-highlighted={crossMatched || undefined}
                  onMouseEnter={() => { if (entityCell) setActiveEntity(entityCell); }}
                  onMouseLeave={() => { if (entityCell) setActiveEntity(null); }}
                  onClick={event => { if (!disabled && clickedRow(event)) choose(index, event.shiftKey); }}
                  className={`border-t border-line/60 transition-colors duration-[var(--motion-state,150ms)] data-linked:bg-accent-soft/60 data-linked:outline-1 data-linked:-outline-offset-1 data-linked:outline-dashed data-linked:outline-accent-fg/60 data-[cross-highlighted=true]:bg-info-soft/45 ${disabled ? '' : 'cursor-pointer'} ${checked ? 'bg-selection-ink/[0.07]' : 'hover:bg-panel-2/55'}`}>
                  {canAsk && (
                    <td className="pt-1.5 pl-1.5 align-top">
                      <button type="button" role="checkbox" aria-checked={checked} disabled={disabled}
                        aria-label={t('a2ui.table.selectRow', { row: index + 1 })} onClick={event => choose(index, event.shiftKey)}
                        className="grid size-7 place-items-center rounded-md text-dim transition-colors duration-[var(--motion-instant,90ms)] hover:text-fg disabled:opacity-40 aria-checked:text-selection-ink">
                        {checked ? <SquareCheck size={15} aria-hidden /> : <Square size={15} aria-hidden />}
                      </button>
                    </td>
                  )}
                  {cells.map((value, c) => {
                    const statusTone = !numeric[c] ? statusCellTone(value) : null;
                    return (
                      <td key={c} className={`min-w-[4.5em] px-3.5 py-2.5 align-top ${numeric[c] ? 'whitespace-nowrap text-right tabular-nums' : ''}`}>
                        {statusTone ? (
                          <span className={`inline-flex items-center gap-1.5 rounded-full px-2 py-0.5 text-xs font-medium leading-4 ${statusPillStyle[statusTone].pill}`}>
                            <span className={`size-1.5 shrink-0 rounded-full ${statusPillStyle[statusTone].dot}`} aria-hidden />
                            <span>{value}</span>
                          </span>
                        ) : (
                          <span className="inline-block w-max max-w-64 align-top [overflow-wrap:anywhere]">{value}</span>
                        )}
                      </td>
                    );
                  })}
                  <td data-row-action className="pr-1.5 pt-1.5 align-top" onClick={event => event.stopPropagation()}>
                    <CopyRow columns={columns} cells={cells} index={index} />
                  </td>
                </tr>
              );
            })}
            {!shown.length && (
              <tr><td colSpan={columns.length + (canAsk ? 2 : 1)} className="px-3.5 py-5 text-center text-xs text-muted">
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
