import type { ChangeEvent, Recording, RecordingEvent } from './api';

export const IDLE_THRESHOLD_MS = 2000;
export const IDLE_COMPRESSED_MS = 500;

export interface TimelineSegment {
  realStart: number;
  realEnd: number;
  virtualStart: number;
  virtualEnd: number;
  compressed: boolean;
}

export interface ReplayTimeline {
  realTotal: number;
  virtualTotal: number;
  savedMs: number;
  segments: TimelineSegment[];
  realToVirtual(realMs: number): number;
  virtualToReal(virtualMs: number): number;
}

export interface SessionCommandItem {
  id: number;
  seq: number;
  kind: 'command' | 'gap';
  atMs: number;
  durationMs: number | null;
  command: string;
  cwd: string;
  exitCode: number | null;
  gap: string;
}

const decoder = new TextDecoder();

/** Strips CSI, OSC and single-character ESC control sequences to inspect visible terminal text. */
export function stripAnsi(text: string): string {
  return text
    .replace(/\x1b\][^\x07\x1b]*(?:\x07|\x1b\\)/g, '')
    .replace(/\x1b\[[0-?]*[ -/]*[@-~]/g, '')
    .replace(/\x1b[@-Z\\-_]/g, '');
}

export function hasVisibleOutput(bytes: Uint8Array): boolean {
  if (bytes.length === 0) return false;
  return /\S/.test(stripAnsi(decoder.decode(bytes)));
}

/**
 * Finds the timestamp of the first visible output burst (prompt / login banner) so opening a
 * replay immediately presents content instead of a blank screen.
 */
export function firstOutputAt(recording: Recording, totalRealMs: number): number {
  const { events } = recording;
  const firstVisible = events.findIndex(event => event.kind === 'o' && hasVisibleOutput(event.data));
  const startIndex = firstVisible >= 0
    ? firstVisible
    : events.findIndex(event => event.kind === 'o' && event.data.length > 0);
  if (startIndex < 0) return 0;

  const firstAt = events[startIndex].at;
  let prevAt = firstAt;
  let endAt = firstAt;
  for (let i = startIndex + 1; i < events.length; i++) {
    const at = events[i].at;
    if (at - prevAt > 150 || at > firstAt + 500) break;
    prevAt = at;
    endAt = at;
  }
  return Math.min(totalRealMs, Math.max(0, endAt));
}

/**
 * Builds a monotonic piecewise-linear mapping between real recording time and playback time.
 * When `skipIdle` is enabled, any idle span longer than 2s is compressed to 0.5s.
 */
export function buildTimeline(
  events: RecordingEvent[],
  totalRealMs: number,
  skipIdle: boolean,
  idleThresholdMs = IDLE_THRESHOLD_MS,
  compressedGapMs = IDLE_COMPRESSED_MS,
): ReplayTimeline {
  const realTotal = Math.max(0, totalRealMs);
  if (realTotal === 0) {
    return {
      realTotal: 0,
      virtualTotal: 0,
      savedMs: 0,
      segments: [],
      realToVirtual: () => 0,
      virtualToReal: () => 0,
    };
  }

  const points: number[] = [0];
  for (const event of events) {
    const at = Math.min(realTotal, Math.max(0, event.at));
    if (at > points[points.length - 1]) points.push(at);
  }
  if (realTotal > points[points.length - 1]) points.push(realTotal);

  const segments: TimelineSegment[] = [];
  let virtualCursor = 0;
  for (let i = 0; i < points.length - 1; i++) {
    const realStart = points[i];
    const realEnd = points[i + 1];
    const realDur = realEnd - realStart;
    const compressed = skipIdle && realDur > idleThresholdMs;
    const virtualDur = compressed ? Math.min(realDur, compressedGapMs) : realDur;
    segments.push({
      realStart,
      realEnd,
      virtualStart: virtualCursor,
      virtualEnd: virtualCursor + virtualDur,
      compressed,
    });
    virtualCursor += virtualDur;
  }

  const virtualTotal = virtualCursor;

  const realToVirtual = (realMs: number): number => {
    const r = Math.min(realTotal, Math.max(0, realMs));
    for (const seg of segments) {
      if (r <= seg.realEnd) {
        const span = seg.realEnd - seg.realStart;
        if (span <= 0) return seg.virtualStart;
        const ratio = (r - seg.realStart) / span;
        return seg.virtualStart + ratio * (seg.virtualEnd - seg.virtualStart);
      }
    }
    return virtualTotal;
  };

  const virtualToReal = (virtualMs: number): number => {
    const v = Math.min(virtualTotal, Math.max(0, virtualMs));
    for (const seg of segments) {
      if (v <= seg.virtualEnd) {
        const span = seg.virtualEnd - seg.virtualStart;
        if (span <= 0) return seg.realStart;
        const ratio = (v - seg.virtualStart) / span;
        return seg.realStart + ratio * (seg.realEnd - seg.realStart);
      }
    }
    return realTotal;
  };

  return {
    realTotal,
    virtualTotal,
    savedMs: Math.max(0, realTotal - virtualTotal),
    segments,
    realToVirtual,
    virtualToReal,
  };
}

