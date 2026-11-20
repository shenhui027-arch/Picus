import { describe, expect, it } from 'vitest';
import { alertNote, runbooksOf, safeLink } from './annotations';
import type { IncidentAlert } from './api';

const alert = (over: Partial<IncidentAlert>): IncidentAlert => ({ fingerprint: 'f', name: 'HighLatency', status: 'firing', starts_at: '2026-11-21T00:00:00Z', ...over });

describe('safeLink', () => {
  it('keeps absolute http and https links', () => {
    expect(safeLink('https://wiki.example.com/runbooks/db')).toBe('https://wiki.example.com/runbooks/db');
    expect(safeLink(' HTTP://wiki.example.com/a b ')).toBe('http://wiki.example.com/a%20b');
  });
  it('drops scripts, data, relative links and user info', () => {
    for (const raw of ['javascript:alert(1)', 'JavaScript:alert(1)', 'data:text/html,x', '/runbooks/db', '//wiki.example.com/x', 'https://u:p@wiki.example.com/', '', undefined]) {
      expect(safeLink(raw)).toBeNull();
    }
  });
});

describe('runbooksOf', () => {
  it('lists each safe runbook once, in order', () => {
    const got = runbooksOf([
      alert({ fingerprint: 'a', runbook_url: 'https://wiki/x' }),
      alert({ fingerprint: 'b', name: 'Other', runbook_url: 'javascript:alert(1)' }),
      alert({ fingerprint: 'c', name: 'Third', runbook_url: 'https://wiki/x' }),
      alert({ fingerprint: 'd', name: 'Fourth', runbook_url: 'https://wiki/y' }),
    ]);
    expect(got).toEqual([{ url: 'https://wiki/x', alert: 'HighLatency' }, { url: 'https://wiki/y', alert: 'Fourth' }]);
  });
});

describe('alertNote', () => {
  const incident = { title: 'Latency high on api', description: 'p99  above 1s\nfor 5m' };
  it('leaves out what repeats the incident', () => {
    expect(alertNote(alert({ summary: 'Latency high on api', description: 'p99 above 1s for 5m' }), incident)).toEqual({ summary: '', description: '' });
  });
  it('keeps what the alert adds', () => {
    expect(alertNote(alert({ summary: 'Latency high on web', description: 'p99 above 2s' }), incident)).toEqual({ summary: 'Latency high on web', description: 'p99 above 2s' });
  });
});
