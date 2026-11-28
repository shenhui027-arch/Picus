import { patchOver, type CatalogEntry } from '../../lib/catalog';
import type { AnomalyInfo } from './api';

export interface AnomalyBaselineDoc {
  window?: string;
  quantile?: number;
  exclude_recent?: string;
  min_coverage?: number;
}

export interface AnomalySeasonalDoc {
  weekly?: boolean;
  window?: string;
}

export interface AnomalyDetectDoc {
  for?: string;
  ratio?: number;
  absolute_min?: number | null;
  new_normal_after?: string;
}

export interface AnomalyGrowthDoc {
  window?: string;
  start_window?: string;
  min_rise_ratio?: number;
  day_window?: string;
}

export interface AnomalySignalDoc {
  expr: string;
  by: string[];
  unit: string;
}

export interface AnomalyVolumeDoc {
  expr?: string;
  min?: number;
}

export interface AnomalyProfileDoc extends Record<string, unknown> {
  category: string;
  onset_kind?: string;
  severity?: string;
  baseline?: AnomalyBaselineDoc;
  seasonal?: AnomalySeasonalDoc;
  detect?: AnomalyDetectDoc;
  onset?: Record<string, unknown>;
  growth?: AnomalyGrowthDoc;
  exclude_metrics?: string[];
}

export interface AnomalyRuleDoc extends Record<string, unknown> {
  name: string;
  category?: string;
  form?: string;
  family?: string;
  title?: string;
  source?: { kind: string; name?: string };
  signal?: AnomalySignalDoc;
  volume?: AnomalyVolumeDoc;
  enabled?: boolean;
  mode?: string;
  severity?: string;
  detect?: AnomalyDetectDoc;
  weekly?: boolean;
  growth?: AnomalyGrowthDoc;
  summary?: string;
  description?: string;
}

export type ByteUnit = 'MiB' | 'GiB';
export type SecondUnit = 'ms' | 's';
export type AbsoluteMinSuffix = ByteUnit | SecondUnit | '';

export interface RuleEditForm {
  for: string;
  ratio: string;
  absoluteMin: string;
  absoluteMinUnit: AbsoluteMinSuffix;
  newNormalAfter: string;
  weekly: boolean;
  severity: string;
  growthWindow: string;
  growthStartWindow: string;
  growthMinRisePercent: string;
  growthDayWindow: string;
  signalExpr: string;
  signalBy: string[];
  volumeExpr: string;
  volumeMin: string;
}

export interface ProfileEditForm {
  baselineWindow: string;
  baselineQuantile: string;
  baselineExcludeRecent: string;
  baselineMinCoveragePercent: string;
  seasonalWeekly: boolean;
  seasonalWindow: string;
  for: string;
  ratio: string;
  absoluteMin: string;
  absoluteMinUnit: AbsoluteMinSuffix;
  newNormalAfter: string;
  severity: string;
  growthWindow: string;
  growthStartWindow: string;
  growthMinRisePercent: string;
  growthDayWindow: string;
}

export interface FieldErrorSpec {
  key: string;
  params?: Record<string, string | number>;
}

const MINUTE_MS = 60_000;
const HOUR_MS = 60 * MINUTE_MS;
const DAY_MS = 24 * HOUR_MS;
const WEEK_MS = 7 * DAY_MS;
const YEAR_MS = 365 * DAY_MS;

export const PROM_DURATION_RE = /^(?:(\d+)y)?(?:(\d+)w)?(?:(\d+)d)?(?:(\d+)h)?(?:(\d+)m)?(?:(\d+)s)?(?:(\d+)ms)?$/;

/** Parses a Prometheus duration string (e.g. `15m`, `1h30m`, `1d`) into milliseconds, or null when invalid. */
export function parsePromDurationMs(input: string): number | null {
  const trimmed = input.trim();
  if (!trimmed) return null;
  const match = PROM_DURATION_RE.exec(trimmed);
  if (!match) return null;
  const [, y, w, d, h, m, s, ms] = match;
  if (!y && !w && !d && !h && !m && !s && !ms) return null;
  const total =
    Number(y ?? 0) * YEAR_MS +
    Number(w ?? 0) * WEEK_MS +
    Number(d ?? 0) * DAY_MS +
    Number(h ?? 0) * HOUR_MS +
    Number(m ?? 0) * MINUTE_MS +
    Number(s ?? 0) * 1000 +
    Number(ms ?? 0);
  return Number.isFinite(total) ? total : null;
}

export function sameDuration(a: string | undefined, b: string | undefined): boolean {
  const msA = parsePromDurationMs(a ?? '');
  const msB = parsePromDurationMs(b ?? '');
  if (msA !== null && msB !== null) return msA === msB;
  return (a ?? '').trim() === (b ?? '').trim();
}

export function parseFiniteNumber(raw: string): number | null {
  const trimmed = raw.trim();
  if (!trimmed) return null;
  const n = Number(trimmed);
  return Number.isFinite(n) ? n : null;
}

export function fractionToPercent(fraction: number): number {
  return Number((fraction * 100).toPrecision(12));
}

export function percentToFraction(percent: number): number {
  return Number((percent / 100).toPrecision(12));
}

