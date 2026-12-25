import { ArrowRight, ArrowUpRight, RotateCcw, SlidersHorizontal, Sparkles } from 'lucide-react';
import {
  createContext,
  useCallback,
  useContext,
  useEffect,
  useId,
  useLayoutEffect,
  useMemo,
  useRef,
  useState,
  type CSSProperties,
  type KeyboardEvent,
  type ReactNode,
} from 'react';
import { useTranslation } from 'react-i18next';
import { formatPercentLiteral } from '../lib/format';
import { useA2uiReply, usePanelState } from './context';
import { useCrossHighlight } from './crossHighlight';
import { drawRecord } from './drawing';
import { EvidenceContext } from './evidence';
import { useFigureRows } from './figureTarget';
import { actionMessage, isObject, reportUnit, resolveActionIntentPath, statReading, type ActionIntent, type UiAction } from './format';
import { IconView, icons } from './icons';
import { evaluateSafeExpr } from './safeExpr';
import { SourceContext, useSource } from './source';

type Tone = 'good' | 'warn' | 'bad' | 'neutral';
type CellValue = string | number | boolean | null;

/* -------------------------------------------------------------------------- */
/*  1. ViewSwitch                                                             */
/* -------------------------------------------------------------------------- */

export interface ViewSwitchOption {
  label: string;
  value: string;
  badge?: string;
  child: string;
}

export interface ViewSwitchProps {
  componentId: string;
  title?: string;
  variant?: 'segmented' | 'pills';
  defaultValue?: string;
  options: ViewSwitchOption[];
  renderChild: (id: string) => ReactNode;
}

export interface SegmentThumbRect {
  left: number;
  top: number;
  width: number;
  height: number;
}

export function readSegmentThumbRect(
  button: Pick<HTMLElement, 'offsetLeft' | 'offsetTop' | 'offsetWidth' | 'offsetHeight'> | null | undefined,
): SegmentThumbRect | null {
  if (!button) return null;
  const { offsetLeft: left, offsetTop: top, offsetWidth: width, offsetHeight: height } = button;
  if (width <= 0 || height <= 0) return null;
  return { left, top, width, height };
}

export function segmentThumbStyle(thumb: SegmentThumbRect): CSSProperties {
  return {
    transform: `translate(${thumb.left}px, ${thumb.top}px)`,
    width: `${thumb.width}px`,
    height: `${thumb.height}px`,
  };
}

export function resolveViewSwitchValue(
  options: readonly Pick<ViewSwitchOption, 'value'>[],
  defaultValue?: string,
  current?: string,
): string {
  if (current && options.some(o => o.value === current)) return current;
  if (defaultValue && options.some(o => o.value === defaultValue)) return defaultValue;
  return options[0]?.value ?? '';
}

