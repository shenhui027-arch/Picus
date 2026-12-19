import { BarChart3, ChevronDown, ChevronUp } from 'lucide-react';
import { useCallback, useMemo, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { useSearchParams } from 'react-router';
import { formatNumber } from '../../lib/format';
import {
  Badge, BlockError, Button, Count, HScrollStrip, PageHeader, Tabs, TabsList, TabsTrigger, Tooltip,
} from '../../ui';
import { categories, useHostSecStats, useOverview, validLevels } from './api';
import { FindingDrawer } from './FindingDrawer';
import { FindingsTab, validStatuses } from './FindingsTab';
import { LevelCounts, scanTone } from './parts';
import { RulesTab } from './RulesTab';
import { RunDrawer } from './RunDrawer';
import { TasksTab } from './TasksTab';

type SecurityTab = 'findings' | 'rules' | 'tasks';
const validTabs: SecurityTab[] = ['findings', 'rules', 'tasks'];
const alertScanStatuses: ('edge_outdated' | 'offline' | 'failed')[] = ['edge_outdated', 'offline', 'failed'];
const pageNamespaces = [
  'security',
  'hostRulesSecurity',
  'hostRulesFault',
  'hostRulesAnomaly',
  'hostRulesMalware',
  'incidents',
  'devices',
  'ui',
];

function parsePositiveInt(raw: string | null): number | null {
  if (!raw) return null;
  const num = Number(raw);
  return Number.isSafeInteger(num) && num > 0 ? num : null;
}

export function SecurityPage() {
  const { t } = useTranslation(pageNamespaces);
  const [params, setParams] = useSearchParams();

  const tab = validTabs.find(value => value === params.get('tab')) ?? 'findings';
  const deviceId = parsePositiveInt(params.get('device'));
  const status = validStatuses.find(value => value === params.get('status')) ?? 'open';
  const category = categories.find(value => value === params.get('category'));
  const level = validLevels.find(value => value === params.get('level'));
  const rule = params.get('rule') || undefined;
  const q = params.get('q') ?? '';
  const page = parsePositiveInt(params.get('page')) ?? 1;
  const findingId = parsePositiveInt(params.get('finding'));
  const runId = parsePositiveInt(params.get('run'));

  const [insightsOpen, setInsightsOpen] = useState(false);
  const [insightDays, setInsightDays] = useState<14 | 30>(14);
  const overview = useOverview();
  const stats = useHostSecStats(insightDays);

  const update = useCallback(
    (changes: Record<string, string | null>, replace = false) => {
      setParams(
        previous => {
          const next = new URLSearchParams(previous);
          for (const [key, value] of Object.entries(changes)) {
            if (
              value === null ||
              value === '' ||
              (key === 'tab' && value === 'findings') ||
              (key === 'status' && value === 'open') ||
              (key === 'page' && value === '1')
            ) {
              next.delete(key);
            } else {
              next.set(key, value);
            }
          }
          return next;
        },
        { replace },
      );
    },
    [setParams],
  );

  const devices = overview.data?.devices ?? [];
  const scannedCount = useMemo(() => devices.filter(d => d.status === 'ok').length, [devices]);
  const openCounts = overview.data?.open;
  const openTotal = openCounts
    ? openCounts.critical + openCounts.high + openCounts.medium + openCounts.low
    : undefined;

  const rulesSummary = overview.data?.rules;
  const scannableTotal = rulesSummary ? Math.max(0, rulesSummary.total - rulesSummary.covered) : 0;
  const isGlobalOpenFilter =
    tab === 'findings' && status === 'open' && deviceId === null && !category && !rule && !q;

  const rulesOverviewNode = rulesSummary ? (
    <span className="tabular-nums text-[13px] text-muted">
      {t('overview.rulesEnabled', {
        enabled: formatNumber(rulesSummary.enabled),
        total: formatNumber(scannableTotal),
      })}
    </span>
  ) : null;

  const complianceScore = stats.data?.compliance?.score ?? null;
  const canShowInsights = devices.length > 0 || (openTotal ?? 0) > 0 || Boolean(stats.data);

  const head = (
    <>
      <PageHeader
        title={t('title')}
        actions={overview.data?.enabled === false ? <Badge tone="neutral">{t('disabled')}</Badge> : undefined}
      />

      <section className="rounded-[10px] border border-line bg-panel px-3 py-1.5">
        {overview.isPending ? (
          <div role="status" aria-label={t('common:loading')} className="flex flex-wrap items-center justify-between gap-3">
            <span aria-hidden className="ui-skeleton h-7 w-64 rounded-md" />
            <span aria-hidden className="ui-skeleton h-5 w-40 rounded-md" />
            <span aria-hidden className="ui-skeleton h-5 w-36 rounded-md" />
          </div>
        ) : overview.isError && !overview.data ? (
          <BlockError message={overview.error.message} onRetry={() => void overview.refetch()} />
        ) : overview.data ? (
          <div className="flex flex-wrap items-center justify-between gap-x-6 gap-y-1.5">
            <HScrollStrip aria-label={t('columns.level')} className="max-w-full min-w-0 sm:overflow-visible">
              <LevelCounts
                counts={overview.data.open}
                active={isGlobalOpenFilter ? level : undefined}
                className="flex-nowrap sm:flex-wrap"
                onPick={picked => {
                  const toggleOff = isGlobalOpenFilter && level === picked;
                  update({
                    tab: null,
                    status: null,
                    category: null,
                    device: null,
                    rule: null,
                    q: null,
                    page: null,
                    level: toggleOff ? null : picked,
                  });
                }}
              />
            </HScrollStrip>

            {rulesSummary && (
              rulesSummary.covered > 0 ? (
                <Tooltip content={t('overview.coveredHint', { count: rulesSummary.covered })}>
                  <span
                    tabIndex={0}
                    className="cursor-help rounded-sm underline decoration-line-strong decoration-dotted underline-offset-4"
                  >
                    {rulesOverviewNode}
                  </span>
                </Tooltip>
              ) : (
                rulesOverviewNode
              )
            )}

            <div className="flex flex-wrap items-center gap-x-3 gap-y-1.5 text-[13px]">
              <span className="tabular-nums text-muted">
                {t('overview.scanned', { scanned: formatNumber(scannedCount), total: formatNumber(devices.length) })}
              </span>
              {alertScanStatuses.map(scanState => {
                const matched = devices.filter(d => d.status === scanState);
                if (matched.length === 0) return null;
                const shown = matched.slice(0, 8);
                const extra = matched.length - shown.length;
                return (
                  <Tooltip
                    key={scanState}
                    content={
                      <div className="flex flex-col gap-0.5 font-mono">
                        {shown.map(d => <span key={d.device_id} className="truncate">{d.device_name}</span>)}
                        {extra > 0 && <span className="font-sans text-muted">{t('overview.moreHosts', { count: extra })}</span>}
                      </div>
                    }
                  >
                    <span tabIndex={0} className="inline-flex cursor-help rounded outline-offset-2">
                      <Badge tone={scanTone[scanState]}>
                        {t(`scan.${scanState}`)} {formatNumber(matched.length)}
                      </Badge>
                    </span>
                  </Tooltip>
                );
              })}
              {tab === 'findings' && complianceScore !== null && (
                <span className="inline-flex items-center gap-1.5 text-xs tabular-nums text-muted">
                  <span>{t('charts.complianceTitle')}</span>
                  <span className="font-semibold text-fg">{Math.round(complianceScore)}</span>
                </span>
              )}
              {tab === 'findings' && canShowInsights && (
                <Button size="sm" variant="ghost" aria-expanded={insightsOpen} onClick={() => setInsightsOpen(v => !v)}>
                  <BarChart3 size={14} aria-hidden />
                  <span>{t('charts.insights')}</span>
                  {insightsOpen ? <ChevronUp size={14} aria-hidden /> : <ChevronDown size={14} aria-hidden />}
                </Button>
              )}
            </div>
          </div>
        ) : null}
      </section>

      <TabsList aria-label={t('title')}>
        <TabsTrigger value="findings">
          <span>{t('tabs.findings')}</span>
          {openTotal !== undefined && <Count value={openTotal} className="text-xs text-muted" />}
        </TabsTrigger>
        <TabsTrigger value="rules">
          <span>{t('tabs.rules')}</span>
          {rulesSummary && <Count value={rulesSummary.enabled} className="text-xs text-muted" />}
        </TabsTrigger>
        <TabsTrigger value="tasks">{t('tabs.tasks')}</TabsTrigger>
      </TabsList>
    </>
  );

  return (
    <Tabs value={tab} onValueChange={next => update({ tab: next })} className="flex min-h-0 flex-col md:h-full">
      {tab === 'findings' && (
        <FindingsTab
          head={head}
          devices={devices}
          openCounts={openCounts}
          status={status}
          category={category}
          level={level}
          deviceId={deviceId}
          rule={rule}
          q={q}
          page={page}
          findingId={findingId}
          insightsOpen={insightsOpen}
          days={insightDays}
          onDaysChange={setInsightDays}
          onUpdateParams={update}
        />
      )}
      {tab === 'rules' && (
        <RulesTab
          head={head}
          onJumpFindings={ruleId =>
            update({
              tab: null,
              status: null,
              category: null,
              level: null,
              device: null,
              rule: ruleId,
              q: null,
              page: null,
            })
          }
        />
      )}
      {tab === 'tasks' && (
        <TasksTab
          head={head}
          overviewDisabled={overview.data?.enabled === false}
          openRunId={runId}
          onOpenRun={nextRunId => update({ run: nextRunId === null ? null : String(nextRunId) }, true)}
        />
      )}

      <FindingDrawer id={findingId} onClose={() => update({ finding: null }, true)} />
      <RunDrawer id={runId} onClose={() => update({ run: null }, true)} />
    </Tabs>
  );
}
