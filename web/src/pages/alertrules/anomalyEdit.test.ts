import { describe, expect, it } from 'vitest';
import type { CatalogEntry } from '../../lib/catalog';
import type { AnomalyInfo } from './api';
import {
  normalizeRuleDoc,
  buildAnomalyProfilePatch,
  buildAnomalyRulePatch,
  bytesToDisplay,
  displayToBytes,
  displayToSeconds,
  fractionToPercent,
  GIB,
  initialProfileForm,
  initialRuleForm,
  MIB,
  parsePromDurationMs,
  percentToFraction,
  secondsToDisplay,
  validateProfileForm,
  validateRuleForm,
  type AnomalyProfileDoc,
  type AnomalyRuleDoc,
} from './anomalyEdit';

function latencyProfile(overrides: Partial<AnomalyProfileDoc> = {}): CatalogEntry<AnomalyProfileDoc> {
  const effective: AnomalyProfileDoc = {
    category: 'latency',
    onset_kind: 'latency',
    severity: 'warning',
    baseline: { window: '1d', quantile: 0.95, exclude_recent: '30m', min_coverage: 0.5 },
    seasonal: { weekly: true, window: '1h' },
    detect: { for: '2m', ratio: 1.5, absolute_min: 0.2, new_normal_after: '6h' },
    onset: { threshold: 3.5, backtrack: '15m', min_baseline: '5m', min_requests: 30 },
    ...overrides,
  };
  return {
    key: 'latency',
    source: 'builtin',
    layers: { builtin: { file: 'builtin/profiles.yaml', yaml: '' }, file: [], ui: null },
    effective,
    effective_yaml: '',
    ui_value: null,
    below_value: effective,
    version: 1,
    apply_mode: 'hot',
  };
}

function growthProfile(): CatalogEntry<AnomalyProfileDoc> {
  const effective: AnomalyProfileDoc = {
    category: 'growth',
    onset_kind: 'saturation',
    severity: 'warning',
    baseline: { window: '1d', quantile: 0.5, exclude_recent: '6h', min_coverage: 0.5 },
    seasonal: { weekly: false, window: '0s' },
    detect: { for: '15m', ratio: 1.2, new_normal_after: '0s' },
    growth: { window: '6h', start_window: '15m', min_rise_ratio: 0.2, day_window: '1h' },
    onset: { threshold: 3.5, backtrack: '15m', min_baseline: '5m', min_requests: 30 },
  };
  return {
    key: 'growth',
    source: 'builtin',
    layers: { builtin: { file: 'builtin/profiles.yaml', yaml: '' }, file: [], ui: null },
    effective,
    effective_yaml: '',
    ui_value: null,
    below_value: effective,
    version: 1,
    apply_mode: 'hot',
  };
}

function sampleRuleEntry(
  below: AnomalyRuleDoc,
  uiValue: Partial<AnomalyRuleDoc> | null = null,
): CatalogEntry<AnomalyRuleDoc> {
  const effective: AnomalyRuleDoc = {
    ...below,
    ...(uiValue ?? {}),
    detect: uiValue?.detect ? { ...(below.detect ?? {}), ...uiValue.detect } : below.detect,
    growth: uiValue?.growth ? { ...(below.growth ?? {}), ...uiValue.growth } : below.growth,
  };
  return {
    key: below.name,
    source: uiValue ? 'ui' : 'builtin',
    layers: {
      builtin: { file: 'builtin/rules.yaml', yaml: '' },
      file: [],
      ui: uiValue ? { file: `${below.name}.yaml`, yaml: '' } : null,
    },
    effective,
    effective_yaml: '',
    ui_value: uiValue,
    below_value: below,
    version: 2,
    apply_mode: 'hot',
  };
}

const latencyAnomaly: AnomalyInfo = {
  rule: 'service_entry_latency_p99',
  category: 'latency',
  form: 'service',
  title: '服务入口 P99 延迟',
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
  records: {},
};

const growthAnomaly: AnomalyInfo = {
  rule: 'container_memory_growth',
  category: 'growth',
  form: 'container',
  title: '容器工作集内存',
  signal: 'sum by (namespace, pod, container) (container_memory_working_set_bytes)',
  by: ['namespace', 'pod', 'container'],
  unit: 'bytes',
  baseline_window: '1d',
  quantile: 0.5,
  exclude_recent: '6h',
  min_coverage: 0.5,
  weekly: false,
  ratio: 1.2,
  absolute_min: 256 * MIB,
  volume_min: null,
  growth: { window: '6h', start_window: '15m', min_rise_ratio: 0.2, day_window: '1h' },
  records: {},
};