export function ViewSwitchView({
  componentId,
  title,
  variant = 'segmented',
  defaultValue,
  options,
  renderChild,
}: ViewSwitchProps) {
  const { t } = useTranslation('assistant');
  const baseId = useId();
  const initial = useMemo(() => resolveViewSwitchValue(options, defaultValue), [options, defaultValue]);
  const [stored, setStored] = usePanelState<string>(componentId, 'value', initial);
  const activeValue = resolveViewSwitchValue(options, defaultValue, stored);
  const activeOption = options.find(o => o.value === activeValue) ?? options[0];

  const listRef = useRef<HTMLDivElement | null>(null);
  const tabRefs = useRef(new Map<string, HTMLButtonElement | null>());
  const [thumb, setThumb] = useState<SegmentThumbRect | null>(null);

  const measureThumb = useCallback(() => {
    if (variant !== 'segmented') return;
    const next = readSegmentThumbRect(tabRefs.current.get(activeValue));
    if (!next) {
      setThumb(null);
      return;
    }
    setThumb(prev =>
      prev &&
      prev.left === next.left &&
      prev.top === next.top &&
      prev.width === next.width &&
      prev.height === next.height
        ? prev
        : next,
    );
  }, [variant, activeValue]);

  useLayoutEffect(() => {
    measureThumb();
    const container = listRef.current;
    if (variant !== 'segmented' || !container || typeof ResizeObserver === 'undefined') return;
    const observer = new ResizeObserver(measureThumb);
    observer.observe(container);
    return () => observer.disconnect();
  }, [measureThumb, variant, options]);

  function onTabKeyDown(event: KeyboardEvent<HTMLButtonElement>, index: number) {
    let nextIndex = -1;
    if (event.key === 'ArrowRight') nextIndex = (index + 1) % options.length;
    else if (event.key === 'ArrowLeft') nextIndex = (index - 1 + options.length) % options.length;
    else if (event.key === 'Home') nextIndex = 0;
    else if (event.key === 'End') nextIndex = options.length - 1;
    if (nextIndex < 0) return;
    event.preventDefault();
    const target = options[nextIndex];
    if (!target) return;
    setStored(target.value);
    tabRefs.current.get(target.value)?.focus();
  }

  return (
    <div className="flex min-w-0 flex-col gap-2.5">
      <div className="flex min-w-0 flex-wrap items-center justify-between gap-2">
        {title && <span className="min-w-0 text-[13px] font-semibold leading-5 text-fg [overflow-wrap:anywhere]">{title}</span>}
        <div
          ref={listRef}
          role="tablist"
          aria-label={title || t('a2ui.interactive.viewSwitch', { defaultValue: '视图切换' })}
          className={
            variant === 'segmented'
              ? 'relative inline-flex max-w-full flex-wrap items-center gap-0.5 rounded-lg border border-line bg-panel-2/75 p-0.5'
              : 'inline-flex max-w-full flex-wrap items-center gap-1.5'
          }
        >
          {variant === 'segmented' && thumb && (
            <span
              aria-hidden
              className="ui-segment-thumb pointer-events-none absolute top-0 left-0 rounded-[6px] transition-[transform,width,height] duration-[var(--motion-state,150ms)] ease-[var(--ease-smooth)]"
              style={segmentThumbStyle(thumb)}
            />
          )}
          {options.map((opt, index) => {
            const selected = opt.value === activeValue;
            const tabId = `${baseId}-tab-${index}`;
            const panelId = `${baseId}-panel-${index}`;
            return (
              <button
                key={opt.value}
                ref={node => {
                  tabRefs.current.set(opt.value, node);
                }}
                id={tabId}
                type="button"
                role="tab"
                aria-selected={selected}
                aria-controls={panelId}
                tabIndex={selected ? 0 : -1}
                onClick={() => setStored(opt.value)}
                onKeyDown={event => onTabKeyDown(event, index)}
                className={
                  variant === 'segmented'
                    ? `relative z-10 inline-flex min-h-7 items-center gap-1.5 rounded-[6px] px-2.5 py-1 text-xs font-medium transition-colors duration-[var(--motion-state,150ms)] ${
                        selected
                          ? thumb
                            ? 'text-fg'
                            : 'ui-segment-thumb text-fg'
                          : 'text-muted hover:text-fg'
                      }`
                    : `inline-flex min-h-7 items-center gap-1.5 rounded-full border px-3 py-1 text-xs font-medium transition-colors duration-[var(--motion-state,150ms)] ${
                        selected
                          ? 'border-accent-fg/45 bg-accent-soft text-accent-fg'
                          : 'border-line bg-panel text-muted hover:border-line-strong hover:text-fg'
                      }`
                }
              >
                <span>{opt.label}</span>
                {opt.badge && (
                  <span
                    className={`rounded-full px-1.5 py-px text-[10px] font-medium tabular-nums ${
                      selected
                        ? 'bg-accent-soft text-accent-fg'
                        : 'bg-panel-2 text-dim'
                    }`}
                  >
                    {opt.badge}
                  </span>
                )}
              </button>
            );
          })}
        </div>
      </div>

      {activeOption && (
        <div
          key={activeOption.value}
          id={`${baseId}-panel-${options.findIndex(o => o.value === activeOption.value)}`}
          role="tabpanel"
          aria-labelledby={`${baseId}-tab-${options.findIndex(o => o.value === activeOption.value)}`}
          className="ui-swap min-w-0"
        >
          {renderChild(activeOption.child)}
        </div>
      )}
    </div>
  );
}

/* -------------------------------------------------------------------------- */
/*  2. CompareCard                                                            */
/* -------------------------------------------------------------------------- */

