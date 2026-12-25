import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { createInstance } from 'i18next';
import { renderToStaticMarkup } from 'react-dom/server';
import { I18nextProvider } from 'react-i18next';
import { describe, expect, it, vi } from 'vitest';
import alertrules from '../../locales/zh-CN/alertrules.json';
import { TooltipProvider } from '../../ui';

vi.mock('../../i18n', async () => ({ default: (await import('i18next')).createInstance() }));

const { AlertAiDraftPreview } = await import('./AlertAiDraftDrawer');
const { BacktestCard } = await import('./BacktestCard');
const { NoiseDiagnoseList } = await import('./NoiseDiagnoseDrawer');
const { ProposalItemCard } = await import('./ConfigProposalsDrawer');
const { buildAnomalyCatalogPayload, customDraftToRuleInput } = await import('./copilotApi');

async function makeI18n() {
  const i18n = createInstance();
  await i18n.init({ lng: 'zh-CN', resources: { 'zh-CN': { alertrules } } });
  return i18n;
}

function wrap(i18n: Awaited<ReturnType<typeof makeI18n>>, node: React.ReactNode) {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return (
    <QueryClientProvider client={qc}>
      <I18nextProvider i18n={i18n}>
        <TooltipProvider>{node}</TooltipProvider>
      </I18nextProvider>
    </QueryClientProvider>
  );
}