export const MIB = 1024 * 1024;
export const GIB = 1024 * 1024 * 1024;

export function bytesToDisplay(bytes: number): { value: number; unit: ByteUnit } {
  if (bytes >= GIB) return { value: Number((bytes / GIB).toPrecision(12)), unit: 'GiB' };
  return { value: Number((bytes / MIB).toPrecision(12)), unit: 'MiB' };
}

export function displayToBytes(value: number, unit: ByteUnit): number {
  return Number((value * (unit === 'GiB' ? GIB : MIB)).toPrecision(12));
}

export function secondsToDisplay(seconds: number): { value: number; unit: SecondUnit } {
  if (seconds > 0 && seconds < 1) return { value: Number((seconds * 1000).toPrecision(12)), unit: 'ms' };
  return { value: Number(seconds.toPrecision(12)), unit: 's' };
}

export function displayToSeconds(value: number, unit: SecondUnit): number {
  return unit === 'ms' ? Number((value / 1000).toPrecision(12)) : value;
}

export function defaultAbsoluteMinUnit(signalUnit: string): AbsoluteMinSuffix {
  if (signalUnit === 'bytes') return 'MiB';
  if (signalUnit === 'seconds') return 'ms';
  return '';
}

export function absoluteMinToDisplay(value: number, signalUnit: string): { value: number; unit: AbsoluteMinSuffix } {
  if (signalUnit === 'bytes') return bytesToDisplay(value);
  if (signalUnit === 'seconds') return secondsToDisplay(value);
  return { value, unit: '' };
}

export function displayToAbsoluteMin(value: number, suffix: AbsoluteMinSuffix): number {
  if (suffix === 'MiB' || suffix === 'GiB') return displayToBytes(value, suffix);
  if (suffix === 'ms' || suffix === 's') return displayToSeconds(value, suffix);
  return value;
}

export function profileAbsoluteMinUnit(category: string): string {
  return category === 'latency' ? 'seconds' : '';
}

function isZeroDuration(value: string | undefined): boolean {
  if (!value || !value.trim()) return true;
  return parsePromDurationMs(value) === 0;
}

function cleanDurationString(value: string | undefined): string {
  return !value || isZeroDuration(value) ? '' : value.trim();
}

/**
 * Rule-level detect and growth fields override the category only when non-zero (server
 * resolveRule); the catalog serializes unset ones as 0 / "0s", so drop those before reading.
 */
export function normalizeRuleDoc<T extends Partial<AnomalyRuleDoc>>(doc: T | null | undefined): T | null | undefined {
  if (!doc) return doc;
  const isZeroDuration = (v: unknown) => typeof v === 'string' && parsePromDurationMs(v) === 0;
  const keep = (obj: Record<string, unknown> | undefined) => {
    if (!obj) return undefined;
    const out: Record<string, unknown> = {};
    for (const [k, v] of Object.entries(obj)) {
      if (v == null || v === '' || v === 0 || isZeroDuration(v)) continue;
      out[k] = v;
    }
    return Object.keys(out).length ? out : undefined;
  };
  return { ...doc, detect: keep(doc.detect as Record<string, unknown> | undefined), growth: keep(doc.growth as Record<string, unknown> | undefined) };
}

/** The rule as judged: rule-level values, with the category's filling whatever the rule leaves unset. */
export function withProfileDefaults(
  doc: AnomalyRuleDoc | null | undefined,
  profile: AnomalyProfileDoc | null | undefined,
): AnomalyRuleDoc | null | undefined {
  const rule = normalizeRuleDoc(doc);
  if (!rule || !profile) return rule;
  const growth = rule.category === 'growth' || profile.category === 'growth';
  return {
    ...rule,
    severity: rule.severity || profile.severity,
    weekly: growth ? undefined : rule.weekly ?? profile.seasonal?.weekly,
    detect: { ...profile.detect, ...rule.detect, ...(growth ? { new_normal_after: undefined } : {}) },
    growth: growth ? { ...profile.growth, ...rule.growth } : undefined,
  };
}