export interface CompareItem {
  label: string;
  left: CellValue;
  right: CellValue;
  delta?: string;
  unit?: string;
  tone?: Tone;
}

export interface CompareCardProps {
  componentId: string;
  title: string;
  subtitle?: string;
  leftLabel: string;
  rightLabel: string;
  items: CompareItem[];
  summary?: string;
}

const deltaBadgeClass: Record<Tone, string> = {
  good: 'bg-ok-soft text-ok border-ok-line/60',
  warn: 'bg-warn-soft text-warn border-warn/30',
  bad: 'bg-bad-soft text-bad-text border-bad-line/70',
  neutral: 'bg-panel-2 text-muted border-line',
};

function formatCompareCell(value: CellValue, unit?: string): string {
  if (value === null || value === undefined) return '—';
  const raw = String(value).trim();
  if (!raw) return '—';
  if (unit?.trim()) {
    const { reading, suffix } = statReading(raw, unit);
    return reading + suffix;
  }
  return formatPercentLiteral(raw) || '—';
}

export function CompareCardView({
  componentId,
  title,
  subtitle,
  leftLabel,
  rightLabel,
  items,
  summary,
}: CompareCardProps) {
  const { t } = useTranslation('assistant');
  const target = useFigureRows(componentId, title, 'items', items.map((_, i) => i));
  const { setActiveEntity, matchesEntity } = useCrossHighlight();
  const hasDelta = items.some(item => !!item.delta?.trim());

  return (
    <div {...target.frame} className="min-w-0 overflow-hidden picus-a2ui-card picus-a2ui-card--elevated">
      <div className="flex flex-wrap items-start justify-between gap-2 border-b border-line px-3.5 py-2.5">
        <div className="flex min-w-0 flex-col gap-0.5">
          <span className="text-[13px] font-semibold leading-5 text-fg [overflow-wrap:anywhere]">{title}</span>
          {subtitle && <span className="text-xs leading-4 text-muted [overflow-wrap:anywhere]">{subtitle}</span>}
        </div>
        <div className="flex shrink-0 items-center gap-1.5 text-[11px] font-medium">
          <span className="rounded-full border border-line bg-panel-2/80 px-2 py-0.5 text-muted">{leftLabel}</span>
          <span className="text-dim" aria-hidden>→</span>
          <span className="rounded-full border border-info/35 bg-info-soft px-2 py-0.5 text-info">{rightLabel}</span>
        </div>
      </div>

      <div className="overflow-x-auto">
        <div
          className={`grid min-w-[20rem] items-center gap-x-3 border-b border-line/75 bg-panel-2/40 px-3.5 py-1.5 text-[11px] font-medium text-muted ${
            hasDelta
              ? 'grid-cols-[minmax(6rem,1.4fr)_minmax(4.5rem,1fr)_minmax(4.5rem,1fr)_minmax(4.5rem,auto)]'
              : 'grid-cols-[minmax(6rem,1.4fr)_minmax(4.5rem,1fr)_minmax(4.5rem,1fr)]'
          }`}
        >
          <span>{t('a2ui.interactive.metric', { defaultValue: '指标项' })}</span>
          <span className="text-right">{leftLabel}</span>
          <span className="text-right">{rightLabel}</span>
          {hasDelta && <span className="text-right">{t('a2ui.interactive.delta', { defaultValue: '变化' })}</span>}
        </div>

        <ul className="m-0 list-none divide-y divide-line/65 p-0">
          {items.map((item, index) => {
            const tone: Tone = item.tone ?? 'neutral';
            const highlighted = matchesEntity(item.label);
            return (
              <li
                key={index}
                {...drawRecord(index)}
                {...target.row(index)}
                data-cross-highlighted={highlighted || undefined}
                onMouseEnter={() => setActiveEntity(item.label)}
                onMouseLeave={() => setActiveEntity(null)}
                className={`grid min-w-[20rem] items-center gap-x-3 px-3.5 py-2.5 text-[13px] leading-5 transition-colors duration-[var(--motion-instant,90ms)] hover:bg-panel-2/45 data-[cross-highlighted=true]:bg-info-soft/45 ${
                  hasDelta
                    ? 'grid-cols-[minmax(6rem,1.4fr)_minmax(4.5rem,1fr)_minmax(4.5rem,1fr)_minmax(4.5rem,auto)]'
                    : 'grid-cols-[minmax(6rem,1.4fr)_minmax(4.5rem,1fr)_minmax(4.5rem,1fr)]'
                }`}
              >
                <span className="min-w-0 font-medium text-fg [overflow-wrap:anywhere]">{item.label}</span>
                <span className="text-right tabular-nums text-muted [overflow-wrap:anywhere]">
                  {formatCompareCell(item.left, item.unit)}
                </span>
                <span className="text-right font-medium tabular-nums text-fg [overflow-wrap:anywhere]">
                  {formatCompareCell(item.right, item.unit)}
                </span>
                {hasDelta && (
                  <span className="flex justify-end">
                    {item.delta?.trim() ? (
                      <span
                        className={`inline-flex items-center rounded-full border px-2 py-px text-[11px] font-medium tabular-nums ${deltaBadgeClass[tone]}`}
                      >
                        {item.delta.trim()}
                      </span>
                    ) : (
                      <span className="text-xs text-dim">—</span>
                    )}
                  </span>
                )}
              </li>
            );
          })}
        </ul>
      </div>

      {summary && (
        <div className="border-t border-line bg-panel-2/35 px-3.5 py-2 text-xs leading-5 text-muted [overflow-wrap:anywhere]">
          {summary}
        </div>
      )}
    </div>
  );
}

