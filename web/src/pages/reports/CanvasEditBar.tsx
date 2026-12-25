import { useCallback, useMemo, useState } from 'react';
import {
  AlertCircle,
  ArrowDown,
  ArrowDownWideNarrow,
  ArrowUp,
  ArrowUpNarrowWide,
  Check,
  Eye,
  EyeOff,
  GitCompare,
  GripVertical,
  RotateCcw,
  Save,
  Undo2,
  X,
} from 'lucide-react';
import { useTranslation } from 'react-i18next';
import {
  Badge,
  Button,
  Dialog,
  DialogContent,
  DialogFooter,
  IconButton,
  Spinner,
  Tooltip,
  toast,
} from '../../ui';
import { cx } from '../../ui/cx';
import { useTimezone } from '../../lib/session';
import { describeError, usePreviewPageRevision, useRevisePageBlocks } from './api';
import { BlockDiffCard } from './BlockDiffCard';
import type {
  BlockEdit,
  BlockEditSort,
  BlockWidth,
  ChartBlockData,
  ResolvedBlock,
  RevisePageBlocksInput,
  TableBlockData,
  TableColumn,
  VersionDiff,
} from './types';

export interface CanvasBlockDraft {
  key: string;
  title: string;
  takeaway: string;
  width: BlockWidth;
  kind?: string;
  sort?: BlockEditSort;
  hidden: boolean;
  section: string;
}

export interface CanvasDraftState {
  order: string[];
  byKey: Record<string, CanvasBlockDraft>;
}

export interface CanvasDraftValidation {
  hasErrors: boolean;
  invalidBlocks: Record<string, { title?: boolean; takeaway?: boolean }>;
}

/** Matches backend server/internal/pages/block_edits.go inline text character restriction. */
export const FORBIDDEN_INLINE_TEXT_RE = /[{}[\]]/;

export function hasForbiddenInlineChars(text: string): boolean {
  return FORBIDDEN_INLINE_TEXT_RE.test(text);
}

export function validateCanvasDraft(
  originalBlocks: ResolvedBlock[],
  draft: CanvasDraftState,
): CanvasDraftValidation {
  const visibleOriginal = originalBlocks.filter(b => b.state !== 'hidden');
  const origByKey = new Map(visibleOriginal.map(b => [b.key, b]));
  const invalidBlocks: Record<string, { title?: boolean; takeaway?: boolean }> = {};
  let hasErrors = false;

  for (const key of draft.order) {
    const orig = origByKey.get(key);
    const cur = draft.byKey[key];
    if (!orig || !cur) continue;

    const origTitle = (orig.title ?? '').trim();
    const curTitle = cur.title.trim();
    const titleInvalid = curTitle !== origTitle && hasForbiddenInlineChars(curTitle);

    const origTakeaway = (orig.takeaway ?? '').trim();
    const curTakeaway = cur.takeaway.trim();
    const takeawayInvalid = curTakeaway !== origTakeaway && hasForbiddenInlineChars(curTakeaway);

    if (titleInvalid || takeawayInvalid) {
      invalidBlocks[key] = {
        ...(titleInvalid ? { title: true } : {}),
        ...(takeawayInvalid ? { takeaway: true } : {}),
      };
      hasErrors = true;
    }
  }

  return { hasErrors, invalidBlocks };
}

export interface CanvasEditController {
  draft: CanvasDraftState;
  validation?: CanvasDraftValidation;
  draggingKey: string | null;
  setDraggingKey: (key: string | null) => void;
  updateBlock: (key: string, patch: Partial<CanvasBlockDraft>) => void;
  moveBlock: (key: string, direction: 'up' | 'down') => void;
  reorderBlocks: (sourceKey: string, targetKey: string) => void;
}

export const CANVAS_WIDTH_OPTIONS: { value: BlockWidth; labelKey: string }[] = [
  { value: 'one-third', labelKey: 'canvasEdit.widthOneThird' },
  { value: 'half', labelKey: 'canvasEdit.widthHalf' },
  { value: 'two-thirds', labelKey: 'canvasEdit.widthTwoThirds' },
  { value: 'full', labelKey: 'canvasEdit.widthFull' },
];