describe('Alert Rules AI Copilot, Backtest, Noise Diagnose & Config Proposals', () => {
  it('normalizes flat growth anomaly AI draft to catalog payload with shadow mode', () => {
    const payload = buildAnomalyCatalogPayload(
      {
        name: 'db_conn_wait_growth',
        title: '数据库连接等待数增长',
        category: 'growth',
        form: 'component',
        family: 'postgresql',
        signal: 'pg_stat_activity_waiting',
        by: ['instance'],
        unit: 'number',
        severity: 'warning',
        for: '10m',
        ratio: 1.5,
        absolute_min: 5,
        growth: { window: '2h', start_window: '15m', min_rise_ratio: 0.3, day_window: '1h' },
      },
      'shadow',
    );
    expect(payload).toMatchObject({
      name: 'db_conn_wait_growth',
      category: 'growth',
      form: 'component',
      family: 'postgresql',
      mode: 'shadow',
      enabled: true,
      signal: { expr: 'pg_stat_activity_waiting', by: ['instance'], unit: 'number' },
      detect: { for: '10m', ratio: 1.5, absolute_min: 5 },
      growth: { window: '2h', start_window: '15m', min_rise_ratio: 0.3, day_window: '1h' },
    });

    const seed = customDraftToRuleInput({
      name: 'DiskFullSoon',
      expr: 'predict_linear(node_filesystem_avail_bytes[6h], 24*3600) < 0',
      for: '10m',
      severity: 'critical',
      labels: { severity: 'critical', team: 'sre' },
      summary: '磁盘预计 24h 内写满',
    });
    expect(seed).toMatchObject({
      name: 'DiskFullSoon',
      for: '10m',
      severity: 'critical',
      labels: { team: 'sre' },
      summary: '磁盘预计 24h 内写满',
    });
  });

  it('renders growth anomaly AI draft with live discovered metrics, backtest card and shadow mode actions', async () => {
    const i18n = await makeI18n();
    const backtest = {
      valid: true,
      issues: [],
      generated_promql: 'picus:anomaly:db_conn_wait_growth:rise > 5',
      recording_rules: ['picus:anomaly:db_conn_wait_growth:value: pg_stat_activity_waiting'],
      window: '24h',
      prometheus_available: true,
      firing_count: 2,
      firing_windows: [
        {
          start: '2026-12-25T12:00:00Z',
          end: '2026-12-25T12:20:00Z',
          duration_seconds: 1200,
          peak: 18.5,
          labels: { instance: 'pg-primary-01' },
        },
      ],
      series_count: 4,
      cardinality_risk: 'low',
      noise_grade: 'low',
      summary: '异常增长率规则（影子模式）校验通过：过去 24h 内覆盖 4 条时间序列，预计触发 2 次告警。',
    };
    const html = renderToStaticMarkup(
      wrap(
        i18n,
        <AlertAiDraftPreview
          draft={{
            kind: 'anomaly',
            explanation: '通过 growth 类别检测数据库连接等待数连续 2 小时单调攀升且高于昨日同期。',
            recommendation: '建议先以影子模式（shadow）观察 24 小时。',
            recommended_mode: 'shadow',
            rule_draft: { name: 'db_conn_wait_growth', category: 'growth' },
            backtest,
            discovered_metrics: ['pg_stat_activity_waiting', 'pg_stat_database_numbackends'],
            issues: [],
          }}
          draftJson='{"name":"db_conn_wait_growth","category":"growth"}'
          jsonError={null}
          backtest={backtest}
          backtesting={false}
          savingAnomaly={false}
          submittingProposal={false}
          canSaveAnomaly={true}
          canEditCustom={true}
          onDraftJsonChange={() => {}}
          onRerunBacktest={() => {}}
          onSaveAnomaly={() => {}}
          onOpenCustomEditor={() => {}}
          onSubmitProposal={() => {}}
        />,
      ),
    );
    expect(html).toContain('pg_stat_activity_waiting');
    expect(html).toContain('pg-primary-01');
    expect(html).toContain(alertrules.aiCopilot.saveShadow);
    expect(html).toContain(alertrules.aiCopilot.saveActive);
    expect(html).toContain(alertrules.aiCopilot.submitProposal);
    expect(html).toContain(alertrules.backtest.title);
  });

  it('shows honest Prometheus unavailable notice when prometheus_available is false', async () => {
    const i18n = await makeI18n();
    const html = renderToStaticMarkup(
      wrap(
        i18n,
        <BacktestCard
          result={{
            valid: true,
            issues: [],
            generated_promql: 'up == 0',
            window: '24h',
            prometheus_available: false,
            prometheus_unavailable: true,
            firing_count: 0,
            firing_windows: [],
            series_count: 0,
            cardinality_risk: 'low',
            noise_grade: 'unknown',
            summary: '规则语法校验通过，但未配置或无法连接 Prometheus',
          }}
        />,
      ),
    );
    expect(html).toContain(alertrules.backtest.promUnavailable);
    expect(html).not.toContain(alertrules.backtest.firingCount);
  });

  it('renders NoiseDiagnoseList with ranked noisy rules and tuning action buttons', async () => {
    const i18n = await makeI18n();
    const html = renderToStaticMarkup(
      wrap(
        i18n,
        <NoiseDiagnoseList
          data={{
            total: 1,
            llm_enriched: true,
            summary: '共识别 1 条高频抖动规则',
            items: [
              {
                rule_key: 'custom:HighCpuSpike',
                rule_name: 'HighCpuSpike',
                source: 'custom',
                severity: 'warning',
                noise_score: 72,
                noise_grade: 'high',
                firings_7d: 14,
                firings_30d: 42,
                avg_minutes_30d: 2.3,
                investigated_30d: 10,
                no_fault_30d: 7,
                false_alarm_ratio: 0.7,
                diagnosis: '平均持续仅 2.3 分钟且无故障误报占比 70%',
                recommendations: [
                  {
                    action: 'increase_for',
                    title: '延长持续时间（for）至 10m',
                    reason: '过滤瞬时毛刺',
                    backtest_kind: 'custom',
                    candidate_patch: { name: 'HighCpuSpike', expr: 'cpu > 80', for: '10m' },
                  },
                ],
              },
            ],
          }}
          backtestResults={{}}
          backtestingKey={null}
          proposingKey={null}
          onBacktest={() => {}}
          onPropose={() => {}}
        />,
      ),
    );
    expect(html).toContain('HighCpuSpike');
    expect(html).toContain('70% (7/10)');
    expect(html).toContain(alertrules.noiseDiagnose.backtestAction);
    expect(html).toContain(alertrules.noiseDiagnose.proposeAction);
    expect(html).toContain(alertrules.noiseDiagnose.llmEnriched);
  });

  it('renders ConfigProposalsDrawer card with approve/reject and admin guard for redaction', async () => {
    const i18n = await makeI18n();
    const pendingHtml = renderToStaticMarkup(
      wrap(
        i18n,
        <ProposalItemCard
          proposal={{
            id: 42,
            domain: 'anomaly_rule',
            entry_key: 'db_conn_wait_growth',
            title: '新增数据库连接等待增长异常规则',
            summary: '通过 MCP Agent 提交，建议影子观察',
            payload: { name: 'db_conn_wait_growth', mode: 'shadow' },
            validation: { valid: true },
            backtest: { firing_count: 1 },
            status: 'pending',
            source: 'mcp',
            proposed_by: 'mcp:claude-code',
            reviewed_by: null,
            reviewed_at: null,
            review_note: '',
            apply_error: '',
            created_at: '2026-12-25T15:00:00Z',
          }}
          canOperate={true}
          isAdmin={false}
          approving={false}
          rejecting={false}
          onApprove={() => {}}
          onReject={() => {}}
        />,
      ),
    );
    expect(pendingHtml).toContain('#42');
    expect(pendingHtml).toContain(alertrules.proposals.domain.anomaly_rule);
    expect(pendingHtml).toContain(alertrules.proposals.source.mcp);
    expect(pendingHtml).toContain(alertrules.proposals.approve);
    expect(pendingHtml).toContain(alertrules.proposals.reject);

    const redactionGuardHtml = renderToStaticMarkup(
      wrap(
        i18n,
        <ProposalItemCard
          proposal={{
            id: 43,
            domain: 'redaction',
            entry_key: 'custom_secret',
            title: '新增密钥脱敏规则',
            summary: '脱敏 Bearer Token',
            payload: { name: 'custom_secret', pattern: 'tok_[a-z0-9]{20}' },
            validation: {},
            backtest: {},
            status: 'pending',
            source: 'mcp',
            proposed_by: 'mcp:sec-bot',
            reviewed_by: null,
            reviewed_at: null,
            review_note: '',
            apply_error: '',
            created_at: '2026-12-25T15:05:00Z',
          }}
          canOperate={true}
          isAdmin={false}
          approving={false}
          rejecting={false}
          onApprove={() => {}}
          onReject={() => {}}
        />,
      ),
    );
    expect(redactionGuardHtml).toContain(alertrules.proposals.adminRequiredForRedaction);
    expect(redactionGuardHtml).not.toContain(alertrules.proposals.approve);
  });
});