/* -------------------------------------------------------------------------- */
/*  3. ActionBar                                                              */
/* -------------------------------------------------------------------------- */

export interface ActionBarItem {
  label: string;
  detail?: string;
  icon?: string;
  variant?: 'primary' | 'default';
  action?: {
    event: {
      name: string;
      userMessage?: string;
      context?: Record<string, unknown>;
    };
  };
  intent?: ActionIntent;
  target?: string;
}

export interface ActionBarProps {
  componentId: string;
  title?: string;
  items: ActionBarItem[];
}

export function buildActionBarMessage(
  item: ActionBarItem,
  source?: { step_id: number; component_id: string },
  evidence: NonNullable<UiAction['source']>['evidence'] = [],
): string {
  if (!item.action) return '';
  const event = item.action.event;
  const label =
    typeof event.userMessage === 'string' && event.userMessage.trim()
      ? event.userMessage.trim()
      : item.label.trim() || event.name;
  const context = isObject(event.context) ? event.context : {};
  return actionMessage({
    name: event.name,
    label,
    context,
    ...(source && { source: { ...source, evidence } }),
  });
}

export function ActionBarView({ componentId, title, items }: ActionBarProps) {
  const { onAction, onNavigate, historical } = useA2uiReply();
  const source = useSource(componentId);
  const sourceCtx = useContext(SourceContext);
  const snapshots = useContext(EvidenceContext);

  function trigger(item: ActionBarItem, intentPath: string | null) {
    if (intentPath) {
      onNavigate?.(intentPath);
      return;
    }
    if (historical || !onAction || !item.action) return;
    const evidence = [...snapshots].map(([cid, snap]) => ({
      component_id: sourceCtx?.originals.get(cid) ?? cid,
      start: snap.start,
      end: snap.end,
      source: snap.source,
    }));
    onAction(buildActionBarMessage(item, source, evidence));
  }

  return (
    <div className="flex min-w-0 flex-col gap-2">
      {title && <span className="text-xs font-medium text-muted [overflow-wrap:anywhere]">{title}</span>}
      <div className="flex flex-wrap gap-2">
        {items.map((item, index) => {
          const primary = item.variant === 'primary';
          const intentPath = item.intent ? resolveActionIntentPath(item.intent, item.target) : null;
          const itemDisabled = intentPath ? !onNavigate : !!historical || !onAction || !item.action;
          const CueIcon = intentPath ? ArrowUpRight : ArrowRight;
          return (
            <button
              key={index}
              type="button"
              disabled={itemDisabled}
              data-action-intent={intentPath ? item.intent : undefined}
              data-intent-path={intentPath ?? undefined}
              onClick={() => trigger(item, intentPath)}
              className={`group flex min-w-[min(12rem,100%)] flex-1 items-center gap-2.5 rounded-xl border px-3 py-2.5 text-left transition-all duration-[var(--motion-state,150ms)] ease-[var(--ease-smooth)] disabled:cursor-not-allowed disabled:opacity-55 ${
                primary
                  ? 'border-accent-fg/45 bg-accent-soft/80 text-fg enabled:hover:border-accent-fg/75 enabled:hover:bg-accent-soft'
                  : 'border-line bg-panel text-fg enabled:hover:border-line-strong enabled:hover:bg-panel-2/65'
              }`}
            >
              {item.icon && (
                <span
                  className={`flex size-7 shrink-0 items-center justify-center rounded-lg ${
                    primary ? 'bg-accent-fg/15 text-accent-fg' : 'bg-panel-2 text-muted group-hover:text-fg'
                  }`}
                >
                  {icons[item.icon] ? <IconView name={item.icon} size={15} inherit /> : <Sparkles size={15} aria-hidden />}
                </span>
              )}
              <span className="flex min-w-0 flex-1 flex-col gap-0.5">
                <span className="text-[13px] font-medium leading-4 text-fg [overflow-wrap:anywhere]">
                  {item.label}
                </span>
                {item.detail && (
                  <span className="text-xs leading-4 text-muted [overflow-wrap:anywhere]">{item.detail}</span>
                )}
              </span>
              <CueIcon
                size={14}
                aria-hidden
                className={`shrink-0 transition-transform duration-[var(--motion-state,150ms)] ${
                  primary ? 'text-accent-fg' : 'text-dim group-hover:text-fg'
                } ${intentPath ? 'group-enabled:group-hover:translate-x-0.5 group-enabled:group-hover:-translate-y-0.5' : 'group-enabled:group-hover:translate-x-0.5'}`}
              />
            </button>
          );
        })}
      </div>
    </div>
  );
}

