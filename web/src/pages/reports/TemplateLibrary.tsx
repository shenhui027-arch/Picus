import { useMemo, useState } from 'react';
import { ArrowUpRight, Blocks, Bookmark, Layers, Sparkles, Trash2 } from 'lucide-react';
import { Link } from 'react-router';
import { useTranslation } from 'react-i18next';
import { Ago, Badge, Button, buttonClass, Drawer, EmptyState, IconButton, ToggleChips } from '../../ui';
import { cx } from '../../ui/cx';
import { useTimezone } from '../incidents/time';
import { SearchBox } from '../mcp/parts';
import { usePageTemplates, usePersonalTemplates } from './api';
import { CoverPreview } from './blocks/Thumbnails';
import { usePageLabels } from './labels';
import { buildTemplateSnapshot, resolvePersonalTemplate, templateDisplayTitle } from './templatePreview';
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
  onSelect,
}: {
  tpl: PageTemplate;
  showExample: boolean;
  onSelect: () => void;
}) {
  const { t } = useTranslation('reports');
  const snapshot = useMemo(() => buildTemplateSnapshot(tpl, showExample, t), [tpl, showExample, t]);
  const title = t(`templates.titles.${tpl.key}`, { defaultValue: tpl.title });
  const category = resolveTemplateCategory(tpl);
  const categoryLabel = t(`templates.categories.${category}`, { defaultValue: '' });

  return (
    <article
      className="group flex flex-col overflow-hidden rounded-[12px] border border-line bg-panel transition-[border-color,box-shadow] motion-fast hover:border-line-strong hover:shadow-[0_10px_28px_-14px_rgba(0,0,0,0.7)]"
    >
      <button
        type="button"
        onClick={onSelect}
        className="w-full text-left focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-accent/60"
      >
        <CoverPreview
          snapshot={snapshot}
          title={title}
          summary={t(`templates.summaries.${tpl.key}`, { defaultValue: tpl.purpose || title })}
          path={`${tpl.blocks.length} ${t('templates.blocksUnit')}`}
          templateLabel={categoryLabel || undefined}
          status={showExample ? 'done' : undefined}
          example={showExample && tpl.example}
        />
      </button>

      <div className="flex flex-1 flex-col justify-end border-t border-line bg-panel px-3.5 py-2.5">
        <div className="flex flex-wrap items-center justify-between gap-2">
          <div className="flex min-w-0 flex-wrap items-center gap-1.5">
            {category === 'chart' ? (
              <Badge tone="accent">{t('templates.chartCardBadge')}</Badge>
            ) : (
              <Badge tone="neutral">{t('personalTemplates.presetBadge')}</Badge>
            )}
            <span className="rounded bg-panel-2 px-1.5 py-0.5 text-[11px] tabular-nums lining-nums text-dim">
              {`v${tpl.version}`}
            </span>
            {(tpl.entrypoints ?? []).slice(0, 2).map(ep => (
              <Badge key={ep} tone="neutral">
                {t(`templates.entrypoints.${ep}`, { defaultValue: ep })}
              </Badge>
            ))}
            {tpl.skills && tpl.skills.length > 0 && (
              <Badge tone="neutral">{t('templates.skillsCount', { count: tpl.skills.length })}</Badge>
            )}
          </div>
          <Button size="sm" variant="ghost" onClick={onSelect}>
            {t('templates.inspect')}
          </Button>
        </div>
      </div>
    </article>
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
          })
        : undefined,
    [resolved, showExample, t, personal.name, personal.template_key, baseTitle],
  );
  const boundCount = Object.keys(personal.bindings ?? {}).length;

  return (
    <article
      className="group flex flex-col overflow-hidden rounded-[12px] border border-line bg-panel transition-[border-color,box-shadow] motion-fast hover:border-line-strong hover:shadow-[0_10px_28px_-14px_rgba(0,0,0,0.7)]"
    >
      <button
        type="button"
        onClick={onSelect}
        disabled={!resolved}
        className="w-full text-left focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-accent/60 disabled:cursor-default"
      >
        <CoverPreview
          snapshot={snapshot}
          title={personal.name}
          summary={baseTitle}
          path={resolved ? `${resolved.blocks.length} ${t('templates.blocksUnit')}` : undefined}
          templateLabel={t('personalTemplates.badge')}
          status={showExample ? 'done' : undefined}
          example={showExample && (resolved?.example ?? false)}
        />
      </button>

      <div className="flex flex-1 flex-col justify-between gap-2.5 border-t border-line bg-panel px-3.5 py-2.5">
        <div className="flex flex-wrap items-center gap-1.5 text-[12px] text-dim">
          <Badge tone="accent">{t('personalTemplates.badge')}</Badge>
          <span className="rounded bg-panel-2 px-1.5 py-0.5 text-[11px] tabular-nums lining-nums text-dim">
            {`v${personal.template_version}`}
          </span>
          {baseTitle && <span className="truncate">{baseTitle}</span>}
        </div>

        <div className="flex flex-wrap items-center justify-between gap-2 border-t border-panel-2 pt-2">
          <div className="flex min-w-0 items-center gap-2 text-[12px] text-dim">
            <span className="tabular-nums lining-nums text-muted">
              {t('personalTemplates.boundSlots', { count: boundCount })}
            </span>
            <span aria-hidden>·</span>
            <Ago at={personal.created_at} timezone={timezone} />
          </div>
          <div className="flex items-center gap-1">
            <Button size="sm" variant="ghost" disabled={!resolved} onClick={onSelect}>
              {t('templates.inspect')}
            </Button>
            <IconButton
              label={t('personalTemplates.deleteUnsupported')}
              tone="danger"
              disabled
            >
              <Trash2 size={14} aria-hidden />
            </IconButton>
          </div>
        </div>
      </div>
    </article>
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
  const [entrypoint, setEntrypoint] = useState<string>('all');
  const [showExample, setShowExample] = useState(true);
  const [selected, setSelected] = useState<SelectedTemplateEntry | null>(null);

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

  const entrypointOptions = useMemo(() => {
    const counts = new Map<string, number>();
    for (const tpl of items) {
      for (const ep of tpl.entrypoints ?? []) {
        counts.set(ep, (counts.get(ep) ?? 0) + 1);
      }
    }
    return [
      { value: 'all', label: t('templates.allEntrypoints'), count: items.length },
      ...Array.from(counts.entries()).map(([ep, count]) => ({
        value: ep,
        label: t(`templates.entrypoints.${ep}`, { defaultValue: ep }),
        count,
      })),
    ];
  }, [items, t]);

  const filteredPresets = useMemo(() => {
    const needle = query.trim().toLowerCase();
    return items.filter(tpl => {
      if (entrypoint !== 'all' && !(tpl.entrypoints ?? []).includes(entrypoint)) return false;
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
        (tpl.skills ?? []).some(s => s.toLowerCase().includes(needle))
      );
    });
  }, [items, entrypoint, query, t]);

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
      if (entrypoint !== 'all' && !(resolved?.entrypoints ?? []).includes(entrypoint)) return false;
      if (!needle) return true;
      return (
        personal.name.toLowerCase().includes(needle) ||
        (resolved?.skills ?? []).some(s => s.toLowerCase().includes(needle))
      );
    });
  }, [resolvedPersonals, entrypoint, query]);

  const selectedSnapshot = useMemo(
    () =>
      selected
        ? buildTemplateSnapshot(selected.template, showExample, t, {
            title: selected.kind === 'personal' ? selected.personal.name : undefined,
            summary: selected.kind === 'personal' ? selected.baseTitle : undefined,
            sampleKey: selected.sampleKey,
          })
        : undefined,
    [selected, showExample, t],
  );
  const selectedTitle = selected
    ? selected.kind === 'personal'
      ? selected.personal.name
      : t(`templates.titles.${selected.template.key}`, { defaultValue: selected.template.title })
    : '';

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
      <div className="grid grid-cols-[repeat(auto-fill,minmax(min(100%,310px),1fr))] gap-4">
        {Array.from({ length: 6 }).map((_, idx) => (
          <div
            key={idx}
            className="animate-pulse overflow-hidden rounded-[12px] border border-line bg-panel"
          >
            <div className="h-[196px] bg-panel-2/60" />
            <div className="flex items-center justify-between border-t border-line px-3.5 py-2.5">
              <div className="h-4 w-28 rounded bg-panel-2" />
              <div className="h-6 w-14 rounded bg-panel-2/70" />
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
  const hasFilters = Boolean(query || entrypoint !== 'all');
  const nothingMatched =
    (sourceFilter === 'all' && filteredPersonals.length === 0 && filteredPresets.length === 0) ||
    (sourceFilter === 'preset' && filteredPresets.length === 0);

  return (
    <div className="space-y-5">
      <div className="space-y-2.5">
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

          <div
            role="group"
            aria-label={t('templates.previewMode')}
            className="inline-flex items-center rounded-md border border-line bg-bg/70 p-0.5 text-[12px]"
          >
            <button
              type="button"
              onClick={() => setShowExample(true)}
              aria-pressed={showExample}
              className={cx(
                'inline-flex items-center gap-1 rounded px-2.5 py-1 transition-colors',
                showExample ? 'bg-panel-2 font-medium text-fg' : 'text-dim hover:text-fg',
              )}
            >
              <Sparkles size={12} aria-hidden />
              {t('templates.modeExample')}
            </button>
            <button
              type="button"
              onClick={() => setShowExample(false)}
              aria-pressed={!showExample}
              className={cx(
                'rounded px-2.5 py-1 transition-colors',
                !showExample ? 'bg-panel-2 font-medium text-fg' : 'text-dim hover:text-fg',
              )}
            >
              {t('templates.modeEmpty')}
            </button>
          </div>
        </div>

        {entrypointOptions.length > 1 && (
          <ToggleChips
            single
            aria-label={t('templates.allEntrypoints')}
            options={entrypointOptions.map(opt => ({
              value: opt.value,
              label: (
                <>
                  <span>{opt.label}</span>
                  <span className="text-[11px] tabular-nums lining-nums opacity-75">{opt.count}</span>
                </>
              ),
            }))}
            value={[entrypoint]}
            onChange={vals => setEntrypoint(vals[0] ?? 'all')}
          />
        )}
      </div>

      {nothingMatched ? (
        <div className="rounded-[12px] border border-line bg-panel">
          <EmptyState
            title={t('templates.emptyTitle')}
            action={
              hasFilters ? (
                <Button
                  size="sm"
                  onClick={() => {
                    setQuery('');
                    setEntrypoint('all');
                  }}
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
              <div className="flex items-center gap-2">
                <Bookmark size={14} aria-hidden className="text-accent-fg" />
                <h2 className="m-0 text-[14px] font-semibold leading-[20px] text-fg">
                  {t('personalTemplates.sectionTitle')}
                </h2>
                <span className="rounded-full bg-panel-2 px-1.5 py-px text-[11px] tabular-nums lining-nums text-muted">
                  {filteredPersonals.length}
                </span>
              </div>
              {filteredPersonals.length === 0 ? (
                <div className="rounded-[12px] border border-line bg-panel">
                  <EmptyState
                    title={hasFilters ? t('templates.emptyTitle') : t('personalTemplates.emptyTitle')}
                    action={
                      hasFilters ? (
                        <Button
                          size="sm"
                          onClick={() => {
                            setQuery('');
                            setEntrypoint('all');
                          }}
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
                          setSelected({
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
                  <div className="flex flex-wrap items-baseline gap-2">
                    <h2 className="m-0 text-[14px] font-semibold leading-[20px] text-fg">
                      {t(`templates.categories.${group.category}`)}
                    </h2>
                    <span className="rounded-full bg-panel-2 px-1.5 py-px text-[11px] tabular-nums lining-nums text-muted">
                      {group.templates.length}
                    </span>
                    <span className="text-[12px] leading-[18px] text-dim">
                      {t(`templates.categoryHints.${group.category}`)}
                    </span>
                  </div>
                  <div className="grid grid-cols-[repeat(auto-fill,minmax(min(100%,310px),1fr))] gap-4">
                    {group.templates.map(tpl => (
                      <TemplateCard
                        key={tpl.key}
                        tpl={tpl}
                        showExample={showExample}
                        onSelect={() => setSelected({ kind: 'preset', template: tpl, sampleKey: tpl.key })}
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
        onClose={() => setSelected(null)}
        title={selectedTitle}
        meta={selected ? `v${selected.template.version}` : undefined}
        width="w-[min(720px,100vw)]"
      >
        {selected && (
          <div className="space-y-5">
            <div className="overflow-hidden rounded-[12px] border border-line bg-panel">
              <CoverPreview
                snapshot={selectedSnapshot}
                title={selectedTitle}
                summary={
                  selected.kind === 'personal'
                    ? selected.baseTitle
                    : t(`templates.summaries.${selected.sampleKey}`, { defaultValue: selected.template.purpose || selectedTitle })
                }
                path={`${selected.template.blocks.length} ${t('templates.blocksUnit')}`}
                templateLabel={
                  selected.kind === 'personal'
                    ? t('personalTemplates.badge')
                    : t(`templates.categories.${resolveTemplateCategory(selected.template)}`, {
                        defaultValue: t('personalTemplates.presetBadge'),
                      })
                }
                status={showExample ? 'done' : undefined}
                example={showExample && selected.template.example}
              />
            </div>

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

            <section className="space-y-2">
              <h3 className="flex items-center gap-1.5 text-[12px] font-semibold text-muted">
                <Layers size={13} aria-hidden />
                {t('templates.layoutTitle', { count: selected.template.blocks.length })}
              </h3>
              <div className="grid grid-cols-12 gap-2">
                {selected.template.blocks.map(blk => {
                  const blkTitle = blk.title_key
                    ? t(blk.title_key, { defaultValue: blk.title || '' })
                    : (blk.title || t(`blocks.defaultTitle.${blk.type}`, { defaultValue: '' }));
                  const typeLabel = blk.kind
                    ? t(`chart.kinds.${blk.kind}`, {
                        defaultValue: t(`blocks.defaultTitle.${blk.type}`, { defaultValue: blk.type }),
                      })
                    : t(`blocks.defaultTitle.${blk.type}`, { defaultValue: blk.type });
                  const slotLabels = blk.slots
                    .map(sKey => selectedSlotLabelMap.get(sKey))
                    .filter((v): v is string => Boolean(v));
                  return (
                    <div
                      key={blk.key}
                      className={cx(
                        'rounded-md border border-line bg-bg/70 p-2.5',
                        widthColSpan[blk.width] ?? 'col-span-12',
                      )}
                    >
                      <div className="flex flex-wrap items-center justify-between gap-1">
                        <span className="text-[12px] font-medium text-fg">{blkTitle}</span>
                        <div className="flex items-center gap-1">
                          <Badge tone="neutral">{typeLabel}</Badge>
                          {blk.fold && <Badge tone="warn">{t('templates.foldedBadge')}</Badge>}
                        </div>
                      </div>
                      {slotLabels.length > 0 && (
                        <p className="m-0 mt-1 text-[11px] text-dim">{slotLabels.join(' · ')}</p>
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
              {selected.template.notes && (
                <p className="text-[12px] leading-[18px] text-muted">
                  {t(`templates.notes.${selected.sampleKey}`, { defaultValue: selected.template.notes })}
                </p>
              )}
              <div className="overflow-hidden border-y border-line-strong">
                <table className="w-full text-left text-[12px]">
                  <thead className="border-b border-line-strong text-[11px] text-dim">
                    <tr>
                      <th className="py-1.5 pr-3 font-medium">{t('templates.slotLabel')}</th>
                      <th className="py-1.5 font-medium">{t('templates.slotSources')}</th>
                    </tr>
                  </thead>
                  <tbody className="divide-y divide-line">
                    {selected.template.slots.map(slot => {
                      const lockedBinding =
                        selected.kind === 'personal' ? selected.personal.bindings?.[slot.key] : undefined;
                      const slotLabel = resolveLabel(slot.label_key, slot.label ?? '');
                      return (
                        <tr key={slot.key}>
                          <td className="py-1.5 pr-3 text-fg">
                            <span>{slotLabel}</span>
                            {slot.required && (
                              <span className="ml-1 text-bad" title={t('templates.required')}>
                                *
                              </span>
                            )}
                          </td>
                          <td className="py-1.5 text-[12px] text-dim">
                            {lockedBinding ? (
                              <span className="inline-flex items-center gap-1.5 text-accent-fg">
                                <span>
                                  {t(`evidence.tools.${lockedBinding.kind}`, { defaultValue: lockedBinding.kind })}
                                </span>
                                <Badge tone="accent">{t('personalTemplates.lockedSource')}</Badge>
                              </span>
                            ) : (
                              slot.sources
                                .map(s =>
                                  s.kind === '*'
                                    ? t('templates.anyReadSource')
                                    : t(`evidence.tools.${s.kind}`, { defaultValue: s.kind }),
                                )
                                .join(' · ')
                            )}
                          </td>
                        </tr>
                      );
                    })}
                  </tbody>
                </table>
              </div>
            </section>

            <div className="flex flex-wrap items-center justify-end gap-2 border-t border-line pt-3">
              {selected.kind === 'personal' && (
                <IconButton
                  label={t('personalTemplates.deleteUnsupported')}
                  tone="danger"
                  disabled
                >
                  <Trash2 size={14} aria-hidden />
                </IconButton>
              )}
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
          </div>
        )}
      </Drawer>
    </div>
  );
}
