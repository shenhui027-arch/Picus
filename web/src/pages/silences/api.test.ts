import { expect, it, vi } from 'vitest';
import { silencePreviewState, type Matcher } from './api';

vi.mock('../../lib/api', () => ({ api: vi.fn() }));

const service: Matcher = { name: 'service', value: 'api', is_equal: true, is_regex: false };
const instance: Matcher = { name: 'instance', value: 'api-1', is_equal: true, is_regex: false };
const narrow = [service, instance];
const broad = [service];
const narrowResult: Parameters<typeof silencePreviewState>[2] = {
  status: 'success',
  fetchStatus: 'idle',
  data: { total: 1, alerts: [] },
  isPlaceholderData: false,
  errorUpdateCount: 0,
};

it('hides the one-instance count and blocks creating a service silence until its preview returns', () => {
  expect(silencePreviewState(narrow, narrow, narrowResult, null)).toMatchObject({ canSubmit: true, data: { total: 1 } });
  expect(silencePreviewState(broad, narrow, narrowResult, null)).toEqual({ status: 'loading', canSubmit: false });
  expect(silencePreviewState(broad, broad, { ...narrowResult, isPlaceholderData: true }, null)).toEqual({ status: 'loading', canSubmit: false });
  expect(silencePreviewState(broad, broad, { ...narrowResult, fetchStatus: 'fetching' }, null)).toEqual({ status: 'loading', canSubmit: false });
  const broadResult = { ...narrowResult, data: { total: 22, alerts: [] } };
  expect(silencePreviewState(broad, broad, broadResult, null)).toMatchObject({ canSubmit: true, data: { total: 22 } });
});

it('requires confirmation for the current failed preview and hides any cached count', () => {
  const failed = { ...narrowResult, status: 'error' as const, errorUpdateCount: 1 };
  expect(silencePreviewState(narrow, narrow, failed, null)).toEqual({ status: 'error', canSubmit: false });
  const confirmation = { matchers: narrow, errorUpdateCount: 1 };
  expect(silencePreviewState(narrow, narrow, failed, confirmation)).toEqual({ status: 'error', canSubmit: true });
  expect(silencePreviewState(broad, broad, failed, confirmation)).toEqual({ status: 'error', canSubmit: false });
  expect(silencePreviewState(narrow, narrow, { ...failed, errorUpdateCount: 2 }, confirmation)).toEqual({ status: 'error', canSubmit: false });
});