/* -------------------------------------------------------------------------- */
/*  4. WhatIf (Safe Declarative Formula Simulator)                            */
/* -------------------------------------------------------------------------- */

export interface WhatIfControl {
  key: string;
  label: string;
  min: number;
  max: number;
  step?: number;
  value: number;
  unit?: string;
}

export interface WhatIfMetric {
  label: string;
  expr: string;
  unit?: string;
  max?: number;
  warnAt?: number;
  badAt?: number;
  invertTone?: boolean;
}

export interface WhatIfSummaryPair {
  kind: 'control' | 'metric';
  label: string;
  baselineDisplay: string;
  currentDisplay: string;
}

export interface WhatIfOverrideSnapshot {
  messageId?: number;
  stepId: number;
  componentId: string;
  title?: string;
  values: Record<string, number>;
  defaults: Record<string, number>;
  changed: boolean;
  summaryPairs: WhatIfSummaryPair[];
}

export interface WhatIfOverridesRegistry {
  report: (snapshot: WhatIfOverrideSnapshot) => void;
}

export const WhatIfOverridesContext = createContext<WhatIfOverridesRegistry | null>(null);

export interface WhatIfProps {
  componentId: string;
  title: string;
  subtitle?: string;
  controls: WhatIfControl[];
  metrics: WhatIfMetric[];
  note?: string;
  onValuesChange?: (snapshot: WhatIfOverrideSnapshot) => void;
}

export type WhatIfTone = 'ok' | 'warn' | 'bad' | 'neutral';

export function computeWhatIfTone(
  value: number | null,
  warnAt?: number,
  badAt?: number,
  invertTone = false,
): WhatIfTone {
  if (value === null || !Number.isFinite(value)) return 'neutral';
  if (warnAt === undefined && badAt === undefined) return 'neutral';
  if (invertTone) {
    if (badAt !== undefined && value <= badAt) return 'bad';
    if (warnAt !== undefined && value <= warnAt) return 'warn';
    return 'ok';
  }
  if (badAt !== undefined && value >= badAt) return 'bad';
  if (warnAt !== undefined && value >= warnAt) return 'warn';
  return 'ok';
}

export function defaultControlStep(min: number, max: number, step?: number): number {
  if (typeof step === 'number' && Number.isFinite(step) && step > 0) return step;
  const span = max - min;
  if (span >= 10 && Number.isInteger(min) && Number.isInteger(max)) return 1;
  const auto = Number((span / 100).toPrecision(2));
  return auto > 0 ? auto : 0.01;
}