describe('anomalyEdit unit conversions and duration parsing', () => {
  it('converts bytes (MiB / GiB), seconds (ms / s), and percentages cleanly without float noise', () => {
    expect(bytesToDisplay(256 * MIB)).toEqual({ value: 256, unit: 'MiB' });
    expect(bytesToDisplay(2 * GIB)).toEqual({ value: 2, unit: 'GiB' });
    expect(displayToBytes(512, 'MiB')).toBe(512 * MIB);
    expect(displayToBytes(1.5, 'GiB')).toBe(1.5 * GIB);

    expect(secondsToDisplay(0.2)).toEqual({ value: 200, unit: 'ms' });
    expect(secondsToDisplay(1.5)).toEqual({ value: 1.5, unit: 's' });
    expect(displayToSeconds(200, 'ms')).toBe(0.2);
    expect(displayToSeconds(2.5, 's')).toBe(2.5);

    expect(fractionToPercent(0.14)).toBe(14);
    expect(fractionToPercent(0.755)).toBe(75.5);
    expect(percentToFraction(20)).toBe(0.2);
    expect(percentToFraction(14)).toBe(0.14);

    expect(parsePromDurationMs('15m')).toBe(15 * 60_000);
    expect(parsePromDurationMs('1h30m')).toBe(90 * 60_000);
    expect(parsePromDurationMs('1d')).toBe(24 * 60 * 60_000);
    expect(parsePromDurationMs('')).toBeNull();
    expect(parsePromDurationMs('5x')).toBeNull();
  });
});

describe('buildAnomalyRulePatch', () => {
  const belowLatency: AnomalyRuleDoc = {
    name: 'service_entry_latency_p99',
    category: 'latency',
    signal: { expr: latencyAnomaly.signal, by: ['service'], unit: 'seconds' },
    volume: { expr: 'sum by (service) (rate(calls_total[5m]))', min: 0.1 },
  };

  it('keeps existing enabled/mode UI keys and writes only minimal nested overrides', () => {
    const profile = latencyProfile().effective!;
    const entry = sampleRuleEntry(belowLatency, { name: belowLatency.name, enabled: false, mode: 'shadow' });
    const form = initialRuleForm(entry, profile, latencyAnomaly, '2m', 'warning');

    form.ratio = '2.5';
    form.absoluteMin = '500';
    form.absoluteMinUnit = 'ms';

    expect(buildAnomalyRulePatch({ entry, profile, form, isGrowth: false })).toEqual({
      name: belowLatency.name,
      enabled: false,
      mode: 'shadow',
      detect: { ratio: 2.5, absolute_min: 0.5 },
    });
  });

  it('returns null (restore) when all overrides revert to below_value and no other ui_value keys exist', () => {
    const profile = latencyProfile().effective!;
    const entry = sampleRuleEntry(belowLatency, { name: belowLatency.name, detect: { ratio: 2.5 } });
    const form = initialRuleForm(entry, profile, latencyAnomaly, '2m', 'warning');

    form.ratio = '1.5';
    expect(buildAnomalyRulePatch({ entry, profile, form, isGrowth: false })).toBeNull();
  });

  it('preserves enabled/mode when detect overrides are reverted back to below_value', () => {
    const profile = latencyProfile().effective!;
    const entry = sampleRuleEntry(belowLatency, { name: belowLatency.name, enabled: false, detect: { ratio: 2.5 } });
    const form = initialRuleForm(entry, profile, latencyAnomaly, '2m', 'warning');

    form.ratio = '1.5';
    expect(buildAnomalyRulePatch({ entry, profile, form, isGrowth: false })).toEqual({
      name: belowLatency.name,
      enabled: false,
    });
  });

  it('emits an override when resetting a server-file rule override back to the category default', () => {
    const profile = latencyProfile().effective!;
    const fileRule: AnomalyRuleDoc = { ...belowLatency, detect: { for: '5m' } };
    const entry = sampleRuleEntry(fileRule, null);
    const form = initialRuleForm(entry, profile, { ...latencyAnomaly }, '5m', 'warning');

    form.for = '2m';
    expect(buildAnomalyRulePatch({ entry, profile, form, isGrowth: false })).toEqual({
      name: fileRule.name,
      detect: { for: '2m' },
    });
  });

  it('never emits weekly or detect.new_normal_after on growth rules and converts bytes & percent', () => {
    const profile = growthProfile().effective!;
    const belowGrowth: AnomalyRuleDoc = {
      name: 'container_memory_growth',
      category: 'growth',
      signal: { expr: growthAnomaly.signal, by: ['namespace', 'pod', 'container'], unit: 'bytes' },
      detect: { absolute_min: 256 * MIB },
    };
    const entry = sampleRuleEntry(belowGrowth, { name: belowGrowth.name, mode: 'shadow' });
    const form = initialRuleForm(entry, profile, growthAnomaly, '15m', 'warning');

    form.absoluteMin = '1';
    form.absoluteMinUnit = 'GiB';
    form.growthMinRisePercent = '35';
    // Even if someone toggled these in state, growth must never emit them.
    form.weekly = true;
    form.newNormalAfter = '6h';

    const patch = buildAnomalyRulePatch({ entry, profile, form, isGrowth: true });
    expect(patch).toEqual({
      name: belowGrowth.name,
      mode: 'shadow',
      detect: { absolute_min: GIB },
      growth: { min_rise_ratio: 0.35 },
    });
    expect(patch).not.toHaveProperty('weekly');
    expect(patch?.detect?.new_normal_after).toBeUndefined();
  });

  it('omits unchanged signal/volume and emits minimal diffs for advanced edits', () => {
    const profile = latencyProfile().effective!;
    const entry = sampleRuleEntry(belowLatency, null);
    const form = initialRuleForm(entry, profile, latencyAnomaly, '2m', 'warning');

    form.volumeMin = '0.5';
    expect(buildAnomalyRulePatch({ entry, profile, form, isGrowth: false })).toEqual({
      name: belowLatency.name,
      volume: { min: 0.5 },
    });

    form.signalBy = ['service', 'env'];
    expect(buildAnomalyRulePatch({ entry, profile, form, isGrowth: false })).toEqual({
      name: belowLatency.name,
      signal: { expr: belowLatency.signal!.expr, by: ['service', 'env'], unit: 'seconds' },
      volume: { min: 0.5 },
    });
  });
});

