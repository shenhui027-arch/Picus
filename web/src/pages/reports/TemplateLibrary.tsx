import { useMemo, useState, type ReactNode } from 'react';
import { AlertTriangle, ArrowUpRight, Blocks, Layers, Sparkles } from 'lucide-react';
import { Link } from 'react-router';
import { useTranslation } from 'react-i18next';
import { formatDateTime } from '../../lib/format';
import { useTimezone } from '../../lib/session';
import { Ago, Badge, Button, buttonClass, Drawer, EmptyState, SearchBox, Segmented, ToggleChips, Tooltip } from '../../ui';
import { cx } from '../../ui/cx';
import { usePageTemplates, usePersonalTemplates } from './api';
import { PageView } from './blocks/PageView';
import { CoverPreview, reportCardClass } from './blocks/Thumbnails';
import { usePageLabels } from './labels';
import {
  buildTemplateSnapshot,
  canonicalTemplateKey,
  resolvePersonalTemplate,
  templateDisplayTitle,
} from './templatePreview';
import type {
  BlockWidth,
  PageTemplate,
  PersonalTemplate,
  TemplateCategory,
} from './types';

type SourceFilter = 'all' | 'personal' | 'preset';

type SelectedTemplateEntry =
  | { kind: 'preset'; template: PageTemplate; sampleKey: string }
  | { kind: 'personal'; personal: PersonalTemplate; template: PageTemplate; sampleKey: string; baseTitle: string };

const CATEGORY_ORDER: readonly TemplateCategory[] = ['incident', 'analysis', 'periodic', 'chart'];

function resolveTemplateCategory(tpl: PageTemplate): TemplateCategory {
  if (tpl.category && (CATEGORY_ORDER as readonly string[]).includes(tpl.category)) {
    return tpl.category as TemplateCategory;
  }
  return 'analysis';
}

const widthColSpan: Record<BlockWidth, string> = {
  full: 'col-span-12',
  'two-thirds': 'col-span-8',
  half: 'col-span-6',
  'one-third': 'col-span-4',
};

function TemplateCard({
  tpl,
  showExample,
  timezone,
  onSelect,
}: {
  tpl: PageTemplate;
  showExample: boolean;
  timezone: string | undefined;
  onSelect: () => void;
}) {
  const { t } = useTranslation('reports');
  const snapshot = useMemo(
    () => buildTemplateSnapshot(tpl, showExample, t, { timezone }),
    [tpl, showExample, t, timezone],
  );
  const title = t(`templates.titles.${tpl.key}`, { defaultValue: tpl.title });
  const facts = [
    t('templates.blocksCount', { count: tpl.blocks.length }),
    ...(tpl.entrypoints ?? []).slice(0, 2).map(ep => t(`templates.entrypoints.${ep}`, { defaultValue: ep })),
    ...(tpl.skills && tpl.skills.length > 0 ? [t('templates.skillsCount', { count: tpl.skills.length })] : []),
  ];

  return (
    <article className={reportCardClass}>
      <button type="button" onClick={onSelect} className="report-card-hit w-full text-left focus-visible:outline-none">
        <CoverPreview
          snapshot={snapshot}
          template={tpl}
          title={title}
          summary={t(`templates.summaries.${tpl.key}`, { defaultValue: tpl.purpose || title })}
        />
      </button>
      <TemplateCardFooter>{facts.join(' · ')}</TemplateCardFooter>
    </article>
  );
}

function TemplateCardFooter({ children }: { children: ReactNode }) {
  return (
    <div className="flex h-10 shrink-0 items-center justify-between gap-2 px-4 text-[12px] leading-[16px] text-dim">
      <span className="min-w-0 truncate">{children}</span>
      <ArrowUpRight
        size={14}
        aria-hidden
        className="shrink-0 -translate-x-1 opacity-0 transition-[opacity,transform] motion-base group-hover:translate-x-0 group-hover:opacity-100 group-focus-within:translate-x-0 group-focus-within:opacity-100"
      />
    </div>
  );
}