export function initialRuleForm(
  ruleEntry: CatalogEntry<AnomalyRuleDoc> | undefined,
  profile: AnomalyProfileDoc | null | undefined,
  anomaly: AnomalyInfo,
  fallbackFor: string,
  fallbackSeverity: string,
): RuleEditForm {
  const eff = normalizeRuleDoc(ruleEntry?.effective);
  const effFor = eff?.detect?.for || profile?.detect?.for || fallbackFor || '';
  const effRatio = eff?.detect?.ratio ?? profile?.detect?.ratio ?? anomaly.ratio;
  const effAbsMin = eff?.detect?.absolute_min ?? profile?.detect?.absolute_min ?? anomaly.absolute_min;
  const absDisplay = absoluteMinToDisplay(effAbsMin, anomaly.unit);
  const effNewNormal = eff?.detect?.new_normal_after ?? profile?.detect?.new_normal_after ?? anomaly.new_normal_after;
  const effWeekly = eff?.weekly ?? profile?.seasonal?.weekly ?? anomaly.weekly;
  const effSeverity = eff?.severity || profile?.severity || fallbackSeverity || 'warning';

  const growthSrc = eff?.growth;
  const growthProf = profile?.growth;
  const growthFall = anomaly.growth;
  const growthWindow = growthSrc?.window || growthProf?.window || growthFall?.window || '';
  const growthStartWindow = growthSrc?.start_window || growthProf?.start_window || growthFall?.start_window || '';
  const growthMinRise = growthSrc?.min_rise_ratio ?? growthProf?.min_rise_ratio ?? growthFall?.min_rise_ratio ?? 0;
  const growthDayWindow = growthSrc?.day_window || growthProf?.day_window || growthFall?.day_window || '';

  return {
    for: effFor,
    ratio: String(effRatio),
    absoluteMin: String(absDisplay.value),
    absoluteMinUnit: absDisplay.unit,
    newNormalAfter: cleanDurationString(effNewNormal),
    weekly: effWeekly,
    severity: effSeverity,
    growthWindow,
    growthStartWindow,
    growthMinRisePercent: growthMinRise ? String(fractionToPercent(growthMinRise)) : '',
    growthDayWindow,
    signalExpr: eff?.signal?.expr ?? anomaly.signal,
    signalBy: [...(eff?.signal?.by ?? anomaly.by)],
    volumeExpr: eff?.volume?.expr ?? '',
    volumeMin: eff?.volume?.min != null ? String(eff.volume.min) : (anomaly.volume_min != null ? String(anomaly.volume_min) : ''),
  };
}

export function initialProfileForm(
  profileEntry: CatalogEntry<AnomalyProfileDoc> | undefined,
  anomaly: AnomalyInfo,
): ProfileEditForm {
  const p = profileEntry?.effective;
  const unit = profileAbsoluteMinUnit(p?.category ?? anomaly.category);
  const absRaw = p?.detect?.absolute_min;
  const absDisplay = absRaw != null ? absoluteMinToDisplay(absRaw, unit) : { value: null, unit: defaultAbsoluteMinUnit(unit) };
  const minCov = p?.baseline?.min_coverage ?? anomaly.min_coverage;
  const minRise = p?.growth?.min_rise_ratio ?? anomaly.growth?.min_rise_ratio;

  return {
    baselineWindow: p?.baseline?.window ?? anomaly.baseline_window,
    baselineQuantile: String(p?.baseline?.quantile ?? anomaly.quantile),
    baselineExcludeRecent: p?.baseline?.exclude_recent ?? anomaly.exclude_recent,
    baselineMinCoveragePercent: String(fractionToPercent(minCov)),
    seasonalWeekly: p?.seasonal?.weekly ?? anomaly.weekly,
    seasonalWindow: p?.seasonal?.window ?? anomaly.weekly_window ?? '0s',
    for: p?.detect?.for ?? '',
    ratio: String(p?.detect?.ratio ?? anomaly.ratio),
    absoluteMin: absDisplay.value != null ? String(absDisplay.value) : '',
    absoluteMinUnit: absDisplay.unit,
    newNormalAfter: cleanDurationString(p?.detect?.new_normal_after ?? anomaly.new_normal_after),
    severity: p?.severity ?? 'warning',
    growthWindow: p?.growth?.window ?? anomaly.growth?.window ?? '',
    growthStartWindow: p?.growth?.start_window ?? anomaly.growth?.start_window ?? '',
    growthMinRisePercent: minRise != null ? String(fractionToPercent(minRise)) : '',
    growthDayWindow: p?.growth?.day_window ?? anomaly.growth?.day_window ?? '',
  };
}

function resolveBelowRuleValues(
  rawBelow: Partial<AnomalyRuleDoc> | null | undefined,
  profile: AnomalyProfileDoc | null | undefined,
) {
  const below = normalizeRuleDoc(rawBelow);
  return {
    for: below?.detect?.for || profile?.detect?.for || '',
    ratio: below?.detect?.ratio ?? profile?.detect?.ratio,
    absoluteMin: below?.detect?.absolute_min ?? profile?.detect?.absolute_min ?? undefined,
    newNormalAfter: below?.detect?.new_normal_after || profile?.detect?.new_normal_after || '',
    weekly: below?.weekly ?? profile?.seasonal?.weekly ?? false,
    severity: below?.severity || profile?.severity || '',
    growthWindow: below?.growth?.window || profile?.growth?.window || '',
    growthStartWindow: below?.growth?.start_window || profile?.growth?.start_window || '',
    growthMinRiseRatio: below?.growth?.min_rise_ratio ?? profile?.growth?.min_rise_ratio,
    growthDayWindow: below?.growth?.day_window || profile?.growth?.day_window || '',
  };
}

