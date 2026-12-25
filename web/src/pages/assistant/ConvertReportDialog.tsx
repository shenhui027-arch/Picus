import { AlertTriangle, Check, CheckCircle2, ExternalLink, SlidersHorizontal, Sparkles } from 'lucide-react';
import { useEffect, useMemo, useRef, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { Link } from 'react-router';
import { Badge, BlockError, Button, buttonClass, Dialog, DialogContent, DialogFooter, Spinner } from '../../ui';
import { cx } from '../../ui/cx';
import { usePageTemplates } from '../reports/api';
import {
  ConvertReportError,
  useAssistantCustomTemplates,
  useConvertConversationReport,
  type ConvertReportRequest,
  type WhatIfConvertMode,
} from './api';
import { PageArtifactCard } from './PageCard';
import { TemplateMiniLayout } from './TemplateMiniLayout';
import {
  isCustomTemplate,
  mergeAssistantTemplates,
  rankTemplatesForConversation,
  resolveTemplateSummary,
  resolveTemplateTitle,
  type AssistantTemplateOption,
} from './templates';
import type { Message } from './types';
import type { TurnWhatIfState } from './whatIfOverrides';

export interface ConvertReportFormProps {
  conversationId: string;
  messageId?: number;
  defaultTemplateKey?: string;
  language: string;
  messages?: readonly Message[];
  targetMessage?: Message;
  whatIfState?: TurnWhatIfState;
}

export function ConvertReportDialog({
  open,
  onOpenChange,
  ...form
}: ConvertReportFormProps & {
  open: boolean;
  onOpenChange: (open: boolean) => void;
}) {
  const { t } = useTranslation('assistant');
  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent
        size="lg"
        title={t('convert.title')}
        description={form.messageId ? t('convert.descriptionTurn') : t('convert.descriptionConversation')}
        className="!max-h-[min(88dvh,820px)] !overflow-hidden"
      >
        <ConvertReportForm {...form} onClose={() => onOpenChange(false)} />
      </DialogContent>
    </Dialog>
  );
}

export function buildConvertReportPayload({
  templateKey,
  messageId,
  language,
  whatIfState,
  whatIfMode,
}: {
  templateKey: string;
  messageId?: number;
  language: string;
  whatIfState?: TurnWhatIfState;
  whatIfMode: WhatIfConvertMode;
}): ConvertReportRequest {
  const base: ConvertReportRequest = {
    template_key: templateKey,
    ...(messageId !== undefined ? { message_id: messageId } : {}),
    language,
  };
  if (!whatIfState?.hasWhatIf) return base;
  if (whatIfMode === 'adjusted' && whatIfState.payloadOverrides.length > 0) {
    return {
      ...base,
      what_if_mode: 'adjusted',
      what_if_overrides: whatIfState.payloadOverrides,
    };
  }
  return {
    ...base,
    what_if_mode: 'original',
  };
}

type ConvertCategoryFilter = 'all' | 'incident' | 'analysis' | 'periodic' | 'chart';

const CONVERT_CATEGORIES: readonly ConvertCategoryFilter[] = ['all', 'incident', 'analysis', 'periodic', 'chart'];

