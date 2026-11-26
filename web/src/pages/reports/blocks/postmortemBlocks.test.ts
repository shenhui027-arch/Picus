import { describe, expect, it } from 'vitest';
import {
  buildPhaseTimeline,
  formatPhaseDuration,
  hasPhaseTimeline,
  resolveEventSourceKey,
  resolvePhaseEventLabel,
} from './phaseModel';
import {
  isActionItemOverdue,
  isPostmortemActionItemsTable,
  isPostmortemDisposalTable,
} from './postmortemTables';

describe('phaseTimeline', () => {
  const base = Date.parse('2026-11-26T01:00:00Z');

  it('detects phase timelines accurately', () => {
    expect(hasPhaseTimeline(undefined)).toBe(false);
    expect(hasPhaseTimeline([{ at: base, kind: 'alert' }])).toBe(false);
    expect(hasPhaseTimeline([{ at: base, kind: 'onset', phase: 'onset' }])).toBe(true);
  });

  it('segments the six phases in order, skips empty phases as missing, and computes durations', () => {
    const events = [
      { at: base + 600_000, kind: 'recovery', phase: 'recover', source: 'system', label: '恢复正常' },
      { at: base, kind: 'onset', phase: 'onset', source: 'alert', label: '慢查上升' },
      { at: base + 120_000, kind: 'alert', phase: 'detect', source: 'alert', label: '触发告警' },
      { at: base + 300_000, kind: 'mitigate', phase: 'mitigate', source: 'approval', label: '执行限流' },
      { at: base + 900_000, kind: 'review', phase: 'review', source: 'postmortem', label: '' },
    ];

    const model = buildPhaseTimeline(events);
    expect(model.segments.map(s => s.phase)).toEqual([
      'onset',
      'detect',
      'diagnose',
      'mitigate',
      'recover',
      'review',
    ]);
    // onset -> detect = 120s
    expect(model.segments[0].present).toBe(true);
    expect(model.segments[0].durationMs).toBe(120_000);
    // detect -> mitigate (skips missing diagnose) = 180s
    expect(model.segments[1].present).toBe(true);
    expect(model.segments[1].durationMs).toBe(180_000);
    // diagnose missing
    expect(model.segments[2].present).toBe(false);
    expect(model.segments[2].durationMs).toBeNull();
    // mitigate -> recover = 300s
    expect(model.segments[3].durationMs).toBe(300_000);
    // recover -> review = 300s
    expect(model.segments[4].durationMs).toBe(300_000);
    // terminal single review point has null duration (never 0)
    expect(model.segments[5].present).toBe(true);
    expect(model.segments[5].durationMs).toBeNull();
    // sorted ascending
    expect(model.nodes[0].phase).toBe('onset');
    expect(model.nodes[4].phase).toBe('review');
  });

  it('caps key nodes at 12 rows while preserving phased milestones', () => {
    const events = Array.from({ length: 18 }, (_, i) => ({
      at: base + i * 30_000,
      kind: i === 15 ? 'recovery' : 'note',
      phase: i === 0 ? 'onset' : i === 4 ? 'detect' : i === 15 ? 'recover' : '',
      source: i === 0 ? 'alert' : '',
      label: `event-${i}`,
    }));

    const model = buildPhaseTimeline(events, 12);
    expect(model.nodes).toHaveLength(12);
    expect(model.omittedNodes).toBe(6);
    expect(model.nodes.some(ev => ev.phase === 'onset')).toBe(true);
    expect(model.nodes.some(ev => ev.phase === 'detect')).toBe(true);
    expect(model.nodes.some(ev => ev.phase === 'recover')).toBe(true);
  });

  it('maps timeline sources with empty/unknown falling back to manual and derives labels when blank', () => {
    expect(resolveEventSourceKey('approval')).toBe('pages.postmortem.sources.approval');
    expect(resolveEventSourceKey('')).toBe('pages.postmortem.sources.manual');
    expect(resolveEventSourceKey(undefined)).toBe('pages.postmortem.sources.manual');
    expect(resolveEventSourceKey('unknown_src')).toBe('pages.postmortem.sources.manual');

    const dict: Record<string, string> = {
      'pages.postmortem.phases.diagnose': '定位',
      'pages.postmortem.sources.investigation': '调查',
      'pages.postmortem.sources.manual': '补充记录',
    };
    const label = resolvePhaseEventLabel(
      { at: base, kind: 'diagnose', phase: 'diagnose', source: 'investigation' },
      '',
      key => dict[key] ?? key,
    );
    expect(label).toBe('调查 · 定位');
    expect(formatPhaseDuration(120_000, false)).toBe('2 分钟');
    expect(formatPhaseDuration(90_000, true)).toBe('1m 30s');
  });
});

describe('postmortemTables', () => {
  it('checks overdue action items in site timezone only when open and due date has passed', () => {
    const now = new Date('2026-11-26T02:00:00Z'); // 2026-11-26 10:00 Asia/Shanghai
    expect(isActionItemOverdue('2026-11-25', 'open', 'Asia/Shanghai', now)).toBe(true);
    expect(isActionItemOverdue('2026-11-26', 'open', 'Asia/Shanghai', now)).toBe(false);
    expect(isActionItemOverdue('2026-11-27', 'open', 'Asia/Shanghai', now)).toBe(false);
    expect(isActionItemOverdue('2026-11-25', 'done', 'Asia/Shanghai', now)).toBe(false);
    expect(isActionItemOverdue('', 'open', 'Asia/Shanghai', now)).toBe(false);
  });

  it('recognizes action_items and disposal tables by key or column structure', () => {
    expect(isPostmortemActionItemsTable('action_items', [])).toBe(true);
    expect(
      isPostmortemActionItemsTable(undefined, [{ key: 'text' }, { key: 'type' }, { key: 'due' }, { key: 'status' }]),
    ).toBe(true);
    expect(isPostmortemDisposalTable('disposal', [])).toBe(true);
    expect(
      isPostmortemDisposalTable(undefined, [{ key: 'at' }, { key: 'kind' }, { key: 'finished_at' }]),
    ).toBe(true);
  });
});