/** Which rule-scope fields currently differ from the category profile default. */
export function ruleFieldOverrides(
  form: RuleEditForm,
  profile: AnomalyProfileDoc | null | undefined,
  isGrowth: boolean,
): Record<string, boolean> {
  const ratio = parseFiniteNumber(form.ratio);
  const absNum = parseFiniteNumber(form.absoluteMin);
  const absStored = absNum !== null ? displayToAbsoluteMin(absNum, form.absoluteMinUnit) : null;
  const risePct = parseFiniteNumber(form.growthMinRisePercent);
  const riseStored = risePct !== null ? percentToFraction(risePct) : null;
  const profAbs = profile?.detect?.absolute_min;

  return {
    'detect.for': !!profile?.detect?.for && !sameDuration(form.for, profile.detect.for),
    'detect.ratio': profile?.detect?.ratio != null && ratio !== null && ratio !== profile.detect.ratio,
    'detect.absolute_min': profAbs != null && absStored !== null && absStored !== profAbs,
    'detect.new_normal_after': !isGrowth && !sameDuration(cleanDurationString(form.newNormalAfter), cleanDurationString(profile?.detect?.new_normal_after)),
    weekly: !isGrowth && profile?.seasonal?.weekly !== undefined && form.weekly !== profile.seasonal.weekly,
    severity: !!profile?.severity && form.severity !== profile.severity,
    'growth.window': isGrowth && !!profile?.growth?.window && !sameDuration(form.growthWindow, profile.growth.window),
    'growth.start_window': isGrowth && !!profile?.growth?.start_window && !sameDuration(form.growthStartWindow, profile.growth.start_window),
    'growth.min_rise_ratio': isGrowth && profile?.growth?.min_rise_ratio != null && riseStored !== null && riseStored !== profile.growth.min_rise_ratio,
    'growth.day_window': isGrowth && !!profile?.growth?.day_window && !sameDuration(form.growthDayWindow, profile.growth.day_window),
  };
}

const RULE_MANAGED_KEYS = new Set(['detect', 'weekly', 'severity', 'growth', 'signal', 'volume']);

function buildRulePatchComponents({
  entry,
  profile,
  form,
  isGrowth,
}: {
  entry: CatalogEntry<AnomalyRuleDoc>;
  profile: AnomalyProfileDoc | null | undefined;
  form: RuleEditForm;
  isGrowth: boolean;
}) {
  const below = entry.below_value;
  const ui = (entry.ui_value ?? {}) as Record<string, unknown>;
  const resolved = resolveBelowRuleValues(below, profile);

  const detectPatch: AnomalyDetectDoc = {};
  if (form.for.trim() && !sameDuration(form.for, resolved.for)) detectPatch.for = form.for.trim();
  const ratio = parseFiniteNumber(form.ratio);
  if (ratio !== null && ratio !== resolved.ratio) detectPatch.ratio = ratio;
  const absNum = parseFiniteNumber(form.absoluteMin);
  if (absNum !== null) {
    const absStored = displayToAbsoluteMin(absNum, form.absoluteMinUnit);
    if (absStored !== resolved.absoluteMin) detectPatch.absolute_min = absStored;
  }
  if (!isGrowth) {
    const nn = cleanDurationString(form.newNormalAfter);
    const resolvedNn = cleanDurationString(resolved.newNormalAfter);
    if (nn && !sameDuration(nn, resolvedNn)) detectPatch.new_normal_after = nn;
  }

  const growthPatch: AnomalyGrowthDoc = {};
  if (isGrowth) {
    if (form.growthWindow.trim() && !sameDuration(form.growthWindow, resolved.growthWindow)) {
      growthPatch.window = form.growthWindow.trim();
    }
    if (form.growthStartWindow.trim() && !sameDuration(form.growthStartWindow, resolved.growthStartWindow)) {
      growthPatch.start_window = form.growthStartWindow.trim();
    }
    const risePct = parseFiniteNumber(form.growthMinRisePercent);
    if (risePct !== null) {
      const riseStored = percentToFraction(risePct);
      if (riseStored !== resolved.growthMinRiseRatio) growthPatch.min_rise_ratio = riseStored;
    }
    if (form.growthDayWindow.trim() && !sameDuration(form.growthDayWindow, resolved.growthDayWindow)) {
      growthPatch.day_window = form.growthDayWindow.trim();
    }
  }

  const preservedUi: Record<string, unknown> = {};
  for (const [k, v] of Object.entries(ui)) {
    if (!RULE_MANAGED_KEYS.has(k)) preservedUi[k] = v;
  }

  const belowSignal = below?.signal ?? entry.effective?.signal;
  const trimmedSignalExpr = form.signalExpr.trim();
  const signalChanged =
    trimmedSignalExpr !== (belowSignal?.expr ?? '').trim() ||
    JSON.stringify(form.signalBy) !== JSON.stringify(belowSignal?.by ?? []);

  const trimmedVolExpr = form.volumeExpr.trim();
  const parsedVolMin = parseFiniteNumber(form.volumeMin);
  let volumePatch: AnomalyVolumeDoc | undefined;
  if (below?.volume) {
    const vp: AnomalyVolumeDoc = {};
    if (trimmedVolExpr !== (below.volume.expr ?? '').trim()) vp.expr = trimmedVolExpr;
    if (parsedVolMin !== null && parsedVolMin !== below.volume.min) vp.min = parsedVolMin;
    if (Object.keys(vp).length > 0) volumePatch = vp;
  } else if (trimmedVolExpr || parsedVolMin !== null) {
    volumePatch = {
      ...(trimmedVolExpr ? { expr: trimmedVolExpr } : {}),
      ...(parsedVolMin !== null ? { min: parsedVolMin } : {}),
    };
  }

  return { below, resolved, preservedUi, detectPatch, growthPatch, signalChanged, trimmedSignalExpr, belowSignal, volumePatch };
}

