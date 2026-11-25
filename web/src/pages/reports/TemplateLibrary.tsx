import { useMemo, useState } from 'react';
import { ArrowUpRight, Blocks, Bookmark, Layers, Sparkles, Trash2 } from 'lucide-react';
import { Link } from 'react-router';
import { useTranslation } from 'react-i18next';
import { Ago, Badge, Button, buttonClass, Drawer, EmptyState, IconButton, ToggleChips } from '../../ui';
import { cx } from '../../ui/cx';
import { useTimezone } from '../incidents/time';
import { CopyButton, SearchBox } from '../mcp/parts';
import { usePageTemplates, usePersonalTemplates } from './api';
import { CoverPreview } from './blocks/Thumbnails';
import { usePageLabels } from './labels';
import { buildTemplateSnapshot, resolvePersonalTemplate, templateDisplayTitle } from './templatePreview';
import type {
  BlockWidth,
  PageTemplate,
  PersonalTemplate,
} from './types';

type SourceFilter = 'all' | 'personal' | 'preset';

type SelectedTemplateEntry =
  | { kind: 'preset'; template: PageTemplate; sampleKey: string }
  | { kind: 'personal'; personal: PersonalTemplate; template: PageTemplate; sampleKey: string; baseTitle: string };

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
          object={tpl.key}
          summary={t(`templates.summaries.${tpl.key}`, { defaultValue: tpl.purpose || title })}
          path={`${tpl.blocks.length} ${t('templates.blocksUnit')}`}
          templateLabel={title}
          status={showExample ? 'done' : undefined}
          example={showExample && tpl.example}
        />
      </button>

      <div className="flex flex-1 flex-col justify-between gap-3 p-3.5">
        <div>
          <div className="flex items-start justify-between gap-2">
            <button
              type="button"
              onClick={onSelect}
              title={title}
              className="line-clamp-1 text-left text-[14px] font-semibold leading-5 text-fg transition-colors hover:text-accent-fg"
            >
              {title}
            </button>
            <div className="flex shrink-0 items-center gap-1">
              <Badge tone="neutral">{t('personalTemplates.presetBadge')}</Badge>
              <span className="rounded bg-panel-2 px-1.5 py-0.5 font-mono text-[10.5px] text-dim">
                {`v${tpl.version}`}
              </span>
            </div>
          </div>
          <p className="mt-0.5 truncate font-mono text-[11px] text-dim">{tpl.key}</p>
        </div>

        <div className="flex flex-wrap items-center justify-between gap-2 border-t border-panel-2 pt-2.5">
          <div className="flex min-h-[22px] flex-wrap items-center gap-1">
            {(tpl.entrypoints ?? []).slice(0, 2).map(ep => (
              <Badge key={ep} tone="neutral">
                {t(`templates.entrypoints.${ep}`, { defaultValue: ep })}
              </Badge>
            ))}
            {tpl.skills && tpl.skills.length > 0 && (
              <Badge tone="accent">{t('templates.skillsCount', { count: tpl.skills.length })}</Badge>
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
          object={personal.key}
          summary={baseTitle}
          path={resolved ? `${resolved.blocks.length} ${t('templates.blocksUnit')}` : personal.key}
          templateLabel={personal.name}
          status={showExample ? 'done' : undefined}
          example={showExample && (resolved?.example ?? false)}
        />
      </button>

      <div className="flex flex-1 flex-col justify-between gap-3 p-3.5">
        <div>
          <div className="flex items-start justify-between gap-2">
            <button
              type="button"
              onClick={onSelect}
              disabled={!resolved}
              className="line-clamp-1 text-left text-[14px] font-semibold leading-5 text-fg transition-colors hover:text-accent-fg disabled:hover:text-fg"
            >
              {personal.name}
            </button>
            <div className="flex shrink-0 items-center gap-1">
              <Badge tone="accent">{t('personalTemplates.badge')}</Badge>
              <span className="rounded bg-panel-2 px-1.5 py-0.5 font-mono text-[10.5px] text-dim">
                {`v${personal.template_version}`}
              </span>
            </div>
          </div>
          <p className="mt-1 flex flex-wrap items-center gap-1.5 text-[11.5px] text-dim">
            <span className="truncate">{baseTitle}</span>
            <span aria-hidden>·</span>
            <span className="font-mono text-[11px]">{personal.key}</span>
          </p>
        </div>

        <div className="flex flex-wrap items-center justify-between gap-2 border-t border-panel-2 pt-2.5">
          <div className="flex min-w-0 items-center gap-2 text-[11.5px] text-dim">
            <span className="font-mono tabular-nums text-muted">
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

  const items = data?.items ?? [];
  const personalItems = personals.data?.items ?? [];

  const resolvedPersonals = useMemo(
    () =>
      personalItems.map(personal => {
        const resolved = resolvePersonalTemplate(personal, items);
        const baseTitle = templateDisplayTitle(personal.template_key, items, [], t);
        return { personal, resolved, baseTitle };
      }),
    [personalItems, items, t],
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
      return (
        localizedTitle.toLowerCase().includes(needle) ||
        tpl.title.toLowerCase().includes(needle) ||
        tpl.key.toLowerCase().includes(needle) ||
        (tpl.skills ?? []).some(s => s.toLowerCase().includes(needle))
      );
    });
  }, [items, entrypoint, query, t]);

  const filteredPersonals = useMemo(() => {
    const needle = query.trim().toLowerCase();
    return resolvedPersonals.filter(({ personal, resolved, baseTitle }) => {
      if (entrypoint !== 'all' && !(resolved?.entrypoints ?? []).includes(entrypoint)) return false;
      if (!needle) return true;
      return (
        personal.name.toLowerCase().includes(needle) ||
        personal.key.toLowerCase().includes(needle) ||
        personal.template_key.toLowerCase().includes(needle) ||
        baseTitle.toLowerCase().includes(needle)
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

  if (isPending) {
    return (
      <div className="grid grid-cols-[repeat(auto-fill,minmax(min(100%,310px),1fr))] gap-4">
        {Array.from({ length: 6 }).map((_, idx) => (
          <div
            key={idx}
            className="animate-pulse overflow-hidden rounded-[12px] border border-line bg-panel"
          >
            <div className="aspect-[16/9] bg-panel-2/60" />
            <div className="space-y-2 p-3.5">
              <div className="h-4 w-2/3 rounded bg-panel-2" />
              <div className="h-3 w-1/3 rounded bg-panel-2/70" />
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
                      <span className="font-mono text-[10px] opacity-75">{items.length + personalItems.length}</span>
                    </>
                  ),
                },
                {
                  value: 'personal',
                  label: (
                    <>
                      <span>{t('personalTemplates.filterPersonal')}</span>
                      <span className="font-mono text-[10px] opacity-75">{personalItems.length}</span>
                    </>
                  ),
                },
                {
                  value: 'preset',
                  label: (
                    <>
                      <span>{t('personalTemplates.filterPreset')}</span>
                      <span className="font-mono text-[10px] opacity-75">{items.length}</span>
                    </>
                  ),
                },
              ]}
            />
          </div>

          <div
            role="group"
            aria-label={t('templates.previewMode')}
            className="inline-flex items-center rounded-md border border-line bg-bg/70 p-0.5 text-xs"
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
                  <span className="font-mono text-[10px] opacity-75">{opt.count}</span>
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
                <h2 className="m-0 text-sm font-semibold text-fg">{t('personalTemplates.sectionTitle')}</h2>
                <span className="rounded-full bg-panel-2 px-1.5 py-px font-mono text-[11px] tabular-nums text-muted">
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

          {showPresetsSection && filteredPresets.length > 0 && (
            <section className="space-y-3">
              {(sourceFilter === 'all' && personalItems.length > 0) && (
                <div className="flex items-center gap-2">
                  <Layers size={14} aria-hidden className="text-dim" />
                  <h2 className="m-0 text-sm font-semibold text-fg">{t('personalTemplates.presetSectionTitle')}</h2>
                  <span className="rounded-full bg-panel-2 px-1.5 py-px font-mono text-[11px] tabular-nums text-muted">
                    {filteredPresets.length}
                  </span>
                </div>
              )}
              <div className="grid grid-cols-[repeat(auto-fill,minmax(min(100%,310px),1fr))] gap-4">
                {filteredPresets.map(tpl => (
                  <TemplateCard
                    key={tpl.key}
                    tpl={tpl}
                    showExample={showExample}
                    onSelect={() => setSelected({ kind: 'preset', template: tpl, sampleKey: tpl.key })}
                  />
                ))}
              </div>
            </section>
          )}
        </>
      )}

      <Drawer
        open={selected !== null}
        onClose={() => setSelected(null)}
        title={selectedTitle}
        meta={selected ? `${selected.template.key} · v${selected.template.version}` : undefined}
        width="w-[min(720px,100vw)]"
      >
        {selected && (
          <div className="space-y-5">
            <div className="overflow-hidden rounded-[12px] border border-line bg-bg/50">
              <CoverPreview
                snapshot={selectedSnapshot}
                title={selectedTitle}
                object={selected.template.key}
                summary={
                  selected.kind === 'personal'
                    ? selected.baseTitle
                    : t(`templates.summaries.${selected.sampleKey}`, { defaultValue: selected.template.purpose || selectedTitle })
                }
                path={`${selected.template.blocks.length} ${t('templates.blocksUnit')}`}
                templateLabel={selectedTitle}
                status={showExample ? 'done' : undefined}
                example={showExample && selected.template.example}
              />
            </div>

            <div className="flex flex-wrap items-center gap-1.5">
              {selected.kind === 'personal' ? (
                <>
                  <Badge tone="accent">{t('personalTemplates.badge')}</Badge>
                  <Badge tone="neutral">{t('personalTemplates.baseTemplate', { name: selected.baseTitle })}</Badge>
                  <span className="text-xs text-dim">
                    <Ago at={selected.personal.created_at} timezone={timezone} />
                  </span>
                </>
              ) : (
                <Badge tone="neutral">{t('personalTemplates.presetBadge')}</Badge>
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
              <h3 className="flex items-center gap-1.5 text-xs font-semibold uppercase tracking-wide text-muted">
                <Layers size={13} aria-hidden />
                {t('templates.layoutTitle', { count: selected.template.blocks.length })}
              </h3>
              <div className="grid grid-cols-12 gap-2">
                {selected.template.blocks.map(blk => (
                  <div
                    key={blk.key}
                    className={cx(
                      'rounded-md border border-panel-2 bg-bg/70 p-2.5',
                      widthColSpan[blk.width] ?? 'col-span-12',
                    )}
                  >
                    <div className="flex flex-wrap items-center justify-between gap-1">
                      <span className="text-xs font-medium text-fg">{blk.title_key ? t(blk.title_key) : blk.title || blk.key}</span>
                      <div className="flex items-center gap-1">
                        <Badge tone="neutral">
                          {blk.kind ? `${blk.type}:${blk.kind}` : blk.type}
                        </Badge>
                        {blk.fold && <Badge tone="warn">{t('templates.foldedBadge')}</Badge>}
                      </div>
                    </div>
                    {blk.slots.length > 0 && (
                      <p className="mt-1 font-mono text-[10.5px] text-dim">
                        {blk.slots.join(', ')}
                      </p>
                    )}
                  </div>
                ))}
              </div>
            </section>

            <section className="space-y-2">
              <h3 className="flex items-center gap-1.5 text-xs font-semibold uppercase tracking-wide text-muted">
                <Blocks size={13} aria-hidden />
                {t('templates.slotsTitle', { count: selected.template.slots.length })}
              </h3>
              {selected.template.notes && (
                <p className="text-xs leading-5 text-muted">
                  {t(`templates.notes.${selected.sampleKey}`, { defaultValue: selected.template.notes })}
                </p>
              )}
              <div className="overflow-hidden rounded-md border border-panel-2">
                <table className="w-full text-left text-xs">
                  <thead className="border-b border-panel-2 bg-bg/70 text-[11px] text-dim">
                    <tr>
                      <th className="px-2.5 py-1.5 font-medium">{t('templates.slotKey')}</th>
                      <th className="px-2.5 py-1.5 font-medium">{t('templates.slotLabel')}</th>
                      <th className="px-2.5 py-1.5 font-medium">{t('templates.slotSources')}</th>
                    </tr>
                  </thead>
                  <tbody className="divide-y divide-panel-2">
                    {selected.template.slots.map(slot => {
                      const lockedBinding =
                        selected.kind === 'personal' ? selected.personal.bindings?.[slot.key] : undefined;
                      return (
                        <tr key={slot.key}>
                          <td className="px-2.5 py-1.5 font-mono text-[11px] text-fg">
                            <span>{slot.key}</span>
                            {slot.required && (
                              <span className="ml-1 text-bad" title={t('templates.required')}>
                                *
                              </span>
                            )}
                          </td>
                          <td className="px-2.5 py-1.5 text-muted">{resolveLabel(slot.label_key, slot.label ?? slot.key)}</td>
                          <td className="px-2.5 py-1.5 font-mono text-[10.5px] text-dim">
                            {lockedBinding ? (
                              <span className="inline-flex items-center gap-1.5 text-accent-fg">
                                <span>
                                  {lockedBinding.pick ? `${lockedBinding.kind}:${lockedBinding.pick}` : lockedBinding.kind}
                                </span>
                                <Badge tone="accent">{t('personalTemplates.lockedSource')}</Badge>
                              </span>
                            ) : (
                              slot.sources.map(s => (s.kind === '*' ? t('templates.anyReadSource') : s.pick ? `${s.kind}:${s.pick}` : s.kind)).join(' · ')
                            )}
                          </td>
                        </tr>
                      );
                    })}
                  </tbody>
                </table>
              </div>
            </section>

            <div className="flex flex-wrap items-center justify-between gap-2 border-t border-panel-2 pt-3">
              <CopyButton text={selected.template.key} label={t('templates.copyKey')} showText />
              <div className="flex flex-wrap items-center gap-2">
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
          </div>
        )}
      </Drawer>
    </div>
  );
}
