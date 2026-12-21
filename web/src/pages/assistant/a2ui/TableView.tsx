import { ArrowDown, ArrowUp, ArrowUpDown, Copy, Search, Square, SquareCheck, SquareMinus, X } from 'lucide-react';
import { useContext, useLayoutEffect, useMemo, useRef, useState, type MouseEvent } from 'react';
import { useTranslation } from 'react-i18next';
import { Button, CopyButton, IconButton, Pagination, Popover, PopoverContent, PopoverTrigger, SearchBox, Tooltip } from '../../../ui';
import { bindRangeGesture } from '../../../ui/rangeGesture';
import { useLinkedRows } from './linked';
import { useA2uiReply, usePanelState } from './context';
import { RankingWarnings } from './evidence';
import { tableReading } from './format';
import { useSource } from './source';
import { rowRange, rowTsv, selectedRows, tablePageSize, tableSelectionLimit, visibleRows, type TableCell, type TableSort } from './tableRows';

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
  const linked = useLinkedRows(componentId);
  const mismatch = useContext(RankingWarnings).has(componentId);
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

  const body = useRef<HTMLTableSectionElement>(null);
  const anchor = useRef<number | null>(null);
  const [preview, setPreview] = useState<number[]>();
  const [overflow, setOverflow] = useState(false);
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
  const indices = useMemo(() => visibleRows(rows, columns, query, compare, sort, i18n.language),
    [rows, columns, query, compare, sort, i18n.language]);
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

  function choose(index: number, shift: boolean) {
    const start = anchor.current;
    if (shift && start != null && selected.includes(start) && indices.includes(start)) {
      commit(rowRange(indices, selected, start, index));
      return;
    }
    anchor.current = index;
    commit(selectedRows(selected, index));
  }

  function commit(ids?: number[] | null) {
    if (!onSelect || !source || !messageId) return;
    setOverflow(ids === null);
    if (ids === null) return;
    if (ids === selected) return;
    if ((!ids && whole) || ids?.length === 0) {
      onSelect(null, ref);
      return;
    }
    const label = ids ? t('a2ui.table.selected', { count: ids.length }) : t('a2ui.table.all', { count: rows.length });
    const examples = ids?.slice(0, 3).map(id => String(rows[id][0] ?? '').trim()).filter(Boolean);
    onSelect({
      ref: { message_id: messageId, step_id: source.step_id, component_id: source.component_id, kind: 'table', ...(ids && { rows: ids }) },
      label: caption ? `${caption} · ${label}` : label,
      detail: examples?.length ? examples.join(i18n.language.startsWith('zh') ? '、' : ', ') +
        (ids && ids.length > examples.length ? '…' : '') : undefined,
    }, ref);
  }

  useLayoutEffect(() => {
    const host = body.current;
    setPreview(undefined);
    setOverflow(false);
    if (!canAsk || !host) return;
    return bindRangeGesture(host, e => {
      const target = e.target;
      if (!(target instanceof Element) || target.closest('td:last-child,a,input,select,textarea')) return;
      const row = target.closest('tr');
      if (!row || row.parentElement !== host || !shown.length) return;
      const start = shown[row.sectionRowIndex];
      const remove = selected.includes(start);
      let last = start;
      let next: number[] | null | undefined;
      return {
        move(event) {
          // Leave horizontal text selection alone. Start a row gesture only on crossing a row.
          const end = Array.from(host.rows).findIndex(r => event.clientY < r.getBoundingClientRect().bottom);
          const index = shown[end < 0 ? shown.length - 1 : end];
          if (index !== last) {
            last = index;
            next = rowRange(indices, selected, start, last, remove);
            setPreview(next ?? selected);
          }
          return next !== undefined;
        },
        finish(event) {
          setPreview(undefined);
          if (!event || next === undefined) return;
          anchor.current = start;
          commit(next);
        },
      };
    });
  }, [indices, current, selection, canAsk]);

  function cancel(event: MouseEvent) {
    if (!event.altKey || !own) return;
    event.preventDefault();
    const row = event.target instanceof Element ? event.target.closest('tr') : null;
    if (row && row.parentElement === body.current && !whole) {
      const index = shown[row.sectionRowIndex];
      if (selected.includes(index)) commit(selectedRows(selected, index));
    } else onSelect?.(null, ref);
  }

  return (
    <div className="min-w-0 max-w-full overflow-hidden picus-a2ui-card" onContextMenu={cancel}
      onKeyDown={event => {
        if (event.key !== 'Escape' || event.defaultPrevented || !own || event.target instanceof HTMLInputElement) return;
        event.preventDefault();
        event.stopPropagation();
        onSelect?.(null, ref);
      }}>
      {(caption || mismatch || search || rows.length > tablePageSize || own) && (
        <div className="flex flex-wrap items-center gap-1.5 px-2 py-1.5 text-[13px] font-medium">
          {caption && (canAsk
            ? <Tooltip content={t('a2ui.table.gesture')}>
                <button type="button" aria-pressed={whole} className="min-w-0 rounded px-1 text-left [overflow-wrap:anywhere] hover:text-accent-fg aria-pressed:text-accent-fg" onClick={() => commit()}>{caption}</button>
              </Tooltip>
            : <span className="px-1 [overflow-wrap:anywhere]">{caption}</span>)}
          <span className="flex-1" />
          {selected.length > 0 && (
            <Button size="sm" variant="ghost" aria-pressed={comparing} onClick={() => { setComparing(!comparing); setPage(1); }}>
              {comparing ? t('a2ui.table.back') : t('a2ui.table.compare', { count: selected.length })}
            </Button>
          )}
          {!comparing && (search || rows.length > tablePageSize) && (
            <IconButton label={t('a2ui.table.filter')} aria-expanded={search} onClick={() => { setSearch(!search); setQuery(''); setPage(1); }}>
              <Search size={15} aria-hidden />
            </IconButton>
          )}
          {own && <IconButton label={t('a2ui.table.clear')} onClick={() => onSelect?.(null, ref)}><X size={14} aria-hidden /></IconButton>}
          {search && !comparing && <SearchBox className="basis-full" value={query} label={t('a2ui.table.filter')} placeholder={t('a2ui.table.filter')}
            onChange={value => { setQuery(value); setPage(1); }} />}
          {mismatch && <span className="basis-full px-1 text-xs leading-5 text-warn">{t('a2ui.rankingMismatch')}</span>}
          {(atLimit || overflow) && <span role="status" className="basis-full px-1 text-xs text-warn">{t('a2ui.table.limit', { count: tableSelectionLimit })}</span>}
        </div>
      )}
      <div className="overflow-x-auto overscroll-x-contain">
        <table aria-label={caption || t('a2ui.table.all', { count: rows.length })} className="w-full border-collapse text-[13px] leading-5">
          <thead className="bg-panel-2/60">
            <tr>
              {canAsk && <th scope="col" className="w-9 pl-1">
                <Tooltip content={t('a2ui.table.gesture')}>
                  <button type="button" aria-label={t('a2ui.table.whole')} aria-pressed={whole}
                    className="grid size-7 place-items-center rounded-md text-dim hover:text-fg aria-pressed:text-accent-fg" onClick={() => commit()}>
                    {whole ? <SquareCheck size={15} /> : selected.length ? <SquareMinus size={15} /> : <Square size={15} />}
                  </button>
                </Tooltip>
              </th>}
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
          <tbody ref={body} className={preview ? 'select-none' : undefined} onMouseDown={e => { if (canAsk && e.shiftKey && e.button === 0) e.preventDefault(); }}>
            {shown.map(index => {
              const checked = preview ? preview.includes(index) : whole || selected.includes(index);
              const disabled = !canAsk || (atLimit && !checked);
              const cells = columns.map((column, c) => tableReading(String(rows[index][c] ?? ''), column));
              return (
                <tr key={index} data-linked={(!checked && linked.has(index)) || undefined} onClick={event => { if (!disabled && clickedRow(event)) choose(index, event.shiftKey); }}
                  className={`border-t border-panel-2 motion-fast transition-colors data-linked:bg-accent-soft/60 data-linked:outline-1 data-linked:-outline-offset-1 data-linked:outline-dashed data-linked:outline-accent-fg/60 ${disabled ? '' : 'cursor-pointer'} ${checked ? 'bg-accent-soft' : 'hover:bg-panel-2/50'}`}>
                  {canAsk && (
                    <td className="pt-1 pl-1 align-top">
                      <button type="button" role="checkbox" aria-checked={checked} disabled={disabled}
                        aria-label={t('a2ui.table.selectRow', { row: index + 1 })} onClick={event => choose(index, event.shiftKey)}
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
