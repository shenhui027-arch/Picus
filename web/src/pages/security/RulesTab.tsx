import { ArrowUpRight, Check, ChevronRight, Copy, Minus, RotateCcw, Search } from 'lucide-react';
import { Fragment, useEffect, useId, useMemo, useRef, useState, type ReactNode } from 'react';
import { useTranslation } from 'react-i18next';
import { Link } from 'react-router';
import { formatNumber } from '../../lib/format';
import {
  Badge, Button, ConfirmDialog, EmptyState, IconButton, Input, PinnedPage, Switch, Table, Tabs, TabsContent, TabsList, TabsTrigger, TBody, Td, Th,
  THead, toast, Tooltip, Tr,
} from '../../ui';
import { cx } from '../../ui/cx';
import { useCanOperate } from '../actions/parts';
import { Expand, SkeletonRows } from '../mcp/parts';
import { categories, ruleChanged, useResetRules, useRules, useSetRules, type Category, type RuleItem } from './api';
import {
  CategoryLabel, formatActualMs, formatCostMs, LevelBadge, SourceLabel, useRuleParamText, useRuleText, type RuleText,
} from './parts';

const categorySegments: ('all' | Category)[] = ['all', ...categories];
const stop = (event: { stopPropagation: () => void }) => event.stopPropagation();
const toggleable = (item: RuleItem) => !item.covered_by && !item.site_disabled;
/** Turning these off can hide an intrusion; the console asks first. */
const riskyCategories = new Set<Category>(['security', 'malware']);

function CheckBox({
  checked,
  indeterminate,
  disabled,
  label,
  readOnlyHint,
  onChange,
}: {
  checked: boolean;
  indeterminate?: boolean;
  disabled?: boolean;
  label: string;
  readOnlyHint?: string;
  onChange: () => void;
}) {
  const active = checked || Boolean(indeterminate);
  const box = (
    <button
      type="button"
      role="checkbox"
      aria-label={label}
      aria-checked={indeterminate ? 'mixed' : checked}
      disabled={disabled}
      onClick={event => {
        event.stopPropagation();
        onChange();
      }}
      onKeyDown={stop}
      className={cx(
        'motion-fast grid size-4 shrink-0 place-items-center rounded-[4px] border transition-[background-color,border-color,transform] active:scale-95 disabled:cursor-not-allowed disabled:opacity-45',
        active ? 'border-accent-fg bg-accent-fg text-bg' : 'border-line-strong bg-bg hover:border-dim',
      )}
    >
      {indeterminate ? (
        <Minus size={11} strokeWidth={3} aria-hidden />
      ) : (
        <Check
          size={11}
          strokeWidth={3}
          aria-hidden
          className={cx('motion-fast transition-[opacity,transform]', checked ? 'scale-100 opacity-100' : 'scale-50 opacity-0')}
        />
      )}
    </button>
  );
  if (disabled && readOnlyHint) {
    return (
      <Tooltip content={readOnlyHint}>
        <span tabIndex={0} onClick={stop} onKeyDown={stop} className="inline-flex rounded-[4px] [&>button]:pointer-events-none">
          {box}
        </span>
      </Tooltip>
    );
  }
  return box;
}

