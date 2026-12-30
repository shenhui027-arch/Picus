import { parse } from 'lossless-json';
import { ApiError, apiError, sessionFetch } from '../../lib/api';
import type { LogRecordResponse } from './logsApi';

export async function readIndexedLogDocument(path: string): Promise<LogRecordResponse> {
  const response = await sessionFetch(`/api/v1${path}`, { credentials: 'same-origin' });
  let text: string;
  try {
    text = await response.text();
  } catch {
    throw new ApiError(0, '', 'network.unreachable');
  }
  if (!response.ok) {
    let error: unknown;
    try { error = JSON.parse(text); } catch { error = null; }
    throw apiError(response.status, error);
  }
  try {
    const record: LogRecordResponse = JSON.parse(text);
    // Keep the response envelope native. Only the original requires exact JSON
    // numbers, including nested values beyond the browser's numeric precision.
    if (record.available && record.document) {
      record.document = (parse(text) as LogRecordResponse).document;
    }
    return record;
  } catch {
    throw new ApiError(response.status, '', 'request.failed');
  }
}
