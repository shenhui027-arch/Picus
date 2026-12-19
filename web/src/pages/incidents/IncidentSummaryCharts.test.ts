import { describe, expect, it } from 'vitest';
import type { IncidentGroup } from './api';
import { deriveIncidentSummaryFromGroups } from './IncidentSummaryCharts';

describe('deriveIncidentSummaryFromGroups', () => {
  const now = new Date('2026-12-19T12:00:00Z');
  const group: IncidentGroup = {
    id: 1,
    primary_id: 10,
    primary_pinned: false,
    started_at: '2026-12-19T10:00:00Z',
    severity: 'P1',
    status: 'resolved',
    ended_at: '2026-12-19T10:10:00Z',
    member_count: 1,
    impact: null,
    members: [
      {
        id: 10,
        group_key: 'k',
        title: 'API down',
        description: '',
        severity: 'P1',
        status: 'resolved',
        service: 'api',
        assignee: '',
        assignee_name: '',
        labels: {},
        alert_count: 2,
        firing_count: 0,
        started_at: '2026-12-19T10:00:00Z',
        last_seen_at: '2026-12-19T10:05:00Z',
        resolved_at: '2026-12-19T10:10:00Z',
        closed_at: null,
        rule: 'APIDown',
        object_kind: 'service',
        object: 'api',
        group_id: 1,
        source: 'auto',
        related_to: null,
        score: 1,
        reasons: [],
        joined_at: '2026-12-19T10:00:00Z',
        flapping: { count: 0, typical_seconds: 0, flapping: false },
      },
    ],
  };

  it('refuses to derive when paginated', () => {
    expect(deriveIncidentSummaryFromGroups([group], 5, 7, 'UTC', now)).toBeNull();
  });

  it('preserves null MTTR on days without resolved incidents', () => {
    const out = deriveIncidentSummaryFromGroups([group], 1, 7, 'UTC', now)!;
    expect(out.daily).toHaveLength(7);
    expect(out.daily[0].avg_mttr_seconds).toBeNull();
    expect(out.daily[6]).toMatchObject({ date: '2026-12-19', p1: 1, avg_mttr_seconds: 600 });
    expect(out.top_services[0]).toMatchObject({ service: 'api', total: 1, p1: 1 });
  });
});
