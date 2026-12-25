import { ArrowRight, Columns2, Info, SlidersHorizontal, Sparkles } from 'lucide-react';
import { useTranslation } from 'react-i18next';
import { A2uiReplyContext } from '../../../genui/context';
import { isSafeCanvasSpec, VisualCanvasView } from '../../../genui/VisualCanvasView';
import { Badge } from '../../../ui';
import { cx } from '../../../ui/cx';
import { formatMetricValue } from '../format';
import type {
  CompareCardBlockData,
  CompareCardItem,
  ResolvedBlock,
  TableBlockData,
  VisualCanvasBlockData,
  WhatIfBlockData,
  WhatIfControlItem,
  WhatIfMetricItem,
} from '../types';
import { TableBlock } from './CoreBlocks';

const DASH = '—';

function formatScalarOrNull(display: unknown, value: unknown, unit?: string): string {
  if (display !== null && display !== undefined && String(display).trim() !== '') {
    return String(display);
  }
  if (value === null || value === undefined || value === '') {
    return DASH;
  }
  if (typeof value === 'number') {
    return Number.isFinite(value) ? formatMetricValue(value, unit, DASH) : DASH;
  }
  const text = String(value).trim();
  if (!text) return DASH;
  if (unit && !text.endsWith(unit)) {
    return unit === '%' ? `${text}%` : `${text} ${unit}`;
  }
  return text;
}

function deltaToneClass(tone?: string): string {
  switch (tone) {
    case 'ok':
    case 'good':
    case 'positive':
      return 'border-ok-line bg-ok-soft text-ok';
    case 'bad':
    case 'danger':
    case 'negative':
      return 'border-bad-line bg-bad-soft text-bad';
    case 'warn':
    case 'warning':
      return 'border-warn/40 bg-warn-soft text-warn';
    case 'info':
      return 'border-info/35 bg-info-soft text-info';
    default:
      return 'border-line bg-panel-2 text-muted';
  }
}

function whatIfMetricTone(metric: WhatIfMetricItem): 'ok' | 'warn' | 'bad' | 'neutral' {
  if (metric.value === null || metric.value === undefined || !Number.isFinite(metric.value)) {
    return 'neutral';
  }
  const v = metric.value;
  if (metric.invert_tone) {
    if (typeof metric.bad_at === 'number' && v <= metric.bad_at) return 'bad';
    if (typeof metric.warn_at === 'number' && v <= metric.warn_at) return 'warn';
    if (typeof metric.warn_at === 'number' || typeof metric.bad_at === 'number') return 'ok';
    return 'neutral';
  }
  if (typeof metric.bad_at === 'number' && v >= metric.bad_at) return 'bad';
  if (typeof metric.warn_at === 'number' && v >= metric.warn_at) return 'warn';
  if (typeof metric.warn_at === 'number' || typeof metric.bad_at === 'number') return 'ok';
  return 'neutral';
}

const metricCardToneBorder: Record<'ok' | 'warn' | 'bad' | 'neutral', string> = {
  ok: 'border-ok-line/70 bg-ok-soft/30',
  warn: 'border-warn/45 bg-warn-soft/35',
  bad: 'border-bad-line/80 bg-bad-soft/35',
  neutral: 'border-line bg-panel-2/40',
};

const metricValueToneText: Record<'ok' | 'warn' | 'bad' | 'neutral', string> = {
  ok: 'text-ok',
  warn: 'text-warn',
  bad: 'text-bad',
  neutral: 'text-fg',
};

export function hasVisualCanvasContent(data: VisualCanvasBlockData | undefined): boolean {
  if (!data) return false;
  return Boolean(
    (typeof data.html === 'string' && data.html.trim()) ||
      (data.summary_notes && data.summary_notes.length > 0) ||
      (data.rows && data.rows.length > 0) ||
      data.title ||
      data.caption,
  );
}

export function hasCompareCardContent(data: CompareCardBlockData | undefined): boolean {
  if (!data) return false;
  return Boolean((data.items && data.items.length > 0) || (data.rows && data.rows.length > 0));
}