/**
 * Builds the minimal UI layer payload for an anomaly-rules entry (over `below_value` via `patchOver`),
 * preserving unrelated UI keys such as `enabled` and `mode`. Returns `null` when nothing differs from
 * `below_value`, signaling that the caller should restore instead of PUT.
 */
export function buildAnomalyRulePatch(args: {
  entry: CatalogEntry<AnomalyRuleDoc>;
  profile: AnomalyProfileDoc | null | undefined;
  form: RuleEditForm;
  isGrowth: boolean;
}): Partial<AnomalyRuleDoc> | null {
  const { entry, form, isGrowth } = args;
  const { below, resolved, preservedUi, detectPatch, growthPatch, signalChanged, trimmedSignalExpr, belowSignal, volumePatch } =
    buildRulePatchComponents(args);

  if (!below) {
    const full: Record<string, unknown> = { ...(entry.effective ?? {}), ...preservedUi, name: entry.key };
    if (Object.keys(detectPatch).length > 0) full.detect = detectPatch;
    else delete full.detect;
    if (isGrowth) {
      delete full.weekly;
      if (Object.keys(growthPatch).length > 0) full.growth = growthPatch;
      else delete full.growth;
    } else {
      delete full.growth;
      if (form.weekly !== resolved.weekly) full.weekly = form.weekly;
      else delete full.weekly;
    }
    if (form.severity && form.severity !== resolved.severity) full.severity = form.severity;
    else delete full.severity;
    if (signalChanged) full.signal = { expr: trimmedSignalExpr, by: form.signalBy, unit: belowSignal?.unit ?? '' };
    if (volumePatch) full.volume = volumePatch;
    return patchOver(null, full as AnomalyRuleDoc, 'name');
  }

  const full: Record<string, unknown> = { ...preservedUi, name: entry.key };

  if (Object.keys(detectPatch).length > 0) full.detect = detectPatch;
  else if (below.detect !== undefined) full.detect = below.detect;

  if (!isGrowth && form.weekly !== resolved.weekly) full.weekly = form.weekly;
  else if (below.weekly !== undefined) full.weekly = below.weekly;

  if (form.severity && form.severity !== resolved.severity) full.severity = form.severity;
  else if (below.severity !== undefined) full.severity = below.severity;

  if (isGrowth && Object.keys(growthPatch).length > 0) full.growth = growthPatch;
  else if (below.growth !== undefined) full.growth = below.growth;

  if (signalChanged) {
    full.signal = { expr: trimmedSignalExpr, by: form.signalBy, unit: belowSignal?.unit ?? '' };
  } else if (below.signal !== undefined) {
    full.signal = below.signal;
  }

  if (volumePatch) full.volume = volumePatch;
  else if (below.volume !== undefined) full.volume = below.volume;

  return patchOver(below, full as AnomalyRuleDoc, 'name');
}

/** Computes the merged effective rule document after applying the form edits, for `SaveDialog` preview. */
export function buildAnomalyRuleAfter(args: {
  entry: CatalogEntry<AnomalyRuleDoc>;
  profile: AnomalyProfileDoc | null | undefined;
  form: RuleEditForm;
  isGrowth: boolean;
}): AnomalyRuleDoc {
  const { entry, isGrowth } = args;
  const patch = buildAnomalyRulePatch(args);
  const base = (entry.below_value ?? entry.effective ?? { name: entry.key }) as AnomalyRuleDoc;
  if (!patch) return base;
  const merged: AnomalyRuleDoc = { ...base, ...patch };
  if (patch.detect || base.detect) {
    merged.detect = { ...(base.detect ?? {}), ...(patch.detect ?? {}) };
  }
  if (!isGrowth) {
    delete merged.growth;
  } else {
    delete merged.weekly;
    if (patch.growth || base.growth) merged.growth = { ...(base.growth ?? {}), ...(patch.growth ?? {}) };
  }
  if (patch.volume || base.volume) {
    merged.volume = { ...(base.volume ?? {}), ...(patch.volume ?? {}) };
  }
  return merged;
}

const PROFILE_MANAGED_KEYS = new Set(['baseline', 'seasonal', 'detect', 'growth', 'severity']);

