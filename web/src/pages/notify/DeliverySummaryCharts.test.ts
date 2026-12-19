import { describe, expect, it } from 'vitest';
import type { Delivery } from './api';
import { deriveDeliverySummary } from './DeliverySummaryCharts';

describe('deriveDeliverySummary', () => {
  const now = new Date('2026-12-19T12:00:00Z');
  const items: Delivery[] = [
    {
      id: 1,
      channel_id: 7,
      channel_name: 'Ops',
      event: 'created',
      incident_id: 1,
      title: 'Alert',
      status: 'sent',
      attempts: 1,
      error: '',
      created_at: '2026-12-19T10:00:00.000Z',
      sent_at: '2026-12-19T10:00:00.500Z',
    },
    {
      id: 2,
      channel_id: 8,
      channel_name: 'MutedOnly',
      event: 'updated',
      incident_id: 1,
      title: 'Alert',
      status: 'muted',
      attempts: 0,
      error: '',
      created_at: '2026-12-19T10:01:00.000Z',
      sent_at: null,
    },
  ];

  it('refuses to derive when paginated', () => {
    expect(deriveDeliverySummary(items, 50, 7, 'UTC', now)).toBeNull();
  });

  it('computes latency and preserves null success rate when no terminal deliveries exist', () => {
    const out = deriveDeliverySummary(items, 2, 7, 'UTC', now)!;
    expect(out.daily[0].avg_latency_ms).toBeNull();
    expect(out.daily[6]).toMatchObject({ date: '2026-12-19', sent: 1, muted: 1, avg_latency_ms: 500 });
    expect(out.by_channel.find(c => c.channel_id === 7)?.success_rate).toBe(1);
    expect(out.by_channel.find(c => c.channel_id === 8)?.success_rate).toBeNull();
  });
});
