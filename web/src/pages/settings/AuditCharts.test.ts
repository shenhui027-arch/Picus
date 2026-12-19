import { describe, expect, it } from 'vitest';
import type { AuditRow } from './api';
import { actionModulePrefix, deriveAuditSummaryFromRows } from './AuditCharts';

function makeRow(id: number, at: string, actor: string, action: string, source = '10.0.0.1'): AuditRow {
  return { id, at, actor, action, target: '', source, detail: {} };
}

describe('AuditCharts helpers', () => {
  it('extracts module prefix like Postgres split_part(action, ".", 1)', () => {
    expect(actionModulePrefix('llm.model.update')).toBe('llm');
    expect(actionModulePrefix('login')).toBe('login');
    expect(actionModulePrefix('.leading')).toBe('other');
    expect(actionModulePrefix('')).toBe('other');
  });

  it('returns null when total exceeds loaded rows to avoid partial fake charts', () => {
    const rows = [makeRow(1, '2026-12-19T05:00:00Z', 'admin', 'login')];
    expect(deriveAuditSummaryFromRows(rows, 2, '7d', new Date('2026-12-19T06:00:00Z'))).toBeNull();
  });

  it('buckets rows explicitly and aggregates top actors, actions and sources', () => {
    const now = new Date('2026-12-19T12:00:00.000Z');
    const rows = [
      makeRow(1, '2026-12-19T11:55:00.000Z', 'admin', 'llm.model.update', '10.0.0.1'),
      makeRow(2, '2026-12-19T11:56:00.000Z', 'admin', 'llm.provider.test', '10.0.0.1'),
      makeRow(3, '2026-12-19T11:40:00.000Z', 'alice', 'mcp.server.create', '10.0.0.2'),
    ];
    const summary = deriveAuditSummaryFromRows(rows, 3, '1h', now);
    expect(summary).not.toBeNull();
    expect(summary?.bucket_unit).toBe('5m');
    expect(summary?.buckets).toHaveLength(12);
    expect(summary?.modules).toEqual(['llm', 'mcp']);
    expect(summary?.actors).toEqual([
      { key: 'admin', count: 2 },
      { key: 'alice', count: 1 },
    ]);
    expect(summary?.sources).toEqual([
      { key: '10.0.0.1', count: 2 },
      { key: '10.0.0.2', count: 1 },
    ]);
  });
});