export function hasWhatIfContent(data: WhatIfBlockData | undefined): boolean {
  if (!data) return false;
  const active = data.adjusted ?? data.baseline;
  return Boolean(
    (active?.controls && active.controls.length > 0) ||
      (active?.metrics && active.metrics.length > 0) ||
      (data.rows && data.rows.length > 0),
  );
}

export function FrozenVisualCanvasBlock({
  block,
  staticMode = false,
}: {
  block: ResolvedBlock;
  staticMode?: boolean;
}) {
  const { t } = useTranslation('reports');
  const data = (block.data ?? {}) as VisualCanvasBlockData;
  const title = data.title?.trim() || block.title?.trim() || t('blocks.defaultTitle.visual_canvas');
  const html = typeof data.html === 'string' ? data.html : '';
  const canRenderSandbox =
    !staticMode &&
    Boolean(html.trim()) &&
    isSafeCanvasSpec({ html, css: data.css, script: data.script });

  if (canRenderSandbox) {
    const binding = data.data_binding;
    const bindingSummary = binding
      ? [binding.tool, binding.metric, binding.captured_at].filter(Boolean).join(' · ')
      : '';
    return (
      <div className="flex min-w-0 flex-col gap-2" data-frozen-genui="visual_canvas">
        <A2uiReplyContext.Provider value={{ historical: true }}>
          <div className="picus-a2ui min-w-0 [&_.picus-a2ui-card]:border-line/80 [&_.picus-a2ui-card]:shadow-none">
            <VisualCanvasView
              componentId={block.key}
              title={title}
              subtitle={data.subtitle}
              height={data.height}
              html={html}
              css={data.css}
              script={data.script}
              caption={data.caption}
            />
          </div>
        </A2uiReplyContext.Provider>
        {bindingSummary && (
          <div className="flex items-center justify-between gap-2 px-0.5 text-[11px] text-dim">
            <span className="truncate font-mono">{bindingSummary}</span>
            <span className="shrink-0">{t('frozenGenui.visualCanvas.frozenLabel')}</span>
          </div>
        )}
      </div>
    );
  }

  // Static export or stripped markup fallback: crisp structured summary card with zero scripts/iframes.
  const notes = (data.summary_notes ?? []).filter(n => n.field && n.value);
  const hasTable = Boolean(data.columns?.length && data.rows?.length);

  return (
    <div
      data-frozen-genui="visual_canvas_fallback"
      className="flex min-w-0 flex-col gap-2.5 rounded-lg border border-line bg-panel-2/35 p-3.5"
    >
      <div className="flex flex-wrap items-start justify-between gap-2">
        <div className="flex min-w-0 flex-col gap-0.5">
          <span className="text-[13px] font-semibold leading-5 text-fg [overflow-wrap:anywhere]">{title}</span>
          {data.subtitle && (
            <span className="text-xs leading-4 text-muted [overflow-wrap:anywhere]">{data.subtitle}</span>
          )}
        </div>
        <span className="inline-flex shrink-0 items-center gap-1 rounded-full border border-line bg-panel px-2 py-0.5 text-[11px] font-medium text-muted">
          <Sparkles size={11} aria-hidden className="text-accent-fg" />
          {t('frozenGenui.visualCanvas.staticSummaryBadge')}
        </span>
      </div>

      {data.caption && (
        <p className="m-0 text-xs leading-5 text-muted [overflow-wrap:anywhere]">{data.caption}</p>
      )}

      {notes.length > 0 ? (
        <dl className="m-0 grid grid-cols-1 gap-x-4 gap-y-1.5 border-t border-line/70 pt-2.5 text-xs sm:grid-cols-2">
          {notes.map((note, idx) => (
            <div key={`${note.field}-${idx}`} className="flex min-w-0 items-baseline justify-between gap-2">
              <dt className="shrink-0 text-dim">{note.field}</dt>
              <dd className="m-0 min-w-0 truncate font-medium text-fg [overflow-wrap:anywhere]">{note.value}</dd>
            </div>
          ))}
        </dl>
      ) : hasTable ? (
        <TableBlock
          data={{ columns: data.columns, rows: data.rows, total: data.total } as TableBlockData}
          blockKey={block.key}
          truncated={block.truncated}
        />
      ) : (
        <p className="m-0 text-xs text-dim">{t('frozenGenui.visualCanvas.staticFallbackHint')}</p>
      )}
    </div>
  );
}

