import { LosslessNumber, parse } from 'lossless-json';
import { ApiError, apiError } from '../../lib/api';
import type { LogRecordResponse } from './logsApi';

// Only an indexed original needs the source spelling of numeric tokens. Keep
// regular envelope fields (for example item.time) as native numbers.
function parseNumber(token: string) {
  const value = Number(token);
  return String(value) === token ? value : new LosslessNumber(token);
}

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
    return parse(text, null, { parseNumber }) as LogRecordResponse;
  } catch {
    throw new ApiError(response.status, '', 'request.failed');
  }
}