export function formatWhatIfNumber(value: number | null, unit?: string): string {
  if (value === null || !Number.isFinite(value)) return '—';
  const normalized = Object.is(value, -0) ? 0 : value;
  const abs = Math.abs(normalized);
  const formatted = Number.isInteger(normalized)
    ? String(normalized)
    : abs >= 100
      ? normalized.toFixed(1).replace(/\.0$/, '')
      : normalized.toFixed(2).replace(/\.?0+$/, '');
  const suffix = reportUnit(unit, false) ?? '';
  if (!suffix) return formatted;
  return suffix === '%' ? `${formatted}%` : `${formatted} ${suffix}`;
}

const whatIfToneStyles: Record<WhatIfTone, { badge: string; bar: string; dot: string; label: string }> = {
  ok: { badge: 'bg-ok-soft text-ok border-ok-line/60', bar: 'bg-ok', dot: 'bg-ok', label: '正常' },
  warn: { badge: 'bg-warn-soft text-warn border-warn/35', bar: 'bg-warn', dot: 'bg-warn', label: '预警' },
  bad: { badge: 'bg-bad-soft text-bad-text border-bad-line/70', bar: 'bg-bad', dot: 'bg-bad', label: '超限' },
  neutral: { badge: 'bg-panel-2 text-muted border-line', bar: 'bg-info', dot: 'bg-line-strong', label: '参考' },
};

function buildDefaults(controls: WhatIfControl[]): Record<string, number> {
  const map: Record<string, number> = {};
  for (const c of controls) {
    map[c.key] = Math.max(c.min, Math.min(c.max, c.value));
  }
  return map;
}

export function buildWhatIfOverrideSnapshot({
  messageId,
  stepId,
  componentId,
  title,
  controls,
  metrics,
  values,
  defaults,
}: {
  messageId?: number;
  stepId: number;
  componentId: string;
  title?: string;
  controls: readonly WhatIfControl[];
  metrics: readonly WhatIfMetric[];
  values: Record<string, number>;
  defaults: Record<string, number>;
}): WhatIfOverrideSnapshot {
  const summaryPairs: WhatIfSummaryPair[] = [];
  let changed = false;

  for (const c of controls) {
    const base = defaults[c.key] ?? Math.max(c.min, Math.min(c.max, c.value));
    const current = values[c.key] ?? base;
    if (Math.abs(current - base) > 1e-9) {
      changed = true;
      summaryPairs.push({
        kind: 'control',
        label: c.label,
        baselineDisplay: formatWhatIfNumber(base, c.unit),
        currentDisplay: formatWhatIfNumber(current, c.unit),
      });
    }
  }

  if (changed) {
    for (const metric of metrics) {
      const baseVal = evaluateSafeExpr(metric.expr, defaults);
      const currVal = evaluateSafeExpr(metric.expr, values);
      const differs =
        (baseVal === null) !== (currVal === null)
        || (baseVal !== null && currVal !== null && Math.abs(baseVal - currVal) > 1e-9);
      if (differs) {
        summaryPairs.push({
          kind: 'metric',
          label: metric.label,
          baselineDisplay: formatWhatIfNumber(baseVal, metric.unit),
          currentDisplay: formatWhatIfNumber(currVal, metric.unit),
        });
      }
    }
  }

  return {
    messageId,
    stepId,
    componentId,
    title,
    values: { ...values },
    defaults: { ...defaults },
    changed,
    summaryPairs,
  };
}