export function initCanvasDraft(blocks: ResolvedBlock[]): CanvasDraftState {
  const order: string[] = [];
  const byKey: Record<string, CanvasBlockDraft> = {};
  for (const b of blocks) {
    if (b.state === 'hidden') continue;
    order.push(b.key);
    const chartData = b.type === 'chart' ? (b.data as ChartBlockData | undefined) : undefined;
    byKey[b.key] = {
      key: b.key,
      title: b.title ?? '',
      takeaway: b.takeaway ?? '',
      width: b.width ?? 'full',
      kind: b.type === 'chart' ? (chartData?.kind ?? 'line') : undefined,
      hidden: Boolean(b.hidden),
      section: b.section ?? '',
    };
  }
  return { order, byKey };
}

/** Returns allowed chart kind switches matching server/internal/pages/block_edits.go rules. */
export function compatibleChartKinds(block: ResolvedBlock): string[] {
  if (block.type !== 'chart' || block.state !== 'ok' || !block.data) return [];
  const data = block.data as ChartBlockData;
  const kind = data.kind ?? 'line';
  if (kind === 'line' || kind === 'area') {
    const multiAxis = (data.axis_units?.length ?? 0) > 1;
    return multiAxis ? ['line'] : ['line', 'area'];
  }
  if (kind === 'pie' || kind === 'donut') {
    return ['pie', 'donut'];
  }
  if (kind === 'gauge' || kind === 'progress') {
    return ['gauge', 'progress'];
  }
  return [];
}

/** Returns sortable columns for plain table blocks matching server/internal/pages/block_edits.go rules. */
export function sortableTableColumns(block: ResolvedBlock): TableColumn[] {
  if (block.type !== 'table' || block.state !== 'ok' || !block.data) return [];
  const data = block.data as TableBlockData;
  if (data.figure != null || !data.columns?.length || !data.rows?.length) return [];
  return data.columns.filter(col => Boolean(col.key));
}

/** Client-side stable row sort mirroring server EditSort.apply for instant WYSIWYG preview. */
export function sortTableRows(
  rows: Record<string, unknown>[],
  sort: BlockEditSort,
): Record<string, unknown>[] {
  const numOf = (v: unknown): number | null => {
    if (typeof v === 'number' && Number.isFinite(v)) return v;
    return null;
  };
  return rows
    .map((row, idx) => ({ row, idx }))
    .sort((left, right) => {
      const a = left.row[sort.field];
      const b = right.row[sort.field];
      if (a === null || a === undefined || b === null || b === undefined) {
        const aMissing = a === null || a === undefined ? 1 : 0;
        const bMissing = b === null || b === undefined ? 1 : 0;
        return aMissing !== bMissing ? aMissing - bMissing : left.idx - right.idx;
      }
      const x = numOf(a);
      const y = numOf(b);
      let diff = 0;
      if (x !== null && y !== null) {
        diff = x < y ? -1 : x > y ? 1 : 0;
      } else if ((x !== null) !== (y !== null)) {
        diff = x !== null ? -1 : 1;
      } else {
        const sa = String(a);
        const sb = String(b);
        diff = sa < sb ? -1 : sa > sb ? 1 : 0;
      }
      if (diff === 0) return left.idx - right.idx;
      return sort.desc ? -diff : diff;
    })
    .map(entry => entry.row);
}

