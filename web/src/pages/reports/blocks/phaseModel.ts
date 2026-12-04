import type { TimelineEvent } from '../types';

export const POSTMORTEM_PHASES = [
  'onset',
  'detect',
  'diagnose',
  'mitigate',
  'recover',
  'review',
] as const;

export type PostmortemPhase = (typeof POSTMORTEM_PHASES)[number];

export const KNOWN_TIMELINE_SOURCES = new Set([
  'alert',
  'system',
  'human',
  'ai',
  'investigation',
  'approval',
  'workflow',
  'postmortem',
]);

export interface PhaseSegment {
  phase: PostmortemPhase;
  present: boolean;
  count: number;
  firstAt: number | null;
  lastAt: number | null;
  durationMs: number | null;
}

export interface PhaseTimelineModel {
  segments: PhaseSegment[];
  nodes: TimelineEvent[];
  totalEvents: number;
  omittedNodes: number;
}

export function isPostmortemPhase(phase?: string): phase is PostmortemPhase {
  return typeof phase === 'string' && (POSTMORTEM_PHASES as readonly string[]).includes(phase);
}

/** Returns true when the timeline carries postmortem phase annotations on any event. */
export function hasPhaseTimeline(events?: TimelineEvent[]): boolean {
  return Array.isArray(events) && events.some(ev => isPostmortemPhase(ev.phase));
}

/** Maps a timeline event's source code to its reports i18n key; empty/unknown falls back to manual. */
export function resolveEventSourceKey(source?: string): string {
  const norm = (source ?? '').trim().toLowerCase();
  if (norm && KNOWN_TIMELINE_SOURCES.has(norm)) {
    return `pages.postmortem.sources.${norm}`;
  }
  return 'pages.postmortem.sources.manual';
}

/** Derives a human-readable event label from resolved label text, falling back to source + phase when empty. */
export function resolvePhaseEventLabel(
  event: TimelineEvent,
  resolvedLabel: string | undefined,
  translate: (key: string) => string,
): string {
  const text = (resolvedLabel ?? '').trim();
  if (text) return text;
  const phaseText = isPostmortemPhase(event.phase)
    ? translate(`pages.postmortem.phases.${event.phase}`)
    : '';
  const sourceText = translate(resolveEventSourceKey(event.source));
  if (phaseText && sourceText && sourceText !== phaseText) {
    return `${sourceText} · ${phaseText}`;
  }
  return phaseText || sourceText;
}

/** Formats segment duration concisely without inventing zeros for negative values. */
export function formatPhaseDuration(durationMs: number, isEn: boolean): string {
  if (!Number.isFinite(durationMs) || durationMs < 0) return '—';
  if (durationMs < 1000) return isEn ? '<1 s' : '<1 秒';
  const totalSec = Math.round(durationMs / 1000);
  if (totalSec < 60) return isEn ? `${totalSec} s` : `${totalSec} 秒`;
  const totalMin = Math.floor(totalSec / 60);
  const remSec = totalSec % 60;
  if (totalMin < 60) {
    if (totalMin < 5 && remSec > 0) {
      return isEn ? `${totalMin}m ${remSec}s` : `${totalMin} 分 ${remSec} 秒`;
    }
    return isEn ? `${totalMin} min` : `${totalMin} 分钟`;
  }
  const hours = Math.floor(totalMin / 60);
  const remMin = totalMin % 60;
  if (remMin === 0) {
    return isEn ? `${hours}h` : `${hours} 小时`;
  }
  return isEn ? `${hours}h ${remMin}m` : `${hours} 小时 ${remMin} 分钟`;
}

/**
 * Segments a timeline into the six fixed postmortem phases (`onset` -> `review`), computes
 * inter-phase durations where neighboring timestamps exist, and picks up to `maxRows` key nodes.
 */
export function buildPhaseTimeline(events: TimelineEvent[], maxRows = 12): PhaseTimelineModel {
  const sorted = events
    .filter(ev => Number.isFinite(ev.at))
    .slice()
    .sort((a, b) => a.at - b.at);

  const byPhase = new Map<PostmortemPhase, TimelineEvent[]>();
  for (const phase of POSTMORTEM_PHASES) {
    byPhase.set(phase, []);
  }
  for (const ev of sorted) {
    if (isPostmortemPhase(ev.phase)) {
      byPhase.get(ev.phase)!.push(ev);
    }
  }

  const rawSegments: PhaseSegment[] = POSTMORTEM_PHASES.map(phase => {
    const list = byPhase.get(phase)!;
    return {
      phase,
      present: list.length > 0,
      count: list.length,
      firstAt: list[0]?.at ?? null,
      lastAt: list[list.length - 1]?.at ?? null,
      durationMs: null,
    };
  });

  for (let i = 0; i < rawSegments.length; i += 1) {
    const cur = rawSegments[i];
    if (!cur.present || cur.firstAt === null) continue;
    let nextPresent: PhaseSegment | undefined;
    for (let j = i + 1; j < rawSegments.length; j += 1) {
      if (rawSegments[j].present && rawSegments[j].firstAt !== null) {
        nextPresent = rawSegments[j];
        break;
      }
    }
    if (nextPresent && nextPresent.firstAt !== null && nextPresent.firstAt >= cur.firstAt) {
      cur.durationMs = nextPresent.firstAt - cur.firstAt;
    } else if (cur.lastAt !== null && cur.lastAt > cur.firstAt) {
      cur.durationMs = cur.lastAt - cur.firstAt;
    }
  }

  let nodes: TimelineEvent[];
  if (sorted.length <= maxRows) {
    nodes = sorted;
  } else {
    const picked = new Set<TimelineEvent>();
    for (const phase of POSTMORTEM_PHASES) {
      const first = byPhase.get(phase)![0];
      if (first && picked.size < maxRows) {
        picked.add(first);
      }
    }
    for (const ev of sorted) {
      if (picked.size >= maxRows) break;
      if (isPostmortemPhase(ev.phase) && !picked.has(ev)) {
        picked.add(ev);
      }
    }
    for (const ev of sorted) {
      if (picked.size >= maxRows) break;
      if (!picked.has(ev)) {
        picked.add(ev);
      }
    }
    nodes = sorted.filter(ev => picked.has(ev));
  }

  return {
    segments: rawSegments,
    nodes,
    totalEvents: sorted.length,
    omittedNodes: Math.max(0, sorted.length - nodes.length),
  };
}
