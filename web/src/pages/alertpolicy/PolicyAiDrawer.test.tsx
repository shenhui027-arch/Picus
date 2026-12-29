import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { createInstance } from 'i18next';
import type { ComponentProps, ReactNode } from 'react';
import { renderToStaticMarkup } from 'react-dom/server';
import { I18nextProvider } from 'react-i18next';
import { describe, expect, it, vi } from 'vitest';
import enAlertpolicy from '../../locales/en/alertpolicy.json';
import zhAlertpolicy from '../../locales/zh-CN/alertpolicy.json';
import enSilences from '../../locales/en/silences.json';
import { TooltipProvider } from '../../ui';
import { SilenceDialog } from '../silences/SilenceDialog';
import type { SimulatePolicyResponse } from './api';
import { ChannelChips, ChannelPicker } from './parts';
import { isPolicyCandidateApplicable, PolicyAiDrawer, resolveSimulateKind } from './PolicyAiDrawer';
import {
  normalizeInhibitCandidate,
  normalizeIntervalCandidate,
  normalizePolicyCandidate,
  normalizeSilenceCandidate,
  SimulationImpactCard,
} from './PolicySimulationCard';

vi.mock('../../i18n', async () => ({ default: (await import('i18next')).createInstance() }));
const createSilence = vi.fn();
let submitSilence: () => void;
vi.mock('../silences/api', async importOriginal => ({
  ...await importOriginal<typeof import('../silences/api')>(),
  useCreateSilence: () => ({ mutate: createSilence }),
  useSilencePreview: () => ({ status: 'success', fetchStatus: 'idle', data: { total: 0, alerts: [] } }),
}));
vi.mock('../../ui', async importOriginal => {
  const ui = await importOriginal<typeof import('../../ui')>();
  return {
    ...ui,
    Button: (props: ComponentProps<typeof ui.Button>) => {
      if (props.variant === 'primary') submitSilence = props.onClick as () => void;
      return <ui.Button {...props} />;
    },
    Drawer: ({ open, title, meta, footer, children }: {
      open: boolean;
      title: ReactNode;
      meta?: ReactNode;
      footer?: ReactNode;
      children: ReactNode;
    }) => (open ? <aside data-drawer><h2>{title}</h2><div>{meta}</div><div>{children}</div><footer>{footer}</footer></aside> : null),
    Dialog: ({ open, children }: { open: boolean; children: ReactNode }) => (open ? <div data-dialog>{children}</div> : null),
    DialogContent: ({ title, children }: { title: ReactNode; children: ReactNode }) => <section><h2>{title}</h2>{children}</section>,
    Select: ({ children }: { children: ReactNode }) => <div>{children}</div>,
    SelectTrigger: ({ children }: { children: ReactNode }) => <div>{children}</div>,
    SelectValue: ({ placeholder }: { placeholder?: string }) => <span>{placeholder}</span>,
    SelectContent: ({ children }: { children: ReactNode }) => <div>{children}</div>,
    SelectItem: ({ value, children }: { value: string; children: ReactNode }) => <div data-select-item={value}>{children}</div>,
  };
});

async function renderMarkup(element: ReactNode, lng: 'en' | 'zh-CN' = 'zh-CN') {
  const i18n = createInstance();
  await i18n.init({
    lng,
    resources: {
      en: { alertpolicy: enAlertpolicy, silences: enSilences },
      'zh-CN': { alertpolicy: zhAlertpolicy },
    },
  });
  const client = new QueryClient();
  return renderToStaticMarkup(
    <I18nextProvider i18n={i18n}>
      <QueryClientProvider client={client}>
        <TooltipProvider>{element}</TooltipProvider>
      </QueryClientProvider>
    </I18nextProvider>,
  );
}

