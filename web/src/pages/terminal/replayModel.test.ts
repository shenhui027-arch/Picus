import { describe, expect, it } from 'vitest';
import { broadcastSpans, isBroadcasting, type ChangeEvent, type Recording } from './api';
import {
  activeCommandIdAt,
  buildSessionTimeline,
  buildTimeline,
  computeOverflowScale,
  computeReplayFontSize,
  firstOutputAt,
} from './replayModel';

const bytes = (text: string) => new TextEncoder().encode(text);

function makeRecording(events: Recording['events'], duration_ms = 20_000): Recording {
  return {
    header: { version: 2, cols: 120, rows: 36, started_at: '2026-11-26T00:00:00.000Z', duration_ms },
    events,
    broadcasts: [],
  };
}

describe('replay first frame detection', () => {
  it('skips leading resize and pure ANSI sequences to land on the first visible prompt burst', () => {
    const rec = makeRecording([
      { at: 0, kind: 'r', cols: 120, rows: 36 },
      { at: 40, kind: 'o', data: bytes('\x1b[?25l\x1b[H   ') },
      { at: 180, kind: 'o', data: bytes('[ops@host ~]$ ') },
      { at: 240, kind: 'o', data: bytes('\x1b[0m') },
      { at: 1500, kind: 'o', data: bytes('uptime\r\n') },
    ]);
    expect(firstOutputAt(rec, 20_000)).toBe(240);
  });

  it('returns 0 when recording has no output events', () => {
    const rec = makeRecording([{ at: 0, kind: 'r', cols: 80, rows: 24 }], 5000);
    expect(firstOutputAt(rec, 5000)).toBe(0);
  });
});

describe('idle compression timeline', () => {
  const events: Recording['events'] = [
    { at: 200, kind: 'o', data: bytes('$ ') },
    { at: 1200, kind: 'o', data: bytes('ls\r\n') },
    { at: 11_200, kind: 'o', data: bytes('done\r\n') },
  ];

  it('acts as identity when skipIdle is disabled', () => {
    const tl = buildTimeline(events, 15_200, false);
    expect(tl.virtualTotal).toBe(15_200);
    expect(tl.savedMs).toBe(0);
    expect(tl.realToVirtual(6200)).toBe(6200);
    expect(tl.virtualToReal(6200)).toBe(6200);
  });

  it('compresses idle gaps over 2s to 0.5s while keeping short gaps intact', () => {
    const tl = buildTimeline(events, 15_200, true);
    // [0..200]=200, [200..1200]=1000, [1200..11200] (10s -> 500ms), [11200..15200] (4s -> 500ms)
    expect(tl.virtualTotal).toBe(2200);
    expect(tl.savedMs).toBe(13_000);

    expect(tl.realToVirtual(1200)).toBeCloseTo(1200, 5);
    expect(tl.realToVirtual(6200)).toBeCloseTo(1450, 5);
    expect(tl.realToVirtual(11_200)).toBeCloseTo(1700, 5);
    expect(tl.virtualToReal(1450)).toBeCloseTo(6200, 5);
    expect(tl.virtualToReal(1950)).toBeCloseTo(13_200, 5);
  });

  it('handles zero-duration recordings safely', () => {
    const tl = buildTimeline([], 0, true);
    expect(tl.virtualTotal).toBe(0);
    expect(tl.realToVirtual(100)).toBe(0);
    expect(tl.virtualToReal(100)).toBe(0);
  });
});

describe('responsive replay sizing', () => {
  it('keeps preferred font size when stage is large enough and shrinks for wide recordings', () => {
    expect(computeReplayFontSize(1200, 700, 80, 24, 14, 0.6)).toBe(14);
    expect(computeReplayFontSize(900, 600, 160, 45, 14, 0.6)).toBe(9);
  });

  it('clamps to minimum font size and computes fallback CSS scale when still wider than stage', () => {
    expect(computeReplayFontSize(600, 400, 240, 60, 14, 0.6)).toBe(8);
    expect(computeOverflowScale(600, 400, 1200, 500)).toBe(0.5);
    expect(computeOverflowScale(800, 600, 600, 400)).toBe(1);
  });
});

describe('session command timeline projection', () => {
  const sampleEvents: ChangeEvent[] = [
    {
      id: 1, window_id: 10, session_id: 99, device_id: 1, device_name: 'web01',
      seq: 1, kind: 'command', started_at: '2026-11-26T00:00:05.000Z',
      ended_at: '2026-11-26T00:00:05.250Z', cwd: '/etc/nginx', command: 'nginx -t', exit_code: 0,
    },
    {
      id: 2, window_id: 10, session_id: 77, device_id: 1, device_name: 'web01',
      seq: 2, kind: 'command', started_at: '2026-11-26T00:00:12.000Z',
      ended_at: '2026-11-26T00:00:13.000Z', cwd: '/etc/nginx', command: 'systemctl reload nginx', exit_code: 1,
    },
    {
      id: 3, window_id: 10, session_id: 77, device_id: 1, device_name: 'web01',
      seq: 1, kind: 'command', started_at: '2026-11-26T00:00:02.000Z',
      ended_at: '2026-11-26T00:00:02.120Z', cwd: '~', command: 'uptime', exit_code: 0,
    },
    {
      id: 4, window_id: 10, session_id: 77, device_id: 1, device_name: 'web01',
      seq: 3, kind: 'gap', started_at: '2026-11-26T00:00:35.000Z', gap: 'disconnected',
    },
  ];

  it('filters by session_id, sorts by seq, and computes relative timestamps', () => {
    const items = buildSessionTimeline(sampleEvents, 77, '2026-11-26T00:00:00.000Z', 30_000);
    expect(items.map(item => item.id)).toEqual([3, 2, 4]);
    expect(items[0]).toMatchObject({ atMs: 2000, durationMs: 120, command: 'uptime', exitCode: 0 });
    expect(items[1]).toMatchObject({ atMs: 12_000, durationMs: 1000, exitCode: 1 });
    expect(items[2]).toMatchObject({ atMs: 30_000, kind: 'gap', gap: 'disconnected', durationMs: null });
  });

  it('identifies the active command at any playback timestamp', () => {
    const items = buildSessionTimeline(sampleEvents, 77, '2026-11-26T00:00:00.000Z', 30_000);
    expect(activeCommandIdAt(items, 1000)).toBeNull();
    expect(activeCommandIdAt(items, 2000)).toBe(3);
    expect(activeCommandIdAt(items, 11_999)).toBe(3);
    expect(activeCommandIdAt(items, 12_500)).toBe(2);
    expect(activeCommandIdAt(items, 30_000)).toBe(4);
  });
});

describe('broadcast marks of a recording', () => {
  it('turns on and off marks into stretches, ignoring a mark that repeats the state', () => {
    const spans = broadcastSpans([
      { at: 500, on: false },
      { at: 1000, on: true },
      { at: 1500, on: true },
      { at: 4000, on: false },
      { at: 9000, on: true },
    ]);
    expect(spans).toEqual([{ from: 1000, to: 4000 }, { from: 9000, to: null }]);
    expect(isBroadcasting(spans, 999)).toBe(false);
    expect(isBroadcasting(spans, 1000)).toBe(true);
    expect(isBroadcasting(spans, 3999)).toBe(true);
    expect(isBroadcasting(spans, 4000)).toBe(false);
    expect(isBroadcasting(spans, 60_000)).toBe(true);
    expect(broadcastSpans([])).toEqual([]);
  });
});
