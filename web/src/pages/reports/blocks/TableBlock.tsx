import { useMemo, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { useChartPick } from '../../../ui/chart/useChartPick';
import { clickedRow, useTableSelection } from '../../../genui/useTableSelection';
import { useTimezone } from '../../../lib/session';
import { Badge, StatusDot, Table, TBody, Td, Th, THead, Tr, type Tone } from '../../../ui';
import { labelVisualLength } from '../../../ui/chart/buildOption';
import { cx } from '../../../ui/cx';
import { formatAbsDateTime, formatExportInstant, formatMetricValue, formatPercentLiteral, formatScaledValue, pickScale } from '../format';
import type { TableBlockData, TableColumn } from '../types';
import { useReportLinks } from './LinkedReport';
import { resolveEffectiveTz } from './MetricBlocks';
import { isActionItemOverdue, isPostmortemActionItemsTable, isPostmortemDisposalTable } from './postmortemTables';
import { usePageRenderContext } from './RichText';

const statusDotTone: Record<string, Tone> = {
  pass: 'ok',
  ok: 'ok',
  healthy: 'ok',
  fixed: 'ok',
  recovered: 'ok',
  done: 'ok',
  succeeded: 'ok',
  approved: 'ok',
  completed: 'ok',
  confirmed: 'ok',
  better: 'info',
  accepted: 'info',
  warn: 'warn',
  warning: 'warn',
  degraded: 'warn',
  affected: 'warn',
  pending: 'warn',
  running: 'warn',
  draft: 'warn',
  open: 'bad',
  fail: 'bad',
  bad: 'bad',
  down: 'bad',
  unhealthy: 'bad',
  critical: 'bad',
  failed: 'bad',
  rejected: 'bad',
  expired: 'bad',
  new: 'bad',
  worse: 'bad',
  high: 'bad',
  medium: 'warn',
  low: 'info',
  p1: 'bad',
  p2: 'warn',
  p3: 'info',
  p4: 'neutral',
  nodata: 'neutral',
  ignored: 'neutral',
  cancelled: 'neutral',
  canceled: 'neutral',
  unknown: 'neutral',
};

const nonNumericTableKeys = new Set(['at', 'finished_at', 'due', 'id', 'device_id', 'rule', 'check_id']);
const nowrapTableCols = new Set([
  'type',
  'kind',
  'owner',
  'status',
  'previous_status',
  'change',
  'at',
  'finished_at',
  'due',
  'severity',
  'level',
  'postmortem',
  'object',
]);
const wideTextTableCols = new Set(['title', 'text', 'root_cause', 'finding', 'summary', 'description', 'incident']);

function isNumericTableValue(val: unknown): boolean {
  if (typeof val === 'number') return Number.isFinite(val);
  if (typeof val !== 'string') return false;
  const trimmed = val.trim();
  if (!trimmed) return false;
  return /^[+\-\u2212]?\d[\d,]*(?:\.\d+)?(?:\s*(?:%|pp|ms|s|min|h|B|KiB|MiB|GiB|TiB|rps|\/s|\/min|x|×))?$/i.test(trimmed);
}

const SCREEN_TABLE_ROW_CAP = 10;

/** Identifiers up to this visual length (CJK counts 2) stay on one line in a table cell. */
const MONO_ID_NOWRAP_MAX = 32;

function useTableCells(blockKey: string | undefined, columns: TableColumn[], rows: Record<string, unknown>[]) {
  const { t } = useTranslation('reports');
  const { t: tInvestigate } = useTranslation('investigate', { useSuspense: false });
  const { staticMode, timezone, exportMeta } = usePageRenderContext();
  const siteTz = useTimezone();
  const effectiveTz = resolveEffectiveTz(exportMeta?.timezone, timezone, siteTz);
  const isActionItems = isPostmortemActionItemsTable(blockKey, columns);
  const isDisposal = isPostmortemDisposalTable(blockKey, columns);

  const numericCols = new Set(
    columns
      .filter(col => {
        if (nonNumericTableKeys.has(col.key)) return false;
        const vals = rows
          .map(r => r[col.key])
          .filter(v => v !== null && v !== undefined && v !== '' && v !== '—' && v !== '-');
        return vals.length > 0 && vals.every(isNumericTableValue);
      })
      .map(col => col.key),
  );

  const errorRateValues = rows
    .map(row => row.error_rate)
    .filter((v): v is number => typeof v === 'number' && Number.isFinite(v));
  const p99Values = rows
    .map(row => row.p99_seconds)
    .filter((v): v is number => typeof v === 'number' && Number.isFinite(v));
  const p99Scale = p99Values.length > 0 ? pickScale(p99Values, 's') : null;

  const columnTitle = (col: { key: string; label?: string }) => {
    const pmHeader = isActionItems || isDisposal
      ? t(`pages.postmortem.columns.${col.key}`, { defaultValue: '' })
      : '';
    const base = pmHeader || col.label || t(`table.columns.${col.key}`, { defaultValue: col.key });
    if (col.key === 'error_rate' && errorRateValues.length > 0) {
      return `${base} (%)`;
    }
    if (col.key === 'p99_seconds' && p99Scale?.unit) {
      return `${base} (${p99Scale.unit})`;
    }
    return base;
  };

  const renderCell = (colKey: string, value: unknown, row: Record<string, unknown>) => {
    if (isActionItems && colKey === 'type' && (value === null || value === undefined || value === '')) {
      return <span className="text-dim">{t('pages.postmortem.noActionType')}</span>;
    }
    if (value === null || value === undefined || value === '') {
      return <span className="text-dim">—</span>;
    }
    if ((colKey === 'at' || colKey === 'finished_at') && (typeof value === 'number' || typeof value === 'string')) {
      const formatted = staticMode ? formatExportInstant(value, effectiveTz || 'UTC') : formatAbsDateTime(value, effectiveTz);
      if (formatted) return formatted;
      // An unparsable time never reaches a printed or exported page as raw text.
      if (isDisposal || staticMode) return '—';
    }
    if (typeof value === 'number') {
      if (colKey === 'error_rate') {
        return formatMetricValue(value, value > 1 ? '%' : 'ratio').replace(/%$/, '');
      }
      if (colKey === 'p99_seconds' && p99Scale) {
        return formatScaledValue(value, p99Scale, false);
      }
      return formatMetricValue(value);
    }
    if (typeof value === 'boolean') {
      return (
        <span className="inline-flex items-center gap-1.5 text-fg">
          <StatusDot tone={value ? 'ok' : 'neutral'} size="xs" />
          <span>{value ? t('table.yes') : t('table.no')}</span>
        </span>
      );
    }
    const text = formatPercentLiteral(String(value));
    if (isActionItems && colKey === 'type') {
      return t(`pages.postmortem.actionTypes.${text.toLowerCase()}`, { defaultValue: text });
    }
    if (isActionItems && colKey === 'due') {
      const overdue = isActionItemOverdue(text, row.status, effectiveTz);
      return (
        <span className="inline-flex flex-wrap items-center gap-1.5 tabular-nums lining-nums">
          <span>{text}</span>
          {overdue && (
            staticMode ? (
              <span className="font-semibold text-bad">{t('pages.postmortem.overdue')}</span>
            ) : (
              <Badge tone="bad">{t('pages.postmortem.overdue')}</Badge>
            )
          )}
        </span>
      );
    }
    if (isDisposal && colKey === 'kind') {
      return t(`pages.postmortem.disposalKinds.${text.toLowerCase()}`, { defaultValue: text });
    }
    if (colKey === 'kind') {
      const kind = text.toLowerCase();
      return t(`kinds.${kind}`, {
        defaultValue: tInvestigate(`rca.kind.${kind}`, { defaultValue: staticMode ? t('table.values.unknown') : text }),
      });
    }
    if (colKey === 'template') {
      return t(`templates.titles.${text}`, { defaultValue: text });
    }
    if (colKey === 'level') {
      return t(`table.values.${text.toLowerCase()}`, { defaultValue: staticMode ? t('table.values.unknown') : text });
    }
    if (colKey === 'status' || colKey === 'previous_status' || colKey === 'change' || colKey === 'severity' || colKey === 'postmortem') {
      const lower = text.toLowerCase();
      const dotTone = statusDotTone[lower] ?? 'neutral';
      if (/^p[1-4]$/.test(lower)) {
        return (
          <span className="inline-flex items-center gap-1.5 text-fg">
            <StatusDot tone={dotTone} size="xs" />
            <span>{text.toUpperCase()}</span>
          </span>
        );
      }
      const fallback = t(`doc.statuses.${lower}`, {
        defaultValue: t(`evidence.state.${lower}`, { defaultValue: staticMode ? t('table.values.unknown') : text }),
      });
      return (
        <span className="inline-flex items-center gap-1.5 text-fg">
          <StatusDot tone={dotTone} size="xs" />
          <span>{t(`table.values.${lower}`, { defaultValue: fallback })}</span>
        </span>
      );
    }
    if (colKey === 'check_id') {
      return t(`table.checks.${text}`, { defaultValue: text });
    }
    return text;
  };

  return { columnTitle, renderCell, numericCols };
}

const reportRowLimit = 256;

function useReportRows(blockKey: string | undefined, rows: Record<string, unknown>[], visibleCount: number) {
  const { t } = useTranslation('assistant', { useSuspense: false });
  const { staticMode, exportMeta } = usePageRenderContext();
  const origin = !staticMode && blockKey && exportMeta?.reportId && exportMeta.version
    ? { id: exportMeta.reportId, version: exportMeta.version, key: blockKey } : undefined;
  const scope = origin && 'report:' + origin.id + ':' + origin.key + ':' + origin.version;
  const pick = useChartPick(scope ?? '');
  const enabled = !!scope && pick.enabled;
  const order = useMemo(() => Array.from({ length: rows.length }, (_, i) => i), [rows]);
  const shown = order.slice(0, visibleCount);
  const selected = [...new Set(pick.items.flatMap(item => {
    if (!origin || item.origin?.id !== origin.id || item.origin.version !== origin.version || item.origin.key !== origin.key ||
      item.slice?.field !== 'rows' || !item.slice.rows.every(i => Number.isInteger(i) && i >= 0 && i < rows.length)) return [];
    return item.slice.rows;
  }))].sort((a, b) => a - b);
  const { rows: linked } = useReportLinks(enabled ? blockKey : undefined, pick.items);
  const selection = useTableSelection({
    scope: enabled ? scope : undefined, order, shown, selected, limit: reportRowLimit, replace: true,
    commit(ids) {
      if (!origin) return;
      if (!ids.length) return pick.clear();
      const host = selection.body.current;
      const label = host?.closest('[data-block-key]')?.getAttribute('aria-label') || origin.key;
      const detail = ids.slice(0, 3).map(index => {
        const text = host?.rows[index]?.innerText.trim().slice(0, 100);
        return '#' + (index + 1) + (text ? ' · ' + text : '');
      }).join(' / ') + (ids.length > 3 ? ' … (' + ids.length + ')' : '');
      // Commit the entire gesture in one store update, so one undo restores the previous group.
      pick.select({ key: 'rows:' + ids.join(','), origin, slice: { field: 'rows', rows: ids }, label, detail });
    },
  });
  return { ...selection, enabled, linked, checked: new Set(selection.preview ?? selected),
    limitNotice: t('a2ui.table.limit', { count: reportRowLimit }) };
}

export function TableBlock({
  data,
  blockKey,
  truncated,
}: {
  data: TableBlockData;
  blockKey?: string;
  truncated?: boolean;
}) {
  const { t } = useTranslation('reports');
  const { staticMode } = usePageRenderContext();
  const [expanded, setExpanded] = useState(false);
  const columns = data.columns ?? [];
  const rows = data.rows ?? [];
  const canCap = !staticMode && rows.length > SCREEN_TABLE_ROW_CAP;
  const visibleRows = canCap && !expanded ? rows.slice(0, SCREEN_TABLE_ROW_CAP) : rows;
  const { columnTitle, renderCell, numericCols } = useTableCells(blockKey, columns, rows);
  const { body, preview, overflow, choose, cancel, keyDown, enabled, linked, checked, limitNotice } =
    useReportRows(blockKey, rows, visibleRows.length);
  if (columns.length === 0 || rows.length === 0) {
    return <p className="m-0 text-[13px] leading-5 text-dim">{t('blocks.emptyTable')}</p>;
  }

  return (
    <div className="flex flex-col gap-1.5" onContextMenu={cancel}>
      <div className="w-full max-w-full overflow-x-auto print:overflow-visible">
        <Table className="text-[13px] leading-5">
          <THead className="border-b border-line-strong bg-transparent text-[13px] font-semibold text-muted">
            <Tr>
              {columns.map(col => (
                <Th
                  key={col.key}
                  className={cx(
                    'px-3 py-2 font-semibold',
                    !staticMode && 'whitespace-nowrap',
                    numericCols.has(col.key) ? 'text-right' : 'text-left',
                  )}
                >
                  {columnTitle(col)}
                </Th>
              ))}
            </Tr>
          </THead>
          <TBody ref={body} className={cx('border-b border-line-strong', preview && 'select-none')}
            onMouseDown={event => { if (enabled && event.shiftKey && event.button === 0) event.preventDefault(); }}>
            {visibleRows.map((row, rowIdx) => (
              <Tr key={rowIdx} className="border-t border-line first:border-t-0 motion-fast transition-colors data-linked:bg-accent-soft/60 data-linked:outline-1 data-linked:-outline-offset-1 data-linked:outline-dashed data-linked:outline-accent-fg/60"
                data-linked={linked.has(rowIdx) && !checked.has(rowIdx) || undefined}
                selected={enabled ? checked.has(rowIdx) : undefined}
                onClick={enabled ? event => { if (clickedRow(event)) choose(rowIdx, event.shiftKey); } : undefined}
                onKeyDown={enabled ? keyDown : undefined}
              >
                {columns.map(col => {
                  const val = row[col.key];
                  const isNumeric = numericCols.has(col.key);
                  const isTime = col.key === 'at' || col.key === 'finished_at' || col.key === 'due';
                  const isNowrap = nowrapTableCols.has(col.key);
                  const isWideText = wideTextTableCols.has(col.key);
                  const isMonoId =
                    col.key === 'device_name' ||
                    col.key === 'device_id' ||
                    col.key === 'host' ||
                    col.key === 'service' ||
                    col.key === 'mount' ||
                    col.key === 'rule' ||
                    col.key === 'id' ||
                    (col.key.endsWith('_id') && col.key !== 'check_id');
                  const rowStatus = typeof row.status === 'string' ? row.status.toLowerCase() : '';
                  const emphasizeMetric =
                    (col.key === 'p99_seconds' || col.key === 'error_rate') &&
                    (rowStatus === 'degraded' || rowStatus === 'down' || rowStatus === 'unhealthy' || rowStatus === 'fail' || rowStatus === 'bad');
                  const metricHighlightClass =
                    rowStatus === 'down' || rowStatus === 'unhealthy' || rowStatus === 'fail' || rowStatus === 'bad'
                      ? 'font-semibold text-bad'
                      : 'font-semibold text-warn';
                  return (
                    <Td
                      key={col.key}
                      className={cx(
                        'h-9 px-3 py-2',
                        !staticMode && isNowrap && 'whitespace-nowrap',
                        !staticMode && isWideText && 'min-w-[160px]',
                        isNumeric
                          ? cx('whitespace-nowrap text-right tabular-nums lining-nums', emphasizeMetric ? metricHighlightClass : 'text-fg')
                          : isTime
                            ? 'whitespace-nowrap text-left tabular-nums lining-nums text-muted'
                            : isMonoId
                              ? cx(
                                  // A long identifier wraps rather than pushing the table past the page.
                                  !(typeof val === 'string' && labelVisualLength(val) > MONO_ID_NOWRAP_MAX) && 'whitespace-nowrap',
                                  'font-mono text-[12px] text-code-fg',
                                )
                              : 'text-muted',
                      )}
                    >
                      {renderCell(col.key, val, row)}
                    </Td>
                  );
                })}
              </Tr>
            ))}
          </TBody>
        </Table>
      </div>
      {overflow && <p role="status" data-export-hide="" className="m-0 text-xs text-warn">{limitNotice}</p>}
      {canCap && (
        <div className="flex items-center justify-between pt-1 print:hidden" data-export-hide="">
          <button
            type="button"
            onClick={() => setExpanded(prev => !prev)}
            className="text-[12px] font-medium text-accent-fg hover:underline"
          >
            {expanded
              ? t('blocks.collapseRows', { shown: SCREEN_TABLE_ROW_CAP })
              : t('blocks.showAllRows', { total: rows.length })}
          </button>
        </div>
      )}
      {(truncated || (typeof data.total === 'number' && data.total > rows.length)) && (
        <p className="m-0 text-[12px] leading-4 text-dim">
          {t('blocks.showingRows', { shown: rows.length, total: data.total ?? rows.length })}
        </p>
      )}
    </div>
  );
}