function buildProfilePatchComponents({
  entry,
  form,
  isGrowth,
}: {
  entry: CatalogEntry<AnomalyProfileDoc>;
  form: ProfileEditForm;
  isGrowth: boolean;
}) {
  const below = entry.below_value;
  const base = below ?? entry.effective;
  const ui = (entry.ui_value ?? {}) as Record<string, unknown>;

  const preservedUi: Record<string, unknown> = {};
  for (const [k, v] of Object.entries(ui)) {
    if (!PROFILE_MANAGED_KEYS.has(k)) preservedUi[k] = v;
  }

  const baselinePatch: AnomalyBaselineDoc = {};
  const bBase = base?.baseline;
  if (form.baselineWindow.trim() && !sameDuration(form.baselineWindow, bBase?.window)) {
    baselinePatch.window = form.baselineWindow.trim();
  }
  const q = parseFiniteNumber(form.baselineQuantile);
  if (q !== null && q !== bBase?.quantile) baselinePatch.quantile = q;
  if (form.baselineExcludeRecent.trim() && !sameDuration(form.baselineExcludeRecent, bBase?.exclude_recent)) {
    baselinePatch.exclude_recent = form.baselineExcludeRecent.trim();
  }
  const covPct = parseFiniteNumber(form.baselineMinCoveragePercent);
  if (covPct !== null) {
    const covStored = percentToFraction(covPct);
    if (covStored !== bBase?.min_coverage) baselinePatch.min_coverage = covStored;
  }

  const seasonalPatch: AnomalySeasonalDoc = {};
  const sBase = base?.seasonal;
  if (!isGrowth) {
    const nextWeekly = form.seasonalWeekly;
    const nextWindow = nextWeekly ? form.seasonalWindow.trim() : '0s';
    if (nextWeekly !== sBase?.weekly) seasonalPatch.weekly = nextWeekly;
    if (!sameDuration(nextWindow, sBase?.window ?? '0s')) seasonalPatch.window = nextWindow;
  }

  const detectPatch: AnomalyDetectDoc = {};
  const dBase = base?.detect;
  if (form.for.trim() && !sameDuration(form.for, dBase?.for)) detectPatch.for = form.for.trim();
  const ratio = parseFiniteNumber(form.ratio);
  if (ratio !== null && ratio !== dBase?.ratio) detectPatch.ratio = ratio;
  const absNum = parseFiniteNumber(form.absoluteMin);
  if (absNum !== null) {
    const absStored = displayToAbsoluteMin(absNum, form.absoluteMinUnit);
    if (absStored !== dBase?.absolute_min) detectPatch.absolute_min = absStored;
  } else if (form.absoluteMin.trim() === '' && dBase?.absolute_min != null) {
    detectPatch.absolute_min = null;
  }
  if (!isGrowth) {
    const nextNn = cleanDurationString(form.newNormalAfter) || '0s';
    const baseNn = cleanDurationString(dBase?.new_normal_after) || '0s';
    if (!sameDuration(nextNn, baseNn)) detectPatch.new_normal_after = nextNn;
  }

  const growthPatch: AnomalyGrowthDoc = {};
  const gBase = base?.growth;
  if (isGrowth) {
    if (form.growthWindow.trim() && !sameDuration(form.growthWindow, gBase?.window)) {
      growthPatch.window = form.growthWindow.trim();
    }
    if (form.growthStartWindow.trim() && !sameDuration(form.growthStartWindow, gBase?.start_window)) {
      growthPatch.start_window = form.growthStartWindow.trim();
    }
    const risePct = parseFiniteNumber(form.growthMinRisePercent);
    if (risePct !== null) {
      const riseStored = percentToFraction(risePct);
      if (riseStored !== gBase?.min_rise_ratio) growthPatch.min_rise_ratio = riseStored;
    }
    if (form.growthDayWindow.trim() && !sameDuration(form.growthDayWindow, gBase?.day_window)) {
      growthPatch.day_window = form.growthDayWindow.trim();
    }
  }

  return { below, base, preservedUi, baselinePatch, seasonalPatch, detectPatch, growthPatch };
}

/**
 * Builds the minimal UI layer payload for an anomaly-profiles entry (over `below_value` via `patchOver`).
 * Returns `null` when nothing differs from `below_value`.
 */
export function buildAnomalyProfilePatch(args: {
  entry: CatalogEntry<AnomalyProfileDoc>;
  form: ProfileEditForm;
  isGrowth: boolean;
}): Partial<AnomalyProfileDoc> | null {
  const { entry, form, isGrowth } = args;
  const { below, base, preservedUi, baselinePatch, seasonalPatch, detectPatch, growthPatch } =
    buildProfilePatchComponents(args);

  if (!below) {
    const full: Record<string, unknown> = { ...(entry.effective ?? {}), ...preservedUi, category: entry.key };
    if (Object.keys(baselinePatch).length > 0) full.baseline = { ...(base?.baseline ?? {}), ...baselinePatch };
    if (!isGrowth && Object.keys(seasonalPatch).length > 0) full.seasonal = { ...(base?.seasonal ?? {}), ...seasonalPatch };
    if (Object.keys(detectPatch).length > 0) {
      const d = { ...(base?.detect ?? {}), ...detectPatch };
      if (d.absolute_min === null) delete d.absolute_min;
      full.detect = d;
    }
    if (isGrowth && Object.keys(growthPatch).length > 0) full.growth = { ...(base?.growth ?? {}), ...growthPatch };
    if (form.severity) full.severity = form.severity;
    return patchOver(null, full as AnomalyProfileDoc, 'category');
  }

  const full: Record<string, unknown> = { ...preservedUi, category: entry.key };

  if (Object.keys(baselinePatch).length > 0) full.baseline = baselinePatch;
  else if (below.baseline !== undefined) full.baseline = below.baseline;

  if (!isGrowth && Object.keys(seasonalPatch).length > 0) full.seasonal = seasonalPatch;
  else if (below.seasonal !== undefined) full.seasonal = below.seasonal;

  if (Object.keys(detectPatch).length > 0) full.detect = detectPatch;
  else if (below.detect !== undefined) full.detect = below.detect;

  if (isGrowth && Object.keys(growthPatch).length > 0) full.growth = growthPatch;
  else if (below.growth !== undefined) full.growth = below.growth;

  if (form.severity && form.severity !== below.severity) full.severity = form.severity;
  else if (below.severity !== undefined) full.severity = below.severity;

  return patchOver(below, full as AnomalyProfileDoc, 'category');
}

