import { describe, expect, it } from 'vitest';
import { manualLook, quietTraffic, routeMid, runOverdue } from './marks';

const now = '2026-11-21T10:00:00Z';

describe('quietTraffic', () => {
  const at = '2026-11-21T07:00:00Z';
  it('tells the last traffic of a relation gone quiet', () => {
    for (const state of ['disconnected', 'pending', 'dormant'] as const) {
      expect(quietTraffic({ presence: { state }, last_traffic_at: at })).toBe(at);
    }
  });
  it('says nothing for a live relation or one without traffic', () => {
    expect(quietTraffic({ presence: { state: 'online' }, last_traffic_at: at })).toBeNull();
    expect(quietTraffic({ presence: { state: 'unknown' }, last_traffic_at: at })).toBeNull();
    expect(quietTraffic({ presence: { state: 'disconnected' }, last_traffic_at: null })).toBeNull();
    expect(quietTraffic({ presence: { state: 'dormant' } })).toBeNull();
    expect(quietTraffic({ last_traffic_at: at })).toBeNull();
  });
});

describe('manualLook', () => {
  const manual = { manual: true, sources: [{ source: 'manual', via: 'manual', reporter: '', last_seen_at: null, stale: false }] };
  const seen = { manual: false, sources: [{ source: 'traces', via: '', reporter: '', last_seen_at: now, stale: false }] };
  const both = { manual: true, sources: [...manual.sources, ...seen.sources] };
  it('draws a line only a person added as hand-made', () => {
    expect(manualLook([manual])).toBe('only');
    expect(manualLook([manual, undefined])).toBe('only');
  });
  it('pins a line a source also saw', () => {
    expect(manualLook([both])).toBe('mixed');
    expect(manualLook([manual, seen])).toBe('mixed');
  });
  it('leaves a discovered line alone', () => {
    expect(manualLook([seen])).toBe('');
    expect(manualLook([])).toBe('');
    expect(manualLook([undefined])).toBe('');
  });
});

describe('runOverdue', () => {
  it('marks a scope that finished more than one and a half rounds ago', () => {
    expect(runOverdue({ finished_at: '2026-11-21T09:50:00Z' }, 300, now)).toBe(true);
    expect(runOverdue({ finished_at: '2026-11-21T09:53:00Z' }, 300, now)).toBe(false);
    expect(runOverdue({ finished_at: '2026-11-21T09:52:30Z' }, 300, now)).toBe(false);
  });
  it('never marks one still running, never finished, or without an interval', () => {
    expect(runOverdue({ finished_at: null }, 300, now)).toBe(false);
    expect(runOverdue({ finished_at: '2026-11-20T00:00:00Z' }, 0, now)).toBe(false);
    expect(runOverdue({ finished_at: 'not a time' }, 300, now)).toBe(false);
  });
});

describe('routeMid', () => {
  it('finds the point halfway along the route', () => {
    expect(routeMid([{ x: 0, y: 0 }, { x: 100, y: 0 }])).toEqual({ x: 50, y: 0 });
    expect(routeMid([{ x: 0, y: 0 }, { x: 30, y: 0 }, { x: 30, y: 70 }])).toEqual({ x: 30, y: 20 });
  });
  it('copes with a single point or none', () => {
    expect(routeMid([{ x: 4, y: 5 }])).toEqual({ x: 4, y: 5 });
    expect(routeMid([])).toBeUndefined();
  });
});