/** Computes the largest integer font size (bounded by `baseFontSize` and `minFontSize`) that fits the stage. */
export function computeReplayFontSize(
  stageW: number,
  stageH: number,
  cols: number,
  rows: number,
  baseFontSize: number,
  charWidthRatio: number,
  lineHeight = 1.2,
  minFontSize = 8,
  scrollbarReserve = 18,
): number {
  if (stageW <= 0 || stageH <= 0 || cols <= 0 || rows <= 0) return baseFontSize;
  const maxW = Math.floor(Math.max(1, stageW - scrollbarReserve) / (cols * Math.max(0.3, charWidthRatio)));
  const maxH = Math.floor(stageH / (rows * lineHeight));
  return Math.max(minFontSize, Math.min(baseFontSize, maxW, maxH));
}

/** Fallback scale factor when even the minimum font size overflows a narrow viewport. */
export function computeOverflowScale(stageW: number, stageH: number, naturalW: number, naturalH: number): number {
  if (stageW <= 0 || stageH <= 0 || naturalW <= 0 || naturalH <= 0) return 1;
  return Math.min(1, stageW / naturalW, stageH / naturalH);
}

/** Filters change events for the current session and projects them onto recording-relative milliseconds. */
export function buildSessionTimeline(
  events: ChangeEvent[],
  sessionId: number,
  originIso: string,
  totalRealMs: number,
): SessionCommandItem[] {
  const originMs = Date.parse(originIso);
  const items: SessionCommandItem[] = [];
  for (const event of events) {
    if (event.session_id !== sessionId) continue;
    const startedMs = Date.parse(event.started_at);
    const atMs = Number.isFinite(originMs) && Number.isFinite(startedMs)
      ? Math.max(0, Math.min(totalRealMs, startedMs - originMs))
      : 0;
    const endedMs = event.ended_at ? Date.parse(event.ended_at) : NaN;
    const durationMs = Number.isFinite(startedMs) && Number.isFinite(endedMs)
      ? Math.max(0, endedMs - startedMs)
      : null;
    items.push({
      id: event.id,
      seq: event.seq,
      kind: event.kind === 'gap' ? 'gap' : 'command',
      atMs,
      durationMs,
      command: event.command ?? '',
      cwd: event.cwd ?? '',
      exitCode: event.exit_code ?? null,
      gap: event.gap ?? '',
    });
  }
  items.sort((a, b) => a.seq - b.seq || a.atMs - b.atMs);
  return items;
}

export function activeCommandIdAt(items: SessionCommandItem[], realMs: number): number | null {
  let active: number | null = null;
  for (const item of items) {
    if (item.atMs <= realMs) active = item.id;
    else break;
  }
  return active;
}