function PersonalTemplateCard({
  personal,
  resolved,
  baseTitle,
  showExample,
  timezone,
  onSelect,
}: {
  personal: PersonalTemplate;
  resolved: PageTemplate | null;
  baseTitle: string;
  showExample: boolean;
  timezone: string | undefined;
  onSelect: () => void;
}) {
  const { t } = useTranslation('reports');
  const snapshot = useMemo(
    () =>
      resolved
        ? buildTemplateSnapshot(resolved, showExample, t, {
            title: personal.name,
            summary: baseTitle,
            sampleKey: personal.template_key,
            timezone,
          })
        : undefined,
    [resolved, showExample, t, personal.name, personal.template_key, baseTitle, timezone],
  );
  const boundCount = Object.keys(personal.bindings ?? {}).length;

  return (
    <article className={reportCardClass}>
      <button
        type="button"
        onClick={onSelect}
        disabled={!resolved}
        className="report-card-hit w-full text-left focus-visible:outline-none disabled:cursor-default"
      >
        <CoverPreview
          snapshot={snapshot}
          template={resolved ?? undefined}
          title={personal.name}
          summary={baseTitle}
          templateLabel={t('personalTemplates.badge')}
        />
      </button>
      <TemplateCardFooter>
        <span className="tabular-nums lining-nums">{`v${personal.template_version}`}</span>
        <span aria-hidden>{' · '}</span>
        <span>{t('personalTemplates.boundSlots', { count: boundCount })}</span>
        <span aria-hidden>{' · '}</span>
        <Ago at={personal.created_at} timezone={timezone} />
      </TemplateCardFooter>
    </article>
  );
}

function GroupHeading({ title, count, hint }: { title: string; count: number; hint?: string }) {
  return (
    <div className="flex items-baseline gap-2">
      <h2 className="m-0 text-[13px] font-semibold leading-[20px] text-fg">{title}</h2>
      <span className="text-[12px] tabular-nums lining-nums text-dim">{count}</span>
      {hint && <span className="ml-1 truncate text-[12px] leading-[18px] text-dim">{hint}</span>}
    </div>
  );
}

