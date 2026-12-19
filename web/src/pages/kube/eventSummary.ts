import type { EventSummary, KubeEvent } from './api';

const stepSeconds = [60, 300, 900, 3600, 21600, 86400];
const maxBuckets = 24;
const maxReasons = 10;

/**
 * Client-side fallback summary for Kubernetes events ONLY when the server
 * omitted `summary` and returned the full result set (`total <= items.length`).
 */
export function summarizeClientEvents(items: KubeEvent[]): EventSummary {
  const reasonMap = new Map<string, number>();
  let minMs = Infinity;
  let maxMs = -Infinity;
  const parsed: { event: KubeEvent; ms: number | null; weight: number }[] = [];

  for (const event of items) {
    const weight = event.count > 0 ? event.count : 1;
    if (event.type === 'Warning' && event.reason) {
      reasonMap.set(event.reason, (reasonMap.get(event.reason) ?? 0) + weight);
    }
    const raw = event.last_seen ?? event.first_seen;
    const ms = raw ? Date.parse(raw) : NaN;
    if (Number.isFinite(ms)) {
      if (ms < minMs) minMs = ms;
      if (ms > maxMs) maxMs = ms;
      parsed.push({ event, ms, weight });
    } else {
      parsed.push({ event, ms: null, weight });
    }
  }

  const buckets: EventSummary['buckets'] = [];
  if (Number.isFinite(minMs) && Number.isFinite(maxMs)) {
    const spanSec = Math.max(0, (maxMs - minMs) / 1000);
    let step = stepSeconds[stepSeconds.length - 1];
    for (const candidate of stepSeconds) {
      if (spanSec <= candidate * (maxBuckets - 1)) {
        step = candidate;
        break;
      }
    }
    const stepMs = step * 1000;
    const startMs = Math.floor(minMs / stepMs) * stepMs;
    const endMs = Math.floor(maxMs / stepMs) * stepMs;
    const count = Math.min(maxBuckets, Math.max(1, Math.floor((endMs - startMs) / stepMs) + 1));
    for (let i = 0; i < count; i += 1) {
      buckets.push({ time: new Date(startMs + i * stepMs).toISOString(), normal: 0, warning: 0 });
    }
    for (const { event, ms, weight } of parsed) {
      if (ms === null) continue;
      const idx = Math.max(0, Math.min(buckets.length - 1, Math.floor((ms - startMs) / stepMs)));
      if (event.type === 'Warning') buckets[idx].warning += weight;
      else buckets[idx].normal += weight;
    }
  }

  const reasons = Array.from(reasonMap, ([reason, count]) => ({ reason, count }))
    .sort((a, b) => (b.count !== a.count ? b.count - a.count : a.reason.localeCompare(b.reason)))
    .slice(0, maxReasons);

  return { buckets, reasons };
}
