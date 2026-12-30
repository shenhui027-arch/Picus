import { useQuery } from '@tanstack/react-query';
import { Activity, AlertTriangle, Copy, Inbox, LineChart, Lock, MoreHorizontal, Pencil, Plus, Power, Search, Sparkles, Trash2, Wand2 } from 'lucide-react';
import { useEffect, useMemo, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { Link, useLocation, useNavigate, useSearchParams } from 'react-router';
import { errorText, readSessionDraft, type SessionDraft } from '../../lib/api';
import { useCatalogRestore } from '../../lib/catalog';
import { useCanOperate, useIsAdmin } from '../../lib/session';
import { useCanEditCatalog } from '../../ui/catalog';
import {
  Badge, Button, buttonClass, ConfirmDialog, DropdownMenu, DropdownMenuContent, DropdownMenuItem, DropdownMenuSeparator, DropdownMenuTrigger, EmptyState, FilterSelect, IconButton, Input, PageHeader,
  PinnedPage, SearchBox, Select, SelectContent, SelectItem, SelectTrigger, SelectValue, SkeletonRows, Spinner, Switch, Table, TableScroll, TBody, Td, Th, THead, toast, ToggleChips, Tooltip, Tr, useKept, WarningBanner,
} from '../../ui';
import { fetchTraceServices } from '../telemetry/tracesApi';
import { ApmAlertTemplatesDrawer } from '../devices/ServiceApmPanels';
import { AlertAiDraftDrawer } from './AlertAiDraftDrawer';
import { anomalyRulesDir, deletable, isAnomaly, isUnsaved, localizeAnomalyRule, matchesRuleSearch, ruleMetricsHref, rulesDir, useAlertRules, useRulesRefresh, useToggleRule, type Rule, type RuleInput, type RuleSource } from './api';
import { ConfigProposalsDrawer } from './ConfigProposalsDrawer';
import { useConfigProposals } from './copilotApi';
import { NoiseDiagnoseDrawer } from './NoiseDiagnoseDrawer';
import { AnomalyCategoryBadge, AnomalyFormBadge, DeliveryBar, EvalError, ExprTip, LevelLabel, SourceLabel, StatePill } from './parts';
import { RuleDetail } from './RuleDetail';
import { ShadowBadge } from './AnomalyNoiseCard';
import { RuleEditor, type EditorTarget } from './RuleEditor';

type StateFilter = 'all' | 'firing' | 'pending' | 'inactive' | 'disabled';
const stateFilters: StateFilter[] = ['all', 'firing', 'pending', 'inactive', 'disabled'];
const sources: RuleSource[] = ['builtin', 'custom', 'anomaly', 'external'];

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
  const isAdmin = useIsAdmin();
  const canOperate = useCanOperate();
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
  const [aiDraftOpen, setAiDraftOpen] = useState(false);
  const [noiseDiagnoseOpen, setNoiseDiagnoseOpen] = useState(false);
  const [proposalsOpen, setProposalsOpen] = useState(() => params.get('proposals') === '1');
  const [apmService, setApmService] = useState<string | null>(null);
  const pendingProposals = useConfigProposals('pending', true);
  const pendingCount = pendingProposals.data?.pending_count ?? 0;

  useEffect(() => {
    if (params.get('proposals') === '1') {
      setProposalsOpen(true);
      const next = new URLSearchParams(params);
      next.delete('proposals');
      setParams(next, { replace: true });
    }
  }, [params, setParams]);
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
    const navState = location.state as { ruleSeed?: SessionDraft<Partial<RuleInput>> } | null;
    if (navState?.ruleSeed) {
      const seed = readSessionDraft(navState.ruleSeed);
      if (seed) setEditing({ target: { mode: 'create', seed }, key: Date.now(), open: true });
      void navigate(`${location.pathname}${location.search}`, { replace: true, state: null });
    }
  }, [location, navigate]);

  const data = rules.data;
  const items = useMemo(() => data?.items.map(rule => localizeAnomalyRule(rule, t)) ?? [], [data, t]);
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

  const proposalsButton = (
    <Button variant="secondary" onClick={() => setProposalsOpen(true)}>
      <Inbox size={14} aria-hidden />
      <span>{t('proposals.open')}</span>
      {pendingCount > 0 && (
        <Badge tone="warn" className="tabular-nums">{pendingCount}</Badge>
      )}
    </Button>
  );

  const actionNode = (
    <div className="flex min-w-0 max-w-full flex-wrap items-center gap-2">
      {proposalsButton}
      {canOperate && (
        <>
          <Button variant="secondary" onClick={() => setNoiseDiagnoseOpen(true)}>
            <Activity size={14} aria-hidden />
            {t('noiseDiagnose.open')}
          </Button>
          <Button variant="secondary" onClick={() => setAiDraftOpen(true)}>
            <Wand2 size={14} aria-hidden />
            {t('aiCopilot.open')}
          </Button>
        </>
      )}
      {readonlyReason ? (
        <Tooltip content={readonlyReason}>
          <span tabIndex={0} className="inline-flex rounded">
            <Badge><span className="inline-flex items-center gap-1"><Lock size={11} aria-hidden />{t('readonly.label')}</span></Badge>
          </span>
        </Tooltip>
      ) : canWrite ? (
        <>
          <Button variant="secondary" onClick={() => setApmDrawerOpen(true)}><Sparkles size={14} aria-hidden />{t('apmTemplates.open')}</Button>
          <Button variant="primary" onClick={create}><Plus size={15} aria-hidden />{t('create')}</Button>
        </>
      ) : null}
    </div>
  );

  const showDelivery = Boolean(data && (data.delivery.mode === 'ruler' || data.delivery.mode === 'file' || data.delivery.mode === 'unknown'));
  const deliveryAndBanner = (
    <>
      {data && showDelivery && <DeliveryBar delivery={data.delivery} />}

      {loadError && (
        <div className="ui-reveal wrap-anywhere [&_[role=alert]>div]:max-w-full [&_[role=alert]>div:first-child]:basis-48">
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
    <div className="flex min-w-0 flex-wrap items-center gap-x-3 gap-y-2">
      <SearchBox
        value={search}
        onChange={setSearch}
        label={t('filters.search')}
        placeholder={t('filters.search')}
        className="w-[260px] max-w-full"
      />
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
      <FilterSelect
        label={t('filters.source')}
        value={source}
        onChange={setSource}
        options={[
          { value: '', label: t('filters.all') },
          ...sources.map(value => ({ value, label: t(`source.${value}`) })),
        ]}
      />
      <FilterSelect
        label={t('filters.level')}
        value={level}
        onChange={setLevel}
        options={[
          { value: '', label: t('filters.all') },
          ...severities.map(item => ({
            value: item.incident_severity,
            label: `${item.incident_severity} · ${t(`severity.${item.value}`, { defaultValue: item.value })}`,
          })),
        ]}
      />
    </div>
  );

  const listAndDialogs = (
    <>
      <div className="min-w-0 max-w-full">
        {rules.isPending && <div role="status" aria-label={t('loading')}><SkeletonRows rows={6} /></div>}
        {rules.isError && !data && (
          <EmptyState icon={<AlertTriangle size={20} />} tone="bad" title={t('list.failed')} action={<Button size="sm" onClick={() => void rules.refetch()}>{t('retry')}</Button>}>{rules.error.message}</EmptyState>
        )}
        {data && items.length === 0 && (
          <div className="page-enter">
            <EmptyState icon={<AlertTriangle size={20} />} title={t(loadError ? 'list.emptyLoadError' : 'list.empty')} action={canWrite ? <Button size="sm" onClick={create}>{t('create')}</Button> : undefined} />
          </div>
        )}
        {data && items.length > 0 && shown.length === 0 && (
          <div className="page-enter"><EmptyState icon={<Search size={20} />} title={t('list.emptyFiltered')} action={<Button size="sm" onClick={clearFilters}>{t('filters.clear')}</Button>} /></div>
        )}
        {shown.length > 0 && (
          <TableScroll aria-label={t('title')} className="isolate">
            <Table className="min-w-[980px]">
              <THead>
                <Tr>
                  <Th className="w-[1%]">{t('columns.state')}</Th><Th>{t('columns.name')}</Th><Th>{t('columns.expr')}</Th><Th>{t('columns.for')}</Th>
                  <Th>{t('columns.level')}</Th><Th>{t('columns.source')}</Th><Th className="sticky right-0 w-[1%] bg-panel-2"><span className="sr-only">{t('columns.actions')}</span></Th>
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
                          {rule.anomaly?.title && rule.anomaly.title !== rule.name && (
                            <Tooltip content={rule.anomaly.title}>
                              <span tabIndex={0} data-row-tooltip="" className="truncate rounded-sm text-xs text-muted">{rule.anomaly.title}</span>
                            </Tooltip>
                          )}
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
                        <Tooltip content={<ExprTip expr={rule.expr} />}><span tabIndex={0} data-row-tooltip="" className="block truncate rounded-sm font-mono text-xs text-muted">{rule.expr}</span></Tooltip>
                      </Td>
                      <Td className="whitespace-nowrap text-muted">{rule.for || t('forNow')}</Td>
                      <Td className="whitespace-nowrap"><LevelLabel rule={rule} /></Td>
                      <Td className="whitespace-nowrap"><SourceLabel rule={rule} /></Td>
                      <Td className="sticky right-0 bg-panel whitespace-nowrap shadow-[-1px_0_var(--color-line)]" onClick={stop}>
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
          </TableScroll>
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
      <AlertAiDraftDrawer
        open={aiDraftOpen}
        canSaveAnomaly={canToggleAnomaly}
        canEditCustom={canWrite}
        onClose={() => setAiDraftOpen(false)}
        onOpenCustomEditor={seed => edit({ mode: 'create', seed })}
        onProposalCreated={() => setProposalsOpen(true)}
      />
      <NoiseDiagnoseDrawer
        open={noiseDiagnoseOpen}
        onClose={() => setNoiseDiagnoseOpen(false)}
        onProposalCreated={() => setProposalsOpen(true)}
      />
      <ConfigProposalsDrawer
        open={proposalsOpen}
        onClose={() => setProposalsOpen(false)}
      />
    </>
  );

  if (embedded) {
    return (
      <>
        <div className="flex min-w-0 max-w-full flex-col gap-3 border-b border-panel-2 px-4 py-3.5 md:px-5">
          {(showDelivery || loadError || actionNode) && (
            <div className="flex flex-wrap items-center justify-between gap-2">
              <div className="min-w-0 flex-[1_1_20rem]">{deliveryAndBanner}</div>
              {actionNode}
            </div>
          )}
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