export function WhatIfView({ componentId, title, subtitle, controls, metrics, note, onValuesChange }: WhatIfProps) {
  const { t } = useTranslation('assistant');
  const { messageId, viewId } = useA2uiReply();
  const source = useSource(componentId);
  const overridesCtx = useContext(WhatIfOverridesContext);
  const resolvedMessageId = messageId ?? viewId;
  const resolvedStepId = source?.step_id ?? 0;
  const resolvedComponentId = source?.component_id ?? componentId;
  const defaults = useMemo(() => buildDefaults(controls), [controls]);
  const [stored, setStored] = usePanelState<Record<string, number>>(componentId, 'values', defaults);

  const values = useMemo(() => {
    const merged: Record<string, number> = {};
    for (const c of controls) {
      const candidate = stored && Object.hasOwn(stored, c.key) ? stored[c.key] : c.value;
      const numeric = typeof candidate === 'number' && Number.isFinite(candidate) ? candidate : c.value;
      merged[c.key] = Math.max(c.min, Math.min(c.max, numeric));
    }
    return merged;
  }, [controls, stored]);

  const snapshot = useMemo(
    () =>
      buildWhatIfOverrideSnapshot({
        messageId: resolvedMessageId,
        stepId: resolvedStepId,
        componentId: resolvedComponentId,
        title,
        controls,
        metrics,
        values,
        defaults,
      }),
    [resolvedMessageId, resolvedStepId, resolvedComponentId, title, controls, metrics, values, defaults],
  );
  const modified = snapshot.changed;

  useEffect(() => {
    if (snapshot.changed) overridesCtx?.report(snapshot);
  }, [overridesCtx, snapshot]);

  function updateControl(key: string, nextValue: number) {
    if (!Number.isFinite(nextValue)) return;
    const nextValues = { ...values, [key]: nextValue };
    setStored(nextValues);
    const nextSnapshot = buildWhatIfOverrideSnapshot({
      messageId: resolvedMessageId,
      stepId: resolvedStepId,
      componentId: resolvedComponentId,
      title,
      controls,
      metrics,
      values: nextValues,
      defaults,
    });
    onValuesChange?.(nextSnapshot);
    overridesCtx?.report(nextSnapshot);
  }

  function resetAll() {
    setStored(defaults);
    const nextSnapshot = buildWhatIfOverrideSnapshot({
      messageId: resolvedMessageId,
      stepId: resolvedStepId,
      componentId: resolvedComponentId,
      title,
      controls,
      metrics,
      values: defaults,
      defaults,
    });
    onValuesChange?.(nextSnapshot);
    overridesCtx?.report(nextSnapshot);
  }

  const evaluated = useMemo(
    () =>
      metrics.map(metric => {
        const value = evaluateSafeExpr(metric.expr, values);
        const tone = computeWhatIfTone(value, metric.warnAt, metric.badAt, metric.invertTone);
        const unitNorm = reportUnit(metric.unit, false);
        const barMax = metric.max ?? (unitNorm === '%' ? 100 : undefined);
        const ratio =
          value !== null && barMax !== undefined && barMax > 0
            ? Math.max(0, Math.min(100, (value / barMax) * 100))
            : null;
        return { metric, value, tone, barMax, ratio };
      }),
    [metrics, values],
  );

  return (
    <div className="@container min-w-0 overflow-hidden picus-a2ui-card picus-a2ui-card--elevated">
      <div className="flex flex-wrap items-center justify-between gap-2 border-b border-line px-3.5 py-2.5">
        <div className="flex min-w-0 flex-col gap-0.5">
          <span className="text-[13px] font-semibold leading-5 text-fg [overflow-wrap:anywhere]">{title}</span>
          {subtitle && <span className="text-xs leading-4 text-muted [overflow-wrap:anywhere]">{subtitle}</span>}
        </div>
        <div className="flex shrink-0 items-center gap-2">
          <span className="inline-flex items-center gap-1 rounded-full border border-line bg-panel-2/75 px-2 py-0.5 text-[11px] font-medium text-muted">
            <SlidersHorizontal size={11} aria-hidden className="text-accent-fg" />
            {t('a2ui.interactive.simulationBadge', { defaultValue: 'AI 示意推演' })}
          </span>
          <button
            type="button"
            disabled={!modified}
            onClick={resetAll}
            className="inline-flex items-center gap-1 rounded-md border border-line bg-panel px-2 py-0.5 text-[11px] font-medium text-muted transition-colors hover:border-line-strong hover:text-fg disabled:cursor-not-allowed disabled:opacity-45"
          >
            <RotateCcw size={11} aria-hidden />
            {t('a2ui.interactive.reset', { defaultValue: '重置' })}
          </button>
        </div>
      </div>

      <div className="grid grid-cols-1 gap-4 p-3.5 @[34rem]:grid-cols-[minmax(0,1fr)_minmax(0,1.15fr)]">
        <div className="flex min-w-0 flex-col gap-3">
          {controls.map(control => {
            const current = values[control.key] ?? control.value;
            const step = defaultControlStep(control.min, control.max, control.step);
            const pct =
              control.max > control.min
                ? Math.max(0, Math.min(100, ((current - control.min) / (control.max - control.min)) * 100))
                : 0;
            return (
              <label key={control.key} className="flex min-w-0 flex-col gap-1.5">
                <span className="flex items-baseline justify-between gap-2 text-xs">
                  <span className="min-w-0 font-medium text-fg [overflow-wrap:anywhere]">{control.label}</span>
                  <span className="shrink-0 font-semibold tabular-nums text-accent-fg">
                    {formatWhatIfNumber(current, control.unit)}
                  </span>
                </span>
                <input
                  type="range"
                  aria-label={control.label}
                  min={control.min}
                  max={control.max}
                  step={step}
                  value={current}
                  onChange={event => updateControl(control.key, Number(event.target.value))}
                  className="h-1.5 w-full cursor-pointer appearance-none rounded-full accent-[var(--color-accent-fg)]"
                  style={{
                    background: `linear-gradient(to right, var(--color-accent-fg) 0%, var(--color-accent-fg) ${pct}%, var(--color-panel-2) ${pct}%, var(--color-panel-2) 100%)`,
                  }}
                />
                <span className="flex justify-between text-[10px] tabular-nums text-dim">
                  <span>{formatWhatIfNumber(control.min, control.unit)}</span>
                  <span>{formatWhatIfNumber(control.max, control.unit)}</span>
                </span>
              </label>
            );
          })}
        </div>

        <div className="grid min-w-0 grid-cols-1 content-start gap-2.5 @[20rem]:grid-cols-2 @[34rem]:grid-cols-1 @[44rem]:grid-cols-2">
          {evaluated.map(({ metric, value, tone, barMax, ratio }, index) => {
            const style = whatIfToneStyles[tone];
            const warnPct =
              barMax && metric.warnAt !== undefined && metric.warnAt >= 0 && metric.warnAt <= barMax
                ? (metric.warnAt / barMax) * 100
                : null;
            const badPct =
              barMax && metric.badAt !== undefined && metric.badAt >= 0 && metric.badAt <= barMax
                ? (metric.badAt / barMax) * 100
                : null;
            return (
              <div
                key={index}
                data-whatif-tone={tone}
                className="flex min-w-0 flex-col gap-1.5 rounded-xl border border-line bg-panel-2/40 px-3 py-2.5"
              >
                <div className="flex items-center justify-between gap-2">
                  <span className="min-w-0 text-xs text-muted [overflow-wrap:anywhere]">{metric.label}</span>
                  {(metric.warnAt !== undefined || metric.badAt !== undefined) && (
                    <span
                      className={`inline-flex shrink-0 items-center gap-1 rounded-full border px-1.5 py-px text-[10px] font-medium ${style.badge}`}
                    >
                      <span className={`size-1.5 rounded-full ${style.dot}`} aria-hidden />
                      {t(`a2ui.interactive.tones.${tone}`, { defaultValue: style.label })}
                    </span>
                  )}
                </div>
                <output className="text-lg font-semibold leading-6 tracking-tight tabular-nums text-fg">
                  {formatWhatIfNumber(value, metric.unit)}
                </output>
                {ratio !== null && (
                  <div className="relative mt-0.5 h-1.5 w-full overflow-hidden rounded-full bg-panel-2">
                    <div
                      className={`h-full rounded-full transition-[width] duration-[var(--motion-state,150ms)] ease-[var(--ease-smooth)] ${style.bar}`}
                      style={{ width: `${ratio}%` }}
                    />
                    {warnPct !== null && (
                      <span
                        aria-hidden
                        className="absolute top-0 bottom-0 w-px bg-warn/80"
                        style={{ left: `${warnPct}%` }}
                      />
                    )}
                    {badPct !== null && (
                      <span
                        aria-hidden
                        className="absolute top-0 bottom-0 w-px bg-bad/80"
                        style={{ left: `${badPct}%` }}
                      />
                    )}
                  </div>
                )}
              </div>
            );
          })}
        </div>
      </div>

      {note && (
        <div className="border-t border-line bg-panel-2/35 px-3.5 py-2 text-xs leading-5 text-muted [overflow-wrap:anywhere]">
          {note}
        </div>
      )}
    </div>
  );
}