function RuleDetailPane({ rule, text }: { rule: RuleItem; text: RuleText }) {
  const { t } = useTranslation('security');
  const [copyState, setCopyState] = useState<'idle' | 'done' | 'failed'>('idle');
  const timer = useRef<number>(undefined);
  useEffect(() => () => window.clearTimeout(timer.current), []);

  const copyId = async () => {
    try {
      await navigator.clipboard.writeText(rule.id);
      setCopyState('done');
    } catch {
      setCopyState('failed');
    }
    window.clearTimeout(timer.current);
    timer.current = window.setTimeout(() => setCopyState('idle'), 2000);
  };

  const copyLabel = copyState === 'done' ? t('drawer.copied') : copyState === 'failed' ? t('drawer.copyFailed') : t('rules.copyId');

  return (
    <div className="flex flex-col gap-2.5 px-4 py-3.5 pl-11 text-[13px] leading-5">
      {text.desc && <p className="m-0 text-fg">{text.desc}</p>}
      <RuleThresholds rule={rule} />
      {text.fix && (
        <div className="flex flex-col gap-0.5">
          <span className="text-xs font-semibold text-muted">{t('rules.fix')}</span>
          <p className="m-0 text-muted">{text.fix}</p>
        </div>
      )}
      <div className="flex flex-wrap items-center gap-x-5 gap-y-2 pt-0.5 text-xs">
        {rule.requires.length > 0 && (
          <span className="inline-flex flex-wrap items-center gap-1.5">
            <span className="text-dim">{t('rules.requiresLabel')}</span>
            {rule.requires.map(req => (
              <Badge key={req} tone="neutral">{t(`rules.requires.${req}`, { defaultValue: req })}</Badge>
            ))}
          </span>
        )}
        <span className="inline-flex items-center gap-1.5">
          <span className="text-dim">{t('rules.kindLabel')}</span>
          <Badge tone="neutral">{t(`kind.${rule.kind}`)}</Badge>
        </span>
        <span className="inline-flex items-center gap-1">
          <span className="text-dim">{t('rules.idLabel')}</span>
          <code className="rounded bg-panel-2 px-1.5 py-0.5 font-mono text-xs text-muted">{rule.id}</code>
          <IconButton label={copyLabel} onClick={() => void copyId()}>
            {copyState === 'done' ? <Check size={13} aria-hidden className="text-ok" /> : <Copy size={13} aria-hidden />}
          </IconButton>
        </span>
      </div>
    </div>
  );
}

function RuleThresholds({ rule }: { rule: RuleItem }) {
  const { t } = useTranslation('security');
  const paramText = useRuleParamText();
  const params = rule.params ?? [];
  const levels = rule.levels;
  if (params.length === 0 && !levels) return null;
  return (
    <div className="flex flex-wrap items-center gap-x-5 gap-y-2 text-xs">
      {params.length > 0 && (
        <span className="inline-flex flex-wrap items-center gap-1.5">
          <span className="text-dim">{t('rules.thresholdsLabel')}</span>
          {params.map(param => {
            const label = paramText(rule.id, rule.category, param.name, param.value);
            if (param.value === param.default) return <Badge key={param.name} tone="neutral">{label}</Badge>;
            return (
              <Tooltip
                key={param.name}
                content={t('rules.paramDefault', { value: paramText(rule.id, rule.category, param.name, param.default) })}
              >
                <span tabIndex={0} className="inline-flex cursor-help rounded outline-offset-2">
                  <Badge tone="accent">{label}</Badge>
                </span>
              </Tooltip>
            );
          })}
        </span>
      )}
      {levels && levels.steps.length > 0 && (
        <span className="inline-flex flex-wrap items-center gap-1.5">
          <span className="text-dim">{t('rules.levelsLabel')}</span>
          {levels.steps.map(step => {
            const bound = step.min !== undefined ? `≥ ${formatNumber(step.min)}` : `≤ ${formatNumber(step.max ?? 0)}`;
            return (
              <span key={`${bound}:${step.level}`} className="inline-flex items-center gap-1">
                <span className="tabular-nums text-muted">{bound}</span>
                <LevelBadge level={step.level} />
              </span>
            );
          })}
          {levels.otherwise && (
            <span className="inline-flex items-center gap-1">
              <span className="text-muted">{t('rules.otherwiseLabel')}</span>
              <LevelBadge level={levels.otherwise} />
            </span>
          )}
        </span>
      )}
    </div>
  );
}