describe('buildAnomalyProfilePatch', () => {
  it('writes minimal nested patch with key category and preserves untouched ui keys', () => {
    const entry = latencyProfile();
    entry.ui_value = { category: 'latency', onset: { threshold: 4, backtrack: '15m', min_baseline: '5m', min_requests: 30 } };
    const form = initialProfileForm(entry, latencyAnomaly);

    form.baselineMinCoveragePercent = '70';
    form.ratio = '2';

    expect(buildAnomalyProfilePatch({ entry, form, isGrowth: false })).toEqual({
      category: 'latency',
      onset: { threshold: 4, backtrack: '15m', min_baseline: '5m', min_requests: 30 },
      baseline: { min_coverage: 0.7 },
      detect: { ratio: 2 },
    });
  });

  it('returns null when nothing differs from below_value and allows clearing optional absolute_min', () => {
    const entry = latencyProfile();
    const form = initialProfileForm(entry, latencyAnomaly);
    expect(buildAnomalyProfilePatch({ entry, form, isGrowth: false })).toBeNull();

    form.absoluteMin = '';
    expect(buildAnomalyProfilePatch({ entry, form, isGrowth: false })).toEqual({
      category: 'latency',
      detect: { absolute_min: null },
    });
  });

  it('never emits seasonal or detect.new_normal_after on growth profile', () => {
    const entry = growthProfile();
    const form = initialProfileForm(entry, growthAnomaly);
    form.seasonalWeekly = true;
    form.newNormalAfter = '6h';
    form.growthMinRisePercent = '25';

    const patch = buildAnomalyProfilePatch({ entry, form, isGrowth: true });
    expect(patch).toEqual({
      category: 'growth',
      growth: { min_rise_ratio: 0.25 },
    });
    expect(patch).not.toHaveProperty('seasonal');
    expect(patch?.detect?.new_normal_after).toBeUndefined();
  });
});

describe('client-side validation mirrors server constraints', () => {
  it('checks for multiple of 1m, ratio > 1, exclude_recent >= for, growth start_window, and signal.by', () => {
    const prof = latencyProfile();
    const profForm = initialProfileForm(prof, latencyAnomaly);
    profForm.for = '90s';
    profForm.ratio = '1';
    profForm.baselineExcludeRecent = '1m';
    profForm.baselineMinCoveragePercent = '105';
    const profErrs = validateProfileForm(profForm, false);
    expect(profErrs['detect.for']?.key).toBe('forRange');
    expect(profErrs['detect.ratio']?.key).toBe('ratioMin');
    expect(profErrs['baseline.exclude_recent']?.key).toBe('excludeRecentRange');
    expect(profErrs['baseline.min_coverage']?.key).toBe('coverageRange');

    const gProf = growthProfile();
    const gEntry = sampleRuleEntry({
      name: 'container_memory_growth',
      category: 'growth',
      signal: { expr: growthAnomaly.signal, by: ['pod'], unit: 'bytes' },
      detect: { absolute_min: 256 * MIB },
    });
    const rForm = initialRuleForm(gEntry, gProf.effective, growthAnomaly, '15m', 'warning');
    rForm.growthStartWindow = '2h';
    rForm.signalBy = ['picus_internal'];
    const rErrs = validateRuleForm(rForm, gProf.effective, true, false);
    expect(rErrs['growth.start_window']?.key).toBe('growthStartRange');
    expect(rErrs['signal.by']?.key).toBe('signalByInvalid');
  });
});

describe('normalizeRuleDoc', () => {
  it('drops zero detect and growth fields the catalog serializes for unset overrides', () => {
    const doc = normalizeRuleDoc({ name: 'r', detect: { for: '0s', ratio: 0, absolute_min: 1, new_normal_after: '0s' }, growth: { window: '0s', min_rise_ratio: 0 } });
    expect(doc?.detect).toEqual({ absolute_min: 1 });
    expect(doc?.growth).toBeUndefined();
  });
});
