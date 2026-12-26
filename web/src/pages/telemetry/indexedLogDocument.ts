import { parse } from 'lossless-json';
import { ApiError, apiError } from '../../lib/api';
import type { LogRecordResponse } from './logsApi';

export async function readIndexedLogDocument(path: string): Promise<LogRecordResponse> {
  let response: Response;
  let text: string;
  try {
    response = await fetch(`/api/v1${path}`, { credentials: 'same-origin' });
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