function RuleRow({
  rule,
  text,
  checked,
  expanded,
  canOperate,
  onToggleSelect,
  onToggleExpand,
  onToggleEnabled,
  onReset,
  onJumpFindings,
}: {
  rule: RuleItem;
  text: RuleText;
  checked: boolean;
  expanded: boolean;
  canOperate: boolean;
  onToggleSelect: () => void;
  onToggleExpand: () => void;
  onToggleEnabled: (enabled: boolean) => void;
  onReset: () => void;
  onJumpFindings: () => void;
}) {
  const { t } = useTranslation('security');
  const panelId = useId();
  const isCovered = Boolean(rule.covered_by);
  const siteDisabled = !isCovered && rule.site_disabled;
  const dimmed = !isCovered && !rule.enabled;
  const locked = !canOperate || siteDisabled;
  const changed = ruleChanged(rule);

  const switchEl = (
    <Switch
      checked={rule.enabled}
      disabled={locked}
      aria-label={t('rules.toggleLabel', { name: text.title })}
      onClick={stop}
      onKeyDown={stop}
      onCheckedChange={onToggleEnabled}
    />
  );

  const costNode = isCovered ? (
    <span className="text-dim">—</span>
  ) : rule.avg_duration_ms > 0 ? (
    <Tooltip content={t('rules.avgDuration', { duration: formatActualMs(rule.avg_duration_ms) })}>
      <span
        tabIndex={0}
        onClick={stop}
        className="cursor-help rounded-sm tabular-nums text-muted underline decoration-line-strong decoration-dotted underline-offset-2"
      >
        {formatCostMs(rule.cost_ms)}
      </span>
    </Tooltip>
  ) : (
    <span className="tabular-nums text-muted">{formatCostMs(rule.cost_ms)}</span>
  );

  return (
    <Fragment>
      <Tr
        onClick={onToggleExpand}
        aria-expanded={expanded}
        aria-controls={panelId}
        className={cx('motion-fast transition-[background-color,opacity]', dimmed && 'opacity-60', expanded && 'bg-panel-2/40')}
      >
        <Td className="w-[1%] pr-1">
          {!isCovered && !siteDisabled && (
            <CheckBox
              checked={checked}
              disabled={!canOperate}
              label={t('rules.selectOne', { name: text.title })}
              readOnlyHint={!canOperate ? t('readOnly') : undefined}
              onChange={onToggleSelect}
            />
          )}
        </Td>
        <Td className="w-[1%] whitespace-nowrap">
          {isCovered ? (
            <Tooltip content={t('rules.coveredByTip', { rule: rule.covered_by })}>
              <Link
                to="/alert-rules"
                onClick={stop}
                onKeyDown={stop}
                className="motion-fast inline-flex items-center gap-0.5 rounded bg-info-soft px-1.5 text-xs font-semibold leading-5 text-info transition-opacity hover:opacity-85"
              >
                {t('rules.coveredByBadge')}
                <ArrowUpRight size={11} aria-hidden />
              </Link>
            </Tooltip>
          ) : !locked ? (
            switchEl
          ) : (
            <Tooltip content={siteDisabled ? t('rules.siteDisabledTip') : t('readOnly')}>
              <span tabIndex={0} onClick={stop} onKeyDown={stop} className="inline-flex rounded-full [&>button]:pointer-events-none">
                {switchEl}
              </span>
            </Tooltip>
          )}
        </Td>
        <Td className="w-[1%] whitespace-nowrap">
          <LevelBadge level={rule.level} />
        </Td>
        <Td className="max-w-[380px]">
          <span className="flex items-center gap-1.5">
            <ChevronRight size={14} aria-hidden className={cx('motion-base shrink-0 text-dim transition-transform', expanded && 'rotate-90')} />
            <span className="truncate font-medium text-fg">{text.title}</span>
            {siteDisabled && <Badge tone="neutral">{t('rules.siteDisabled')}</Badge>}
            {changed && (
              <span className="ui-reveal inline-flex shrink-0 items-center">
                <Tooltip content={t(rule.default_enabled ? 'rules.changedTipOn' : 'rules.changedTipOff')}>
                  <span tabIndex={0} onClick={stop} onKeyDown={stop} className="inline-flex cursor-help rounded outline-offset-2">
                    <Badge tone="accent">{t('rules.changed')}</Badge>
                  </span>
                </Tooltip>
                {canOperate && (
                  <IconButton
                    label={t('rules.reset')}
                    onClick={event => {
                      event.stopPropagation();
                      onReset();
                    }}
                    onKeyDown={stop}
                    className="-my-1"
                  >
                    <RotateCcw size={12} aria-hidden />
                  </IconButton>
                )}
              </span>
            )}
          </span>
          {text.desc && <span className="block truncate pl-5 text-xs text-muted">{text.desc}</span>}
        </Td>
        <Td className="w-[1%] whitespace-nowrap">
          <CategoryLabel category={rule.category} />
        </Td>
        <Td className="w-[1%] whitespace-nowrap">
          <SourceLabel source={rule.source} />
        </Td>
        <Td className="w-[1%] whitespace-nowrap">{costNode}</Td>
        <Td className="w-[1%] whitespace-nowrap">
          {rule.not_applicable_count > 0 ? (
            <span className="text-xs tabular-nums text-muted">
              {t('rules.notApplicableCount', { count: rule.not_applicable_count })}
            </span>
          ) : (
            <span className="text-dim">—</span>
          )}
        </Td>
        <Td className="w-[1%] whitespace-nowrap text-right">
          {isCovered ? (
            <span className="text-dim">—</span>
          ) : rule.open_count > 0 ? (
            <button
              type="button"
              aria-label={t('rules.viewOpenFindings', { count: rule.open_count })}
              onClick={event => {
                event.stopPropagation();
                onJumpFindings();
              }}
              onKeyDown={stop}
              className="motion-fast inline-flex h-6 items-center rounded-md bg-warn-soft px-2 text-xs font-semibold tabular-nums text-warn transition-[filter,transform] hover:brightness-110 active:scale-95"
            >
              {formatNumber(rule.open_count)}
            </button>
          ) : (
            <span className="text-xs tabular-nums text-dim">0</span>
          )}
        </Td>
      </Tr>
      <tr className={expanded ? 'border-t border-panel-2 bg-bg/40' : 'border-0'}>
        <td colSpan={9} className="p-0">
          <Expand open={expanded} id={panelId}>
            <RuleDetailPane rule={rule} text={text} />
          </Expand>
        </td>
      </tr>
    </Fragment>
  );
}