export function TemplateLibrary() {
  const { t } = useTranslation('reports');
  const { resolveLabel } = usePageLabels();
  const timezone = useTimezone();
  const { data, isPending, isError, refetch } = usePageTemplates();
  const personals = usePersonalTemplates();
  const [query, setQuery] = useState('');
  const [sourceFilter, setSourceFilter] = useState<SourceFilter>('all');
  const [showExample, setShowExample] = useState(true);
  const [selected, setSelected] = useState<SelectedTemplateEntry | null>(null);
  const [drawerView, setDrawerView] = useState<'preview' | 'structure'>('preview');
  const [hoveredBlockKey, setHoveredBlockKey] = useState<string | null>(null);
  const [hoveredSlotKey, setHoveredSlotKey] = useState<string | null>(null);

  const openTemplate = (entry: SelectedTemplateEntry) => {
    setHoveredBlockKey(null);
    setHoveredSlotKey(null);
    setSelected(entry);
  };

  const allItems = data?.items ?? [];
  const items = useMemo(() => allItems.filter(tpl => !tpl.hidden), [allItems]);
  const personalItems = personals.data?.items ?? [];

  const resolvedPersonals = useMemo(
    () =>
      personalItems.map(personal => {
        const resolved = resolvePersonalTemplate(personal, allItems);
        const baseTitle = templateDisplayTitle(personal.template_key, allItems, [], t);
        return { personal, resolved, baseTitle };
      }),
    [personalItems, allItems, t],
  );

  const filteredPresets = useMemo(() => {
    const needle = query.trim().toLowerCase();
    return items.filter(tpl => {
      if (!needle) return true;
      const localizedTitle = t(`templates.titles.${tpl.key}`, { defaultValue: tpl.title });
      const localizedSummary = t(`templates.summaries.${tpl.key}`, { defaultValue: tpl.purpose ?? '' });
      const categoryLabel = t(`templates.categories.${resolveTemplateCategory(tpl)}`, { defaultValue: '' });
      return (
        localizedTitle.toLowerCase().includes(needle) ||
        localizedSummary.toLowerCase().includes(needle) ||
        categoryLabel.toLowerCase().includes(needle) ||
        tpl.title.toLowerCase().includes(needle) ||
        (tpl.purpose ?? '').toLowerCase().includes(needle) ||
        (tpl.entrypoints ?? []).some(ep =>
          t(`templates.entrypoints.${ep}`, { defaultValue: ep }).toLowerCase().includes(needle),
        ) ||
        (tpl.skills ?? []).some(s => s.toLowerCase().includes(needle))
      );
    });
  }, [items, query, t]);

  const groupedPresets = useMemo(() => {
    const buckets = new Map<TemplateCategory, PageTemplate[]>();
    for (const cat of CATEGORY_ORDER) buckets.set(cat, []);
    for (const tpl of filteredPresets) {
      const cat = resolveTemplateCategory(tpl);
      buckets.get(cat)?.push(tpl);
    }
    return CATEGORY_ORDER
      .map(category => ({ category, templates: buckets.get(category) ?? [] }))
      .filter(group => group.templates.length > 0);
  }, [filteredPresets]);

  const filteredPersonals = useMemo(() => {
    const needle = query.trim().toLowerCase();
    return resolvedPersonals.filter(({ personal, resolved }) => {
      if (!needle) return true;
      return (
        personal.name.toLowerCase().includes(needle) ||
        (resolved?.skills ?? []).some(s => s.toLowerCase().includes(needle))
      );
    });
  }, [resolvedPersonals, query]);

  const selectedSnapshot = useMemo(
    () =>
      selected
        ? buildTemplateSnapshot(selected.template, showExample, t, {
            title: selected.kind === 'personal' ? selected.personal.name : undefined,
            summary: selected.kind === 'personal' ? selected.baseTitle : undefined,
            sampleKey: selected.sampleKey,
            timezone,
          })
        : undefined,
    [selected, showExample, t, timezone],
  );
  const selectedTitle = selected
    ? selected.kind === 'personal'
      ? selected.personal.name
      : t(`templates.titles.${selected.template.key}`, { defaultValue: selected.template.title })
    : '';
  const selectedCanonicalKey = selected ? canonicalTemplateKey(selected.sampleKey) : '';
  const selectedSummary = selected
    ? selected.kind === 'personal'
      ? selected.baseTitle
      : t(`templates.summaries.${selected.sampleKey}`, {
          defaultValue: t(`templates.summaries.${selectedCanonicalKey}`, {
            defaultValue: selected.template.purpose || selectedTitle,
          }),
        })
    : '';
  const isSingleChartTemplate = Boolean(
    selected &&
      (selected.template.category === 'chart' ||
        (selected.template.blocks.length === 1 && selected.template.blocks[0].type === 'chart')),
  );

  // Single-chart templates show the template name in the drawer header, so give the lone card its metric subtitle.
  const drawerPreviewSnapshot = useMemo(() => {
    if (!selectedSnapshot) return undefined;
    if (!isSingleChartTemplate || selectedSnapshot.blocks.length !== 1) return selectedSnapshot;
    const chartTitle = showExample
      ? t(`templates.samples.chartTitles.${selectedCanonicalKey}`, { defaultValue: selectedSummary })
      : selectedSummary;
    const [only] = selectedSnapshot.blocks;
    return {
      ...selectedSnapshot,
      blocks: [{ ...only, title: chartTitle, title_key: undefined }],
    };
  }, [selectedSnapshot, isSingleChartTemplate, showExample, t, selectedCanonicalKey, selectedSummary]);

  const sampleWindowLabel = useMemo(() => {
    const period = selectedSnapshot?.header.period;
    if (!showExample || !period) return '';
    const tz = selectedSnapshot?.timezone || timezone;
    const startMs = Date.parse(period.start);
    const endMs = Date.parse(period.end);
    if (!Number.isFinite(startMs) || !Number.isFinite(endMs)) return '';
    const sameDay =
      formatDateTime(startMs, tz, { year: 'numeric', month: '2-digit', day: '2-digit' }) ===
      formatDateTime(endMs, tz, { year: 'numeric', month: '2-digit', day: '2-digit' });
    const fullOpts: Intl.DateTimeFormatOptions = {
      month: '2-digit',
      day: '2-digit',
      hour: '2-digit',
      minute: '2-digit',
      hourCycle: 'h23',
    };
    const endOpts: Intl.DateTimeFormatOptions = sameDay
      ? { hour: '2-digit', minute: '2-digit', hourCycle: 'h23' }
      : fullOpts;
    return `${formatDateTime(startMs, tz, fullOpts)}–${formatDateTime(endMs, tz, endOpts)}`;
  }, [selectedSnapshot, showExample, timezone]);

  const hoveredBlock = useMemo(
    () => (selected && hoveredBlockKey ? selected.template.blocks.find(b => b.key === hoveredBlockKey) : undefined),
    [selected, hoveredBlockKey],
  );
  const hoveredBlockRequiredSlots = useMemo(() => new Set(hoveredBlock?.slots ?? []), [hoveredBlock]);
  const hoveredBlockOptionalSlots = useMemo(() => new Set(hoveredBlock?.optional_slots ?? []), [hoveredBlock]);

  const selectedSlotLabelMap = useMemo(() => {
    const map = new Map<string, string>();
    if (!selected) return map;
    for (const slot of selected.template.slots ?? []) {
      const label = resolveLabel(slot.label_key, slot.label ?? '');
      if (label) map.set(slot.key, label);
    }
    return map;
  }, [selected, resolveLabel]);

  if (isPending) {
    return (
      <div role="status" aria-label={t('common:loading')} className="grid grid-cols-[repeat(auto-fill,minmax(min(100%,310px),1fr))] gap-4">
        {Array.from({ length: 6 }).map((_, idx) => (
          <div
            key={idx}
            aria-hidden
            className="overflow-hidden rounded-[12px] border border-line bg-panel"
          >
            <div className="flex flex-col gap-2.5 p-3.5">
              <div className="ui-skeleton h-[132px] w-full rounded-lg" />
              <div className="ui-skeleton mt-0.5 h-4 w-2/5 rounded" />
              <div className="ui-skeleton h-3 w-4/5 rounded" />
            </div>
            <div className="flex h-10 items-center px-4">
              <div className="ui-skeleton h-3 w-32 rounded" />
            </div>
          </div>
        ))}
      </div>
    );
  }

  if (isError) {
    return (
      <div className="rounded-[12px] border border-line bg-panel">
        <EmptyState
          tone="bad"
          icon={<AlertTriangle size={20} />}
          title={t('templates.loadFailed')}
          action={
            <Button size="sm" variant="primary" onClick={() => void refetch()}>
              {t('gallery.retry')}
            </Button>
          }
        />
      </div>
    );
  }

  const showPersonalsSection = sourceFilter !== 'preset' && (filteredPersonals.length > 0 || sourceFilter === 'personal');
  const showPresetsSection = sourceFilter !== 'personal';
  const hasFilters = Boolean(query);
  const nothingMatched =
    (sourceFilter === 'all' && filteredPersonals.length === 0 && filteredPresets.length === 0) ||
    (sourceFilter === 'preset' && filteredPresets.length === 0);

  return (
    <div className="space-y-5">
      <div className="flex flex-wrap items-center justify-between gap-2.5">
        <div className="flex w-full flex-wrap items-center gap-2 sm:w-auto">
          <SearchBox
            value={query}
            onChange={setQuery}
            label={t('templates.searchLabel')}
            placeholder={t('templates.searchPlaceholder')}
            className="w-full sm:w-64"
          />
          <ToggleChips
            single
            aria-label={t('personalTemplates.sourceFilterLabel')}
            value={[sourceFilter]}
            onChange={vals => setSourceFilter((vals[0] as SourceFilter) ?? 'all')}
            options={[
              {
                value: 'all',
                label: (
                  <>
                    <span>{t('personalTemplates.filterAll')}</span>
                    <span className="text-[11px] tabular-nums lining-nums opacity-75">
                      {items.length + personalItems.length}
                    </span>
                  </>
                ),
              },
              {
                value: 'personal',
                label: (
                  <>
                    <span>{t('personalTemplates.filterPersonal')}</span>
                    <span className="text-[11px] tabular-nums lining-nums opacity-75">
                      {personalItems.length}
                    </span>
                  </>
                ),
              },
              {
                value: 'preset',
                label: (
                  <>
                    <span>{t('personalTemplates.filterPreset')}</span>
                    <span className="text-[11px] tabular-nums lining-nums opacity-75">
                      {items.length}
                    </span>
                  </>
                ),
              },
            ]}
          />
        </div>

        <Segmented
          label={t('templates.previewMode')}
          value={showExample ? 'example' : 'empty'}
          onChange={val => setShowExample(val === 'example')}
          options={[
            {
              value: 'example',
              label: (
                <span className="inline-flex items-center gap-1">
                  <Sparkles size={12} aria-hidden />
                  {t('templates.modeExample')}
                </span>
              ),
            },
            { value: 'empty', label: t('templates.modeEmpty') },
          ]}
        />
      </div>

      {nothingMatched ? (
        <div className="rounded-[12px] border border-line bg-panel">
          <EmptyState
            icon={<Layers size={20} />}
            title={t('templates.emptyTitle')}
            action={
              hasFilters ? (
                <Button
                  size="sm"
                  onClick={() => setQuery('')}
                >
                  {t('gallery.resetFilters')}
                </Button>
              ) : undefined
            }
          >
            {t('templates.emptyHint')}
          </EmptyState>
        </div>
      ) : (
        <>
          {showPersonalsSection && (
            <section className="space-y-3">
              <GroupHeading title={t('personalTemplates.sectionTitle')} count={filteredPersonals.length} />
              {filteredPersonals.length === 0 ? (
                <div className="rounded-[12px] border border-line bg-panel">
                  <EmptyState
                    title={hasFilters ? t('templates.emptyTitle') : t('personalTemplates.emptyTitle')}
                    action={
                      hasFilters ? (
                        <Button
                          size="sm"
                          onClick={() => setQuery('')}
                        >
                          {t('gallery.resetFilters')}
                        </Button>
                      ) : undefined
                    }
                  >
                    {hasFilters ? t('templates.emptyHint') : t('personalTemplates.emptyHint')}
                  </EmptyState>
                </div>
              ) : (
                <div className="grid grid-cols-[repeat(auto-fill,minmax(min(100%,310px),1fr))] gap-4">
                  {filteredPersonals.map(({ personal, resolved, baseTitle }) => (
                    <PersonalTemplateCard
                      key={personal.key}
                      personal={personal}
                      resolved={resolved}
                      baseTitle={baseTitle}
                      showExample={showExample}
                      timezone={timezone}
                      onSelect={() => {
                        if (resolved) {
                          openTemplate({
                            kind: 'personal',
                            personal,
                            template: resolved,
                            sampleKey: personal.template_key,
                            baseTitle,
                          });
                        }
                      }}
                    />
                  ))}
                </div>
              )}
            </section>
          )}

          {showPresetsSection && groupedPresets.length > 0 && (
            <div className="space-y-6">
              {groupedPresets.map(group => (
                <section key={group.category} className="space-y-3">
                  <GroupHeading
                    title={t(`templates.categories.${group.category}`)}
                    count={group.templates.length}
                    hint={t(`templates.categoryHints.${group.category}`)}
                  />
                  <div className="grid grid-cols-[repeat(auto-fill,minmax(min(100%,310px),1fr))] gap-4">
                    {group.templates.map(tpl => (
                      <TemplateCard
                        key={tpl.key}
                        tpl={tpl}
                        showExample={showExample}
                        timezone={timezone}
                        onSelect={() => openTemplate({ kind: 'preset', template: tpl, sampleKey: tpl.key })}
                      />
                    ))}
                  </div>
                </section>
              ))}
            </div>
          )}
        </>
      )}

      <Drawer
        open={selected !== null}
        onClose={() => {
          setSelected(null);
          setHoveredBlockKey(null);
          setHoveredSlotKey(null);
        }}
        title={selectedTitle}
        width="w-[min(1120px,100vw)]"
        actions={
          selected && (
            <Segmented
              value={drawerView}
              onChange={setDrawerView}
              label={t('templates.drawerView')}
              options={[
                { value: 'preview', label: t('templates.drawerViews.preview') },
                { value: 'structure', label: t('templates.drawerViews.structure') },
              ]}
            />
          )
        }
        footer={
          selected && (selected.template.assistant_eligible || (selected.template.entrypoints ?? []).includes('inspection')) ? (
        <div className="flex w-full flex-wrap items-center justify-end gap-2">
          {(selected.template.entrypoints ?? []).includes('inspection') && (
            <Link
              to="/inspections"
              className={buttonClass({ variant: 'secondary', size: 'sm' })}
            >
              {t('templates.openInspections')}
              <ArrowUpRight size={13} aria-hidden />
            </Link>
          )}
          {selected.template.assistant_eligible && (
            <Link
              to={`/assistant?template=${encodeURIComponent(selected.template.key)}`}
              className={buttonClass({ variant: 'primary', size: 'sm' })}
            >
              {t('templates.useInAssistant')}
              <ArrowUpRight size={13} aria-hidden />
            </Link>
          )}
        </div>
          ) : undefined
        }
      >
        {selected && drawerView === 'preview' && drawerPreviewSnapshot && (
          <div className="bg-bg">
            <div className="flex flex-wrap items-center justify-between gap-2 border-b border-line bg-panel/60 px-6 py-2.5">
              <div className="flex min-w-0 flex-wrap items-center gap-2 text-[12px]">
                <Badge tone="neutral">
                  {selected.kind === 'personal'
                    ? t('personalTemplates.badge')
                    : t(`templates.categories.${resolveTemplateCategory(selected.template)}`, {
                        defaultValue: t('personalTemplates.presetBadge'),
                      })}
                </Badge>
                <span className="tabular-nums text-dim">
                  {t('templates.blocksCount', { count: selected.template.blocks.length })}
                </span>
                {sampleWindowLabel && (
                  <span className="truncate font-mono text-[11px] text-dim">
                    {t('templates.sampleWindow', { window: sampleWindowLabel })}
                  </span>
                )}
              </div>
              <Segmented
                label={t('templates.previewMode')}
                value={showExample ? 'example' : 'empty'}
                onChange={val => setShowExample(val === 'example')}
                options={[
                  {
                    value: 'example',
                    label: (
                      <span className="inline-flex items-center gap-1">
                        <Sparkles size={12} aria-hidden />
                        {t('templates.modeExample')}
                      </span>
                    ),
                  },
                  { value: 'empty', label: t('templates.modeEmpty') },
                ]}
              />
            </div>
            <div className="px-6 py-5">
              <PageView snapshot={drawerPreviewSnapshot} showHeader={!isSingleChartTemplate} hideTitle />
            </div>
          </div>
        )}
        {selected && drawerView === 'structure' && (
          <div className="space-y-5 p-5">
            <div className="flex flex-wrap items-center justify-between gap-3 border-b border-line pb-3.5">
              <p className="m-0 min-w-0 flex-1 text-[13px] leading-5 text-muted">{selectedSummary}</p>
              <div className="flex flex-wrap items-center gap-1.5">
                {selected.kind === 'personal' ? (
                  <>
                    <Badge tone="accent">{t('personalTemplates.badge')}</Badge>
                    <Badge tone="neutral">{t('personalTemplates.baseTemplate', { name: selected.baseTitle })}</Badge>
                    <span className="text-[12px] text-dim">
                      <Ago at={selected.personal.created_at} timezone={timezone} />
                    </span>
                  </>
                ) : (
                  <Badge tone="neutral">
                    {t(`templates.categories.${resolveTemplateCategory(selected.template)}`, {
                      defaultValue: t('personalTemplates.presetBadge'),
                    })}
                  </Badge>
                )}
                {(selected.template.entrypoints ?? []).map(ep => (
                  <Badge key={ep} tone="neutral">
                    {t(`templates.entrypoints.${ep}`, { defaultValue: ep })}
                  </Badge>
                ))}
                {(selected.template.skills ?? []).map(sk => (
                  <Badge key={sk} tone="accent">
                    {sk}
                  </Badge>
                ))}
              </div>
            </div>

            <section className="space-y-2">
              <h3 className="flex items-center gap-1.5 text-[12px] font-semibold text-muted">
                <Layers size={13} aria-hidden />
                {t('templates.layoutTitle', { count: selected.template.blocks.length })}
              </h3>
              <div className="grid grid-cols-12 gap-2">
                {selected.template.blocks.map(blk => {
                  const blkTitle = blk.title_key
                    ? resolveLabel(blk.title_key, blk.title)
                    : (blk.title || t(`blocks.defaultTitle.${blk.type}`, { defaultValue: blk.type }));
                  const typeLabel = blk.kind
                    ? t(`chart.kinds.${blk.kind}`, {
                        defaultValue: t(`blocks.defaultTitle.${blk.type}`, { defaultValue: blk.type }),
                      })
                    : t(`blocks.defaultTitle.${blk.type}`, { defaultValue: blk.type });
                  const blockSlotKeys = [...(blk.slots ?? []), ...(blk.optional_slots ?? [])];
                  const isSelfHovered = hoveredBlockKey === blk.key;
                  const isLinkedFromSlot = hoveredSlotKey !== null && blockSlotKeys.includes(hoveredSlotKey);
                  const isActive = isSelfHovered || isLinkedFromSlot;
                  const isDimmed = (hoveredBlockKey !== null || hoveredSlotKey !== null) && !isActive;
                  return (
                    <div
                      key={blk.key}
                      tabIndex={0}
                      onMouseEnter={() => setHoveredBlockKey(blk.key)}
                      onMouseLeave={() => setHoveredBlockKey(cur => (cur === blk.key ? null : cur))}
                      onFocus={() => setHoveredBlockKey(blk.key)}
                      onBlur={() => setHoveredBlockKey(cur => (cur === blk.key ? null : cur))}
                      className={cx(
                        'motion-fast cursor-default rounded-md border p-2.5 transition-[border-color,background-color,opacity,box-shadow] focus-visible:outline-none',
                        blk.fold && 'border-dashed',
                        isActive
                          ? 'border-accent-fg bg-accent-soft/60 shadow-[inset_0_0_0_1px_var(--color-accent-fg)]'
                          : 'border-line bg-bg/70 hover:border-line-strong',
                        isDimmed && 'opacity-45',
                        widthColSpan[blk.width] ?? 'col-span-12',
                      )}
                    >
                      <div className="flex flex-wrap items-center justify-between gap-1">
                        <span className="text-[12px] font-medium text-fg">{blkTitle}</span>
                        <div className="flex items-center gap-1">
                          {typeLabel !== blkTitle && <Badge tone="neutral">{typeLabel}</Badge>}
                          {blk.fold && <Badge tone="warn">{t('templates.foldedBadge')}</Badge>}
                        </div>
                      </div>
                      {blockSlotKeys.length > 0 && (
                        <div className="mt-1.5 flex flex-wrap gap-1">
                          {blockSlotKeys.map(sKey => {
                            const label = selectedSlotLabelMap.get(sKey);
                            if (!label) return null;
                            const slotMatched = hoveredSlotKey === sKey;
                            return (
                              <span
                                key={sKey}
                                className={cx(
                                  'rounded px-1.5 py-px text-[10px] leading-4',
                                  slotMatched
                                    ? 'bg-accent text-on-accent font-medium'
                                    : 'bg-panel-2/80 text-dim',
                                )}
                              >
                                {label}
                              </span>
                            );
                          })}
                        </div>
                      )}
                    </div>
                  );
                })}
              </div>
            </section>

            <section className="space-y-2">
              <h3 className="flex items-center gap-1.5 text-[12px] font-semibold text-muted">
                <Blocks size={13} aria-hidden />
                {t('templates.slotsTitle', { count: selected.template.slots.length })}
              </h3>
              <div className="overflow-hidden border-y border-line-strong">
                <table className="w-full text-left text-[12px]">
                  <thead className="border-b border-line-strong text-[11px] text-dim">
                    <tr>
                      <th className="py-1.5 pl-2 pr-3 font-medium">{t('templates.slotLabel')}</th>
                      <th className="py-1.5 pr-2 font-medium">{t('templates.slotSources')}</th>
                    </tr>
                  </thead>
                  <tbody className="divide-y divide-line">
                    {selected.template.slots.map(slot => {
                      const lockedBinding =
                        selected.kind === 'personal' ? selected.personal.bindings?.[slot.key] : undefined;
                      const slotLabel = resolveLabel(slot.label_key, slot.label ?? '');
                      const isSelfHovered = hoveredSlotKey === slot.key;
                      const isRequiredByHoveredBlock = hoveredBlockRequiredSlots.has(slot.key);
                      const isOptionalByHoveredBlock = hoveredBlockOptionalSlots.has(slot.key);
                      const isHighlighted = isSelfHovered || isRequiredByHoveredBlock || isOptionalByHoveredBlock;
                      const isDimmed = (hoveredBlockKey !== null || hoveredSlotKey !== null) && !isHighlighted;
                      return (
                        <tr
                          key={slot.key}
                          tabIndex={0}
                          onMouseEnter={() => setHoveredSlotKey(slot.key)}
                          onMouseLeave={() => setHoveredSlotKey(cur => (cur === slot.key ? null : cur))}
                          onFocus={() => setHoveredSlotKey(slot.key)}
                          onBlur={() => setHoveredSlotKey(cur => (cur === slot.key ? null : cur))}
                          className={cx(
                            'motion-fast transition-[background-color,opacity] focus-visible:outline-none',
                            isHighlighted
                              ? 'bg-accent-soft/55 shadow-[inset_2px_0_0_var(--color-accent-fg)]'
                              : 'hover:bg-panel-2/40',
                            isDimmed && 'opacity-45',
                          )}
                        >
                          <td className="py-1.5 pl-2 pr-3 text-fg">
                            <span>{slotLabel}</span>
                            {slot.required && (
                              <Tooltip content={t('templates.required')}>
                                <span tabIndex={0} className="ml-1 text-bad">
                                  *
                                </span>
                              </Tooltip>
                            )}
                            {isOptionalByHoveredBlock && !isRequiredByHoveredBlock && (
                              <span className="ml-1.5 rounded bg-panel-2 px-1 py-px text-[10px] text-dim">
                                {t('templates.optionalSlot')}
                              </span>
                            )}
                          </td>
                          <td className="py-1.5 pr-2 text-[12px] text-dim">
                            {lockedBinding ? (
                              <span className="inline-flex items-center gap-1.5 text-accent-fg">
                                <span>
                                  {t(`evidence.tools.${lockedBinding.kind}`, { defaultValue: lockedBinding.kind })}
                                </span>
                                <Badge tone="accent">{t('personalTemplates.lockedSource')}</Badge>
                              </span>
                            ) : (
                              // One label per source kind: several picks from the same tool read as one source.
                              [
                                ...new Set(
                                  slot.sources.map(s =>
                                    s.kind === '*'
                                      ? t('templates.anyReadSource')
                                      : t(`evidence.tools.${s.kind}`, { defaultValue: s.kind }),
                                  ),
                                ),
                              ].join(' · ')
                            )}
                          </td>
                        </tr>
                      );
                    })}
                  </tbody>
                </table>
              </div>
            </section>

          </div>
        )}
      </Drawer>
    </div>
  );
}