/** Computes the merged effective profile document after applying the form edits, for `SaveDialog` preview. */
export function buildAnomalyProfileAfter(args: {
  entry: CatalogEntry<AnomalyProfileDoc>;
  form: ProfileEditForm;
  isGrowth: boolean;
}): AnomalyProfileDoc {
  const { entry } = args;
  const patch = buildAnomalyProfilePatch(args);
  const base = (entry.below_value ?? entry.effective ?? { category: entry.key }) as AnomalyProfileDoc;
  if (!patch) return base;
  const merged: AnomalyProfileDoc = { ...base, ...patch };
  if (patch.baseline || base.baseline) merged.baseline = { ...(base.baseline ?? {}), ...(patch.baseline ?? {}) };
  if (patch.seasonal || base.seasonal) merged.seasonal = { ...(base.seasonal ?? {}), ...(patch.seasonal ?? {}) };
  if (patch.detect || base.detect) {
    const d: AnomalyDetectDoc = { ...(base.detect ?? {}), ...(patch.detect ?? {}) };
    if (d.absolute_min === null) delete d.absolute_min;
    merged.detect = d;
  }
  if (patch.growth || base.growth) merged.growth = { ...(base.growth ?? {}), ...(patch.growth ?? {}) };
  return merged;
}

const VALID_LABEL_NAME_RE = /^[a-zA-Z_][a-zA-Z0-9_]*$/;

function validateForDuration(raw: string): { ms: number | null; error?: FieldErrorSpec } {
  const ms = parsePromDurationMs(raw);
  if (ms === null) return { ms: null, error: { key: 'invalidDuration' } };
  if (ms < MINUTE_MS || ms > HOUR_MS || ms % MINUTE_MS !== 0) {
    return { ms, error: { key: 'forRange' } };
  }
  return { ms };
}

function validateGrowthFields(
  values: { window: string; startWindow: string; minRisePercent: string; dayWindow: string },
  excludeRecentMs: number | null,
  errors: Record<string, FieldErrorSpec>,
) {
  const winMs = parsePromDurationMs(values.window);
  if (winMs === null) errors['growth.window'] = { key: 'invalidDuration' };
  else if (winMs < HOUR_MS || winMs > DAY_MS) errors['growth.window'] = { key: 'growthWindowRange' };
  else if (excludeRecentMs !== null && winMs > excludeRecentMs) errors['growth.window'] = { key: 'growthWindowExclude' };

  const startMs = parsePromDurationMs(values.startWindow);
  if (startMs === null) errors['growth.start_window'] = { key: 'invalidDuration' };
  else if (startMs < 5 * MINUTE_MS || (winMs !== null && startMs > winMs / 4)) {
    errors['growth.start_window'] = { key: 'growthStartRange' };
  }

  const risePct = parseFiniteNumber(values.minRisePercent);
  if (risePct === null || !(risePct > 0)) errors['growth.min_rise_ratio'] = { key: 'positiveNumber' };

  const dayMs = parsePromDurationMs(values.dayWindow);
  if (dayMs === null) errors['growth.day_window'] = { key: 'invalidDuration' };
  else if (dayMs < 10 * MINUTE_MS || dayMs > 6 * HOUR_MS) errors['growth.day_window'] = { key: 'growthDayRange' };
}

export function validateRuleForm(
  form: RuleEditForm,
  profile: AnomalyProfileDoc | null | undefined,
  isGrowth: boolean,
  hasBelowVolume: boolean,
): Record<string, FieldErrorSpec> {
  const errors: Record<string, FieldErrorSpec> = {};

  const { ms: forMs, error: forErr } = validateForDuration(form.for);
  if (forErr) errors['detect.for'] = forErr;

  const ratio = parseFiniteNumber(form.ratio);
  if (ratio === null || !(ratio > 1)) errors['detect.ratio'] = { key: 'ratioMin' };

  const absNum = parseFiniteNumber(form.absoluteMin);
  if (absNum === null || !(absNum > 0)) errors['detect.absolute_min'] = { key: 'positiveNumber' };

  const baselineWinMs = parsePromDurationMs(profile?.baseline?.window ?? '');
  const excludeRecentMs = parsePromDurationMs(profile?.baseline?.exclude_recent ?? '');

  if (forMs !== null && excludeRecentMs !== null && forMs > excludeRecentMs && !errors['detect.for']) {
    errors['detect.for'] = { key: 'forExceedsExclude' };
  }

  if (!isGrowth) {
    const nnTrimmed = form.newNormalAfter.trim();
    if (!nnTrimmed || parsePromDurationMs(nnTrimmed) === 0) {
      if (profile?.detect?.new_normal_after && !isZeroDuration(profile.detect.new_normal_after)) {
        errors['detect.new_normal_after'] = { key: 'newNormalRuleOff' };
      }
    } else {
      const nnMs = parsePromDurationMs(nnTrimmed);
      if (nnMs === null) errors['detect.new_normal_after'] = { key: 'invalidDuration' };
      else if ((forMs !== null && nnMs < 4 * forMs) || (baselineWinMs !== null && nnMs >= baselineWinMs)) {
        errors['detect.new_normal_after'] = { key: 'newNormalRange' };
      }
    }
  } else {
    validateGrowthFields(
      {
        window: form.growthWindow,
        startWindow: form.growthStartWindow,
        minRisePercent: form.growthMinRisePercent,
        dayWindow: form.growthDayWindow,
      },
      excludeRecentMs,
      errors,
    );
  }

  if (!form.signalExpr.trim()) errors['signal.expr'] = { key: 'required' };
  if (form.signalBy.length === 0) {
    errors['signal.by'] = { key: 'signalByEmpty' };
  } else {
    for (const label of form.signalBy) {
      if (
        !VALID_LABEL_NAME_RE.test(label) ||
        label === '__name__' ||
        label === 'severity' ||
        label === 'alertname' ||
        label.startsWith('picus_')
      ) {
        errors['signal.by'] = { key: 'signalByInvalid', params: { label } };
        break;
      }
    }
  }

  const hasVolExpr = !!form.volumeExpr.trim();
  const hasVolMin = !!form.volumeMin.trim();
  if (hasVolExpr || hasVolMin || hasBelowVolume) {
    if (!hasVolExpr) errors['volume.expr'] = { key: 'required' };
    const volMin = parseFiniteNumber(form.volumeMin);
    if (volMin === null || !(volMin > 0)) errors['volume.min'] = { key: 'positiveNumber' };
  }

  return errors;
}

