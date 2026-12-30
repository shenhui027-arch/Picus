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

  it('separates unconfirmed attempts from skips and counts only confirmed results in the selected window', () => {
    const skipped: Delivery = { ...items[0], id: 3, status: 'skipped', sent_at: null };
    const unknown = { ...skipped, id: 4, error_code: 'notify.delivery_unknown' };
    const records: Delivery[] = [
      ...items, skipped, unknown,
      { ...unknown, id: 5, channel_id: 8, channel_name: 'MutedOnly' },
      { ...skipped, id: 6, status: 'failed' },
      { ...items[0], id: 7, created_at: '2026-12-12T23:59:59Z' },
    ];
    const out = deriveDeliverySummary(records, records.length, 7, 'UTC', now)!;
    expect(out.total).toBe(6);
    expect(out.by_event).toEqual({ created: 5, updated: 1 });
    expect(out.daily[6]).toMatchObject({ sent: 1, failed: 1, skipped: 1, unknown: 2 });
    expect(out.by_channel).toMatchObject([
      { channel_id: 7, total: 4, unknown: 1, success_rate: 0.5 },
      { channel_id: 8, total: 2, unknown: 1, success_rate: null },
    ]);
  });
});
