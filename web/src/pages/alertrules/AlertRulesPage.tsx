import { useQuery } from '@tanstack/react-query';
import { Copy, LineChart, Lock, MoreHorizontal, Pencil, Plus, Power, Search, Sparkles, Trash2 } from 'lucide-react';
import { useEffect, useMemo, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { Link, useLocation, useNavigate, useSearchParams } from 'react-router';
import { errorText } from '../../lib/api';
import { useCatalogRestore } from '../../lib/catalog';
import { useMe } from '../../lib/session';
import { useCanEditCatalog } from '../../ui/catalog';
import {
  Badge, Button, buttonClass, ConfirmDialog, DropdownMenu, DropdownMenuContent, DropdownMenuItem, DropdownMenuSeparator, DropdownMenuTrigger, EmptyState, FilterBox, IconButton, Input, PageHeader,
  PinnedPage, Select, SelectContent, SelectItem, SelectTrigger, SelectValue, Spinner, Switch, Table, TBody, Td, Th, THead, toast, ToggleChips, Tooltip, Tr, useKept, WarningBanner,
} from '../../ui';
import { fetchTraceServices } from '../telemetry/tracesApi';
import { ApmAlertTemplatesDrawer } from '../devices/ServiceApmPanels';
import { SkeletonRows } from '../mcp/parts';
import { anomalyRulesDir, deletable, isAnomaly, isUnsaved, matchesRuleSearch, ruleMetricsHref, rulesDir, useAlertRules, useRulesRefresh, useToggleRule, type Rule, type RuleInput, type RuleSource } from './api';
import { AnomalyCategoryBadge, AnomalyFormBadge, DeliveryBar, EvalError, ExprTip, LevelLabel, SourceLabel, StatePill } from './parts';
import { RuleDetail } from './RuleDetail';
import { ShadowBadge } from './AnomalyNoiseCard';
import { RuleEditor, type EditorTarget } from './RuleEditor';

type StateFilter = 'all' | 'firing' | 'pending' | 'inactive' | 'disabled';
const stateFilters: StateFilter[] = ['all', 'firing', 'pending', 'inactive', 'disabled'];
const sources: RuleSource[] = ['builtin', 'custom', 'anomaly', 'external'];
/** Radix Select cannot hold an empty value, so "any" travels as this word. */
const any = '__any__';
const filterTrigger = 'h-auto w-auto gap-1.5 border-0 bg-transparent px-0 hover:border-0';

const stop = (event: { stopPropagation: () => void }) => event.stopPropagation();

function RowMenu({ rule, canWrite, canToggleAnomaly, toggling, onView, onEdit, onCopy, onToggle, onDelete }: {
  rule: Rule; canWrite: boolean; canToggleAnomaly: boolean; toggling: boolean; onView: () => void; onEdit: () => void; onCopy: () => void; onToggle: () => void; onDelete: () => void;
}) {
  const { t } = useTranslation('alertrules');
  return (
    <DropdownMenu>
      <DropdownMenuTrigger asChild>
        <IconButton tooltip={false} label={t('actions.more', { name: rule.name })} onClick={stop}><MoreHorizontal size={16} aria-hidden /></IconButton>
      </DropdownMenuTrigger>
      <DropdownMenuContent onClick={stop} onKeyDown={stop}>
        <DropdownMenuItem onSelect={onView}><LineChart size={14} aria-hidden />{t('actions.viewInMetrics')}</DropdownMenuItem>
        {canWrite && rule.source === 'builtin' && <DropdownMenuItem onSelect={onCopy}><Copy size={14} aria-hidden />{t('actions.copy')}</DropdownMenuItem>}
        {rule.source === 'anomaly' && (
          <DropdownMenuItem disabled={!canToggleAnomaly || toggling} onSelect={onToggle}>
            <Power size={14} aria-hidden />{rule.enabled ? t('actions.disable') : t('actions.enable')}
          </DropdownMenuItem>
        )}
        {canWrite && rule.source === 'custom' && !isUnsaved(rule) && (
          <>
            <DropdownMenuItem onSelect={onEdit}><Pencil size={14} aria-hidden />{t('actions.edit')}</DropdownMenuItem>
            <DropdownMenuItem onSelect={onToggle}><Power size={14} aria-hidden />{rule.enabled ? t('actions.disable') : t('actions.enable')}</DropdownMenuItem>
            {deletable(rule) && (
              <>
                <DropdownMenuSeparator />
                <DropdownMenuItem tone="danger" onSelect={onDelete}><Trash2 size={14} aria-hidden />{t('actions.delete')}</DropdownMenuItem>
              </>
            )}
          </>
        )}
      </DropdownMenuContent>
    </DropdownMenu>
  );
}

/** Alert rules section: embeddable inside /incidents?view=rules or standalone via AlertRulesPage. */
export function AlertRulesSection({ embedded = false }: { embedded?: boolean }) {
  // The data-source and catalog namespaces are loaded too: load or toggle errors may carry their codes.
  const { t } = useTranslation(['alertrules', 'telemetry', 'catalog']);
  const navigate = useNavigate();
  const location = useLocation();
  const rules = useAlertRules();
  const toggle = useToggleRule();
  const refresh = useRulesRefresh();
  const remove = useCatalogRestore(rulesDir);
  const isAdmin = useMe().data?.role === 'admin';
  const canEdit = useCanEditCatalog(rulesDir);
  const canEditAnomaly = useCanEditCatalog(anomalyRulesDir);
  const [params, setParams] = useSearchParams();
  const openKey = params.get('rule');
  const [search, setSearch] = useState('');
  const [state, setState] = useState<StateFilter>('all');
  const [source, setSource] = useState('');
  const [level, setLevel] = useState('');
  const [editing, setEditing] = useState<{ target: EditorTarget; key: number; open: boolean } | null>(null);
  const [deleting, setDeleting] = useState<Rule | null>(null);
  const [apmDrawerOpen, setApmDrawerOpen] = useState(false);
  const [apmService, setApmService] = useState<string | null>(null);
  const apmServicesQuery = useQuery({
    queryKey: ['telemetry', 'trace-services', 'apm-templates'],
    queryFn: () => {
      const end = Math.floor(Date.now() / 1000);
      return fetchTraceServices({ start: end - 3600, end });
    },
    enabled: apmDrawerOpen,
    staleTime: 60_000,
    retry: false,
  });
  const apmServices = apmServicesQuery.data?.items ?? [];
  const service = apmService ?? apmServices[0] ?? '';

  useEffect(() => {
    const navState = location.state as { ruleSeed?: Partial<RuleInput> } | null;
    if (navState?.ruleSeed) {
      setEditing({ target: { mode: 'create', seed: navState.ruleSeed }, key: Date.now(), open: true });
      void navigate(`${location.pathname}${location.search}`, { replace: true, state: null });
    }
  }, [location, navigate]);

  const data = rules.data;
  const items = useMemo(() => data?.items ?? [], [data]);
  const canWrite = canEdit && !!data?.editable;
  const canToggleAnomaly = isAdmin && canEditAnomaly && !!data?.editable;
  const open = items.find(rule => rule.key === openKey) ?? null;
  const kept = useKept(open);
  const keptDeleting = useKept(deleting);
  const activeAnomalyCategory = (open ?? kept)?.anomaly?.category;
  const categoryRuleCount = activeAnomalyCategory
    ? items.filter(rule => rule.source === 'anomaly' && rule.anomaly?.category === activeAnomalyCategory).length
    : 0;

  const counts = useMemo(() => {
    const result: Record<StateFilter, number> = { all: items.length, firing: 0, pending: 0, inactive: 0, disabled: 0 };
    for (const rule of items) if (rule.state !== 'unknown') result[rule.state] += 1;
    return result;
  }, [items]);

  const shown = useMemo(() => {
    return items.filter(rule =>
      (state === 'all' || rule.state === state) &&
      (!source || rule.source === source) &&
      (!level || rule.incident_severity === level) &&
      matchesRuleSearch(rule, search));
  }, [items, search, state, source, level]);
  const clearFilters = () => { setSearch(''); setState('all'); setSource(''); setLevel(''); };

  const setOpen = (key: string | null) => {
    const next = new URLSearchParams(params);
    if (key === null) next.delete('rule');
    else next.set('rule', key);
    setParams(next, { replace: true });
  };
  const edit = (target: EditorTarget) => {
    if ((target.mode === 'edit' || target.mode === 'copy') && target.rule.source === 'anomaly') return;
    if (target.mode === 'edit' && isUnsaved(target.rule)) return;
    setOpen(null);
    setEditing({ target, key: Date.now(), open: true });
  };
  const view = (rule: Rule) => void navigate(ruleMetricsHref(rule));
  const setEnabled = (rule: Rule, enabled: boolean) => {
    if (isUnsaved(rule)) return;
    if (rule.source === 'anomaly' && (!canToggleAnomaly || !rule.anomaly?.rule)) return;
    toggle.mutate({ rule, enabled }, {
      onError: error => toast({ title: t('toggleFailed', { name: rule.anomaly?.title || rule.name }), description: error.message, tone: 'bad' }),
    });
  };
  const confirmDelete = () => {
    if (!deleting || isUnsaved(deleting) || deleting.source === 'anomaly') return;
    const rule = deleting;
    remove.mutate({ key: rule.name, base_version: rule.version }, {
      onSettled: refresh,
      onSuccess: () => {
        toast({ title: t('delete.done', { name: rule.name }) });
        setDeleting(null);
        if (rule.key === openKey) setOpen(null);
      },
      onError: error => toast({ title: error.message, tone: 'bad' }),
    });
  };
  const togglingValue = (rule: Rule | null) => (rule && toggle.isPending && toggle.variables.rule.key === rule.key ? toggle.variables.enabled : undefined);

  const readonlyReason = data && !data.editable ? t(`readonly.${data.readonly_reason || 'default'}`) : null;
  const loadError = data?.load_error;
  const create = () => edit({ mode: 'create' });
  const severities = data?.severities ?? [];

  const actionNode = readonlyReason ? (
    <Tooltip content={readonlyReason}>
      <span tabIndex={0} className="inline-flex rounded">
        <Badge><span className="inline-flex items-center gap-1"><Lock size={11} aria-hidden />{t('readonly.label')}</span></Badge>
      </span>
    </Tooltip>
  ) : canWrite ? (
    <div className="flex flex-wrap items-center gap-2">
      <Button variant="secondary" onClick={() => setApmDrawerOpen(true)}><Sparkles size={14} aria-hidden />{t('apmTemplates.open')}</Button>
      <Button variant="primary" onClick={create}><Plus size={15} aria-hidden />{t('create')}</Button>
    </div>
  ) : undefined;

  const deliveryAndBanner = (
    <>
      {data && (data.delivery.mode === 'ruler' || data.delivery.mode === 'file' || data.delivery.mode === 'unknown') && <DeliveryBar delivery={data.delivery} />}

      {loadError && (
        <div className="ui-reveal">
          <WarningBanner
            title={t(items.length === 0 ? 'loadErrorEmpty' : 'loadError')}
            actions={
              <>
                <Button size="sm" disabled={rules.isFetching} onClick={() => void rules.refetch()}>
                  {rules.isFetching && <Spinner size={13} />}{t('retry')}
                </Button>
                {isAdmin && <Link to="/settings/datasources" className={buttonClass({ size: 'sm' })}>{t('datasources')}</Link>}
              </>
            }
          >
            {errorText(loadError.code, loadError.params, loadError.message)}
          </WarningBanner>
        </div>
      )}
    </>
  );

  const filterRow = items.length > 0 && (
    <div className="flex flex-wrap items-center gap-x-3 gap-y-2">
      <div className="relative w-[260px] max-w-full">
        <Search size={14} aria-hidden className="pointer-events-none absolute left-2.5 top-1/2 -translate-y-1/2 text-dim" />
        <Input aria-label={t('filters.search')} placeholder={t('filters.search')} className="pl-8" value={search} onChange={event => setSearch(event.target.value)} />
      </div>
      <ToggleChips
        single aria-label={t('filters.state')} value={[state]} onChange={([next]) => setState(next)}
        options={stateFilters.map(value => ({
          value,
          label: (
            <>
              {t(`filters.states.${value}`)}
              <span className={`tabular-nums ${state === value ? 'text-accent-text/80' : 'text-dim'}`}>
                {loadError && (value === 'firing' || value === 'pending' || value === 'inactive') ? '—' : counts[value]}
              </span>
            </>
          ),
        }))}
      />
      <FilterBox label={t('filters.source')}>
        <Select value={source || any} onValueChange={value => setSource(value === any ? '' : value)}>
          <SelectTrigger aria-label={t('filters.source')} className={filterTrigger}><SelectValue /></SelectTrigger>
          <SelectContent>
            <SelectItem value={any}>{t('filters.all')}</SelectItem>
            {sources.map(value => <SelectItem key={value} value={value}>{t(`source.${value}`)}</SelectItem>)}
          </SelectContent>
        </Select>
      </FilterBox>
      <FilterBox label={t('filters.level')}>
        <Select value={level || any} onValueChange={value => setLevel(value === any ? '' : value)}>
          <SelectTrigger aria-label={t('filters.level')} className={filterTrigger}><SelectValue /></SelectTrigger>
          <SelectContent>
            <SelectItem value={any}>{t('filters.all')}</SelectItem>
            {severities.map(item => <SelectItem key={item.incident_severity} value={item.incident_severity}>{item.incident_severity} · {item.value}</SelectItem>)}
          </SelectContent>
        </Select>
      </FilterBox>
    </div>
  );

  const listAndDialogs = (
    <>
      <div>
        {rules.isPending && <div role="status" aria-label={t('loading')}><SkeletonRows rows={6} /></div>}
        {rules.isError && !data && (
          <EmptyState tone="bad" title={t('list.failed')} action={<Button size="sm" onClick={() => void rules.refetch()}>{t('retry')}</Button>}>{rules.error.message}</EmptyState>
        )}
        {data && items.length === 0 && (
          <div className="page-enter">
            <EmptyState title={t(loadError ? 'list.emptyLoadError' : 'list.empty')} action={canWrite ? <Button size="sm" onClick={create}>{t('create')}</Button> : undefined} />
          </div>
        )}
        {data && items.length > 0 && shown.length === 0 && (
          <div className="page-enter"><EmptyState title={t('list.emptyFiltered')} action={<Button size="sm" onClick={clearFilters}>{t('filters.clear')}</Button>} /></div>
        )}
        {shown.length > 0 && (
            <Table className="min-w-[980px]">
              <THead>
                <Tr>
                  <Th className="w-[1%] whitespace-nowrap">{t('columns.state')}</Th><Th>{t('columns.name')}</Th><Th>{t('columns.expr')}</Th><Th className="whitespace-nowrap">{t('columns.for')}</Th>
                  <Th className="whitespace-nowrap">{t('columns.level')}</Th><Th className="whitespace-nowrap">{t('columns.source')}</Th><Th className="w-[1%]"><span className="sr-only">{t('columns.actions')}</span></Th>
                </Tr>
              </THead>
              <TBody>
                {shown.map(rule => {
                  const select = () => setOpen(rule.key);
                  return (
                    <Tr
                      key={rule.key} selected={rule.key === openKey} onClick={select} tabIndex={0} aria-selected={rule.key === openKey}
                      onKeyDown={event => { if (event.target === event.currentTarget && (event.key === 'Enter' || event.key === ' ')) { event.preventDefault(); select(); } }}
                      data-quiet-focus className="motion-fast transition-colors focus-visible:bg-panel-2 focus-visible:shadow-[inset_0_0_0_1.5px_var(--color-accent-fg)]"
                    >
                      <Td className="whitespace-nowrap"><StatePill rule={rule} delivery={data?.delivery.mode} /></Td>
                      <Td className="max-w-[320px]">
                        <span className="flex items-center gap-1.5">
                          <span className="truncate font-medium text-fg">{rule.name}</span>
                          {rule.anomaly?.title && <span className="truncate text-xs text-muted" title={rule.anomaly.title}>{rule.anomaly.title}</span>}
                          {rule.last_error && <EvalError error={rule.last_error} />}
                        </span>
                        {rule.anomaly ? (
                          <span className="mt-1 flex flex-wrap items-center gap-1.5">
                            <AnomalyCategoryBadge category={rule.anomaly.category} />
                            <AnomalyFormBadge form={rule.anomaly.form} family={rule.anomaly.family} />
                            <ShadowBadge anomaly={rule.anomaly} />
                            {rule.anomaly.noise && (
                              <span className="text-xs tabular-nums text-muted">{t('noise.listFirings', { count: rule.anomaly.noise.firings_7d })}</span>
                            )}
                            {rule.group && <span className="truncate text-xs text-dim">{rule.group}</span>}
                          </span>
                        ) : (
                          rule.group && <span className="block truncate text-xs text-dim">{rule.group}</span>
                        )}
                      </Td>
                      <Td className="max-w-[340px]">
                        <Tooltip content={<ExprTip expr={rule.expr} />}><span tabIndex={0} className="block truncate rounded-sm font-mono text-xs text-muted">{rule.expr}</span></Tooltip>
                      </Td>
                      <Td className="whitespace-nowrap text-muted">{rule.for || t('forNow')}</Td>
                      <Td className="whitespace-nowrap"><LevelLabel rule={rule} /></Td>
                      <Td className="whitespace-nowrap"><SourceLabel rule={rule} /></Td>
                      <Td className="whitespace-nowrap" onClick={stop}>
                        <span className="inline-flex items-center gap-2">
                          {isAnomaly(rule) && (
                            <Tooltip content={t('anomaly.toggleHint')}>
                              <span
                                tabIndex={canToggleAnomaly ? undefined : 0}
                                onClick={stop}
                                onKeyDown={stop}
                                className="inline-flex rounded-full [&>button:disabled]:pointer-events-none"
                              >
                                <Switch
                                  checked={togglingValue(rule) ?? rule.enabled}
                                  disabled={!canToggleAnomaly || togglingValue(rule) !== undefined}
                                  aria-label={`${rule.enabled ? t('actions.disable') : t('actions.enable')} ${rule.anomaly.title || rule.name}`}
                                  onCheckedChange={enabled => setEnabled(rule, enabled)}
                                />
                              </span>
                            </Tooltip>
                          )}
                          <RowMenu
                            rule={rule}
                            canWrite={canWrite}
                            canToggleAnomaly={canToggleAnomaly}
                            toggling={togglingValue(rule) !== undefined}
                            onView={() => view(rule)}
                            onEdit={() => edit({ mode: 'edit', rule })}
                            onCopy={() => edit({ mode: 'copy', rule })}
                            onToggle={() => setEnabled(rule, !rule.enabled)}
                            onDelete={() => setDeleting(rule)}
                          />
                        </span>
                      </Td>
                    </Tr>
                  );
                })}
              </TBody>
            </Table>
        )}
      </div>

      <RuleDetail
        open={!!open} rule={open ?? kept} canWrite={canWrite} canToggleAnomaly={canToggleAnomaly} delivery={data?.delivery.mode} toggling={togglingValue(open ?? kept)} severities={severities} categoryRuleCount={categoryRuleCount} onClose={() => setOpen(null)}
        onEdit={rule => edit({ mode: 'edit', rule })} onCopy={rule => edit({ mode: 'copy', rule })} onToggle={setEnabled} onDelete={setDeleting}
      />
      {editing && (
        <RuleEditor key={editing.key} open={editing.open} target={editing.target} severities={severities} onClose={() => setEditing({ ...editing, open: false })} />
      )}
      <ConfirmDialog
        open={!!deleting} onOpenChange={next => { if (!next) setDeleting(null); }} title={t('delete.title', { name: (deleting ?? keptDeleting)?.name })} confirm={t('actions.delete')}
        pending={remove.isPending} onConfirm={confirmDelete}
      >
        {t('delete.text')}
      </ConfirmDialog>
      <ApmAlertTemplatesDrawer
        open={apmDrawerOpen}
        onClose={() => setApmDrawerOpen(false)}
        selector={{ service: service.trim() }}
        servicePicker={
          <div className="space-y-2">
            {apmServices.length > 0 && (
              <Select value={apmServices.includes(service) ? service : ''} onValueChange={setApmService}>
                <SelectTrigger aria-label={t('apmTemplates.pickService')}><SelectValue placeholder={t('apmTemplates.pickService')} /></SelectTrigger>
                <SelectContent>
                  {apmServices.map(svc => <SelectItem key={svc} value={svc}>{svc}</SelectItem>)}
                </SelectContent>
              </Select>
            )}
            <Input
              aria-label={t('apmTemplates.serviceName')}
              value={service}
              onChange={e => setApmService(e.target.value)}
              placeholder={t('apmTemplates.servicePlaceholder')}
            />
          </div>
        }
        onSelectTemplate={seed => edit({ mode: 'create', seed })}
      />
    </>
  );

  if (embedded) {
    return (
      <>
        <div className="flex flex-col gap-3 border-b border-panel-2 px-4 py-3.5 md:px-5">
          <div className="flex flex-wrap items-center justify-between gap-2">
            <div className="min-w-0 flex-[1_1_20rem]">{deliveryAndBanner}</div>
            {actionNode}
          </div>
          {filterRow}
        </div>
        {listAndDialogs}
      </>
    );
  }

  return (
    <PinnedPage scroll="card" header={<>
      <PageHeader title={t('title')} actions={actionNode} />
      {deliveryAndBanner}
      {filterRow}
    </>}>
      {listAndDialogs}
    </PinnedPage>
  );
}

export function AlertRulesPage() {
  return <AlertRulesSection />;
}