export function buildRevisionPayload(
  version: number,
  originalBlocks: ResolvedBlock[],
  draft: CanvasDraftState,
): { payload: RevisePageBlocksInput; changeCount: number } {
  const visibleOriginal = originalBlocks.filter(b => b.state !== 'hidden');
  const origByKey = new Map(visibleOriginal.map(b => [b.key, b]));
  const origOrder = visibleOriginal.map(b => b.key);

  const edits: BlockEdit[] = [];
  let changeCount = 0;

  for (const key of draft.order) {
    const orig = origByKey.get(key);
    const cur = draft.byKey[key];
    if (!orig || !cur) continue;

    const edit: BlockEdit = { key };
    let dirty = false;

    const origTitle = (orig.title ?? '').trim();
    const curTitle = cur.title.trim();
    if (curTitle && curTitle !== origTitle) {
      edit.title = curTitle;
      dirty = true;
      changeCount += 1;
    }

    const origTakeaway = (orig.takeaway ?? '').trim();
    const curTakeaway = cur.takeaway.trim();
    if (curTakeaway && curTakeaway !== origTakeaway) {
      edit.takeaway = curTakeaway;
      dirty = true;
      changeCount += 1;
    }

    if (cur.width !== orig.width) {
      edit.width = cur.width;
      dirty = true;
      changeCount += 1;
    }

    if (orig.type === 'chart' && orig.state === 'ok') {
      const origKind = ((orig.data as ChartBlockData | undefined)?.kind ?? 'line');
      if (cur.kind && cur.kind !== origKind) {
        edit.kind = cur.kind;
        dirty = true;
        changeCount += 1;
      }
    }

    if (orig.type === 'table' && orig.state === 'ok' && cur.sort?.field) {
      const cols = sortableTableColumns(orig);
      if (cols.some(col => col.key === cur.sort!.field)) {
        edit.sort = { field: cur.sort.field, desc: Boolean(cur.sort.desc) };
        dirty = true;
        changeCount += 1;
      }
    }

    if (Boolean(cur.hidden) !== Boolean(orig.hidden)) {
      edit.hidden = cur.hidden;
      dirty = true;
      changeCount += 1;
    }

    if (cur.section.trim() !== (orig.section ?? '').trim()) {
      edit.section = cur.section.trim();
      dirty = true;
      changeCount += 1;
    }

    if (dirty) edits.push(edit);
  }

  const reordered =
    draft.order.length === origOrder.length &&
    draft.order.some((key, idx) => key !== origOrder[idx]);
  if (reordered) changeCount += 1;

  const payload: RevisePageBlocksInput = {
    version,
    ...(edits.length > 0 ? { edits } : {}),
    ...(reordered ? { order: draft.order } : {}),
  };

  return { payload, changeCount };
}

export function applyDraftToBlocks(blocks: ResolvedBlock[], draft: CanvasDraftState): ResolvedBlock[] {
  const byKey = new Map(blocks.map(b => [b.key, b]));
  const result: ResolvedBlock[] = [];
  for (const key of draft.order) {
    const orig = byKey.get(key);
    const cur = draft.byKey[key];
    if (!orig || !cur) continue;
    let nextData = orig.data;
    if (orig.type === 'chart' && cur.kind && orig.data) {
      nextData = { ...(orig.data as ChartBlockData), kind: cur.kind };
    } else if (orig.type === 'table' && cur.sort?.field && orig.data) {
      const tableData = orig.data as TableBlockData;
      if (tableData.rows?.length && sortableTableColumns(orig).some(c => c.key === cur.sort!.field)) {
        nextData = { ...tableData, rows: sortTableRows(tableData.rows, cur.sort) };
      }
    }
    result.push({
      ...orig,
      title: cur.title,
      title_key: cur.title !== (orig.title ?? '') ? undefined : orig.title_key,
      takeaway: cur.takeaway,
      width: cur.width,
      hidden: cur.hidden,
      section: cur.section || undefined,
      data: nextData,
    });
  }
  return result;
}