export function validateProfileForm(form: ProfileEditForm, isGrowth: boolean): Record<string, FieldErrorSpec> {
  const errors: Record<string, FieldErrorSpec> = {};

  const winMs = parsePromDurationMs(form.baselineWindow);
  if (winMs === null) {
    errors['baseline.window'] = { key: 'invalidDuration' };
  } else if (isGrowth && (winMs < DAY_MS || winMs > 7 * DAY_MS)) {
    errors['baseline.window'] = { key: 'baselineWindowGrowthRange' };
  } else if (!isGrowth && (winMs < HOUR_MS || winMs > 7 * DAY_MS)) {
    errors['baseline.window'] = { key: 'baselineWindowRange' };
  }

  const q = parseFiniteNumber(form.baselineQuantile);
  if (q === null || !(q > 0 && q < 1)) errors['baseline.quantile'] = { key: 'quantileRange' };

  const cov = parseFiniteNumber(form.baselineMinCoveragePercent);
  if (cov === null || !(cov > 0 && cov <= 100)) errors['baseline.min_coverage'] = { key: 'coverageRange' };

  const { ms: forMs, error: forErr } = validateForDuration(form.for);
  if (forErr) errors['detect.for'] = forErr;

  const exclMs = parsePromDurationMs(form.baselineExcludeRecent);
  if (exclMs === null) {
    errors['baseline.exclude_recent'] = { key: 'invalidDuration' };
  } else if ((forMs !== null && exclMs < forMs) || (winMs !== null && exclMs >= winMs)) {
    errors['baseline.exclude_recent'] = { key: 'excludeRecentRange' };
  }

  const ratio = parseFiniteNumber(form.ratio);
  if (ratio === null || !(ratio > 1)) errors['detect.ratio'] = { key: 'ratioMin' };

  if (form.absoluteMin.trim()) {
    const absNum = parseFiniteNumber(form.absoluteMin);
    if (absNum === null || !(absNum > 0)) errors['detect.absolute_min'] = { key: 'positiveNumber' };
  }

  if (!isGrowth) {
    const swTrimmed = form.seasonalWindow.trim();
    if (form.seasonalWeekly || (swTrimmed && parsePromDurationMs(swTrimmed) !== 0)) {
      const swMs = parsePromDurationMs(swTrimmed);
      if (swMs === null) errors['seasonal.window'] = { key: 'invalidDuration' };
      else if (swMs < 10 * MINUTE_MS || swMs > 6 * HOUR_MS) errors['seasonal.window'] = { key: 'seasonalWindowRange' };
    }

    const nnTrimmed = form.newNormalAfter.trim();
    if (nnTrimmed && parsePromDurationMs(nnTrimmed) !== 0) {
      const nnMs = parsePromDurationMs(nnTrimmed);
      if (nnMs === null) errors['detect.new_normal_after'] = { key: 'invalidDuration' };
      else if ((forMs !== null && nnMs < 4 * forMs) || (winMs !== null && nnMs >= winMs)) {
        errors['detect.new_normal_after'] = { key: 'newNormalRange' };
      }
    }
  } else {
    validateGrowthFields(
      {
        window: form.growthWindow,
        startWindow: form.growthStartWindow,
        minRisePercent: form.growthMinRisePercent,
        dayWindow: form.growthDayWindow,
      },
      null,
      errors,
    );
    if (exclMs !== null) {
      const gwMs = parsePromDurationMs(form.growthWindow);
      if (gwMs !== null && exclMs < gwMs && !errors['baseline.exclude_recent']) {
        errors['baseline.exclude_recent'] = { key: 'excludeRecentGrowth' };
      }
    }
  }

  return errors;
}
