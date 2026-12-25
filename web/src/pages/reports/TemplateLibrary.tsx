import { useMemo, useState, type ReactNode } from 'react';
import {
  AlertTriangle,
  ArrowUpRight,
  GitFork,
  Globe,
  Layers,
  Pencil,
  Plus,
  Sparkles,
  Trash2,
} from 'lucide-react';
import { useTranslation } from 'react-i18next';
import { useCanOperate, useTimezone } from '../../lib/session';
import {
  Ago,
  Button,
  ConfirmDialog,
  EmptyState,
  SearchBox,
  Segmented,
  ToggleChips,
  Tooltip,
  toast,
} from '../../ui';
import {
  describeError,
  useCustomTemplates,
  useDeleteCustomTemplate,
  useForkTemplate,
  usePageTemplates,
  usePersonalTemplates,
} from './api';
import { CoverPreview, reportCardClass } from './blocks/Thumbnails';
import {
  buildTemplateSnapshot,
  customTemplateToPageTemplate,
  resolvePersonalTemplate,
  templateDisplayTitle,
} from './templatePreview';
import { TemplatePreviewDrawer, type SelectedTemplateEntry } from './TemplatePreviewDrawer';
import { TemplateStudioDrawer } from './TemplateStudioDrawer';
import type { CustomTemplate, PageTemplate, PersonalTemplate, TemplateCategory } from './types';

type SourceFilter = 'all' | 'personal' | 'platform' | 'preset';

const CATEGORY_ORDER: readonly TemplateCategory[] = ['incident', 'analysis', 'periodic', 'chart'];

function resolveTemplateCategory(tpl: PageTemplate): TemplateCategory {
  if (tpl.category && (CATEGORY_ORDER as readonly string[]).includes(tpl.category)) {
    return tpl.category as TemplateCategory;
  }
  return 'analysis';
}

function TemplateCardFooter({ children, actions }: { children: ReactNode; actions?: ReactNode }) {
  return (
    <div className="flex h-10 shrink-0 items-center justify-between gap-2 px-4 text-[12px] leading-[16px] text-dim">
      <span className="min-w-0 truncate">{children}</span>
      {actions ? (
        <div className="flex shrink-0 items-center gap-1">{actions}</div>
      ) : (
        <ArrowUpRight
          size={14}
          aria-hidden
          className="shrink-0 -translate-x-1 opacity-0 transition-[opacity,transform] motion-base group-hover:translate-x-0 group-hover:opacity-100 group-focus-within:translate-x-0 group-focus-within:opacity-100"
        />
      )}
    </div>
  );
}

function PresetTemplateCard({
  tpl,
  showExample,
  timezone,
  canOperate,
  forking,
  onSelect,
  onFork,
}: {
  tpl: PageTemplate;
  showExample: boolean;
  timezone: string | undefined;
  canOperate: boolean;
  forking: boolean;
  onSelect: () => void;
  onFork: () => void;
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
      <TemplateCardFooter
        actions={
          canOperate ? (
            <button
              type="button"
              disabled={forking}
              onClick={e => {
                e.stopPropagation();
                onFork();
              }}
              className="motion-fast inline-flex items-center gap-1 rounded-md border border-line bg-panel px-2 py-1 text-[11px] font-medium text-muted transition-colors hover:border-accent/60 hover:text-accent-text disabled:opacity-50"
            >
              <GitFork size={11} aria-hidden />
              <span>{t('studio.forkAction')}</span>
            </button>
          ) : undefined
        }
      >
        {facts.join(' · ')}
      </TemplateCardFooter>
    </article>
  );
}

