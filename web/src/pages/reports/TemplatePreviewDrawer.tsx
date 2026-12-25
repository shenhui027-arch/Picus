import { useMemo, useState } from 'react';
import { ArrowUpRight, Blocks, GitFork, Layers, Pencil, Sparkles, Trash2 } from 'lucide-react';
import { Link } from 'react-router';
import { useTranslation } from 'react-i18next';
import { formatDateTime } from '../../lib/format';
import { useTimezone } from '../../lib/session';
import { Ago, Badge, Button, buttonClass, Drawer, Segmented, Spinner } from '../../ui';
import { cx } from '../../ui/cx';
import { PageView } from './blocks/PageView';
import { usePageLabels } from './labels';
import { buildTemplateSnapshot, canonicalTemplateKey } from './templatePreview';
import type { BlockWidth, CustomTemplate, PageTemplate, PersonalTemplate, TemplateCategory } from './types';

export type SelectedTemplateEntry =
  | { kind: 'preset'; template: PageTemplate; sampleKey: string }
  | { kind: 'custom'; custom: CustomTemplate; template: PageTemplate; sampleKey: string; baseTitle: string }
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

export function TemplatePreviewDrawer({
  selected,
  showExample,
  onShowExampleChange,
  canOperate,
  forking,
  onClose,
  onEditCustom,
  onFork,
  onDeleteCustom,
}: {
  selected: SelectedTemplateEntry | null;
  showExample: boolean;
  onShowExampleChange: (next: boolean) => void;
  canOperate: boolean;
  forking: boolean;
  onClose: () => void;
  onEditCustom: (ct: CustomTemplate) => void;
  onFork: (sourceId: string | number) => void;
  onDeleteCustom: (ct: CustomTemplate) => void;
}) {
  const { t } = useTranslation('reports');
  const { resolveLabel } = usePageLabels();
  const timezone = useTimezone();
  const [drawerView, setDrawerView] = useState<'preview' | 'structure'>('preview');
  const [hoveredBlockKey, setHoveredBlockKey] = useState<string | null>(null);
  const [hoveredSlotKey, setHoveredSlotKey] = useState<string | null>(null);

  const selectedSnapshot = useMemo(
    () =>
      selected
        ? buildTemplateSnapshot(selected.template, showExample, t, {
            title:
              selected.kind === 'custom'
                ? selected.custom.name
                : selected.kind === 'personal'
                  ? selected.personal.name
                  : undefined,
            summary:
              selected.kind === 'custom'
                ? (selected.custom.description || selected.baseTitle)
                : selected.kind === 'personal'
                  ? selected.baseTitle
                  : undefined,
            sampleKey: selected.sampleKey,
            timezone,
          })
        : undefined,
    [selected, showExample, t, timezone],
  );

  const selectedTitle = selected
    ? selected.kind === 'custom'
      ? selected.custom.name
      : selected.kind === 'personal'
        ? selected.personal.name
        : t(`templates.titles.${selected.template.key}`, { defaultValue: selected.template.title })
    : '';
  const selectedCanonicalKey = selected ? canonicalTemplateKey(selected.sampleKey) : '';
  const selectedSummary = selected
    ? selected.kind === 'custom'
      ? (selected.custom.description || selected.baseTitle)
      : selected.kind === 'personal'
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
      month: '2-digit', day: '2-digit', hour: '2-digit', minute: '2-digit', hourCycle: 'h23',
    };
    return `${formatDateTime(startMs, tz, fullOpts)}–${formatDateTime(endMs, tz, sameDay ? { hour: '2-digit', minute: '2-digit', hourCycle: 'h23' } : fullOpts)}`;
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

  return (
    <Drawer
      open={selected !== null}
      onClose={() => {
        setHoveredBlockKey(null);
        setHoveredSlotKey(null);
        onClose();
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
        selected ? (
          <div className="flex w-full flex-wrap items-center justify-between gap-2">
            <div className="flex flex-wrap items-center gap-2">
              {selected.kind === 'custom' && selected.custom.can_edit && (
                <Button size="sm" variant="secondary" onClick={() => onEditCustom(selected.custom)}>
                  <Pencil size={13} aria-hidden />
                  <span>{t('studio.editAction')}</span>
                </Button>
              )}
              {canOperate && (
                <Button
                  size="sm"
                  variant="secondary"
                  disabled={forking}
                  onClick={() =>
                    onFork(
                      selected.kind === 'custom'
                        ? selected.custom.id
                        : selected.kind === 'personal'
                          ? selected.personal.template_key
                          : selected.template.key,
                    )
                  }
                >
                  {forking ? <Spinner size={12} /> : <GitFork size={13} aria-hidden />}
                  <span>{t('studio.forkAction')}</span>
                </Button>
              )}
              {selected.kind === 'custom' && selected.custom.can_delete && (
                <Button
                  size="sm"
                  variant="ghost"
                  className="text-bad-text"
                  onClick={() => onDeleteCustom(selected.custom)}
                >
                  <Trash2 size={13} aria-hidden />
                  <span>{t('gallery.delete')}</span>
                </Button>
              )}
            </div>
            <div className="flex flex-wrap items-center gap-2">
              {(selected.template.entrypoints ?? []).includes('inspection') && (
                <Link to="/inspections" className={buttonClass({ variant: 'secondary', size: 'sm' })}>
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
        ) : undefined
      }
    >
      {selected && drawerView === 'preview' && drawerPreviewSnapshot && (
        <div className="bg-bg">
          <div className="flex flex-wrap items-center justify-between gap-2 border-b border-line bg-panel/60 px-6 py-2.5">
            <div className="flex min-w-0 flex-wrap items-center gap-2 text-[12px]">
              <Badge tone="neutral">
                {selected.kind === 'custom'
                  ? selected.custom.scope === 'platform'
                    ? t('studio.scopes.platform')
                    : t('personalTemplates.badge')
                  : selected.kind === 'personal'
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
              onChange={val => onShowExampleChange(val === 'example')}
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
              {selected.kind === 'custom' ? (
                <>
                  <Badge tone="accent">
                    {selected.custom.scope === 'platform'
                      ? t('studio.scopes.platform')
                      : t('personalTemplates.badge')}
                  </Badge>
                  <Badge tone="neutral">{t('personalTemplates.baseTemplate', { name: selected.baseTitle })}</Badge>
                  <span className="text-[12px] text-dim">
                    <Ago at={selected.custom.updated_at || selected.custom.created_at} timezone={timezone} />
                  </span>
                </>
              ) : selected.kind === 'personal' ? (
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
                const isActive =
                  hoveredBlockKey === blk.key ||
                  (hoveredSlotKey !== null && blockSlotKeys.includes(hoveredSlotKey));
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
                          return (
                            <span
                              key={sKey}
                              className={cx(
                                'rounded px-1.5 py-px text-[10px] leading-4',
                                hoveredSlotKey === sKey
                                  ? 'bg-accent font-medium text-on-accent'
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

          {selected.template.slots.length > 0 && (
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
                        selected.kind === 'custom'
                          ? selected.custom.bindings?.[slot.key]
                          : selected.kind === 'personal'
                            ? selected.personal.bindings?.[slot.key]
                            : undefined;
                      const slotLabel = resolveLabel(slot.label_key, slot.label ?? '');
                      const isHighlighted =
                        hoveredSlotKey === slot.key ||
                        hoveredBlockRequiredSlots.has(slot.key) ||
                        hoveredBlockOptionalSlots.has(slot.key);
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
                            {slot.required && <span className="ml-1 text-bad">*</span>}
                          </td>
                          <td className="py-1.5 pr-2 text-[12px] text-dim">
                            {lockedBinding ? (
                              <span className="text-accent-fg">{`${lockedBinding.kind}.${lockedBinding.pick}`}</span>
                            ) : (
                              (slot.sources ?? []).map(s => (s.pick ? `${s.kind}.${s.pick}` : s.kind)).join(', ') ||
                              t('templates.anyReadSource')
                            )}
                          </td>
                        </tr>
                      );
                    })}
                  </tbody>
                </table>
              </div>
            </section>
          )}
        </div>
      )}
    </Drawer>
  );
}