export function FrozenCompareCardBlock({ block }: { block: ResolvedBlock }) {
  const { t } = useTranslation('reports');
  const data = (block.data ?? {}) as CompareCardBlockData;
  const items: CompareCardItem[] = data.items ?? [];

  if (items.length === 0) {
    if (data.columns?.length && data.rows?.length) {
      return (
        <TableBlock
          data={{ columns: data.columns, rows: data.rows, total: data.total } as TableBlockData}
          blockKey={block.key}
          truncated={block.truncated}
        />
      );
    }
    return <p className="m-0 text-[13px] text-dim">{t('blocks.missingData')}</p>;
  }

  const leftLabel = data.left_label?.trim() || t('frozenGenui.compareCard.leftDefault');
  const rightLabel = data.right_label?.trim() || t('frozenGenui.compareCard.rightDefault');
  const hasDelta = items.some(it => it.delta !== undefined && it.delta !== null && String(it.delta).trim() !== '');
  const showInnerTitle = Boolean(data.title && data.title.trim() !== (block.title ?? '').trim());

  return (
    <div className="flex min-w-0 flex-col gap-3" data-frozen-genui="compare_card">
      {(showInnerTitle || data.subtitle || data.summary) && (
        <div className="flex flex-col gap-1">
          {showInnerTitle && (
            <div className="flex items-center gap-1.5 text-[13px] font-semibold text-fg">
              <Columns2 size={13} aria-hidden className="shrink-0 text-accent-fg" />
              <span>{data.title}</span>
            </div>
          )}
          {data.subtitle && <p className="m-0 text-xs text-muted">{data.subtitle}</p>}
          {data.summary && (
            <p className="m-0 rounded-md border border-line bg-panel-2/40 px-3 py-2 text-xs leading-5 text-fg/90">
              {data.summary}
            </p>
          )}
        </div>
      )}

      <div className="overflow-x-auto rounded-lg border border-line">
        <table className="w-full border-collapse text-left text-[13px]">
          <thead>
            <tr className="border-b border-line bg-panel-2/55 text-[11px] font-semibold text-dim">
              <th className="px-3 py-2 font-medium">{t('chart.table.metric')}</th>
              <th className="px-3 py-2 text-right font-medium">
                <span className="inline-flex items-center gap-1 rounded bg-panel px-1.5 py-0.5 text-muted">
                  {leftLabel}
                </span>
              </th>
              <th className="px-3 py-2 text-right font-medium">
                <span className="inline-flex items-center gap-1 rounded bg-accent-soft px-1.5 py-0.5 text-accent-text">
                  {rightLabel}
                </span>
              </th>
              {hasDelta && <th className="px-3 py-2 text-right font-medium">{t('blocks.delta')}</th>}
            </tr>
          </thead>
          <tbody className="divide-y divide-line">
            {items.map((item, idx) => {
              const leftText = formatScalarOrNull(item.left_display, item.left, item.unit);
              const rightText = formatScalarOrNull(item.right_display, item.right, item.unit);
              const deltaText =
                item.delta !== null && item.delta !== undefined && String(item.delta).trim() !== ''
                  ? String(item.delta)
                  : DASH;
              return (
                <tr key={`${item.label}-${idx}`} className="transition-colors motion-fast hover:bg-panel-2/30">
                  <td className="px-3 py-2.5 font-medium text-fg [overflow-wrap:anywhere]">{item.label}</td>
                  <td
                    className={cx(
                      'px-3 py-2.5 text-right font-mono text-[12px] tabular-nums lining-nums',
                      leftText === DASH ? 'text-dim' : 'text-muted',
                    )}
                  >
                    {leftText}
                  </td>
                  <td
                    className={cx(
                      'px-3 py-2.5 text-right font-mono text-[12px] font-semibold tabular-nums lining-nums',
                      rightText === DASH ? 'text-dim' : 'text-fg',
                    )}
                  >
                    {rightText}
                  </td>
                  {hasDelta && (
                    <td className="px-3 py-2.5 text-right tabular-nums lining-nums">
                      {deltaText === DASH ? (
                        <span className="text-xs text-dim">{DASH}</span>
                      ) : (
                        <span
                          className={cx(
                            'inline-flex items-center rounded-full border px-2 py-0.5 font-mono text-[11px] font-medium',
                            deltaToneClass(item.tone),
                          )}
                        >
                          {deltaText}
                        </span>
                      )}
                    </td>
                  )}
                </tr>
              );
            })}
          </tbody>
        </table>
      </div>
    </div>
  );
}