export function BlockEditChrome({
  block,
  draft,
  index,
  total,
  controller,
}: {
  block: ResolvedBlock;
  draft: CanvasBlockDraft;
  index: number;
  total: number;
  controller: CanvasEditController;
}) {
  const { t } = useTranslation('reports');
  const chartKinds = compatibleChartKinds(block);
  const tableColumns = sortableTableColumns(block);

  return (
    <div
      data-canvas-edit-chrome={block.key}
      className="flex flex-wrap items-center justify-between gap-2 border-b border-line bg-panel-2/55 px-3 py-1.5 text-xs"
    >
      <div className="flex items-center gap-1">
        <span
          aria-hidden
          title={t('canvasEdit.dragToReorder')}
          className="inline-flex cursor-grab items-center rounded p-1 text-dim hover:bg-panel hover:text-fg active:cursor-grabbing"
        >
          <GripVertical size={14} />
        </span>
        <IconButton
          label={t('canvasEdit.moveUp')}
          disabled={index <= 0}
          onClick={() => controller.moveBlock(block.key, 'up')}
        >
          <ArrowUp size={13} aria-hidden />
        </IconButton>
        <IconButton
          label={t('canvasEdit.moveDown')}
          disabled={index >= total - 1}
          onClick={() => controller.moveBlock(block.key, 'down')}
        >
          <ArrowDown size={13} aria-hidden />
        </IconButton>
      </div>

      <div className="flex flex-wrap items-center gap-2">
        <div
          role="group"
          aria-label={t('canvasEdit.widthLabel')}
          className="inline-flex items-center rounded-md border border-line bg-panel p-0.5"
        >
          {CANVAS_WIDTH_OPTIONS.map(opt => {
            const active = draft.width === opt.value;
            return (
              <button
                key={opt.value}
                type="button"
                aria-pressed={active}
                onClick={() => controller.updateBlock(block.key, { width: opt.value })}
                className={cx(
                  'motion-fast rounded px-1.5 py-0.5 text-[11px] font-medium transition-colors',
                  active
                    ? 'bg-accent text-on-accent'
                    : 'text-muted hover:bg-panel-2 hover:text-fg',
                )}
              >
                {t(opt.labelKey)}
              </button>
            );
          })}
        </div>

        {chartKinds.length > 1 && (
          <div
            role="group"
            aria-label={t('canvasEdit.chartKindLabel')}
            className="inline-flex items-center rounded-md border border-line bg-panel p-0.5"
          >
            {chartKinds.map(kind => {
              const active = (draft.kind ?? 'line') === kind;
              return (
                <button
                  key={kind}
                  type="button"
                  aria-pressed={active}
                  onClick={() => controller.updateBlock(block.key, { kind })}
                  className={cx(
                    'motion-fast rounded px-1.5 py-0.5 text-[11px] font-medium transition-colors',
                    active
                      ? 'bg-accent-soft text-accent-text'
                      : 'text-muted hover:bg-panel-2 hover:text-fg',
                  )}
                >
                  {t(`chart.kinds.${kind}`, { defaultValue: kind })}
                </button>
              );
            })}
          </div>
        )}

        {tableColumns.length > 0 && (
          <div
            role="group"
            aria-label={t('canvasEdit.sortFieldLabel')}
            data-canvas-table-sort={block.key}
            className="inline-flex items-center gap-1 rounded-md border border-line bg-panel p-0.5"
          >
            <select
              aria-label={t('canvasEdit.sortFieldLabel')}
              value={draft.sort?.field ?? ''}
              onChange={e => {
                const field = e.target.value;
                controller.updateBlock(block.key, {
                  sort: field ? { field, desc: draft.sort?.desc ?? false } : undefined,
                });
              }}
              className="h-6 max-w-[132px] rounded bg-transparent px-1.5 text-[11px] font-medium text-fg focus:bg-field focus:outline-none"
            >
              <option value="">{t('canvasEdit.sortNone')}</option>
              {tableColumns.map(col => (
                <option key={col.key} value={col.key}>
                  {col.label || col.key}
                </option>
              ))}
            </select>
            {draft.sort?.field && (
              <Tooltip content={draft.sort.desc ? t('canvasEdit.sortDesc') : t('canvasEdit.sortAsc')}>
                <button
                  type="button"
                  aria-label={draft.sort.desc ? t('canvasEdit.sortDesc') : t('canvasEdit.sortAsc')}
                  aria-pressed={draft.sort.desc}
                  onClick={() =>
                    controller.updateBlock(block.key, {
                      sort: { field: draft.sort!.field, desc: !draft.sort!.desc },
                    })
                  }
                  className="motion-fast inline-flex h-6 items-center gap-1 rounded bg-accent-soft px-1.5 text-[11px] font-medium text-accent-text transition-colors hover:bg-accent-soft/80"
                >
                  {draft.sort.desc ? (
                    <ArrowDownWideNarrow size={12} aria-hidden />
                  ) : (
                    <ArrowUpNarrowWide size={12} aria-hidden />
                  )}
                  <span>{draft.sort.desc ? t('canvasEdit.sortDescShort') : t('canvasEdit.sortAscShort')}</span>
                </button>
              </Tooltip>
            )}
          </div>
        )}

        <Tooltip content={draft.hidden ? t('canvasEdit.showBlock') : t('canvasEdit.hideBlock')}>
          <IconButton
            label={draft.hidden ? t('canvasEdit.showBlock') : t('canvasEdit.hideBlock')}
            aria-pressed={draft.hidden}
            onClick={() => controller.updateBlock(block.key, { hidden: !draft.hidden })}
          >
            {draft.hidden ? <EyeOff size={14} aria-hidden className="text-warn" /> : <Eye size={14} aria-hidden />}
          </IconButton>
        </Tooltip>
      </div>
    </div>
  );
}