function LegacyPersonalTemplateCard({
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

function CustomTemplateCard({
  custom,
  resolved,
  baseTitle,
  showExample,
  timezone,
  canOperate,
  forking,
  onSelect,
  onEdit,
  onFork,
  onDelete,
}: {
  custom: CustomTemplate;
  resolved: PageTemplate | null;
  baseTitle: string;
  showExample: boolean;
  timezone: string | undefined;
  canOperate: boolean;
  forking: boolean;
  onSelect: () => void;
  onEdit: () => void;
  onFork: () => void;
  onDelete: () => void;
}) {
  const { t } = useTranslation('reports');
  const snapshot = useMemo(
    () =>
      resolved
        ? buildTemplateSnapshot(resolved, showExample, t, {
            title: custom.name,
            summary: custom.description || baseTitle,
            sampleKey: custom.base_template_key || custom.template_key,
            timezone,
          })
        : undefined,
    [resolved, showExample, t, custom, baseTitle, timezone],
  );
  const scopeLabel =
    custom.scope === 'platform' ? t('studio.scopes.platform') : t('personalTemplates.badge');
  const blockCount = custom.layout_spec?.blocks?.length ?? resolved?.blocks.length ?? 0;

  return (
    <article className={reportCardClass} data-custom-template={custom.key}>
      <button
        type="button"
        onClick={onSelect}
        disabled={!resolved}
        className="report-card-hit w-full text-left focus-visible:outline-none disabled:cursor-default"
      >
        <CoverPreview
          snapshot={snapshot}
          template={resolved ?? undefined}
          title={custom.name}
          summary={custom.description || baseTitle}
          templateLabel={scopeLabel}
        />
      </button>
      <TemplateCardFooter
        actions={
          <>
            {custom.can_edit && (
              <Tooltip content={t('studio.editAction')}>
                <button
                  type="button"
                  aria-label={`${t('studio.editAction')} · ${custom.name}`}
                  onClick={e => {
                    e.stopPropagation();
                    onEdit();
                  }}
                  className="motion-fast inline-flex items-center gap-1 rounded-md border border-line bg-panel px-2 py-1 text-[11px] font-medium text-fg transition-colors hover:border-accent/60 hover:text-accent-text"
                >
                  <Pencil size={11} aria-hidden />
                  <span>{t('studio.editAction')}</span>
                </button>
              </Tooltip>
            )}
            {canOperate && (
              <Tooltip content={t('studio.forkAction')}>
                <button
                  type="button"
                  disabled={forking}
                  aria-label={`${t('studio.forkAction')} · ${custom.name}`}
                  onClick={e => {
                    e.stopPropagation();
                    onFork();
                  }}
                  className="motion-fast inline-flex items-center gap-1 rounded-md border border-line bg-panel px-1.5 py-1 text-[11px] font-medium text-muted transition-colors hover:border-accent/60 hover:text-accent-text disabled:opacity-50"
                >
                  <GitFork size={11} aria-hidden />
                </button>
              </Tooltip>
            )}
            {custom.can_delete && (
              <Tooltip content={t('gallery.delete')}>
                <button
                  type="button"
                  aria-label={`${t('gallery.delete')} · ${custom.name}`}
                  onClick={e => {
                    e.stopPropagation();
                    onDelete();
                  }}
                  className="motion-fast inline-flex items-center rounded-md border border-line bg-panel px-1.5 py-1 text-[11px] text-dim transition-colors hover:border-bad-line hover:text-bad-text"
                >
                  <Trash2 size={11} aria-hidden />
                </button>
              </Tooltip>
            )}
          </>
        }
      >
        <span className="inline-flex items-center gap-1.5">
          {custom.scope === 'platform' && <Globe size={11} aria-hidden className="text-accent-fg" />}
          <span className="tabular-nums">{t('templates.blocksCount', { count: blockCount })}</span>
          {custom.theme && custom.theme !== 'auto' && (
            <>
              <span aria-hidden>·</span>
              <span>{t(`studio.themes.${custom.theme}`, { defaultValue: custom.theme })}</span>
            </>
          )}
          <span aria-hidden>·</span>
          <Ago at={custom.updated_at || custom.created_at} timezone={timezone} />
        </span>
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
  const timezone = useTimezone();
  const canOperate = useCanOperate();
  const { data, isPending, isError, refetch } = usePageTemplates();
  const customQuery = useCustomTemplates();
  const personalQuery = usePersonalTemplates();
  const forkTemplate = useForkTemplate();
  const deleteTemplate = useDeleteCustomTemplate();

  const [query, setQuery] = useState('');
  const [sourceFilter, setSourceFilter] = useState<SourceFilter>('all');
  const [showExample, setShowExample] = useState(true);
  const [selected, setSelected] = useState<SelectedTemplateEntry | null>(null);
  const [studioOpen, setStudioOpen] = useState(false);
  const [studioTarget, setStudioTarget] = useState<CustomTemplate | null>(null);
  const [deleteTarget, setDeleteTarget] = useState<CustomTemplate | null>(null);

  const openBlankStudio = () => {
    setStudioTarget(null);
    setStudioOpen(true);
  };

  const openEditStudio = (ct: CustomTemplate) => {
    setSelected(null);
    setStudioTarget(ct);
    setStudioOpen(true);
  };

  const handleFork = (sourceId: string | number) => {
    if (forkTemplate.isPending) return;
    forkTemplate.mutate(
      { id: sourceId },
      {
        onSuccess: forked => {
          toast({ title: t('studio.forkedToast', { name: forked.name }), tone: 'ok' });
          setSelected(null);
          setStudioTarget(forked);
          setStudioOpen(true);
        },
        onError: err => {
          toast({ title: describeError(err, t('studio.forkFailed')), tone: 'bad' });
        },
      },
    );
  };

  const handleConfirmDelete = () => {
    if (!deleteTarget || deleteTemplate.isPending) return;
    deleteTemplate.mutate(deleteTarget.id, {
      onSuccess: () => {
        toast({ title: t('studio.deletedToast', { name: deleteTarget.name }), tone: 'ok' });
        if (selected?.kind === 'custom' && selected.custom.id === deleteTarget.id) {
          setSelected(null);
        }
        setDeleteTarget(null);
      },
      onError: err => {
        toast({ title: describeError(err, t('studio.deleteFailed')), tone: 'bad' });
      },
    });
  };

  const allPresets = data?.items ?? [];
  const presets = useMemo(() => allPresets.filter(tpl => !tpl.hidden), [allPresets]);
  const customItems = customQuery.data?.items ?? [];
  const legacyPersonalItems = useMemo(() => {
    const customIds = new Set(customItems.map(c => String(c.id)));
    return (personalQuery.data?.items ?? []).filter(p => {
      const m = /^(?:personal:|personal-)(\d+)$/.exec(p.key);
      return !m || !customIds.has(m[1]);
    });
  }, [customItems, personalQuery.data?.items]);

  const resolvedCustoms = useMemo(
    () =>
      customItems.map(custom => ({
        custom,
        resolved: customTemplateToPageTemplate(custom, allPresets),
        baseTitle: templateDisplayTitle(custom.base_template_key || custom.template_key, allPresets, [], t),
      })),
    [customItems, allPresets, t],
  );

  const resolvedLegacyPersonals = useMemo(
    () =>
      legacyPersonalItems.map(personal => ({
        personal,
        resolved: resolvePersonalTemplate(personal, allPresets),
        baseTitle: templateDisplayTitle(personal.template_key, allPresets, [], t),
      })),
    [legacyPersonalItems, allPresets, t],
  );

  const personalCount = useMemo(
    () => customItems.filter(c => c.scope === 'personal').length + legacyPersonalItems.length,
    [customItems, legacyPersonalItems.length],
  );
  const platformCount = useMemo(
    () => customItems.filter(c => c.scope === 'platform').length,
    [customItems],
  );

  const filteredPresets = useMemo(() => {
    const needle = query.trim().toLowerCase();
    return presets.filter(tpl => {
      if (!needle) return true;
      const localizedTitle = t(`templates.titles.${tpl.key}`, { defaultValue: tpl.title });
      const localizedSummary = t(`templates.summaries.${tpl.key}`, { defaultValue: tpl.purpose ?? '' });
      return (
        localizedTitle.toLowerCase().includes(needle) ||
        localizedSummary.toLowerCase().includes(needle) ||
        tpl.title.toLowerCase().includes(needle) ||
        (tpl.skills ?? []).some(s => s.toLowerCase().includes(needle))
      );
    });
  }, [presets, query, t]);

  const groupedPresets = useMemo(() => {
    const buckets = new Map<TemplateCategory, PageTemplate[]>();
    for (const cat of CATEGORY_ORDER) buckets.set(cat, []);
    for (const tpl of filteredPresets) buckets.get(resolveTemplateCategory(tpl))?.push(tpl);
    return CATEGORY_ORDER
      .map(category => ({ category, templates: buckets.get(category) ?? [] }))
      .filter(group => group.templates.length > 0);
  }, [filteredPresets]);

  const filteredCustoms = useMemo(() => {
    const needle = query.trim().toLowerCase();
    return resolvedCustoms.filter(({ custom, baseTitle }) => {
      if (sourceFilter === 'personal' && custom.scope !== 'personal') return false;
      if (sourceFilter === 'platform' && custom.scope !== 'platform') return false;
      if (!needle) return true;
      return (
        custom.name.toLowerCase().includes(needle) ||
        (custom.description ?? '').toLowerCase().includes(needle) ||
        baseTitle.toLowerCase().includes(needle)
      );
    });
  }, [resolvedCustoms, sourceFilter, query]);

  const filteredLegacyPersonals = useMemo(() => {
    if (sourceFilter === 'platform' || sourceFilter === 'preset') return [];
    const needle = query.trim().toLowerCase();
    return resolvedLegacyPersonals.filter(({ personal, baseTitle }) => {
      if (!needle) return true;
      return personal.name.toLowerCase().includes(needle) || baseTitle.toLowerCase().includes(needle);
    });
  }, [resolvedLegacyPersonals, sourceFilter, query]);

  if (isPending) {
    return (
      <div role="status" aria-label={t('common:loading')} className="grid grid-cols-[repeat(auto-fill,minmax(min(100%,310px),1fr))] gap-4">
        {Array.from({ length: 6 }).map((_, idx) => (
          <div key={idx} aria-hidden className="overflow-hidden rounded-[12px] border border-line bg-panel">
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

  const totalCustomShown = filteredCustoms.length + filteredLegacyPersonals.length;
  const showCustomsSection =
    sourceFilter !== 'preset' &&
    (totalCustomShown > 0 || sourceFilter === 'personal' || sourceFilter === 'platform');
  const showPresetsSection = sourceFilter === 'all' || sourceFilter === 'preset';
  const hasFilters = Boolean(query);
  const nothingMatched =
    (sourceFilter === 'all' && totalCustomShown === 0 && filteredPresets.length === 0) ||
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
                      {presets.length + customItems.length + legacyPersonalItems.length}
                    </span>
                  </>
                ),
              },
              {
                value: 'personal',
                label: (
                  <>
                    <span>{t('personalTemplates.filterPersonal')}</span>
                    <span className="text-[11px] tabular-nums lining-nums opacity-75">{personalCount}</span>
                  </>
                ),
              },
              {
                value: 'platform',
                label: (
                  <>
                    <span>{t('studio.filterPlatform')}</span>
                    <span className="text-[11px] tabular-nums lining-nums opacity-75">{platformCount}</span>
                  </>
                ),
              },
              {
                value: 'preset',
                label: (
                  <>
                    <span>{t('personalTemplates.filterPreset')}</span>
                    <span className="text-[11px] tabular-nums lining-nums opacity-75">{presets.length}</span>
                  </>
                ),
              },
            ]}
          />
        </div>

        <div className="flex flex-wrap items-center gap-2">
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
          {canOperate && (
            <Button size="sm" variant="primary" onClick={openBlankStudio}>
              <Plus size={13} aria-hidden />
              <span>{t('studio.newBlankButton')}</span>
            </Button>
          )}
        </div>
      </div>

      {nothingMatched ? (
        <div className="rounded-[12px] border border-line bg-panel">
          <EmptyState
            icon={<Layers size={20} />}
            title={t('templates.emptyTitle')}
            action={
              hasFilters ? (
                <Button size="sm" onClick={() => setQuery('')}>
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
          {showCustomsSection && (
            <section className="space-y-3">
              <GroupHeading
                title={
                  sourceFilter === 'platform'
                    ? t('studio.platformSectionTitle')
                    : sourceFilter === 'personal'
                      ? t('personalTemplates.sectionTitle')
                      : t('studio.customSectionTitle')
                }
                count={totalCustomShown}
              />
              {totalCustomShown === 0 ? (
                <div className="rounded-[12px] border border-line bg-panel">
                  <EmptyState
                    title={hasFilters ? t('templates.emptyTitle') : t('personalTemplates.emptyTitle')}
                    action={
                      hasFilters ? (
                        <Button size="sm" onClick={() => setQuery('')}>
                          {t('gallery.resetFilters')}
                        </Button>
                      ) : canOperate ? (
                        <Button size="sm" variant="primary" onClick={openBlankStudio}>
                          <Plus size={13} aria-hidden />
                          <span>{t('studio.newBlankButton')}</span>
                        </Button>
                      ) : undefined
                    }
                  >
                    {hasFilters ? t('templates.emptyHint') : t('personalTemplates.emptyHint')}
                  </EmptyState>
                </div>
              ) : (
                <div className="grid grid-cols-[repeat(auto-fill,minmax(min(100%,310px),1fr))] gap-4">
                  {filteredCustoms.map(({ custom, resolved, baseTitle }) => (
                    <CustomTemplateCard
                      key={custom.key}
                      custom={custom}
                      resolved={resolved}
                      baseTitle={baseTitle}
                      showExample={showExample}
                      timezone={timezone}
                      canOperate={canOperate}
                      forking={forkTemplate.isPending}
                      onSelect={() => {
                        if (resolved) {
                          setSelected({
                            kind: 'custom',
                            custom,
                            template: resolved,
                            sampleKey: custom.base_template_key || custom.template_key,
                            baseTitle,
                          });
                        }
                      }}
                      onEdit={() => openEditStudio(custom)}
                      onFork={() => handleFork(custom.id)}
                      onDelete={() => setDeleteTarget(custom)}
                    />
                  ))}
                  {filteredLegacyPersonals.map(({ personal, resolved, baseTitle }) => (
                    <LegacyPersonalTemplateCard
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
                  <GroupHeading
                    title={t(`templates.categories.${group.category}`)}
                    count={group.templates.length}
                    hint={t(`templates.categoryHints.${group.category}`)}
                  />
                  <div className="grid grid-cols-[repeat(auto-fill,minmax(min(100%,310px),1fr))] gap-4">
                    {group.templates.map(tpl => (
                      <PresetTemplateCard
                        key={tpl.key}
                        tpl={tpl}
                        showExample={showExample}
                        timezone={timezone}
                        canOperate={canOperate}
                        forking={forkTemplate.isPending}
                        onSelect={() => setSelected({ kind: 'preset', template: tpl, sampleKey: tpl.key })}
                        onFork={() => handleFork(tpl.key)}
                      />
                    ))}
                  </div>
                </section>
              ))}
            </div>
          )}
        </>
      )}

      <TemplatePreviewDrawer
        selected={selected}
        showExample={showExample}
        onShowExampleChange={setShowExample}
        canOperate={canOperate}
        forking={forkTemplate.isPending}
        onClose={() => setSelected(null)}
        onEditCustom={openEditStudio}
        onFork={handleFork}
        onDeleteCustom={setDeleteTarget}
      />

      <TemplateStudioDrawer
        open={studioOpen}
        template={studioTarget}
        presets={allPresets}
        onClose={() => setStudioOpen(false)}
      />

      <ConfirmDialog
        open={deleteTarget !== null}
        onOpenChange={open => { if (!open) setDeleteTarget(null); }}
        title={t('studio.confirmDeleteTitle')}
        confirm={t('gallery.delete')}
        tone="danger"
        pending={deleteTemplate.isPending}
        onConfirm={handleConfirmDelete}
      >
        {t('studio.confirmDeleteHint', { name: deleteTarget?.name ?? '' })}
      </ConfirmDialog>
    </div>
  );
}