export function FrozenWhatIfBlock({ block }: { block: ResolvedBlock }) {
  const { t } = useTranslation('reports');
  const data = (block.data ?? {}) as WhatIfBlockData;
  const isUserAdjusted = data.assumption_source === 'user_adjusted';
  const activeScenario = isUserAdjusted ? (data.adjusted ?? data.baseline) : (data.baseline ?? data.adjusted);
  const controls: WhatIfControlItem[] = activeScenario?.controls ?? [];
  const metrics: WhatIfMetricItem[] = activeScenario?.metrics ?? [];

  const provenanceLabel = isUserAdjusted
    ? t('frozenGenui.whatIf.userAdjustedBadge')
    : t('frozenGenui.whatIf.originalReplyBadge');
  const provenanceDetail =
    data.assumption_note && data.assumption_note.trim() !== provenanceLabel.trim()
      ? data.assumption_note.trim()
      : '';

  if (controls.length === 0 && metrics.length === 0) {
    if (data.columns?.length && data.rows?.length) {
      return (
        <div className="flex min-w-0 flex-col gap-2.5" data-frozen-genui="what_if" data-assumption-source={data.assumption_source ?? 'original_reply'}>
          <WhatIfProvenanceBanner
            isUserAdjusted={isUserAdjusted}
            label={provenanceLabel}
            detail={provenanceDetail}
          />
          <TableBlock
            data={{ columns: data.columns, rows: data.rows, total: data.total } as TableBlockData}
            blockKey={block.key}
            truncated={block.truncated}
          />
        </div>
      );
    }
    return <p className="m-0 text-[13px] text-dim">{t('blocks.missingData')}</p>;
  }

  return (
    <div
      className="flex min-w-0 flex-col gap-3.5"
      data-frozen-genui="what_if"
      data-assumption-source={isUserAdjusted ? 'user_adjusted' : 'original_reply'}
    >
      <WhatIfProvenanceBanner
        isUserAdjusted={isUserAdjusted}
        label={provenanceLabel}
        detail={provenanceDetail}
      />

      {data.subtitle && <p className="m-0 text-xs leading-5 text-muted">{data.subtitle}</p>}

      {controls.length > 0 && (
        <div className="flex flex-col gap-1.5">
          <div className="text-[11px] font-semibold uppercase tracking-wide text-dim">
            {t('frozenGenui.whatIf.parametersTitle')}
          </div>
          <div className="overflow-x-auto rounded-lg border border-line">
            <table className="w-full border-collapse text-left text-xs">
              <thead>
                <tr className="border-b border-line bg-panel-2/50 text-[11px] text-dim">
                  <th className="px-3 py-1.5 font-medium">{t('frozenGenui.whatIf.parameterCol')}</th>
                  {isUserAdjusted && (
                    <th className="px-3 py-1.5 text-right font-medium">{t('frozenGenui.whatIf.baselineCol')}</th>
                  )}
                  <th className="px-3 py-1.5 text-right font-medium">
                    {isUserAdjusted
                      ? t('frozenGenui.whatIf.adjustedCol')
                      : t('frozenGenui.whatIf.assumedValueCol')}
                  </th>
                </tr>
              </thead>
              <tbody className="divide-y divide-line">
                {controls.map((ctrl, idx) => {
                  const valText = formatScalarOrNull(ctrl.display, ctrl.value, ctrl.unit);
                  const baseText = formatScalarOrNull(ctrl.baseline_display, ctrl.baseline_value, ctrl.unit);
                  const changed = Boolean(isUserAdjusted && ctrl.changed);
                  return (
                    <tr
                      key={`${ctrl.key}-${idx}`}
                      className={cx(changed && 'bg-warn-soft/20')}
                    >
                      <td className="px-3 py-2 font-medium text-fg">
                        <span>{ctrl.label || ctrl.key}</span>
                        {changed && (
                          <Badge tone="warn" className="ml-2">
                            {t('frozenGenui.whatIf.changedPill')}
                          </Badge>
                        )}
                      </td>
                      {isUserAdjusted && (
                        <td className="px-3 py-2 text-right font-mono tabular-nums lining-nums text-dim">
                          {baseText}
                        </td>
                      )}
                      <td className="px-3 py-2 text-right font-mono font-semibold tabular-nums lining-nums text-fg">
                        {changed && baseText !== DASH ? (
                          <span className="inline-flex items-center justify-end gap-1.5">
                            <span className="font-normal text-dim line-through">{baseText}</span>
                            <ArrowRight size={11} aria-hidden className="shrink-0 text-warn" />
                            <span className="text-warn">{valText}</span>
                          </span>
                        ) : (
                          valText
                        )}
                      </td>
                    </tr>
                  );
                })}
              </tbody>
            </table>
          </div>
        </div>
      )}

      {metrics.length > 0 && (
        <div className="flex flex-col gap-1.5">
          <div className="text-[11px] font-semibold uppercase tracking-wide text-dim">
            {t('frozenGenui.whatIf.outputsTitle')}
          </div>
          <div className="grid grid-cols-1 gap-2.5 sm:grid-cols-2 lg:grid-cols-3">
            {metrics.map((metric, idx) => {
              const tone = whatIfMetricTone(metric);
              const valText = formatScalarOrNull(metric.display, metric.value, metric.unit);
              const baseText =
                isUserAdjusted && (metric.baseline_display !== undefined || metric.baseline_value !== undefined)
                  ? formatScalarOrNull(metric.baseline_display, metric.baseline_value, metric.unit)
                  : null;
              const diffFromBase = Boolean(baseText && baseText !== valText);
              return (
                <div
                  key={`${metric.label}-${idx}`}
                  className={cx(
                    'flex min-w-0 flex-col gap-1 rounded-lg border px-3 py-2.5 transition-colors motion-fast',
                    metricCardToneBorder[tone],
                  )}
                >
                  <span className="truncate text-[11px] font-medium text-muted" title={metric.label}>
                    {metric.label}
                  </span>
                  <span
                    className={cx(
                      'font-mono text-[18px] font-semibold leading-6 tabular-nums lining-nums',
                      valText === DASH ? 'text-dim' : metricValueToneText[tone],
                    )}
                  >
                    {valText}
                  </span>
                  {diffFromBase && baseText && (
                    <span className="inline-flex items-center gap-1 font-mono text-[11px] tabular-nums text-dim">
                      <span>{t('frozenGenui.whatIf.baselineShort')}</span>
                      <span>{baseText}</span>
                    </span>
                  )}
                </div>
              );
            })}
          </div>
        </div>
      )}

      {data.note && (
        <p className="m-0 border-t border-line/70 pt-2 text-xs leading-5 text-dim [overflow-wrap:anywhere]">
          {data.note}
        </p>
      )}
    </div>
  );
}

function WhatIfProvenanceBanner({
  isUserAdjusted,
  label,
  detail,
}: {
  isUserAdjusted: boolean;
  label: string;
  detail?: string;
}) {
  return (
    <div
      role="status"
      data-whatif-provenance={isUserAdjusted ? 'user_adjusted' : 'original_reply'}
      className={cx(
        'flex flex-wrap items-center gap-2 rounded-lg border px-3 py-2 text-xs leading-5',
        isUserAdjusted
          ? 'border-warn/45 bg-warn-soft/45 text-warn'
          : 'border-line bg-panel-2/65 text-muted',
      )}
    >
      {isUserAdjusted ? (
        <SlidersHorizontal size={13} aria-hidden className="shrink-0" />
      ) : (
        <Info size={13} aria-hidden className="shrink-0" />
      )}
      <span className="font-semibold">{label}</span>
      {detail && <span className="text-[11px] opacity-85">{detail}</span>}
    </div>
  );
}
