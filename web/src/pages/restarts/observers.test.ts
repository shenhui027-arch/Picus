import { describe, expect, it, vi } from 'vitest';
import type { RestartObserver } from './api';
import { observerLook } from './Observers';

// The app's i18n setup needs a page; these tests pass their own t.
vi.mock('../../i18n', () => ({ default: { language: 'en', t: (key: string) => key } }));

// Echoes the key, so a test sees which wording was picked.
const t = ((key: string) => key) as never;

const observer = (extra: Partial<RestartObserver>): RestartObserver => ({
  host: 'device:1', form: 'systemd', observable: true, reason: '', detail: '', hooks: false, ...extra,
});

describe('observerLook', () => {
  it('names how systemd is watched when the Edge says so', () => {
    expect(observerLook(observer({ mode: 'journal' }), t)).toMatchObject({ label: 'form.systemd · observers.mode.journal', tone: 'neutral' });
    expect(observerLook(observer({ mode: 'properties', detail: 'journal unreadable' }), t))
      .toEqual({ label: 'form.systemd · observers.mode.properties', tone: 'warn', why: 'journal unreadable' });
  });

  it('falls back to the detail for an Edge too old to report the mode', () => {
    expect(observerLook(observer({}), t)).toMatchObject({ label: 'form.systemd · observers.on', tone: 'neutral' });
    expect(observerLook(observer({ detail: 'polling' }), t)).toMatchObject({ label: 'form.systemd · observers.reduced', tone: 'warn' });
  });

  it('ignores a mode on a form it cannot watch', () => {
    expect(observerLook(observer({ observable: false, mode: 'journal', reason: 'journal_denied' }), t))
      .toMatchObject({ label: 'form.systemd · observers.off', tone: 'bad' });
  });
});
