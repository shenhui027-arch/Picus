import { describe, expect, it } from 'vitest';
import type { MapComponent, MapLink } from './api';
import { edgeWidthByTraffic, layerTierTone, statusDotShape, summarizeMapHealth, tierTokens, tierTone } from './visual';

describe('statusDotShape', () => {
  it('maps each health status to a distinct geometric shape', () => {
    expect(statusDotShape('ok')).toBe('circle');
    expect(statusDotShape('warn')).toBe('triangle');
    expect(statusDotShape('bad')).toBe('square');
    expect(statusDotShape('unknown')).toBe('ring');
  });
});

describe('tierTone and tierTokens', () => {
  it('maps tier, kind, and role to the five low-chroma tier tones and their CSS tokens', () => {
    expect(tierTone({ kind: 'middleware', tier: 'access', role: 'gateway' })).toBe('access');
    expect(tierTone({ kind: 'service', tier: 'app', role: 'gateway' })).toBe('access');
    expect(tierTone({ kind: 'service', tier: 'app', role: 'entry' })).toBe('app');
    expect(tierTone({ kind: 'middleware', tier: 'middleware', role: '' })).toBe('mw');
    expect(tierTone({ kind: 'middleware', tier: 'data', role: '' })).toBe('data');
    expect(tierTone({ kind: 'workload', tier: 'observability', role: '' })).toBe('neutral');
    expect(tierTone({ kind: 'external', tier: 'data', role: '' })).toBe('neutral');

    expect(tierTokens('access')).toEqual({
      fg: 'var(--color-topo-tier-access-fg)',
      soft: 'var(--color-topo-tier-access-soft)',
      wash: 'var(--color-topo-tier-access-wash)',
      line: 'var(--color-topo-tier-access-line)',
    });
    expect(tierTokens('mw')).toEqual({
      fg: 'var(--color-topo-tier-mw-fg)',
      soft: 'var(--color-topo-tier-mw-soft)',
      wash: 'var(--color-topo-tier-mw-wash)',
      line: 'var(--color-topo-tier-mw-line)',
    });
    expect(tierTokens('neutral')).toEqual({
      fg: 'var(--color-topo-tier-neutral-fg)',
      soft: 'var(--color-topo-tier-neutral-soft)',
      wash: 'var(--color-topo-tier-neutral-wash)',
      line: 'var(--color-topo-tier-neutral-line)',
    });
  });

  it('maps legacy layer and kind names via tierTone', () => {
    expect(layerTierTone('access')).toBe('access');
    expect(layerTierTone('gateway')).toBe('access');
    expect(layerTierTone('application')).toBe('app');
    expect(layerTierTone('service')).toBe('app');
    expect(layerTierTone('process')).toBe('app');
    expect(layerTierTone('workload')).toBe('app');
    expect(layerTierTone('middleware')).toBe('mw');
    expect(layerTierTone('cluster')).toBe('mw');
    expect(layerTierTone('data')).toBe('data');
    expect(layerTierTone('datastore')).toBe('data');
    expect(layerTierTone('database')).toBe('data');
    expect(layerTierTone('device')).toBe('neutral');
    expect(layerTierTone('host')).toBe('neutral');
    expect(layerTierTone('network')).toBe('neutral');
    expect(layerTierTone('external')).toBe('neutral');
    expect(layerTierTone('observability')).toBe('neutral');
    expect(layerTierTone(undefined)).toBe('neutral');
  });
});

describe('edgeWidthByTraffic', () => {
  it('pairs stroke width with luminance tone across traffic buckets', () => {
    expect(edgeWidthByTraffic(100, true)).toEqual({ width: 1.25, tone: 'weak' });
    expect(edgeWidthByTraffic(undefined, false)).toEqual({ width: 1.25, tone: 'normal' });
    expect(edgeWidthByTraffic(0.5, false)).toEqual({ width: 1.25, tone: 'normal' });
    expect(edgeWidthByTraffic(5, false)).toEqual({ width: 2, tone: 'normal' });
    expect(edgeWidthByTraffic(20, false)).toEqual({ width: 3, tone: 'strong' });
  });
});

describe('summarizeMapHealth', () => {
  const mkComp = (key: string, status: MapComponent['status']): Pick<MapComponent, 'key' | 'name' | 'status'> => ({
    key,
    name: key,
    status,
  });
  const mkLink = (from: string, to: string, status: MapLink['status']): MapLink => ({
    from,
    to,
    mode: 'sync',
    evidence: 'trace',
    protocol: 'http',
    status,
    edge_ids: [`${from}>${to}`],
  });

  it('flags abnormal links even when all components are ok or unknown', () => {
    const summaryBad = summarizeMapHealth(
      [mkComp('a', 'unknown'), mkComp('b', 'ok')],
      [mkLink('a', 'b', 'bad')],
      { with_health: 1, total: 2 },
    );
    expect(summaryBad.tone).toBe('bad');
    expect(summaryBad.abnormalCompCount).toBe(0);
    expect(summaryBad.abnormalLinkCount).toBe(1);
    expect(summaryBad.primaryLink?.from).toBe('a');

    const summaryWarn = summarizeMapHealth(
      [mkComp('a', 'ok'), mkComp('b', 'ok')],
      [mkLink('a', 'b', 'warn')],
      { with_health: 2, total: 2 },
    );
    expect(summaryWarn.tone).toBe('warn');
    expect(summaryWarn.abnormalLinkCount).toBe(1);
  });

  it('keeps quiet trace links inspectable without counting them as faults or masking real issues', () => {
    const quiet = { ...mkLink('nginx', 'ruoyi', 'unknown'), no_recent_calls: true };
    const coverage = { with_health: 2, total: 2 };
    expect(summarizeMapHealth([], [quiet], coverage)).toMatchObject({
      tone: 'unknown', primaryLink: quiet, abnormalLinkCount: 0, unobservedLinkCount: 1,
    });
    const fault = mkLink('a', 'b', 'bad');
    expect(summarizeMapHealth([], [quiet, fault], coverage)).toMatchObject({
      tone: 'bad', primaryLink: fault, abnormalLinkCount: 1, unobservedLinkCount: 1,
    });
  });

  it('distinguishes partial coverage from zero coverage when no issues are observed', () => {
    expect(
      summarizeMapHealth([mkComp('a', 'unknown')], [], { with_health: 0, total: 1 }).tone,
    ).toBe('unknown');
    expect(
      summarizeMapHealth([mkComp('a', 'ok')], [], { with_health: 1, total: 1 }).tone,
    ).toBe('ok');
  });
});