export function HiddenBlockStrip({
  block,
  label,
  colClass,
  dragProps,
  onShow,
}: {
  block: ResolvedBlock;
  label: string;
  colClass: string;
  dragProps?: Record<string, unknown>;
  onShow: () => void;
}) {
  const { t } = useTranslation('reports');
  return (
    <section
      {...dragProps}
      aria-label={label}
      data-block-type={block.type}
      data-block-key={block.key}
      data-block-hidden="true"
      className={cx(
        'report-block-card flex min-w-0 items-center justify-between gap-2 rounded-lg border border-dashed border-line-strong bg-panel-2/40 px-3 py-2 opacity-65 transition-opacity motion-fast hover:opacity-90',
        colClass,
      )}
    >
      <div className="flex min-w-0 items-center gap-2">
        <Badge tone="neutral">{t('canvasEdit.hiddenBadge')}</Badge>
        <span className="truncate text-xs font-medium text-muted line-through">{label}</span>
      </div>
      <button
        type="button"
        onClick={onShow}
        className="motion-fast inline-flex shrink-0 items-center gap-1 rounded-md border border-line bg-panel px-2 py-1 text-xs font-medium text-fg transition-colors hover:border-line-strong"
      >
        <Eye size={12} aria-hidden />
        <span>{t('canvasEdit.showBlock')}</span>
      </button>
    </section>
  );
}