describe('PolicyAiDrawer & SimulationImpactCard', () => {
  it('renders prominent P1 high-risk safety banner, risk warnings, summary metrics, and highlighted diff rows', async () => {
    const highRiskSim: SimulatePolicyResponse = {
      valid: true,
      issues: [],
      lookback_days: 7,
      total_replayed: 42,
      real_alert_count: 40,
      synthetic_count: 2,
      rerouted_count: 6,
      newly_silenced_count: 5,
      newly_inhibited_count: 3,
      p1_affected_count: 2,
      risk_level: 'high',
      risk_warnings: [
        '高危：候选规则将导致 2 条 P1/critical 告警被静默、抑制或丢弃，存在严重故障漏报风险',
      ],
      samples: [
        {
          alertname: 'DatabaseDown',
          severity: 'critical',
          service: 'orders-db',
          labels: { alertname: 'DatabaseDown', severity: 'critical', service: 'orders-db' },
          before_action: 'notify:oncall-pager',
          after_action: 'silenced',
          matched_rule: 'candidate_silence',
          changed: true,
        },
        {
          alertname: 'UpstreamHTTP500',
          severity: 'warning',
          service: 'checkout-api',
          labels: { alertname: 'UpstreamHTTP500', severity: 'warning', service: 'checkout-api' },
          before_action: 'notify:ops-chat',
          after_action: 'inhibited:db-down-inhibit',
          inhibited_by: 'db-down-inhibit',
          changed: true,
        },
        {
          alertname: 'DiskUsageNotice',
          severity: 'info',
          service: 'analytics',
          labels: { alertname: 'DiskUsageNotice', severity: 'info', service: 'analytics' },
          before_action: 'notify:ops-digest',
          after_action: 'notify:ops-digest',
          matched_rule: 'default',
          changed: false,
        },
      ],
    };

    const html = await renderMarkup(<SimulationImpactCard simulation={highRiskSim} />, 'zh-CN');

    // Prominent P1 Safety Banner with red tone + risk warnings
    expect(html).toContain('data-testid="p1-safety-banner"');
    expect(html).toContain('bg-bad-soft');
    expect(html).toContain('高危安全预警：将影响 2 条 P1 / 严重告警');
    expect(html).toContain('存在严重故障漏报风险');

    // Summary metrics (tabular-nums)
    expect(html).toContain('tabular-nums');
    expect(html).toContain('42');
    expect(html).toContain('6');
    expect(html).toContain('5');
    expect(html).toContain('3');
    expect(html).toContain('2');

    // Diff table with before/after transitions, inhibited_by / silenced_by, and changed row flags
    expect(html).toContain('DatabaseDown');
    expect(html).toContain('orders-db');
    expect(html).toContain('notify:oncall-pager');
    expect(html).toContain('silenced');
    expect(html).toContain('UpstreamHTTP500');
    expect(html).toContain('checkout-api');
    expect(html).toContain('抑制：db-down-inhibit');
    expect(html).toContain('静默：candidate_silence');
    expect(html).toContain('data-changed="true"');
    expect(html).toContain('data-changed="false"');
  });

  it('limits the P1 finding to complete replays and keeps replay totals separate from displayed examples', async () => {
    const coverage = {
      window_start: '2026-12-15T00:00:00Z', window_end: '2026-12-29T00:00:00Z',
      real_alert_total: 200, targets_truncated: false, sources_truncated: false, complete: true,
    };
    const safeSim: SimulatePolicyResponse = {
      valid: true,
      issues: [],
      lookback_days: 14,
      coverage,
      channel_scope: { status: 'enabled', enabled_count: 2, delivery_verified: false },
      total_replayed: 200,
      real_alert_count: 200,
      synthetic_count: 0,
      unknown_count: 0,
      rerouted_count: 4,
      newly_silenced_count: 0,
      newly_inhibited_count: 0,
      p1_affected_count: 0,
      risk_level: 'low',
      risk_warnings: [],
      samples: Array.from({ length: 100 }, (_, i) => ({
        alertname: `Alert${i}`, severity: 'P3', service: 'api', labels: {},
        before_action: 'notify:ops', after_action: i < 4 ? 'notify:team' : 'notify:ops', changed: i < 4,
      })),
    };

    const html = await renderMarkup(<SimulationImpactCard simulation={safeSim} />, 'en');
    expect(html).not.toContain('data-testid="p1-safety-banner"');
    expect(html).toContain(enAlertpolicy.ai.p1SafeHint);
    expect(html).toContain('14-Day Real Alert Replay Impact');
    expect(html).toContain(coverage.window_start);
    expect(html).toContain(coverage.window_end);
    expect(html).toContain('200 / 200 historical alerts replayed');
    expect(html).toContain('200 replayed, 4 changed · Showing 100 examples');
    expect(html).toContain('All (200)');
    expect(html).toContain('Changed (4)');
    expect(html).toContain('2 enabled');
    expect(html).toContain(enAlertpolicy.ai.scope.unverified);

    const partial = await renderMarkup(<SimulationImpactCard simulation={{
      ...safeSim, risk_level: 'medium',
      coverage: { ...coverage, real_alert_total: 201, targets_truncated: true, complete: false },
    }} />);
    expect(partial).toContain('历史回放 200 / 201');
    expect(partial).toContain('更早的 1 条未回放');
    expect(partial).toContain(zhAlertpolicy.ai.risk.incomplete);
    expect(partial).not.toContain(zhAlertpolicy.ai.p1SafeHint);
    expect(partial).not.toContain('bg-ok-soft');

    const limitedSources = await renderMarkup(<SimulationImpactCard simulation={{
      ...safeSim, coverage: { ...coverage, sources_truncated: true, complete: false },
    }} />, 'en');
    expect(limitedSources).toContain(enAlertpolicy.ai.sourcesTruncated);
    expect(limitedSources).not.toContain(enAlertpolicy.ai.p1SafeHint);

    const legacy = await renderMarkup(<SimulationImpactCard simulation={{ ...safeSim, coverage: undefined }} />, 'en');
    expect(legacy).toContain(enAlertpolicy.ai.coverageUnavailable);
    expect(legacy).not.toContain(enAlertpolicy.ai.p1SafeHint);

    const unavailable = await renderMarkup(<SimulationImpactCard simulation={{
      ...safeSim, real_alert_count: 0, total_replayed: 0, rerouted_count: 0, samples: [],
      coverage: { ...coverage, history_available: false, real_alert_total: 0, complete: false },
      channel_scope: { status: 'unknown', delivery_verified: false },
    }} />, 'en');
    expect(unavailable).toContain(enAlertpolicy.channels.status.unknown);
    expect(unavailable).toContain(enAlertpolicy.ai.historyUnavailable);
    expect(unavailable).not.toContain(enAlertpolicy.channels.status.empty);
    expect(unavailable).not.toContain(enAlertpolicy.ai.noHistoricalTargets);
    expect(unavailable).not.toContain('0 / 0 historical alerts');
    expect(unavailable).not.toContain(enAlertpolicy.ai.metrics.p1Affected);
    expect(unavailable).not.toContain(enAlertpolicy.ai.p1SafeHint);

    const syntheticOnly = await renderMarkup(<SimulationImpactCard simulation={{
      ...safeSim, real_alert_count: 0, total_replayed: 1, synthetic_count: 1, rerouted_count: 1, risk_level: 'medium',
      coverage: { ...coverage, history_available: false, real_alert_total: 0, complete: false },
      channel_scope: { status: 'conclusions_only', enabled_count: 2, delivery_verified: false },
      samples: [{ ...safeSim.samples[0], before_action: 'notify:passthrough:ops', before_channel_status: 'unknown', after_channel_status: 'conclusions_only' }],
    }} />, 'en');
    expect(syntheticOnly).toContain(enAlertpolicy.ai.historyUnavailable);
    expect(syntheticOnly).toContain('1 synthetic');
    expect(syntheticOnly).toContain('Alert0');
    expect(syntheticOnly).toContain(enAlertpolicy.ai.target.unknown);
    expect(syntheticOnly).toContain(enAlertpolicy.channels.status.conclusions_only);
    expect(syntheticOnly).not.toContain(enAlertpolicy.ai.p1SafeHint);

    const incomplete = await renderMarkup(<SimulationImpactCard simulation={{
      ...safeSim, coverage: { ...coverage, complete: false }, unknown_count: 1, samples: [{
        alertname: 'A', severity: 'P1', service: 'test', labels: {}, fired_at: '2026-12-25T11:00:00Z',
        ends_at: '2026-12-25T11:03:00Z', unknown: true, before_action: 'notify', after_action: 'unknown', changed: false,
      }],
    }} />, 'en');
    expect(incomplete).not.toContain(enAlertpolicy.ai.p1SafeHint);
    expect(incomplete).toContain(enAlertpolicy.ai.risk.incomplete);
    expect(incomplete).toContain(enAlertpolicy.ai.sample.unknown);
    expect(incomplete).toContain('2026-12-25T11:03:00Z');
  });

  it('distinguishes hypothetical muting, current policy references and target availability in the same replay', async () => {
    const replay: SimulatePolicyResponse = {
      valid: true, issues: [], lookback_days: 7, total_replayed: 1, real_alert_count: 1, synthetic_count: 0,
      rerouted_count: 0, newly_silenced_count: 1, newly_inhibited_count: 0, p1_affected_count: 1,
      risk_level: 'high', risk_warnings: [], unknown_count: 0,
      coverage: {
        window_start: '2026-12-22T00:00:00Z', window_end: '2026-12-29T00:00:00Z', history_available: true,
        real_alert_total: 1, targets_truncated: false, sources_truncated: false, complete: true,
      },
      interval_scope: { mode: 'global_assumption', referenced_policies: [] },
      channel_scope: { status: 'disabled', enabled_count: 0, delivery_verified: false },
      samples: [{
        alertname: 'DatabaseDown', severity: 'critical', service: 'orders', labels: {},
        before_action: 'notify:pager', before_channel_status: 'none', after_action: 'muted:night', changed: true,
      }],
    };
    const assumed = await renderMarkup(<SimulationImpactCard simulation={replay} />);
    expect(assumed).toContain(zhAlertpolicy.ai.scope.global_assumption);
    expect(assumed).toContain(zhAlertpolicy.ai.scope.unreferenced);
    expect(assumed).toContain(zhAlertpolicy.channels.status.disabled);
    expect(assumed).toContain(zhAlertpolicy.ai.target.none);
    expect(assumed).toContain(zhAlertpolicy.ai.scope.unverified);
    expect(assumed).toContain(zhAlertpolicy.ai.columns.assumedTransition);
    expect(assumed).toContain('全局静默假设下，1 条 P1');
    expect(assumed).not.toContain('将影响 1 条 P1');

    const referenced = await renderMarkup(<SimulationImpactCard simulation={{
      ...replay, newly_silenced_count: 0, rerouted_count: 1, risk_level: 'medium',
      interval_scope: { mode: 'referenced', referenced_policies: ['db-oncall', 'us-east'] },
      channel_scope: { status: 'enabled', enabled_count: 2, delivery_verified: false },
      samples: [{
        ...replay.samples[0], before_channel_status: 'enabled', after_action: 'notify:pager,chat', after_channel_status: 'partial',
      }],
    }} />, 'en');
    expect(referenced).toContain(enAlertpolicy.ai.scope.referenced);
    expect(referenced).toContain('db-oncall, us-east');
    expect(referenced).toContain(enAlertpolicy.ai.target.enabled);
    expect(referenced).toContain(enAlertpolicy.ai.target.partial);
    expect(referenced).toContain(enAlertpolicy.ai.scope.unverified);
    expect(referenced).not.toContain(enAlertpolicy.ai.scope.global_assumption);

    const legacy = await renderMarkup(<PolicyAiDrawer open onClose={vi.fn()} kind="interval" onApply={vi.fn()}
      initialResult={{ explanation: 'All channels reachable', simulation: {
        ...replay, interval_scope: undefined, channel_scope: undefined, p1_affected_count: 0, risk_level: 'low',
        samples: [{ ...replay.samples[0], severity: 'info', before_channel_status: undefined }],
      } }} />, 'en');
    expect(legacy).toContain(enAlertpolicy.ai.scope.unknown);
    expect(legacy).not.toContain(enAlertpolicy.ai.scope.unreferenced);
    expect(legacy).not.toContain('All channels reachable');
    expect(legacy).not.toContain(enAlertpolicy.ai.p1SafeHint);
  });

  it('preserves channel references during a failed lookup and distinguishes empty, missing and disabled channels', async () => {
    const failed = await renderMarkup(<ChannelPicker mode="pick" onMode={vi.fn()} value={['pager']} onChange={vi.fn()} channels="error" inheritable />);
    expect(failed).toContain('pager');
    expect(failed).toContain(zhAlertpolicy.channels.status.unknown);
    expect(failed).not.toContain(zhAlertpolicy.channels.empty);
    expect(failed).not.toContain(zhAlertpolicy.channels.notFound);
    const empty = await renderMarkup(<ChannelChips names={['*']} channels={{ items: [], complete: true }} />);
    expect(empty).toContain(zhAlertpolicy.channels.status.empty);
    expect(empty).not.toContain(zhAlertpolicy.channels.none);
    const channels = { items: [{ id: 1, name: 'pager', kind: 'webhook', enabled: false }], complete: true };
    const disabled = await renderMarkup(<ChannelChips names={['*']} channels={channels} />);
    expect(disabled).toContain(zhAlertpolicy.channels.status.disabled);
    const named = await renderMarkup(<ChannelChips names={['pager', 'missing']} channels={channels} />);
    expect(named).toContain(`pager · ${zhAlertpolicy.channels.disabled}`);
    expect(named).toContain(`missing · ${zhAlertpolicy.channels.notFound}`);
    const truncated = await renderMarkup(<ChannelChips names={['*', 'later']} channels={{ ...channels, complete: false }} />);
    expect(truncated).toContain(zhAlertpolicy.channels.incomplete);
    expect(truncated).toContain(`later · ${zhAlertpolicy.ai.sample.unknown}`);
    expect(truncated).not.toContain(zhAlertpolicy.channels.notFound);
    expect(truncated).not.toContain(zhAlertpolicy.channels.status.disabled);
  });

  it('renders PolicyAiDrawer with SRE presets, lookback selector, candidate preview, and apply-to-form CTA', async () => {
    const candidate = {
      name: 'night-p3-digest',
      parent: 'default',
      matchers: [{ label: 'severity', op: '=', value: 'info' }],
      channels: ['ops-digest'],
    };
    const html = await renderMarkup(
      <PolicyAiDrawer
        open
        onClose={vi.fn()}
        kind="policy"
        canDraft
        canApply
        onApply={vi.fn()}
        initialResult={{
          explanation: '将夜间 P3 告警路由到汇总渠道，不影响 P1。',
          candidate,
          simulation: {
            valid: true,
            issues: [],
            lookback_days: 7,
            total_replayed: 10,
            real_alert_count: 10,
            synthetic_count: 0,
            rerouted_count: 3,
            newly_silenced_count: 0,
            newly_inhibited_count: 0,
            p1_affected_count: 0,
            risk_level: 'low',
            risk_warnings: [],
            samples: [],
          },
        }}
      />,
      'zh-CN',
    );

    expect(html).toContain(zhAlertpolicy.ai.title);
    expect(html).toContain(zhAlertpolicy.ai.presets.nightP3Digest.label);
    expect(html).toContain('7 天');
    expect(html).toContain('14 天');
    expect(html).toContain('30 天');
    expect(html).toContain('night-p3-digest');
    expect(html).toContain(zhAlertpolicy.ai.applyToForm);
    expect(html).toContain(zhAlertpolicy.ai.safetyNote);
    expect(html).toContain(zhAlertpolicy.ai.coverageUnavailable);
    expect(html).not.toContain('不影响 P1。');
  });

  it('normalizes structured candidates cleanly for Policy, Inhibit, Interval, and Silence form handoff', async () => {
    const pol = normalizePolicyCandidate({
      name: 'night-p3',
      matchers: [{ label: 'severity', op: '=', value: 'info' }],
      channels: ['ops-digest'],
      repeat_interval: '6h',
      mute_time_intervals: ['night-window'],
    });
    expect(pol).toEqual({
      name: 'night-p3',
      parent: 'default',
      matchers: [{ label: 'severity', op: '=', value: 'info' }],
      channels: ['ops-digest'],
      repeat_interval: '6h',
      mute_time_intervals: ['night-window'],
    });

    const inh = normalizeInhibitCandidate({
      name: 'db-down-inhibit',
      source: [{ label: 'alertname', op: '=', value: 'DatabaseDown' }],
      target: [{ label: 'alertname', op: '=~', value: '.*500.*' }],
      equal: ['cluster', 'namespace'],
    });
    expect(inh).toEqual({
      name: 'db-down-inhibit',
      source: [{ label: 'alertname', op: '=', value: 'DatabaseDown' }],
      target: [{ label: 'alertname', op: '=~', value: '.*500.*' }],
      equal: ['cluster', 'namespace'],
      enabled: true,
    });

    const iv = normalizeIntervalCandidate({
      name: 'sunday-maint',
      location: 'Asia/Shanghai',
      times: [{ weekdays: ['sunday'], times: [{ start_time: '02:00', end_time: '04:00' }] }],
    });
    expect(iv.name).toBe('sunday-maint');
    expect(iv.location).toBe('Asia/Shanghai');
    expect(iv.times).toHaveLength(1);

    const sil = normalizeSilenceCandidate({
      comment: 'Maintenance window for staging',
      duration: '2h',
      matchers: [
        { label: 'env', op: '=', value: 'staging' },
        { label: 'severity', op: '!=', value: 'critical' },
      ],
    });
    expect(sil).toEqual({
      comment: 'Maintenance window for staging',
      duration: '2h',
      matchers: [
        { name: 'env', value: 'staging', is_equal: true, is_regex: false },
        { name: 'severity', value: 'critical', is_equal: false, is_regex: false },
      ],
    });

    // Verify SilenceDialog accepts AI draft for human review without auto-submitting
    const dialogHtml = await renderMarkup(
      <SilenceDialog open onOpenChange={vi.fn()} draft={sil} />,
      'en',
    );
    expect(dialogHtml).toContain('Maintenance window for staging');
    expect(dialogHtml).toContain('staging');
    expect(dialogHtml).toContain('critical');
  });

  it('submits the replayed silence window even when one bound is derived from a duration', async () => {
    const starts_at = '2099-12-20T10:15:38.123456+08:00';
    const ends_at = '2099-12-20T12:15:38.123456+08:00';
    for (const timing of [{ starts_at, ends_at }, { starts_at, duration: '2h' }, { ends_at, duration: '2h' }, { starts_at, ends_at, duration: '2h' }, { ends_at }]) {
      const draft = normalizeSilenceCandidate({ ...timing, comment: 'maintenance', matchers: [{ name: 'env', value: 'test' }] });
      createSilence.mockClear();
      await renderMarkup(<SilenceDialog open onOpenChange={vi.fn()} draft={draft} />, 'en');
      expect(createSilence).not.toHaveBeenCalled();
      submitSilence();
      expect(createSilence).toHaveBeenCalledOnce();
      const body = createSilence.mock.calls[0][0];
      expect(body.starts_at).toBe(timing.starts_at ?? (timing.duration ? '2099-12-20T02:15:38.123456Z' : undefined));
      expect(body.ends_at).toBe(timing.ends_at ?? '2099-12-20T04:15:38.123456Z');
    }
    const expired = normalizeSilenceCandidate({ ends_at: '2020-01-01T12:00:00Z', duration: '2h', comment: 'expired', matchers: [{ name: 'env', value: 'test' }] });
    createSilence.mockClear();
    await renderMarkup(<SilenceDialog open onOpenChange={vi.fn()} draft={expired} />, 'en');
    submitSilence();
    expect(createSilence).not.toHaveBeenCalled();
  });

  it('keeps exact label values and negative Alertmanager matchers in the create request', async () => {
    const draft = normalizeSilenceCandidate({
      comment: 'maintenance', duration: '1h30m',
      matchers: [
        { name: 'env', value: 'test' },
        { name: 'severity', value: ' critical ', isEqual: false, isRegex: false },
        { name: ' ', label: 'node', value: 'web-01', is_equal: false },
        { label: 'zone', op: '!=', value: 'west' },
      ],
    });
    createSilence.mockClear();
    await renderMarkup(<SilenceDialog open onOpenChange={vi.fn()} draft={draft} />, 'en');
    const submittedAt = Date.now() + 60_000;
    const clock = vi.spyOn(Date, 'now').mockReturnValue(submittedAt);
    try {
      submitSilence();
    } finally {
      clock.mockRestore();
    }
    expect(createSilence).toHaveBeenCalledOnce();
    const body = createSilence.mock.calls[0][0];
    expect(body.starts_at).toBeUndefined();
    expect(Date.parse(body.ends_at)).toBe(submittedAt + 90 * 60_000);
    expect(body.matchers).toEqual([
      { name: 'env', value: 'test', is_equal: true, is_regex: false },
      { name: 'severity', value: ' critical ', is_equal: false, is_regex: false },
      { name: 'node', value: 'web-01', is_equal: false, is_regex: false },
      { name: 'zone', value: 'west', is_equal: false, is_regex: false },
    ]);
  });

  it('keeps resultKind consistent on re-simulate and blocks onApply when resultKind mismatches target form kind', async () => {
    expect(resolveSimulateKind('auto', 'silence')).toBe('silence');
    expect(resolveSimulateKind('policy', 'silence')).toBe('silence');

    const validSim: SimulatePolicyResponse = {
      valid: true,
      issues: [],
      lookback_days: 7,
      total_replayed: 5,
      real_alert_count: 5,
      synthetic_count: 0,
      rerouted_count: 0,
      newly_silenced_count: 2,
      newly_inhibited_count: 0,
      p1_affected_count: 0,
      risk_level: 'low',
      risk_warnings: [],
      samples: [],
    };
    const silenceCandidate = { comment: 'maint', duration: '2h', matchers: [{ label: 'env', op: '=', value: 'staging' }] };

    expect(
      isPolicyCandidateApplicable({
        kind: 'policy',
        resultKind: 'silence',
        candidate: silenceCandidate,
        canApply: true,
        simulation: validSim,
      }),
    ).toBe(false);
    expect(
      isPolicyCandidateApplicable({
        kind: 'policy',
        resultKind: 'policy',
        candidate: { name: 'night-p3' },
        canApply: true,
        simulation: validSim,
      }),
    ).toBe(true);
    expect(
      isPolicyCandidateApplicable({
        kind: 'auto',
        resultKind: 'silence',
        candidate: silenceCandidate,
        canApply: true,
        simulation: validSim,
      }),
    ).toBe(true);

    const replay = { kind: 'silence', resultKind: 'silence', candidate: silenceCandidate, canApply: true, lookbackDays: 14 } as const;
    expect(isPolicyCandidateApplicable({ ...replay, simulation: null })).toBe(false);
    expect(isPolicyCandidateApplicable({ ...replay, candidate: null, simulation: validSim })).toBe(false);
    expect(isPolicyCandidateApplicable({ ...replay, simulation: validSim })).toBe(false);
    expect(isPolicyCandidateApplicable({ ...replay, simulation: { ...validSim, lookback_days: 14 } })).toBe(true);

    const mismatchHtml = await renderMarkup(
      <PolicyAiDrawer
        open
        onClose={vi.fn()}
        kind="policy"
        canDraft
        canApply
        onApply={vi.fn()}
        initialResult={{
          kind: 'silence',
          explanation: '生成了一条静默规则',
          candidate: silenceCandidate,
          simulation: validSim,
        }}
      />,
      'zh-CN',
    );
    expect(mismatchHtml).toContain('data-testid="kind-mismatch-warning"');
    expect(mismatchHtml).toMatch(/<button[^>]*disabled=""[^>]*>.*?填入表单确认保存<\/span><\/button>/);

    const autoHtml = await renderMarkup(
      <PolicyAiDrawer
        open
        onClose={vi.fn()}
        kind="auto"
        canDraft
        canApply
        onApply={vi.fn()}
        initialResult={{
          kind: 'silence',
          explanation: '自动识别为静默规则',
          candidate: silenceCandidate,
          simulation: validSim,
        }}
      />,
      'zh-CN',
    );
    expect(autoHtml).not.toContain('data-testid="kind-mismatch-warning"');
    expect(autoHtml).not.toMatch(/<button[^>]*disabled=""[^>]*>.*?填入表单确认保存<\/span><\/button>/);
  });
});
