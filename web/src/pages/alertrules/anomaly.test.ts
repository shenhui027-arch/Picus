import { createInstance } from 'i18next';
import type { Rule } from './api';
import { describe, expect, it, vi } from 'vitest';
import { readFileSync } from 'node:fs';
import { dirname, join } from 'node:path';
import { fileURLToPath } from 'node:url';

vi.mock('../../i18n', () => ({
  default: {
    language: 'zh-CN',
    exists: (key: string, opts?: { ns?: string }) => opts?.ns === 'errors' && key === 'alertrules.anomaly_invalid',
    t: (key: string, opts?: Record<string, unknown>) => `${opts?.ns ? `${String(opts.ns)}:` : ''}${key}:${String(opts?.detail ?? '')}`,
  },
}));

const { apiError, errorText } = await import('../../lib/api');
const {
  anomalyCatalogHref,
  buildAnomalyToggleValue,
  isAnomaly,
  localizeAnomalyRule,
  matchesRuleSearch,
  ruleMetricsHref,
} = await import('./api');
const { formatPercent } = await import('../../lib/format');

function sampleAnomalyRule(overrides: Partial<Rule> = {}): Rule {
  return {
    key: 'anomaly:svc_latency',
    source: 'anomaly',
    catalog_source: 'builtin',
    catalog_layers: ['builtin'],
    version: 0,
    name: 'AnomalySvcLatency',
    expr: 'picus_anomaly:svc_latency:value > picus_anomaly:svc_latency:upper',
    for: '2m',
    severity: 'warning',
    incident_severity: 'P3',
    labels: { picus_rule_pack: 'anomaly', picus_anomaly: 'svc_latency' },
    annotations: {},
    group: 'picus-anomaly',
    file: 'picus-custom.yml',
    enabled: true,
    state: 'inactive',
    firing_count: 0,
    pending_count: 0,
    health: 'ok',
    last_error: '',
    last_evaluation: null,
    incidents: [],
    updated_at: null,
    updated_by: null,
    anomaly: {
      rule: 'svc_latency',
      category: 'latency',
      form: 'service',
      title: '服务延迟偏高',
      signal: 'histogram_quantile(0.99, rate(http_duration_bucket[5m]))',
      by: ['service'],
      unit: 'seconds',
      baseline_window: '1d',
      quantile: 0.95,
      exclude_recent: '30m',
      min_coverage: 0.5,
      weekly: true,
      weekly_window: '1h',
      ratio: 1.5,
      absolute_min: 0.2,
      volume_min: 0.1,
      new_normal_after: '6h',
      records: {
        value: 'picus_anomaly:svc_latency:value',
        upper: 'picus_anomaly:svc_latency:upper',
      },
    },
    ...overrides,
  };
}