export function CanvasEditBar({
  changeCount,
  validationError,
  canUndo,
  saving,
  previewing,
  previewDiff,
  onClearPreview,
  onUndo,
  onReset,
  onPreviewDiff,
  onSave,
  onCancel,
}: {
  changeCount: number;
  validationError?: string | null;
  canUndo: boolean;
  saving: boolean;
  previewing: boolean;
  previewDiff: VersionDiff | null;
  onClearPreview: () => void;
  onUndo: () => void;
  onReset: () => void;
  onPreviewDiff: () => void;
  onSave: () => void;
  onCancel: () => void;
}) {
  const { t } = useTranslation('reports');
  const timezone = useTimezone();
  const hasValidationError = Boolean(validationError);

  return (
    <>
      <div
        role="region"
        aria-label={t('canvasEdit.barLabel')}
        data-canvas-edit-bar=""
        className={cx(
          'sticky bottom-4 z-30 mx-auto flex w-full max-w-[920px] flex-wrap items-center justify-between gap-2.5 rounded-xl border bg-float/95 px-4 py-2.5 shadow-modal backdrop-blur-md transition-all motion-base print:hidden',
          hasValidationError ? 'border-bad/55' : 'border-accent/40',
        )}
      >
        <div className="flex min-w-0 items-center gap-2.5">
          <Badge tone={hasValidationError ? 'bad' : changeCount > 0 ? 'accent' : 'neutral'} className="shrink-0 tabular-nums">
            {changeCount > 0
              ? t('canvasEdit.unsavedCount', { count: changeCount })
              : t('canvasEdit.noChanges')}
          </Badge>
          {hasValidationError ? (
            <span
              role="alert"
              data-canvas-validation-error=""
              className="inline-flex min-w-0 items-center gap-1.5 text-xs font-medium text-bad-text"
            >
              <AlertCircle size={13} aria-hidden className="shrink-0" />
              <span className="truncate">{validationError}</span>
            </span>
          ) : (
            <span className="hidden text-xs text-muted sm:inline">{t('canvasEdit.barHint')}</span>
          )}
        </div>

        <div className="flex flex-wrap items-center gap-1.5">
          <Button size="sm" variant="ghost" disabled={!canUndo || saving} onClick={onUndo}>
            <Undo2 size={13} aria-hidden />
            <span>{t('canvasEdit.undo')}</span>
          </Button>
          <Button size="sm" variant="ghost" disabled={changeCount === 0 || saving} onClick={onReset}>
            <RotateCcw size={13} aria-hidden />
            <span>{t('canvasEdit.reset')}</span>
          </Button>
          <Button
            size="sm"
            variant="secondary"
            disabled={changeCount === 0 || hasValidationError || previewing || saving}
            onClick={onPreviewDiff}
          >
            {previewing ? <Spinner size={12} /> : <GitCompare size={13} aria-hidden />}
            <span>{t('canvasEdit.previewDiff')}</span>
          </Button>
          <Button size="sm" variant="ghost" disabled={saving} onClick={onCancel}>
            <X size={13} aria-hidden />
            <span>{t('personalTemplates.cancel')}</span>
          </Button>
          <Button
            size="sm"
            variant="primary"
            disabled={changeCount === 0 || hasValidationError || saving}
            onClick={onSave}
          >
            {saving ? <Spinner size={12} /> : <Save size={13} aria-hidden />}
            <span>{t('canvasEdit.saveVersion')}</span>
          </Button>
        </div>
      </div>

      <Dialog open={previewDiff !== null} onOpenChange={open => { if (!open) onClearPreview(); }}>
        <DialogContent
          title={t('canvasEdit.previewDiffTitle')}
          size="xl"
        >
          {previewDiff && (
            <div className="max-h-[65vh] space-y-3 overflow-y-auto pr-1">
              {previewDiff.blocks.length === 0 ? (
                <p className="m-0 text-sm text-muted">{t('diff.noVisibleChanges')}</p>
              ) : (
                previewDiff.blocks.map(change => (
                  <BlockDiffCard
                    key={change.key}
                    change={change}
                    from={previewDiff.from}
                    to={previewDiff.to}
                    previousIssue={false}
                    viewMode="side-by-side"
                    timezone={timezone}
                  />
                ))
              )}
            </div>
          )}
          <DialogFooter>
            <Button size="sm" variant="secondary" onClick={onClearPreview}>
              {t('gallery.dismiss')}
            </Button>
            <Button
              size="sm"
              variant="primary"
              disabled={saving || changeCount === 0 || hasValidationError}
              onClick={() => {
                onClearPreview();
                onSave();
              }}
            >
              <Check size={13} aria-hidden />
              <span>{t('canvasEdit.saveVersion')}</span>
            </Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>
    </>
  );
}