export function ConvertReportForm({
  conversationId,
  messageId,
  defaultTemplateKey,
  language,
  messages = [],
  targetMessage,
  whatIfState,
  onClose,
}: ConvertReportFormProps & { onClose: () => void }) {
  const { t } = useTranslation('assistant');
  const { t: tReports } = useTranslation('reports');
  const templates = usePageTemplates(true, 'assistant');
  const customTemplates = useAssistantCustomTemplates(true);
  const convert = useConvertConversationReport(conversationId);
  const [selectedKey, setSelectedKey] = useState(defaultTemplateKey ?? '');
  const [categoryFilter, setCategoryFilter] = useState<ConvertCategoryFilter>('all');
  const [whatIfMode, setWhatIfMode] = useState<WhatIfConvertMode>('original');
  const radioRefs = useRef<(HTMLButtonElement | null)[]>([]);

  const items = useMemo<AssistantTemplateOption[]>(
    () => mergeAssistantTemplates(templates.data?.items ?? [], customTemplates.data?.items ?? []),
    [templates.data?.items, customTemplates.data?.items],
  );
  const recommendations = useMemo(
    () => rankTemplatesForConversation(items, messages, targetMessage),
    [items, messages, targetMessage],
  );

  const categoryCounts = useMemo(() => {
    const counts: Record<ConvertCategoryFilter, number> = {
      all: items.length,
      incident: 0,
      analysis: 0,
      periodic: 0,
      chart: 0,
    };
    for (const item of items) {
      const cat = (item.category || 'analysis') as ConvertCategoryFilter;
      if (cat in counts && cat !== 'all') counts[cat] += 1;
    }
    return counts;
  }, [items]);

  const visibleItems = useMemo(
    () =>
      categoryFilter === 'all'
        ? items
        : items.filter(item => (item.category || 'analysis') === categoryFilter),
    [items, categoryFilter],
  );

  const customItems = useMemo(() => visibleItems.filter(isCustomTemplate), [visibleItems]);
  const builtinItems = useMemo(() => visibleItems.filter(item => !isCustomTemplate(item)), [visibleItems]);
  const orderedVisibleItems = useMemo(() => [...customItems, ...builtinItems], [customItems, builtinItems]);

  const topRecommendedKey = useMemo(() => {
    let bestKey = '';
    let bestScore = 0;
    for (const item of orderedVisibleItems) {
      const rec = recommendations.get(item.key);
      if (rec?.recommended && rec.score > bestScore) {
        bestScore = rec.score;
        bestKey = item.key;
      }
    }
    return bestKey;
  }, [orderedVisibleItems, recommendations]);

  const activeKey =
    orderedVisibleItems.find(tpl => tpl.key === selectedKey)?.key
    ?? (defaultTemplateKey ? orderedVisibleItems.find(tpl => tpl.key === defaultTemplateKey)?.key : undefined)
    ?? topRecommendedKey
    ?? orderedVisibleItems[0]?.key
    ?? '';

  const hasWhatIf = Boolean(whatIfState?.hasWhatIf);
  const adjustedOverrides = whatIfState?.adjustedOverrides ?? [];
  const payloadOverrides = whatIfState?.payloadOverrides ?? [];
  const hasAdjustments = adjustedOverrides.length > 0 && payloadOverrides.length > 0;

  useEffect(() => {
    if (!hasAdjustments && whatIfMode === 'adjusted') {
      setWhatIfMode('original');
    }
  }, [hasAdjustments, whatIfMode]);

  const effectiveWhatIfMode: WhatIfConvertMode = hasAdjustments ? whatIfMode : 'original';

  const receipt = convert.data;
  const issues = convert.error instanceof ConvertReportError ? convert.error.issues : [];
  const errMessage = convert.error?.message;

  function handleSubmit() {
    if (!activeKey || convert.isPending) return;
    convert.mutate(
      buildConvertReportPayload({
        templateKey: activeKey,
        messageId,
        language,
        whatIfState,
        whatIfMode: effectiveWhatIfMode,
      }),
    );
  }

  function renderTemplateCard(tpl: AssistantTemplateOption, flatIdx: number) {
    const active = activeKey === tpl.key;
    const name = resolveTemplateTitle(tpl, tReports);
    const summary = resolveTemplateSummary(tpl, tReports);
    const rec = recommendations.get(tpl.key);
    const custom = isCustomTemplate(tpl);
    const categoryLabel = tpl.category
      ? tReports(`templates.categories.${tpl.category}`, { defaultValue: tpl.category })
      : '';
    const blockCount = tpl.blocks?.length ?? 0;

    const matchBadge =
      rec && rec.totalSlots > 0 && rec.matchedSlots > 0
        ? t('convert.slotMatch', { matched: rec.matchedSlots, total: rec.totalSlots })
        : rec && rec.matchedEvidence > 0
          ? t('convert.evidenceMatch', { count: rec.matchedEvidence })
          : '';

    return (
      <button
        key={tpl.key}
        ref={el => {
          radioRefs.current[flatIdx] = el;
        }}
        type="button"
        role="radio"
        aria-checked={active}
        tabIndex={active ? 0 : -1}
        onClick={() => setSelectedKey(tpl.key)}
        onKeyDown={e => {
          if (!['ArrowLeft', 'ArrowRight', 'ArrowUp', 'ArrowDown'].includes(e.key)) return;
          e.preventDefault();
          if (orderedVisibleItems.length === 0) return;
          const nextIdx = (flatIdx + (e.key === 'ArrowRight' || e.key === 'ArrowDown' ? 1 : -1) + orderedVisibleItems.length) % orderedVisibleItems.length;
          setSelectedKey(orderedVisibleItems[nextIdx].key);
          radioRefs.current[nextIdx]?.focus();
        }}
        className={cx(
          'group relative flex flex-col gap-2 rounded-xl border p-2.5 text-left motion-fast transition-[border-color,background-color,box-shadow]',
          active
            ? 'border-accent-fg bg-accent-soft/45 shadow-[inset_0_0_0_1px_var(--color-accent-fg)]'
            : 'border-line bg-bg/55 hover:border-line-strong hover:bg-panel-2/45',
        )}
      >
        <div className="relative">
          <TemplateMiniLayout template={tpl} variant="card" active={active} />
          {active && (
            <span
              aria-hidden
              className="absolute top-1.5 right-1.5 grid size-4 place-items-center rounded-full bg-accent text-on-accent"
            >
              <Check size={10} strokeWidth={2.8} />
            </span>
          )}
        </div>

        <div className="flex min-w-0 flex-col gap-1 px-0.5">
          <div className="flex items-center gap-1.5">
            <span className="min-w-0 flex-1 truncate text-[13px] font-semibold leading-5 text-fg">{name}</span>
            {rec?.recommended && (
              <Badge tone="accent" className="shrink-0">
                <Sparkles size={10} aria-hidden className="mr-0.5 inline" />
                {t('convert.recommended')}
              </Badge>
            )}
          </div>
          {summary && (
            <p className="m-0 line-clamp-2 text-[11.5px] leading-4 text-muted">{summary}</p>
          )}
          <div className="mt-0.5 flex flex-wrap items-center gap-1.5 text-[11px] leading-4 text-dim">
            {custom && (
              <Badge tone="accent">
                {tpl.scope === 'platform' ? t('templates.scopePlatform') : t('templates.scopePersonal')}
              </Badge>
            )}
            {categoryLabel && <Badge tone="neutral">{categoryLabel}</Badge>}
            {matchBadge && (
              <Badge tone="ok" data-template-match="">
                {matchBadge}
              </Badge>
            )}
            {blockCount > 0 && (
              <span className="ml-auto tabular-nums">{t('templates.blocksCount', { count: blockCount })}</span>
            )}
          </div>
        </div>
      </button>
    );
  }

  return receipt ? (
    <div className="flex flex-col gap-3">
      <div className="flex items-center gap-2 rounded-lg border border-ok/30 bg-ok-soft px-3 py-2 text-xs text-ok">
        <CheckCircle2 size={14} className="shrink-0" aria-hidden />
        <span>{t('convert.success')}</span>
      </div>
      <PageArtifactCard receipt={receipt} />
      <DialogFooter>
        <Button variant="ghost" onClick={onClose}>
          {t('convert.close')}
        </Button>
        <Link
          to={receipt.path}
          onClick={onClose}
          className={buttonClass({ variant: 'primary' })}
        >
          <span>{t('pages.open')}</span>
          <ExternalLink size={13} aria-hidden />
        </Link>
      </DialogFooter>
    </div>
  ) : (
    <div className="flex min-h-0 flex-col gap-3">
      {templates.isPending && items.length === 0 ? (
        <div className="flex items-center gap-2 py-6 text-xs text-muted">
          <Spinner size={14} />
          <span>{t('convert.loadingTemplates')}</span>
        </div>
      ) : templates.isError && items.length === 0 ? (
        <BlockError
          message={t('convert.templatesFailed')}
          onRetry={() => {
            void templates.refetch();
            void customTemplates.refetch();
          }}
        />
      ) : (
        <>
          <div
            role="group"
            aria-label={t('convert.categoryFilterLabel')}
            data-convert-category-filters=""
            className="flex flex-wrap items-center gap-1.5"
          >
            {CONVERT_CATEGORIES.map(cat => {
              const active = categoryFilter === cat;
              const count = categoryCounts[cat];
              const label =
                cat === 'all'
                  ? t('convert.categoryAll')
                  : tReports(`templates.categories.${cat}`, { defaultValue: cat });
              return (
                <button
                  key={cat}
                  type="button"
                  aria-pressed={active}
                  onClick={() => setCategoryFilter(cat)}
                  className={cx(
                    'motion-fast inline-flex items-center gap-1 rounded-full border px-2.5 py-0.5 text-[11.5px] font-medium transition-colors',
                    active
                      ? 'border-accent-fg/50 bg-accent-soft text-accent-text'
                      : 'border-line bg-panel text-muted hover:border-line-strong hover:text-fg',
                  )}
                >
                  <span>{label}</span>
                  {count > 0 && <span className="tabular-nums opacity-75">{count}</span>}
                </button>
              );
            })}
          </div>

          {orderedVisibleItems.length === 0 ? (
            <div className="flex flex-col items-center justify-center gap-2 rounded-xl border border-dashed border-line py-8 text-center text-xs text-muted">
              <span>{t('convert.emptyCategory')}</span>
              <Button size="sm" variant="secondary" onClick={() => setCategoryFilter('all')}>
                {t('convert.resetCategory')}
              </Button>
            </div>
          ) : (
            <div
              role="radiogroup"
              aria-label={t('convert.selectTemplate')}
              className="flex max-h-[min(46dvh,380px)] min-h-0 flex-col gap-3 overflow-y-auto overscroll-contain pr-0.5 [scrollbar-width:thin]"
            >
              {customItems.length > 0 && (
                <div className="flex flex-col gap-2">
                  <div className="flex items-center gap-1.5 text-[11px] font-semibold tracking-wide text-dim">
                    <span>{t('templates.groupCustom')}</span>
                    <span className="tabular-nums opacity-75">{customItems.length}</span>
                  </div>
                  <div className="grid grid-cols-1 gap-2 sm:grid-cols-2">
                    {customItems.map((tpl, idx) => renderTemplateCard(tpl, idx))}
                  </div>
                </div>
              )}

              {builtinItems.length > 0 && (
                <div className="flex flex-col gap-2">
                  {customItems.length > 0 && (
                    <div className="flex items-center gap-1.5 text-[11px] font-semibold tracking-wide text-dim">
                      <span>{t('templates.groupBuiltin')}</span>
                      <span className="tabular-nums opacity-75">{builtinItems.length}</span>
                    </div>
                  )}
                  <div className="grid grid-cols-1 gap-2 sm:grid-cols-2">
                    {builtinItems.map((tpl, idx) => renderTemplateCard(tpl, customItems.length + idx))}
                  </div>
                </div>
              )}
            </div>
          )}
        </>
      )}

      {hasWhatIf && (
        <section
          aria-label={t('convert.whatIf.sectionTitle')}
          className="flex flex-col gap-2 rounded-xl border border-line bg-panel-2/35 p-3"
        >
          <div className="flex flex-wrap items-center justify-between gap-2">
            <span className="inline-flex items-center gap-1.5 text-xs font-semibold text-fg">
              <SlidersHorizontal size={13} className="text-accent-fg" aria-hidden />
              <span>{t('convert.whatIf.sectionTitle')}</span>
            </span>
            <Badge tone={hasAdjustments ? 'accent' : 'neutral'}>
              {hasAdjustments
                ? t('convert.whatIf.adjustedCount', {
                    count: adjustedOverrides.reduce((acc, item) => acc + item.summaryPairs.filter(p => p.kind === 'control').length, 0) || adjustedOverrides.length,
                  })
                : t('convert.whatIf.unmodifiedBadge')}
            </Badge>
          </div>

          <div role="radiogroup" aria-label={t('convert.whatIf.modeLabel')} className="grid grid-cols-1 gap-2">
            <button
              type="button"
              role="radio"
              aria-checked={effectiveWhatIfMode === 'original'}
              onClick={() => setWhatIfMode('original')}
              className={cx(
                'flex items-start gap-2.5 rounded-lg border px-3 py-2 text-left motion-fast transition-colors',
                effectiveWhatIfMode === 'original'
                  ? 'border-accent-fg bg-accent-soft/40'
                  : 'border-line bg-bg/60 hover:border-line-strong',
              )}
            >
              <span
                aria-hidden
                className={cx(
                  'mt-0.5 grid size-3.5 shrink-0 place-items-center rounded-full border',
                  effectiveWhatIfMode === 'original' ? 'border-accent-fg bg-accent-fg' : 'border-line-strong bg-bg',
                )}
              >
                {effectiveWhatIfMode === 'original' && <span className="size-1.5 rounded-full bg-on-accent" />}
              </span>
              <span className="flex min-w-0 flex-1 flex-col gap-0.5">
                <span className="text-xs font-medium text-fg">{t('convert.whatIf.originalLabel')}</span>
                <span className="text-[11px] leading-4 text-muted">{t('convert.whatIf.originalHint')}</span>
              </span>
            </button>

            <button
              type="button"
              role="radio"
              aria-checked={effectiveWhatIfMode === 'adjusted'}
              disabled={!hasAdjustments}
              onClick={() => {
                if (hasAdjustments) setWhatIfMode('adjusted');
              }}
              className={cx(
                'flex items-start gap-2.5 rounded-lg border px-3 py-2 text-left motion-fast transition-colors disabled:cursor-not-allowed disabled:opacity-60',
                effectiveWhatIfMode === 'adjusted'
                  ? 'border-accent-fg bg-accent-soft/40'
                  : 'border-line bg-bg/60 enabled:hover:border-line-strong',
              )}
            >
              <span
                aria-hidden
                className={cx(
                  'mt-0.5 grid size-3.5 shrink-0 place-items-center rounded-full border',
                  effectiveWhatIfMode === 'adjusted' ? 'border-accent-fg bg-accent-fg' : 'border-line-strong bg-bg',
                )}
              >
                {effectiveWhatIfMode === 'adjusted' && <span className="size-1.5 rounded-full bg-on-accent" />}
              </span>
              <span className="flex min-w-0 flex-1 flex-col gap-1">
                <span className="text-xs font-medium text-fg">{t('convert.whatIf.adjustedLabel')}</span>
                <span className="text-[11px] leading-4 text-muted">
                  {hasAdjustments ? t('convert.whatIf.adjustedHint') : t('convert.whatIf.noAdjustmentsHint')}
                </span>
                {hasAdjustments && (
                  <div className="mt-1 flex flex-col gap-1.5">
                    {adjustedOverrides.map(override => (
                      <div
                        key={`${override.stepId}:${override.componentId}`}
                        className="flex flex-col gap-1 rounded-md border border-line/80 bg-panel/75 px-2 py-1.5"
                      >
                        {adjustedOverrides.length > 1 && override.title && (
                          <span className="text-[10.5px] font-medium text-dim">{override.title}</span>
                        )}
                        <div className="flex flex-wrap gap-1.5">
                          {override.summaryPairs.map((pair, idx) => (
                            <span
                              key={`${pair.kind}-${pair.label}-${idx}`}
                              className={cx(
                                'inline-flex items-center gap-1 rounded-md border px-1.5 py-0.5 text-[11px] leading-4 tabular-nums',
                                pair.kind === 'control'
                                  ? 'border-accent/30 bg-accent-soft/50 text-fg'
                                  : 'border-line bg-panel-2/70 text-muted',
                              )}
                            >
                              <span className="font-medium text-muted">{pair.label}:</span>
                              <span className="text-dim">{pair.baselineDisplay}</span>
                              <span aria-hidden className="text-dim">→</span>
                              <span className="font-semibold text-fg">{pair.currentDisplay}</span>
                            </span>
                          ))}
                        </div>
                      </div>
                    ))}
                  </div>
                )}
              </span>
            </button>
          </div>
        </section>
      )}

      {(errMessage || issues.length > 0) && (
        <div role="alert" className="rounded-lg border border-bad-line bg-bad-soft px-3 py-2 text-xs text-bad-text">
          {errMessage && <p className="m-0 font-medium">{errMessage}</p>}
          {issues.length > 0 && (
            <ul className="m-0 mt-1 flex list-none flex-col gap-0.5 p-0 text-[11px]">
              {issues.map((iss, idx) => (
                <li key={`${iss.code}-${idx}`} className="flex items-start gap-1.5">
                  <AlertTriangle size={12} className="mt-0.5 shrink-0" aria-hidden />
                  <span>{iss.hint || t('convert.issueFallback')}</span>
                </li>
              ))}
            </ul>
          )}
        </div>
      )}

      <DialogFooter>
        <Button variant="ghost" onClick={onClose}>
          {t('convert.cancel')}
        </Button>
        <Button
          variant="primary"
          disabled={!activeKey || convert.isPending}
          onClick={handleSubmit}
        >
          {convert.isPending && <Spinner size={13} />}
          <span>{convert.isPending ? t('convert.generating') : t('convert.submit')}</span>
        </Button>
      </DialogFooter>
    </div>
  );
}