export function RulesTab({ head, onJumpFindings }: { head: ReactNode; onJumpFindings: (ruleId: string) => void }) {
  const { t } = useTranslation('security');
  const canOperate = useCanOperate();
  const ruleText = useRuleText();
  const rules = useRules();
  const setRules = useSetRules();
  const resetRules = useResetRules();

  const [category, setCategory] = useState<'all' | Category>('all');
  const [search, setSearch] = useState('');
  const [expandedId, setExpandedId] = useState<string | null>(null);
  const [selected, setSelected] = useState<Set<string>>(() => new Set());
  const [turningOff, setTurningOff] = useState<{ ids: string[]; clearAfter: boolean } | null>(null);

  const items = useMemo(() => rules.data?.items ?? [], [rules.data]);
  const scannableEnabled = useMemo(
    () => items.filter(item => !item.covered_by && item.enabled).length,
    [items],
  );
  const changedIds = useMemo(() => items.filter(ruleChanged).map(item => item.id), [items]);

  const segmentCounts = useMemo(() => {
    const out: Record<'all' | Category, { enabled: number; total: number; covered: number }> = {
      all: { enabled: 0, total: 0, covered: 0 },
      security: { enabled: 0, total: 0, covered: 0 },
      fault: { enabled: 0, total: 0, covered: 0 },
      anomaly: { enabled: 0, total: 0, covered: 0 },
      malware: { enabled: 0, total: 0, covered: 0 },
    };
    for (const item of items) {
      if (item.covered_by) {
        out.all.covered += 1;
        out[item.category].covered += 1;
        continue;
      }
      out.all.total += 1;
      out[item.category].total += 1;
      if (item.enabled) {
        out.all.enabled += 1;
        out[item.category].enabled += 1;
      }
    }
    return out;
  }, [items]);

  const shown = useMemo(() => {
    const needle = search.trim().toLowerCase();
    return items.filter(item => {
      if (category !== 'all' && item.category !== category) return false;
      if (!needle) return true;
      const text = ruleText(item.id, item.category);
      return (
        item.id.toLowerCase().includes(needle) ||
        text.title.toLowerCase().includes(needle) ||
        text.desc.toLowerCase().includes(needle)
      );
    });
  }, [items, category, search, ruleText]);

  const toggleableIds = useMemo(() => new Set(items.filter(toggleable).map(item => item.id)), [items]);
  const activeSelectedIds = useMemo(() => [...selected].filter(id => toggleableIds.has(id)), [selected, toggleableIds]);
  const visibleToggleable = useMemo(() => shown.filter(toggleable), [shown]);
  const allVisibleSelected = visibleToggleable.length > 0 && visibleToggleable.every(item => selected.has(item.id));
  const someVisibleSelected = !allVisibleSelected && visibleToggleable.some(item => selected.has(item.id));

  const toggleSelectOne = (id: string) => {
    setSelected(previous => {
      const next = new Set(previous);
      if (!next.delete(id)) next.add(id);
      return next;
    });
  };

  const toggleSelectVisible = () => {
    setSelected(previous => {
      const next = new Set(previous);
      if (allVisibleSelected) {
        for (const item of visibleToggleable) next.delete(item.id);
      } else {
        for (const item of visibleToggleable) next.add(item.id);
      }
      return next;
    });
  };

  const applyEnabled = (ids: string[], enabled: boolean, clearAfter = false, confirmed = false) => {
    if (ids.length === 0) return;
    if (!enabled && !confirmed && ids.some(id => riskyCategories.has(items.find(item => item.id === id)?.category ?? 'fault'))) {
      setTurningOff({ ids, clearAfter });
      return;
    }
    if (clearAfter) setSelected(new Set());
    setRules.mutate(
      { ids, enabled },
      {
        onError: err => toast({ title: t('rules.toggleFailed'), description: err.message, tone: 'bad' }),
      },
    );
  };

  const resetDefaults = (ids: string[]) => {
    if (ids.length === 0) return;
    resetRules.mutate(
      { ids },
      {
        onSuccess: () => { if (ids.length > 1) toast({ title: t('rules.resetDone', { count: ids.length }), tone: 'ok' }); },
        onError: err => toast({ title: t('rules.toggleFailed'), description: err.message, tone: 'bad' }),
      },
    );
  };

  const filters = (
    <div className="flex flex-wrap items-center gap-2">
      <Tabs
        value={category}
        onValueChange={next => setCategory(next as 'all' | Category)}
        className="min-w-0"
      >
        <TabsList aria-label={t('filters.category')}>
          {categorySegments.map(seg => {
            const counts = segmentCounts[seg];
            return (
              <TabsTrigger key={seg} value={seg}>
                <span>{t(`category.${seg}`)}</span>
                {rules.data && (
                  <span className="text-[11px] font-normal tabular-nums text-muted">
                    {formatNumber(counts.enabled)}/{formatNumber(counts.total)}
                  </span>
                )}
                {rules.data && counts.covered > 0 && (
                  <span className="text-[11px] font-normal tabular-nums text-dim">
                    {t('rules.coveredCount', { count: counts.covered })}
                  </span>
                )}
              </TabsTrigger>
            );
          })}
        </TabsList>
      </Tabs>

      <div className="relative min-w-[200px] flex-1 sm:max-w-[280px]">
        <Search size={14} aria-hidden className="pointer-events-none absolute left-2.5 top-1/2 -translate-y-1/2 text-dim" />
        <Input
          type="search"
          aria-label={t('rules.search')}
          placeholder={t('rules.search')}
          value={search}
          onChange={event => setSearch(event.target.value)}
          className="bg-panel pl-8 [&::-webkit-search-cancel-button]:appearance-none"
        />
      </div>

      {rules.data && (
        <span className="ml-auto flex items-center gap-2">
          {canOperate && changedIds.length > 0 && (
            <Button size="sm" variant="ghost" className="ui-reveal" disabled={resetRules.isPending} onClick={() => resetDefaults(changedIds)}>
              <RotateCcw size={13} aria-hidden />
              {t('rules.resetAll', { count: changedIds.length })}
            </Button>
          )}
          <span className="text-[13px] tabular-nums text-muted">
            {t('rules.enabledCount', { count: scannableEnabled })}
          </span>
        </span>
      )}
    </div>
  );

  return (
    <PinnedPage scroll="card" header={<>{head}{filters}</>} scrollKey="rules">
      <TabsContent value="rules" className="pt-0">
        {rules.isPending && (
          <div role="status" aria-label={t('common:loading')}><SkeletonRows rows={5} /></div>
        )}
        {rules.isError && !rules.data && (
          <EmptyState
            tone="bad"
            title={t('rules.failed')}
            action={<Button size="sm" onClick={() => void rules.refetch()}>{t('common:retry')}</Button>}
          >
            {rules.error.message}
          </EmptyState>
        )}
        {rules.data && shown.length === 0 && (
          <div className="page-enter">
            <EmptyState
              title={t('rules.empty')}
              action={(category !== 'all' || search) ? (
                <Button size="sm" onClick={() => { setCategory('all'); setSearch(''); }}>{t('filters.clear')}</Button>
              ) : undefined}
            />
          </div>
        )}
        {shown.length > 0 && (
          <>
            <Expand open={canOperate && activeSelectedIds.length > 0}>
              <div className="flex flex-wrap items-center gap-2 border-b border-panel-2 bg-selected px-4 py-2 text-[13px]">
                <span className="font-medium text-accent-text">
                  {t('rules.selected', { count: activeSelectedIds.length })}
                </span>
                <div className="ml-auto flex items-center gap-1.5">
                  <Button
                    size="sm"
                    variant="primary"
                    disabled={setRules.isPending}
                    onClick={() => applyEnabled(activeSelectedIds, true, true)}
                  >
                    {t('rules.enableSelected')}
                  </Button>
                  <Button
                    size="sm"
                    disabled={setRules.isPending}
                    onClick={() => applyEnabled(activeSelectedIds, false, true)}
                  >
                    {t('rules.disableSelected')}
                  </Button>
                  <Button size="sm" variant="ghost" onClick={() => setSelected(new Set())}>
                    {t('rules.clearSelection')}
                  </Button>
                </div>
              </div>
            </Expand>

            <div>
              <Table className="min-w-[820px]">
                <THead>
                  <Tr>
                    <Th className="w-[1%] pr-1">
                      <CheckBox
                        checked={allVisibleSelected}
                        indeterminate={someVisibleSelected}
                        disabled={!canOperate || visibleToggleable.length === 0}
                        label={t('rules.selectAll')}
                        readOnlyHint={!canOperate ? t('readOnly') : undefined}
                        onChange={toggleSelectVisible}
                      />
                    </Th>
                    <Th className="whitespace-nowrap">{t('rules.columns.enabled')}</Th>
                    <Th className="whitespace-nowrap">{t('rules.columns.level')}</Th>
                    <Th>{t('rules.columns.rule')}</Th>
                    <Th className="whitespace-nowrap">{t('rules.columns.category')}</Th>
                    <Th className="whitespace-nowrap">{t('rules.columns.source')}</Th>
                    <Th className="whitespace-nowrap">{t('rules.columns.cost')}</Th>
                    <Th className="whitespace-nowrap">{t('rules.columns.coverage')}</Th>
                    <Th className="whitespace-nowrap text-right">{t('rules.columns.open')}</Th>
                  </Tr>
                </THead>
                <TBody>
                  {shown.map(item => (
                    <RuleRow
                      key={item.id}
                      rule={item}
                      text={ruleText(item.id, item.category)}
                      checked={selected.has(item.id)}
                      expanded={expandedId === item.id}
                      canOperate={canOperate}
                      onToggleSelect={() => toggleSelectOne(item.id)}
                      onToggleExpand={() => setExpandedId(current => (current === item.id ? null : item.id))}
                      onToggleEnabled={enabled => applyEnabled([item.id], enabled)}
                      onReset={() => resetDefaults([item.id])}
                      onJumpFindings={() => onJumpFindings(item.id)}
                    />
                  ))}
                </TBody>
              </Table>
            </div>
          </>
        )}
      </TabsContent>
      <ConfirmDialog
        open={turningOff !== null}
        onOpenChange={next => { if (!next) setTurningOff(null); }}
        title={t('rules.riskTitle')}
        confirm={t('rules.riskConfirm')}
        onConfirm={() => {
          if (turningOff) applyEnabled(turningOff.ids, false, turningOff.clearAfter, true);
          setTurningOff(null);
        }}
      >
        {t('rules.riskText')}
      </ConfirmDialog>
    </PinnedPage>
  );
}