export function useCanvasEditSession({
  pageId,
  version,
  blocks,
  onCommitted,
}: {
  pageId: number;
  version: number;
  blocks: ResolvedBlock[];
  onCommitted: (newVersion: number) => void;
}) {
  const { t } = useTranslation('reports');
  const [editing, setEditing] = useState(false);
  const [history, setHistory] = useState<CanvasDraftState[]>([]);
  const [draft, setDraft] = useState<CanvasDraftState>(() => initCanvasDraft(blocks));
  const [draggingKey, setDraggingKey] = useState<string | null>(null);
  const [previewDiff, setPreviewDiff] = useState<VersionDiff | null>(null);
  const revise = useRevisePageBlocks(pageId);
  const preview = usePreviewPageRevision(pageId);

  const enter = useCallback(() => {
    setDraft(initCanvasDraft(blocks));
    setHistory([]);
    setPreviewDiff(null);
    setDraggingKey(null);
    setEditing(true);
  }, [blocks]);

  const exit = useCallback(() => {
    setEditing(false);
    setHistory([]);
    setPreviewDiff(null);
    setDraggingKey(null);
  }, []);

  const commitDraft = useCallback((updater: (prev: CanvasDraftState) => CanvasDraftState) => {
    setDraft(prev => {
      const next = updater(prev);
      if (next === prev) return prev;
      setHistory(h => [...h.slice(-29), prev]);
      return next;
    });
  }, []);

  const updateBlock = useCallback(
    (key: string, patch: Partial<CanvasBlockDraft>) => {
      commitDraft(prev => {
        const cur = prev.byKey[key];
        if (!cur) return prev;
        return {
          ...prev,
          byKey: { ...prev.byKey, [key]: { ...cur, ...patch } },
        };
      });
    },
    [commitDraft],
  );

  const moveBlock = useCallback(
    (key: string, direction: 'up' | 'down') => {
      commitDraft(prev => {
        const idx = prev.order.indexOf(key);
        const nextIdx = direction === 'up' ? idx - 1 : idx + 1;
        if (idx < 0 || nextIdx < 0 || nextIdx >= prev.order.length) return prev;
        const order = [...prev.order];
        [order[idx], order[nextIdx]] = [order[nextIdx], order[idx]];
        return { ...prev, order };
      });
    },
    [commitDraft],
  );

  const reorderBlocks = useCallback(
    (sourceKey: string, targetKey: string) => {
      if (!sourceKey || !targetKey || sourceKey === targetKey) return;
      commitDraft(prev => {
        const from = prev.order.indexOf(sourceKey);
        const to = prev.order.indexOf(targetKey);
        if (from < 0 || to < 0 || from === to) return prev;
        const order = [...prev.order];
        const [moved] = order.splice(from, 1);
        order.splice(to, 0, moved);
        return { ...prev, order };
      });
    },
    [commitDraft],
  );

  const undo = useCallback(() => {
    setHistory(h => {
      if (h.length === 0) return h;
      const last = h[h.length - 1];
      setDraft(last);
      return h.slice(0, -1);
    });
  }, []);

  const reset = useCallback(() => {
    setHistory(h => [...h.slice(-29), draft]);
    setDraft(initCanvasDraft(blocks));
  }, [blocks, draft]);

  const { payload, changeCount } = useMemo(
    () => buildRevisionPayload(version, blocks, draft),
    [version, blocks, draft],
  );
  const validation = useMemo(() => validateCanvasDraft(blocks, draft), [blocks, draft]);
  const validationError = validation.hasErrors ? t('canvasEdit.forbiddenCharsHint') : null;

  const runPreview = useCallback(() => {
    if (changeCount === 0 || validation.hasErrors || preview.isPending) return;
    preview.mutate(payload, {
      onSuccess: diff => setPreviewDiff(diff),
      onError: err => toast({ title: describeError(err, t('canvasEdit.previewFailed')), tone: 'bad' }),
    });
  }, [changeCount, payload, preview, t, validation.hasErrors]);

  const save = useCallback(() => {
    if (changeCount === 0 || validation.hasErrors || revise.isPending) return;
    revise.mutate(payload, {
      onSuccess: res => {
        toast({ title: t('canvasEdit.savedToast', { version: res.version }), tone: 'ok' });
        exit();
        onCommitted(res.version);
      },
      onError: err => toast({ title: describeError(err, t('canvasEdit.saveFailed')), tone: 'bad' }),
    });
  }, [changeCount, exit, onCommitted, payload, revise, t, validation.hasErrors]);

  const controller: CanvasEditController = useMemo(
    () => ({ draft, validation, draggingKey, setDraggingKey, updateBlock, moveBlock, reorderBlocks }),
    [draft, validation, draggingKey, updateBlock, moveBlock, reorderBlocks],
  );

  return {
    editing,
    enter,
    exit,
    controller,
    changeCount,
    validationError,
    canUndo: history.length > 0,
    undo,
    reset,
    previewDiff,
    clearPreview: () => setPreviewDiff(null),
    runPreview,
    previewing: preview.isPending,
    save,
    saving: revise.isPending,
  };
}