describe('anomaly alert rules helpers', () => {
  it('identifies anomaly rules and builds {name, enabled} catalog toggle payloads', () => {
    const rule = sampleAnomalyRule();
    expect(isAnomaly(rule)).toBe(true);
    expect(isAnomaly({ source: 'custom', anomaly: null })).toBe(false);

    expect(buildAnomalyToggleValue('svc_latency', false)).toEqual({ name: 'svc_latency', enabled: false });
    expect(buildAnomalyToggleValue('svc_latency', true, { detect: { ratio: 2 } })).toEqual({
      detect: { ratio: 2 },
      name: 'svc_latency',
      enabled: true,
    });
  });

  it('builds overlay metrics URL from records.value + records.upper and falls back for non-anomaly rules', () => {
    const anomalyRule = sampleAnomalyRule();
    const href = ruleMetricsHref(anomalyRule);
    const url = new URL(href, 'http://localhost');
    expect(url.pathname).toBe('/explore');
    expect(url.searchParams.get('tab')).toBe('metrics');
    expect(url.searchParams.get('query')).toBe('picus_anomaly:svc_latency:value');
    expect(url.searchParams.get('upper')).toBe('picus_anomaly:svc_latency:upper');
    expect(url.searchParams.get('unit')).toBe('seconds');
    expect(url.searchParams.get('title')).toBe('服务延迟偏高');

    const fallback = ruleMetricsHref(sampleAnomalyRule({
      anomaly: { ...anomalyRule.anomaly!, records: { value: 'only_val' } },
    }));
    expect(fallback).toBe(`/explore?tab=metrics&query=${encodeURIComponent(anomalyRule.expr)}`);

    expect(ruleMetricsHref({ source: 'custom', name: 'HighCPU', expr: 'cpu > 90', anomaly: null })).toBe(
      '/explore?tab=metrics&query=cpu%20%3E%2090',
    );
  });

  it('builds catalog link and searches across name, expr, anomaly.title, and anomaly.rule', () => {
    expect(anomalyCatalogHref('svc_latency')).toBe('/settings/catalog?dir=anomaly-rules&key=svc_latency');
    const rule = sampleAnomalyRule();
    expect(matchesRuleSearch(rule, '服务延迟')).toBe(true);
    expect(matchesRuleSearch(rule, 'svc_latency')).toBe(true);
    expect(matchesRuleSearch(rule, 'anomalysvclatency')).toBe(true);
    expect(matchesRuleSearch(rule, 'nonexistent')).toBe(false);
  });

  it('localizes built-in anomaly previews without changing rules, templates, or site annotations', async () => {
    const { default: en } = await import('../../locales/en/alertrules.json');
    const { default: tw } = await import('../../locales/zh-TW/alertrules.json');
    const i18n = createInstance();
    await i18n.init({
      lng: 'en', fallbackLng: false, interpolation: { escapeValue: false },
      resources: { en: { alertrules: en }, 'zh-TW': { alertrules: tw } },
    });
    const t = i18n.getFixedT('en', 'alertrules');
    const rule = sampleAnomalyRule({ annotations: { summary: 'original summary', description: 'original description' } });
    rule.anomaly!.rule = 'service_entry_latency_p99';
    const original = structuredClone(rule);
    const display = localizeAnomalyRule(rule, t);
    expect(matchesRuleSearch(display, 'entry P99')).toBe(true);
    expect(display.annotations.summary).toBe('Service entry P99 latency for {{ $labels.service }} exceeds the baseline');
    expect(display.annotations.description).toContain('{{ $value | printf "%.3g" }}');
    expect(display.annotations.description).toContain('q0.95 × 1.5');
    expect(display.annotations.description).toContain('last week');
    expect(rule).toEqual(original);

    const growth = sampleAnomalyRule({
      annotations: rule.annotations,
      anomaly: {
        ...rule.anomaly!, rule: 'process_resident_memory_growth', category: 'growth', by: ['instance'],
        growth: { window: '6h', start_window: '15m', day_window: '1h', min_rise_ratio: 0.2, max_gap: '1d12h' },
      },
    });
    const preview = localizeAnomalyRule(growth, i18n.getFixedT('zh-TW', 'alertrules'));
    expect(preview.annotations.summary).toBe('{{ $labels.instance }} 程序常駐記憶體持續增長');
    expect(preview.annotations.description).toContain('{{ if ne $value $value }}');
    expect(preview.annotations.description).toContain('1d12h');

    const untouched: Rule[] = [
      sampleAnomalyRule(),
      { ...rule, source: 'custom' },
      { ...rule, catalog_layers: ['builtin', 'file'] },
      { ...rule, catalog_layers: ['builtin', 'ui'] },
    ];
    for (const item of untouched) expect(localizeAnomalyRule(item, t)).toBe(item);
  });

  it('translates alertrules.anomaly_invalid and keeps anomaly locale keys synchronized across zh-CN, en, zh-TW', async () => {
    const err = apiError(400, {
      error: '异常检测规则无法生成：bad expr',
      code: 'alertrules.anomaly_invalid',
      params: { detail: 'bad expr' },
    });
    expect(err.message).toBe('errors:alertrules.anomaly_invalid:bad expr');
    expect(errorText('alertrules.anomaly_invalid', { detail: 'bad expr' }, 'fallback')).toBe(
      'errors:alertrules.anomaly_invalid:bad expr',
    );

    const localesDir = join(dirname(fileURLToPath(import.meta.url)), '..', '..', 'locales');
    for (const lang of ['zh-CN', 'en', 'zh-TW']) {
      const errorsJson = JSON.parse(readFileSync(join(localesDir, lang, 'errors.json'), 'utf8')) as {
        alertrules: Record<string, string>;
      };
      expect(errorsJson.alertrules.anomaly_invalid).toContain('{{detail}}');

      const alertrulesJson = JSON.parse(readFileSync(join(localesDir, lang, 'alertrules.json'), 'utf8')) as {
        source: Record<string, string>;
        anomaly: Record<string, unknown>;
      };
      expect(alertrulesJson.source.anomaly).toBeTruthy();
      expect(alertrulesJson.anomaly.editInCatalog).toBeTruthy();
      expect(alertrulesJson.anomaly.toggleHint).toBeTruthy();
      const i18n = createInstance();
      await i18n.init({ lng: lang, resources: { [lang]: { alertrules: alertrulesJson } } });
      expect(i18n.t('alertrules:anomaly.field.coverageValue', { percent: formatPercent(0.5) })).toMatch(/50\.00%(?!%)/);
      expect(i18n.t('alertrules:anomaly.field.riseValue', { percent: formatPercent(0.755), min: '1' })).toMatch(/75\.50%(?!%)/);

      const telemetryJson = JSON.parse(readFileSync(join(localesDir, lang, 'telemetry.json'), 'utf8')) as {
        metrics: Record<string, string>;
      };
      expect(telemetryJson.metrics.anomalyCompare).toBeTruthy();
      expect(telemetryJson.metrics.anomalyCurrent).toBeTruthy();
      expect(telemetryJson.metrics.anomalyUpper).toBeTruthy();
    }
  });
});
