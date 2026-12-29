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
const { ProposalItemCard, requiresAdminForProposal } = await import('./ConfigProposalsDrawer');
const { buildAnomalyCatalogPayload, createAnomalyDraft, customDraftToRuleInput } = await import('./copilotApi');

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
  it('creates a reviewed draft only on a confirmed missing key and never adopts a newer version', async () => {
    const client = await import('../../lib/api');
    const request = vi.spyOn(client, 'api');
    const input = { draft: { name: 'slow_checkout' }, mode: 'shadow' as const };
    try {
      request.mockResolvedValueOnce({ version: 0 });
      await expect(createAnomalyDraft(input)).rejects.toMatchObject({ code: 'alertrules.name_taken' });
      request.mockRejectedValueOnce(new client.ApiError(503, 'offline'));
      await expect(createAnomalyDraft(input)).rejects.toMatchObject({ status: 503 });
      expect(request).toHaveBeenCalledTimes(2);
      request.mockRejectedValueOnce(new client.ApiError(404, 'missing', 'catalog.entry_not_found')).mockResolvedValueOnce({});
      await createAnomalyDraft(input);
      expect(request).toHaveBeenLastCalledWith(expect.stringContaining('/entries/slow_checkout'), expect.objectContaining({
        method: 'PUT', body: expect.objectContaining({ base_version: 0 }),
      }));
    } finally {
      request.mockRestore();
    }
  });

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

  it('separates aggregate firing counts, displayed windows and missing samples', async () => {
    const i18n = await makeI18n();
    const base = {
      valid: true, issues: [], generated_promql: 'up == 0', window: '24h', prometheus_available: true,
      firing_count: 0, firing_windows: [], series_count: 1, cardinality_risk: 'low', noise_grade: 'unknown',
      summary: '', unknown_points: 4, warmup_points: 3, evaluated_points: 0,
    };
    const missing = renderToStaticMarkup(wrap(i18n, <BacktestCard result={base} />));
    expect(missing).toContain(alertrules.backtest.noCoverage);
    expect(missing).not.toContain(alertrules.backtest.firingCount);
    const result = {
      ...base, evaluated_points: 210, firing_count: 80, firing_windows_truncated: true, firing_windows_limit: 50,
      firing_windows: Array.from({ length: 50 }, (_, i) => ({
        start: '2026-12-25T11:00:00Z', end: '2026-12-25T11:03:00Z', duration_seconds: 180,
        peak: i === 0 ? null : i - 1, labels: { host: 'sample-' + i },
      })),
    };
    const html = renderToStaticMarkup(wrap(i18n, <BacktestCard result={result} compact />));
    expect(html).toContain(i18n.t('alertrules:backtest.windowsLimited', { total: 80, shown: 50 }));
    expect(html).toMatch(/>—<\/td><td[^>]*>[^<]*sample-0\b/);
    expect(html).toMatch(/>0<\/td><td[^>]*>[^<]*sample-1\b/);
    expect(html).toContain('sample-49');
    expect(html).toContain(i18n.t('alertrules:backtest.unknown', { count: 4, warmup: 3 }));
  });

  it.each([false, true])('shows replay issues without inferring history or an outage (Prometheus available: %s)', async available => {
    const i18n = await makeI18n();
    const issue = '无法等价回放此规则';
    const result = {
      valid: true, issues: [issue], generated_promql: 'up @ end()', window: '24h', prometheus_available: available,
      firing_count: 0, firing_windows: [], series_count: 0, cardinality_risk: 'low', noise_grade: 'unknown',
      summary: '规则校验通过，未执行回放', evaluated_points: 0,
    };
    const html = renderToStaticMarkup(wrap(i18n, <BacktestCard result={result} />));
    expect(html).toContain(alertrules.backtest.valid);
    expect(html).toContain(issue);
    expect(html).not.toContain(alertrules.backtest.promUnavailable);
    expect(html).not.toContain(alertrules.backtest.noCoverage);
    expect(html).not.toContain(alertrules.backtest.firingCount);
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

  it('renders local coverage in the selected language without treating missing samples as a clean bill of health', async () => {
    const english = (await import('../../locales/en/alertrules.json')).default;
    const traditional = (await import('../../locales/zh-TW/alertrules.json')).default;
    for (const [lang, resource] of [['zh-CN', alertrules], ['zh-TW', traditional], ['en', english]] as const) {
      const i18n = createInstance();
      await i18n.init({ lng: lang, resources: { [lang]: { alertrules: resource } } });
      for (const status of ['no_data', 'insufficient', 'unavailable', 'not_configured', 'partial', 'quiet'] as const) {
        const firings = status === 'insufficient' ? 1 : status === 'quiet' ? 3 : 0;
        const html = renderToStaticMarkup(wrap(i18n, (
          <NoiseDiagnoseList
            data={{
              items: [], total: 0, summary: 'server-side text', llm_enriched: false,
              coverage: {
                status, firings, observed_rules: firings ? 1 : 0, assessed_rules: firings === 3 ? 1 : 0,
                first_firing: firings ? '2026-12-20T12:20:00Z' : null, last_firing: firings ? '2026-12-20T12:20:00Z' : null,
                minimum_firings: 3, gaps: status === 'partial' ? ['shadow'] : [],
              },
            }}
            backtestResults={{}} backtestingKey={null} proposingKey={null}
            onBacktest={() => {}} onPropose={() => {}} onExplain={() => {}}
          />
        )));
        expect(html).toContain(resource.noiseDiagnose.status[status].replace('{{minimum}}', '3'));
        expect(html).not.toContain('server-side text');
        expect(html).not.toContain(resource.noiseDiagnose.explain);
        if (status !== 'quiet') expect(html).not.toContain(resource.noiseDiagnose.status.quiet);
        if (status === 'partial') expect(html).toContain(resource.noiseDiagnose.gaps.shadow);
      }
    }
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
            coverage: {
              status: 'noisy', firings: 42, observed_rules: 1, assessed_rules: 1, minimum_firings: 3, gaps: [],
              first_firing: '2026-12-01T12:00:00Z', last_firing: '2026-12-22T12:20:00Z',
            },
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

  it('enforces admin-only review for alert_rule, anomaly_rule, and redaction while allowing operators on alert_policy and silence', async () => {
    const i18n = await makeI18n();
    expect(requiresAdminForProposal('alert_rule')).toBe(true);
    expect(requiresAdminForProposal('anomaly_rule')).toBe(true);
    expect(requiresAdminForProposal('redaction')).toBe(true);
    expect(requiresAdminForProposal('alert_policy')).toBe(false);
    expect(requiresAdminForProposal('silence')).toBe(false);

    const baseProposal = {
      entry_key: 'db_conn_wait_growth',
      title: '配置提案示例',
      summary: '通过 MCP Agent 提交',
      payload: { name: 'db_conn_wait_growth' },
      validation: { valid: true },
      backtest: { firing_count: 1 },
      status: 'pending' as const,
      payload_sha256: 'a'.repeat(64),
      base_version: 0,
      source: 'mcp' as const,
      proposed_by: 'mcp:claude-code',
      reviewed_by: null,
      reviewed_at: null,
      review_note: '',
      apply_error: '',
      created_at: '2026-12-25T15:00:00Z',
    };

    const renderApproval = (status: string, verified: boolean, role = 'admin', domain = 'alert_rule', execution_id?: string) => renderToStaticMarkup(
      wrap(i18n, <ProposalItemCard
        proposal={{
          ...baseProposal, id: 45, domain, status, execution_id,
          payload_sha256: verified ? baseProposal.payload_sha256 : undefined,
          conflict: status === 'failed' ? { base_version: 0, latest_version: 2, changed_fields: ['threshold'] } : undefined,
        }}
        canOperate={role !== 'viewer'} isAdmin={role === 'admin'} approving={false} rejecting={false} onApprove={() => {}} onReject={() => {}}
      />),
    );
    const legacyHtml = renderApproval('pending', false);
    expect(legacyHtml).toContain(alertrules.proposals.legacyPending);
    expect(legacyHtml.match(/<button[^>]*disabled/g)).toHaveLength(1);
    expect(renderApproval('pending', true)).not.toMatch(/<button[^>]*disabled/);
    expect(renderApproval('failed', true)).toContain('threshold');
    const uncertain = renderApproval('uncertain', true);
    expect(uncertain).toContain(alertrules.proposals.status.uncertain);
    expect(uncertain).not.toContain(alertrules.proposals.status.applied);
    const { recheck, reviewMissing } = alertrules.proposals;
    expect(uncertain).toContain(recheck);
    expect(uncertain).not.toContain(reviewMissing);
    expect(renderApproval('uncertain', true, 'operator', 'alert_rule', 'run')).not.toContain(recheck);
    expect(renderApproval('uncertain', true, 'operator', 'silence')).not.toContain(recheck);
    expect(renderApproval('uncertain', true, 'viewer', 'silence', 'run')).not.toContain(recheck);
    expect(renderApproval('uncertain', true, 'operator', 'silence', 'run')).toContain(recheck);

    for (const domain of ['alert_rule', 'anomaly_rule', 'redaction'] as const) {
      const operatorHtml = renderToStaticMarkup(
        wrap(
          i18n,
          <ProposalItemCard
            proposal={{ ...baseProposal, id: 42, domain }}
            canOperate={true}
            isAdmin={false}
            approving={false}
            rejecting={false}
            onApprove={() => {}}
            onReject={() => {}}
          />,
        ),
      );
      expect(operatorHtml).toContain('data-testid="proposal-admin-only-badge"');
      expect(operatorHtml).toContain(alertrules.proposals.adminOnlyBadge);
      expect(operatorHtml).toContain('data-testid="proposal-admin-only-hint"');
      expect(operatorHtml).toContain(alertrules.proposals.domain[domain]);
      expect(operatorHtml).not.toContain(alertrules.proposals.approve);
      expect(operatorHtml).not.toContain(alertrules.proposals.reject);

      const adminHtml = renderToStaticMarkup(
        wrap(
          i18n,
          <ProposalItemCard
            proposal={{ ...baseProposal, id: 43, domain }}
            canOperate={true}
            isAdmin={true}
            approving={false}
            rejecting={false}
            onApprove={() => {}}
            onReject={() => {}}
          />,
        ),
      );
      expect(adminHtml).toContain(alertrules.proposals.approve);
      expect(adminHtml).toContain(alertrules.proposals.reject);
      expect(adminHtml).not.toContain('data-testid="proposal-admin-only-badge"');
    }

    for (const domain of ['alert_policy', 'silence'] as const) {
      const operatorHtml = renderToStaticMarkup(
        wrap(
          i18n,
          <ProposalItemCard
            proposal={{ ...baseProposal, id: 44, domain }}
            canOperate={true}
            isAdmin={false}
            approving={false}
            rejecting={false}
            onApprove={() => {}}
            onReject={() => {}}
          />,
        ),
      );
      expect(operatorHtml).toContain(alertrules.proposals.domain[domain]);
      expect(operatorHtml).toContain(alertrules.proposals.approve);
      expect(operatorHtml).toContain(alertrules.proposals.reject);
      expect(operatorHtml).not.toContain('data-testid="proposal-admin-only-badge"');
    }
  });
});
