import { api, ApiError } from '../../lib/api';

export type QueryDialect = 'promql' | 'logql' | 'traceql';
export type QueryTranslateDirection = 'nl_to_query' | 'query_to_nl';

export interface QueryClause {
  expr: string;
  meaning: string;
}

export interface TranslateQueryRequest {
  dialect: QueryDialect;
  direction: QueryTranslateDirection;
  input: string;
  language?: string;
}

export interface TranslateQueryResponse {
  dialect: QueryDialect;
  direction: QueryTranslateDirection;
  query: string;
  explanation: string;
  clauses: QueryClause[];
  risk_warnings: string[];
  optimization_tips: string[];
  valid: boolean;
  syntax_error?: string;
  metrics_used: string[];
}

export const DIALECT_LABELS: Record<QueryDialect, string> = {
  promql: 'PromQL',
  logql: 'LogQL',
  traceql: 'TraceQL',
};

export function normalizeTranslateLanguage(lng?: string): 'zh-CN' | 'en' | 'zh-TW' {
  const lower = (lng ?? '').toLowerCase();
  if (lower.startsWith('en')) return 'en';
  if (lower.startsWith('zh-tw') || lower.startsWith('zh-hk') || lower.startsWith('zh-hant')) return 'zh-TW';
  return 'zh-CN';
}

export function isNoModelError(error: unknown): boolean {
  return error instanceof ApiError && (error.code === 'dslcopilot.no_model' || error.status === 503);
}

/** Resolves a user-facing error message for translation failures without disrupting manual editing. */
export function resolveTranslateError(
  error: unknown,
  messages: { noModel: string; fallback: string },
): string {
  if (isNoModelError(error)) return messages.noModel;
  if (error instanceof ApiError && error.message) return error.message;
  return messages.fallback;
}

/** Calls POST /api/v1/dsl/query/translate for bidirectional PromQL / LogQL / TraceQL translation. */
export function translateObservabilityQuery(
  req: TranslateQueryRequest,
  signal?: AbortSignal,
): Promise<TranslateQueryResponse> {
  return api<TranslateQueryResponse>('/dsl/query/translate', {
    method: 'POST',
    body: req,
    signal,
  });
}
